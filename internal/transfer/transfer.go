// Package transfer implements the Migration Manager side of S3 Phase 2
// "Checkpoint Transfer" (requirements FR-2): the Checkpoint Build & Push
// Request.
//
// For each checkpoint archive the Migration Manager creates a short-lived
// Kubernetes Job that runs the Image Manager (D-6). With build location
// "source" the Job is pinned to the node that holds the archive and reads it
// through a hostPath mount. Creating, watching and deleting the Job all go
// through the API Server (AR-1).
//
// Not implemented yet: build location "builder:<node>" (SFTP transfer, D-6)
// and the Checkpoint Pull Request on the target node.
package transfer

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"strings"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// CheckpointDir is where the kubelet writes checkpoint archives on each node.
const CheckpointDir = "/var/lib/kubelet/checkpoints"

// Labels put on every Image Manager Job.
const (
	LabelApp       = "app.kubernetes.io/name"
	LabelAppValue  = "kairokube-image-manager"
	LabelPod       = "kairokube.io/pod"
	LabelContainer = "kairokube.io/container"
)

// Config is how the Image Manager Jobs are run.
type Config struct {
	// Namespace the Jobs are created in.
	Namespace string
	// ImageManagerImage is the Image Manager container image.
	ImageManagerImage string
	// Registry the checkpoint images are pushed to, e.g. kind-registry:5000.
	Registry string
	// InsecureRegistry allows plain HTTP / unverified TLS to Registry.
	InsecureRegistry bool
	// PollInterval is how often the Job status is checked.
	PollInterval time.Duration
}

// Request is one checkpoint archive to build and push.
type Request struct {
	Node      string // node holding the archive (build location "source")
	Namespace string // namespace of the checkpointed Pod
	Pod       string
	Container string
	Archive   string // archive path on Node, under CheckpointDir
}

// Result describes one pushed checkpoint image.
type Result struct {
	Container  string        `json:"container"`
	Image      string        `json:"image"`
	Digest     string        `json:"digest"`
	Job        string        `json:"job"`
	Duration   time.Duration `json:"-"`
	DurationMs int64         `json:"durationMs"`
}

// ImageRef returns the checkpoint image name for a request:
// <registry>/checkpoint/<namespace>-<pod>-<container>:<archive timestamp>.
func ImageRef(registry string, r Request) string {
	tag := strings.TrimSuffix(path.Base(r.Archive), ".tar")
	// The kubelet names archives checkpoint-<pod>_<ns>-<container>-<RFC3339>.tar;
	// use the timestamp as the tag (":" is not allowed in tags).
	if i := strings.LastIndex(tag, "-"+r.Container+"-"); i >= 0 {
		tag = tag[i+len(r.Container)+2:]
	}
	tag = strings.NewReplacer(":", "", "+", "").Replace(tag)
	return fmt.Sprintf("%s/checkpoint/%s-%s-%s:%s", registry, r.Namespace, r.Pod, r.Container, strings.ToLower(tag))
}

// BuildPush runs one Image Manager Job for r, waits for it, and returns the
// pushed image. The Job is deleted afterwards.
func BuildPush(ctx context.Context, cs kubernetes.Interface, cfg Config, r Request) (*Result, error) {
	if !strings.HasPrefix(path.Clean(r.Archive), CheckpointDir+"/") {
		return nil, fmt.Errorf("archive %q is not under %s", r.Archive, CheckpointDir)
	}
	start := time.Now()
	image := ImageRef(cfg.Registry, r)

	jobName, logs, err := runJob(ctx, cs, cfg, NewJob(cfg, r, image))
	if err != nil {
		return nil, err
	}
	var out struct {
		Image  string `json:"image"`
		Digest string `json:"digest"`
	}
	if err := json.Unmarshal(lastLine(logs), &out); err != nil || out.Digest == "" {
		return nil, fmt.Errorf("image manager job %s: no result in output:\n%s", jobName, logs)
	}
	d := time.Since(start)
	return &Result{
		Container:  r.Container,
		Image:      out.Image,
		Digest:     out.Digest,
		Job:        jobName,
		Duration:   d,
		DurationMs: d.Milliseconds(),
	}, nil
}

