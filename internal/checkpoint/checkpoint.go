// Package checkpoint implements the "Checkpoint Create Request" of S3 Phase 1
// (requirements FR-1, paper Fig. 4) using Kubernetes Forensic Container
// Checkpointing (AR-4, K-4).
//
// Every request goes through the API Server (AR-1): the API Server's
// nodes/proxy subresource forwards it to the kubelet checkpoint API on the
// node that runs the Pod (K-3):
//
//	POST /api/v1/nodes/{node}/proxy/checkpoint/{namespace}/{pod}/{container}
//
// FCC works per container, so a Pod checkpoint is one request per container
// (FR-7, G2).
//
// Service Pause / Continue (the rest of Phase 1) are not part of this package
// yet; they depend on the Consumer and OQ-1.
package checkpoint

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// ContainerCheckpoint is the result of checkpointing one container.
type ContainerCheckpoint struct {
	Container string `json:"container"`
	// ArchivePath is the checkpoint archive on the node's filesystem, as
	// reported by the kubelet (e.g. /var/lib/kubelet/checkpoints/....tar).
	ArchivePath string        `json:"archivePath"`
	Duration    time.Duration `json:"-"`
	DurationMs  int64         `json:"durationMs"`
}

// PodCheckpoint is the result of checkpointing every container of a Pod.
type PodCheckpoint struct {
	Namespace  string                `json:"namespace"`
	Pod        string                `json:"pod"`
	Node       string                `json:"node"`
	Containers []ContainerCheckpoint `json:"containers"`
	// Duration is the time for the whole checkpoint step (metric
	// checkpoint_creation, requirements §7.3, without pause/continue).
	Duration   time.Duration `json:"-"`
	DurationMs int64         `json:"durationMs"`
}

// kubeletResponse is the body the kubelet checkpoint API returns.
type kubeletResponse struct {
	Items []string `json:"items"`
}

// CheckpointPod checkpoints every container of a running Pod and returns the
// archive paths on its node. Containers are checkpointed one after another
// and the processes keep running (the kubelet uses --leave-running).
func CheckpointPod(ctx context.Context, cs kubernetes.Interface, namespace, pod string) (*PodCheckpoint, error) {
	start := time.Now()

	p, err := cs.CoreV1().Pods(namespace).Get(ctx, pod, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("get pod %s/%s: %w", namespace, pod, err)
	}
	if p.Status.Phase != corev1.PodRunning {
		return nil, fmt.Errorf("pod %s/%s is %s, must be Running", namespace, pod, p.Status.Phase)
	}
	node := p.Spec.NodeName
	if node == "" {
		return nil, fmt.Errorf("pod %s/%s is not scheduled to a node", namespace, pod)
	}

	result := &PodCheckpoint{Namespace: namespace, Pod: pod, Node: node}
	for _, c := range p.Spec.Containers {
		cc, err := checkpointContainer(ctx, cs, node, namespace, pod, c.Name)
		if err != nil {
			return nil, err
		}
		result.Containers = append(result.Containers, *cc)
	}
	result.Duration = time.Since(start)
	result.DurationMs = result.Duration.Milliseconds()
	return result, nil
}

func checkpointContainer(ctx context.Context, cs kubernetes.Interface, node, namespace, pod, container string) (*ContainerCheckpoint, error) {
	start := time.Now()
	body, err := cs.CoreV1().RESTClient().Post().
		Resource("nodes").
		Name(node).
		SubResource("proxy").
		Suffix("checkpoint", namespace, pod, container).
		Do(ctx).
		Raw()
	if err != nil {
		return nil, fmt.Errorf("checkpoint container %s/%s/%s on node %s: %w", namespace, pod, container, node, err)
	}

	var resp kubeletResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("parse kubelet checkpoint response %q: %w", body, err)
	}
	if len(resp.Items) != 1 {
		return nil, fmt.Errorf("kubelet checkpoint response for %s/%s/%s: expected 1 archive, got %d (%q)",
			namespace, pod, container, len(resp.Items), body)
	}
	d := time.Since(start)
	return &ContainerCheckpoint{
		Container:   container,
		ArchivePath: resp.Items[0],
		Duration:    d,
		DurationMs:  d.Milliseconds(),
	}, nil
}
