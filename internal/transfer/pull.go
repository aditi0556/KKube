package transfer

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// CRI-O's runtime socket on every node (K-5).
const (
	RuntimeSocketDir  = "/var/run/crio"
	RuntimeSocketPath = RuntimeSocketDir + "/crio.sock"
)

// PullResult describes one checkpoint image pulled on the target node.
type PullResult struct {
	Container string `json:"container"`
	Node      string `json:"node"`
	// Image is the name the target node's runtime pulled (pull registry).
	Image string `json:"image"`
	// ImageRef is the image ID the runtime reports.
	ImageRef   string        `json:"imageRef"`
	Job        string        `json:"job"`
	Duration   time.Duration `json:"-"`
	DurationMs int64         `json:"durationMs"`
}

// PullImageRef rewrites a pushed image name to the name nodes pull it by, by
// replacing the push registry prefix with pullRegistry. In kind, images are
// pushed as kind-registry:5000/... and nodes pull them as localhost:5001/...
// (D-5). An empty pullRegistry, or one equal to the push registry, keeps the
// name unchanged.
func PullImageRef(pushed, pushRegistry, pullRegistry string) (string, error) {
	if pullRegistry == "" || pullRegistry == pushRegistry {
		return pushed, nil
	}
	rest, ok := strings.CutPrefix(pushed, pushRegistry+"/")
	if !ok {
		return "", fmt.Errorf("image %q is not in registry %q", pushed, pushRegistry)
	}
	return pullRegistry + "/" + rest, nil
}

// Pull is the Checkpoint Pull Request: it runs an Image Manager Job on
// targetNode that makes the node's runtime pull image. The Job is deleted
// afterwards.
func Pull(ctx context.Context, cs kubernetes.Interface, cfg Config, targetNode, container, image string) (*PullResult, error) {
	start := time.Now()
	jobName, logs, err := runJob(ctx, cs, cfg, NewPullJob(cfg, targetNode, container, image))
	if err != nil {
		return nil, err
	}
	var out struct {
		Image    string `json:"image"`
		ImageRef string `json:"imageRef"`
	}
	if err := json.Unmarshal(lastLine(logs), &out); err != nil || out.ImageRef == "" {
		return nil, fmt.Errorf("image manager job %s: no pull result in output:\n%s", jobName, logs)
	}
	d := time.Since(start)
	return &PullResult{
		Container:  container,
		Node:       targetNode,
		Image:      out.Image,
		ImageRef:   out.ImageRef,
		Job:        jobName,
		Duration:   d,
		DurationMs: d.Milliseconds(),
	}, nil
}

// NewPullJob returns the Image Manager Job that pulls image on targetNode
// through the node's CRI socket.
func NewPullJob(cfg Config, targetNode, container, image string) *batchv1.Job {
	backoff := int32(0)
	ttl := int32(300) // fallback cleanup if the Migration Manager dies
	labels := map[string]string{
		LabelApp:       LabelAppValue,
		LabelContainer: container,
	}
	socket := corev1.HostPathDirectory
	return &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{
			GenerateName: "image-manager-pull-",
			Namespace:    cfg.Namespace,
			Labels:       labels,
		},
		Spec: batchv1.JobSpec{
			BackoffLimit:            &backoff,
			TTLSecondsAfterFinished: &ttl,
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: labels},
				Spec: corev1.PodSpec{
					NodeName:      targetNode,
					RestartPolicy: corev1.RestartPolicyNever,
					Containers: []corev1.Container{{
						Name:            "image-manager",
						Image:           cfg.ImageManagerImage,
						ImagePullPolicy: corev1.PullIfNotPresent,
						Args:            []string{"pull", "-image", image, "-runtime-endpoint", "unix://" + RuntimeSocketPath},
						VolumeMounts:    []corev1.VolumeMount{{Name: "runtime", MountPath: RuntimeSocketDir}},
					}},
					Volumes: []corev1.Volume{{Name: "runtime", VolumeSource: corev1.VolumeSource{
						HostPath: &corev1.HostPathVolumeSource{Path: RuntimeSocketDir, Type: &socket},
					}}},
				},
			},
		},
	}
}
