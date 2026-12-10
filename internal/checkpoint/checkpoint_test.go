package checkpoint

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
)

// fakeAPIServer serves GET pod and the nodes/proxy checkpoint POST, recording
// the checkpoint paths it was asked for.
func fakeAPIServer(t *testing.T, pod *corev1.Pod, failContainer string) (*httptest.Server, *[]string) {
	t.Helper()
	var calls []string
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/namespaces/"+pod.Namespace+"/pods/"+pod.Name, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(pod)
	})
	mux.HandleFunc("/api/v1/nodes/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("checkpoint request method = %s, want POST", r.Method)
		}
		calls = append(calls, r.URL.Path)
		parts := strings.Split(r.URL.Path, "/")
		container := parts[len(parts)-1]
		if container == failContainer {
			http.Error(w, "checkpoint failed", http.StatusInternalServerError)
			return
		}
		_ = json.NewEncoder(w).Encode(kubeletResponse{Items: []string{"/var/lib/kubelet/checkpoints/" + container + ".tar"}})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, &calls
}

func clientFor(t *testing.T, srv *httptest.Server) kubernetes.Interface {
	t.Helper()
	cs, err := kubernetes.NewForConfig(&rest.Config{Host: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	return cs
}

func runningPod(containers ...string) *corev1.Pod {
	p := &corev1.Pod{
		TypeMeta:   metav1.TypeMeta{Kind: "Pod", APIVersion: "v1"},
		ObjectMeta: metav1.ObjectMeta{Name: "consumer-0", Namespace: "default"},
		Spec:       corev1.PodSpec{NodeName: "kairokube-worker"},
		Status:     corev1.PodStatus{Phase: corev1.PodRunning},
	}
	for _, c := range containers {
		p.Spec.Containers = append(p.Spec.Containers, corev1.Container{Name: c})
	}
	return p
}

func TestCheckpointPodAllContainersViaNodeProxy(t *testing.T) {
	srv, calls := fakeAPIServer(t, runningPod("app", "sidecar"), "")
	got, err := CheckpointPod(context.Background(), clientFor(t, srv), "default", "consumer-0")
	if err != nil {
		t.Fatal(err)
	}

	want := []string{
		"/api/v1/nodes/kairokube-worker/proxy/checkpoint/default/consumer-0/app",
		"/api/v1/nodes/kairokube-worker/proxy/checkpoint/default/consumer-0/sidecar",
	}
	if strings.Join(*calls, ",") != strings.Join(want, ",") {
		t.Errorf("requests = %v, want %v", *calls, want)
	}
	if got.Node != "kairokube-worker" || len(got.Containers) != 2 {
		t.Fatalf("result = %+v", got)
	}
	if got.Containers[1].ArchivePath != "/var/lib/kubelet/checkpoints/sidecar.tar" {
		t.Errorf("archive path = %q", got.Containers[1].ArchivePath)
	}
}

func TestCheckpointPodRejectsNonRunningPod(t *testing.T) {
	p := runningPod("app")
	p.Status.Phase = corev1.PodPending
	srv, calls := fakeAPIServer(t, p, "")
	if _, err := CheckpointPod(context.Background(), clientFor(t, srv), "default", "consumer-0"); err == nil {
		t.Fatal("expected error for non-running pod")
	}
	if len(*calls) != 0 {
		t.Errorf("no checkpoint should be requested, got %v", *calls)
	}
}

func TestCheckpointPodReportsContainerFailure(t *testing.T) {
	srv, _ := fakeAPIServer(t, runningPod("app", "sidecar"), "sidecar")
	_, err := CheckpointPod(context.Background(), clientFor(t, srv), "default", "consumer-0")
	if err == nil || !strings.Contains(err.Error(), "sidecar") {
		t.Fatalf("err = %v, want failure naming container sidecar", err)
	}
}
