package transfer

import (
	"context"
	"strings"
	"testing"
)

var req = Request{
	Node:      "kairokube-worker",
	Namespace: "default",
	Pod:       "consumer-0",
	Container: "app",
	Archive:   "/var/lib/kubelet/checkpoints/checkpoint-consumer-0_default-app-2026-12-10T05:45:52Z.tar",
}

func TestImageRef(t *testing.T) {
	got := ImageRef("kind-registry:5000", req)
	want := "kind-registry:5000/checkpoint/default-consumer-0-app:2026-12-10t054552z"
	if got != want {
		t.Errorf("ImageRef = %q, want %q", got, want)
	}
}

func TestNewJobRunsOnSourceNode(t *testing.T) {
	cfg := Config{Namespace: "kairokube", ImageManagerImage: "im:dev", Registry: "r:5000", InsecureRegistry: true}
	j := NewJob(cfg, req, "r:5000/checkpoint/x:t")
	ps := j.Spec.Template.Spec

	if ps.NodeName != "kairokube-worker" {
		t.Errorf("NodeName = %q, want source node", ps.NodeName)
	}
	if j.Namespace != "kairokube" || *j.Spec.BackoffLimit != 0 {
		t.Errorf("namespace/backoff = %q/%d", j.Namespace, *j.Spec.BackoffLimit)
	}
	c := ps.Containers[0]
	if c.Image != "im:dev" || !*c.SecurityContext.Privileged {
		t.Errorf("container = %+v", c)
	}
	args := strings.Join(c.Args, " ")
	for _, want := range []string{"build-push", "-archive " + req.Archive, "-container app", "-image r:5000/checkpoint/x:t", "-insecure-registry"} {
		if !strings.Contains(args, want) {
			t.Errorf("args %q missing %q", args, want)
		}
	}
	var hostPath string
	for _, v := range ps.Volumes {
		if v.HostPath != nil {
			hostPath = v.HostPath.Path
		}
	}
	if hostPath != CheckpointDir {
		t.Errorf("hostPath = %q, want %q", hostPath, CheckpointDir)
	}
}

func TestBuildPushRejectsArchiveOutsideCheckpointDir(t *testing.T) {
	r := req
	r.Archive = "/etc/shadow"
	if _, err := BuildPush(context.Background(), nil, Config{}, r); err == nil {
		t.Fatal("expected error")
	}
}

func TestLastLine(t *testing.T) {
	if got := string(lastLine("progress\n{\"digest\":\"x\"}\n\n")); got != `{"digest":"x"}` {
		t.Errorf("lastLine = %q", got)
	}
}

func TestPullImageRef(t *testing.T) {
	got, err := PullImageRef("kind-registry:5000/checkpoint/x:t", "kind-registry:5000", "localhost:5001")
	if err != nil || got != "localhost:5001/checkpoint/x:t" {
		t.Errorf("PullImageRef = %q, %v", got, err)
	}
	if got, _ := PullImageRef("r:1/a:b", "r:1", ""); got != "r:1/a:b" {
		t.Errorf("empty pull registry should keep name, got %q", got)
	}
	if _, err := PullImageRef("other:1/a:b", "r:1", "p:2"); err == nil {
		t.Error("expected error for image outside push registry")
	}
}

func TestNewPullJobRunsOnTargetWithRuntimeSocket(t *testing.T) {
	j := NewPullJob(Config{Namespace: "default", ImageManagerImage: "im:dev"}, "kairokube-worker2", "app", "localhost:5001/checkpoint/x:t")
	ps := j.Spec.Template.Spec
	if ps.NodeName != "kairokube-worker2" {
		t.Errorf("NodeName = %q, want target node", ps.NodeName)
	}
	if got := strings.Join(ps.Containers[0].Args, " "); got != "pull -image localhost:5001/checkpoint/x:t -runtime-endpoint unix:///var/run/crio/crio.sock" {
		t.Errorf("args = %q", got)
	}
	if ps.Volumes[0].HostPath == nil || ps.Volumes[0].HostPath.Path != RuntimeSocketDir {
		t.Errorf("volumes = %+v", ps.Volumes)
	}
	if sc := ps.Containers[0].SecurityContext; sc != nil && sc.Privileged != nil && *sc.Privileged {
		t.Error("pull job should not be privileged")
	}
}