// NewJob returns the Image Manager Job for r (build location "source").
func NewJob(cfg Config, r Request, image string) *batchv1.Job {
	backoff := int32(0)
	ttl := int32(300)  // fallback cleanup if the Migration Manager dies
	privileged := true // Buildah needs it to manage its image store
	args := []string{"build-push", "-archive", r.Archive, "-container", r.Container, "-image", image}
	if cfg.InsecureRegistry {
		args = append(args, "-insecure-registry")
	}
	labels := map[string]string{
		LabelApp:       LabelAppValue,
		LabelPod:       r.Pod,
		LabelContainer: r.Container,
	}
	emptyDir := func(name string) corev1.Volume {
		return corev1.Volume{Name: name, VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}}
	}
	hostPathDir := corev1.HostPathDirectory

	return &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{
			GenerateName: "image-manager-",
			Namespace:    cfg.Namespace,
			Labels:       labels,
		},
		Spec: batchv1.JobSpec{
			BackoffLimit:            &backoff,
			TTLSecondsAfterFinished: &ttl,
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: labels},
				Spec: corev1.PodSpec{
					NodeName:      r.Node, // build location "source"
					RestartPolicy: corev1.RestartPolicyNever,
					Containers: []corev1.Container{{
						Name:            "image-manager",
						Image:           cfg.ImageManagerImage,
						ImagePullPolicy: corev1.PullIfNotPresent,
						Args:            args,
						SecurityContext: &corev1.SecurityContext{Privileged: &privileged},
						VolumeMounts: []corev1.VolumeMount{
							{Name: "checkpoints", MountPath: CheckpointDir, ReadOnly: true},
							{Name: "storage", MountPath: "/var/lib/containers"},
							{Name: "run", MountPath: "/run"},
							{Name: "tmp", MountPath: "/tmp"},
							{Name: "var-tmp", MountPath: "/var/tmp"},
						},
					}},
					Volumes: []corev1.Volume{
						{Name: "checkpoints", VolumeSource: corev1.VolumeSource{
							HostPath: &corev1.HostPathVolumeSource{Path: CheckpointDir, Type: &hostPathDir},
						}},
						emptyDir("storage"), emptyDir("run"), emptyDir("tmp"), emptyDir("var-tmp"),
					},
				},
			},
		},
	}
}

// runJob creates job, waits for it to finish, returns its name and logs, and
// deletes it afterwards. All calls go through the API Server (AR-1).
func runJob(ctx context.Context, cs kubernetes.Interface, cfg Config, job *batchv1.Job) (string, string, error) {
	if cfg.PollInterval == 0 {
		cfg.PollInterval = 500 * time.Millisecond
	}
	jobs := cs.BatchV1().Jobs(cfg.Namespace)
	created, err := jobs.Create(ctx, job, metav1.CreateOptions{})
	if err != nil {
		return "", "", fmt.Errorf("create image manager job: %w", err)
	}
	name := created.Name
	defer func() {
		bg := metav1.DeletePropagationBackground
		_ = jobs.Delete(context.Background(), name, metav1.DeleteOptions{PropagationPolicy: &bg})
	}()

	if err := waitForJob(ctx, cs, cfg, name); err != nil {
		logs, _ := jobLogs(ctx, cs, cfg.Namespace, name)
		return name, logs, fmt.Errorf("image manager job %s: %w\n%s", name, err, logs)
	}
	logs, err := jobLogs(ctx, cs, cfg.Namespace, name)
	return name, logs, err
}

func waitForJob(ctx context.Context, cs kubernetes.Interface, cfg Config, name string) error {
	t := time.NewTicker(cfg.PollInterval)
	defer t.Stop()
	for {
		j, err := cs.BatchV1().Jobs(cfg.Namespace).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return err
		}
		for _, c := range j.Status.Conditions {
			if c.Status != corev1.ConditionTrue {
				continue
			}
			switch c.Type {
			case batchv1.JobComplete:
				return nil
			case batchv1.JobFailed:
				return fmt.Errorf("failed: %s", c.Message)
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
		}
	}
}

func jobLogs(ctx context.Context, cs kubernetes.Interface, namespace, job string) (string, error) {
	pods, err := cs.CoreV1().Pods(namespace).List(ctx, metav1.ListOptions{LabelSelector: "job-name=" + job})
	if err != nil {
		return "", err
	}
	if len(pods.Items) == 0 {
		return "", errors.New("no pod found for job " + job)
	}
	raw, err := cs.CoreV1().Pods(namespace).GetLogs(pods.Items[0].Name, &corev1.PodLogOptions{}).DoRaw(ctx)
	return string(raw), err
}

func lastLine(s string) []byte {
	var last []byte
	sc := bufio.NewScanner(strings.NewReader(s))
	for sc.Scan() {
		if line := bytes.TrimSpace(sc.Bytes()); len(line) > 0 {
			last = append(last[:0], line...)
		}
	}
	return last
}
