package stop

import (
	"context"
	"errors"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func pod(owner string) *corev1.Pod {
	p := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "src", Namespace: "default", UID: "uid-1"},
		Spec:       corev1.PodSpec{NodeName: "kairokube-worker"},
	}
	if owner != "" {
		p.OwnerReferences = []metav1.OwnerReference{{Kind: owner, Name: "consumer"}}
	}
	return p
}

func TestStopPodDeletesAndWaits(t *testing.T) {
	cs := fake.NewSimpleClientset(pod(""))
	res, err := StopPod(context.Background(), cs, "default", "src", Options{PollInterval: time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	if res.Node != "kairokube-worker" || res.UID != "uid-1" {
		t.Errorf("result = %+v", res)
	}
	if _, err := cs.CoreV1().Pods("default").Get(context.Background(), "src", metav1.GetOptions{}); err == nil {
		t.Error("pod still exists")
	}
}

func TestStopPodRefusesStatefulSetPod(t *testing.T) {
	cs := fake.NewSimpleClientset(pod("StatefulSet"))
	_, err := StopPod(context.Background(), cs, "default", "src", Options{})
	if !errors.Is(err, ErrStatefulSetPod) {
		t.Fatalf("err = %v, want ErrStatefulSetPod", err)
	}
	if _, err := cs.CoreV1().Pods("default").Get(context.Background(), "src", metav1.GetOptions{}); err != nil {
		t.Error("StatefulSet pod must not be deleted")
	}
}
