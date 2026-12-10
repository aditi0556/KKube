// Package stop implements the S3 Service Stop step (requirements FR-3,
// paper Fig. 4): after the checkpoint transfer, the source service is stopped
// and the source Pod removed, so that source and target never run at the same
// time (FR-9). Deleting the Pod and waiting for it go through the API Server
// (AR-1).
//
// Not implemented yet:
//   - recording the cutoff message ID (needs the Consumer, OQ-9);
//   - StatefulSet-owned Pods: their controller recreates a deleted Pod at once,
//     from its own template and possibly on the source node (OQ-4). Such Pods
//     are refused with an error until that is designed.
package stop

import (
	"context"
	"errors"
	"fmt"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
)

// ErrStatefulSetPod is returned for Pods owned by a StatefulSet (OQ-4).
var ErrStatefulSetPod = errors.New("stopping StatefulSet-owned Pods is not supported yet: the StatefulSet would recreate the Pod immediately (OQ-4)")

// Options configures the stop.
type Options struct {
	// GracePeriod given to the Pod's containers to exit. Nil uses the Pod's
	// own terminationGracePeriodSeconds.
	GracePeriod *int64
	// PollInterval is how often the Pod is checked while it terminates.
	PollInterval time.Duration
}

// Result describes a completed Service Stop.
type Result struct {
	Namespace string `json:"namespace"`
	Pod       string `json:"pod"`
	Node      string `json:"node"`
	UID       string `json:"uid"`
	// Duration is the time from the delete request until the Pod is gone
	// (metric service_stop, requirements §7.3).
	Duration   time.Duration `json:"-"`
	DurationMs int64         `json:"durationMs"`
}

// StopPod deletes the Pod gracefully and waits until it no longer exists.
func StopPod(ctx context.Context, cs kubernetes.Interface, namespace, pod string, o Options) (*Result, error) {
	if o.PollInterval == 0 {
		o.PollInterval = 250 * time.Millisecond
	}
	pods := cs.CoreV1().Pods(namespace)

	p, err := pods.Get(ctx, pod, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("get pod %s/%s: %w", namespace, pod, err)
	}
	for _, ref := range p.OwnerReferences {
		if ref.Kind == "StatefulSet" {
			return nil, fmt.Errorf("pod %s/%s: %w", namespace, pod, ErrStatefulSetPod)
		}
	}

	start := time.Now()
	uid := p.UID
	// The UID precondition makes sure we delete exactly the Pod we looked at.
	err = pods.Delete(ctx, pod, metav1.DeleteOptions{
		GracePeriodSeconds: o.GracePeriod,
		Preconditions:      &metav1.Preconditions{UID: &uid},
	})
	if err != nil && !apierrors.IsNotFound(err) {
		return nil, fmt.Errorf("delete pod %s/%s: %w", namespace, pod, err)
	}
	if err := waitGone(ctx, cs, namespace, pod, uid, o.PollInterval); err != nil {
		return nil, err
	}
	d := time.Since(start)
	return &Result{
		Namespace:  namespace,
		Pod:        pod,
		Node:       p.Spec.NodeName,
		UID:        string(uid),
		Duration:   d,
		DurationMs: d.Milliseconds(),
	}, nil
}

// waitGone returns once no Pod with this name and UID exists. A Pod with the
// same name but a different UID is a replacement, so the original is gone.
func waitGone(ctx context.Context, cs kubernetes.Interface, namespace, pod string, uid types.UID, every time.Duration) error {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		p, err := cs.CoreV1().Pods(namespace).Get(ctx, pod, metav1.GetOptions{})
		switch {
		case apierrors.IsNotFound(err):
			return nil
		case err != nil:
			return fmt.Errorf("wait for pod %s/%s to terminate: %w", namespace, pod, err)
		case p.UID != uid:
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("wait for pod %s/%s to terminate: %w", namespace, pod, ctx.Err())
		case <-t.C:
		}
	}
}
