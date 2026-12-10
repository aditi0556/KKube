// Command migration-manager is the KairoKube Migration Manager (requirements
// §4.1 C1). It drives the S3 migration steps (paper Fig. 4) through the
// Kubernetes API Server (AR-1).
//
// Implemented so far, in the paper's order:
//   - Checkpoint Creation: Checkpoint Create Request for every container
//     (FR-1). Service Pause / Continue are not implemented yet (OQ-1).
//   - Checkpoint Transfer: Build & Push on the source node, then Pull on the
//     target node (FR-2, D-6 build location "source").
//   - Service Stop: delete the source Pod and wait until it is gone (FR-3).
//     The cutoff message ID and StatefulSet Pods are not supported yet
//     (OQ-9, OQ-4).
//
// The command-line interface is a development entry point only; how a
// migration is triggered is still open (OQ-5). The target node is given by
// hand for now (OQ-2).
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"

	"kairokube/internal/checkpoint"
	"kairokube/internal/kube"
	"kairokube/internal/stop"
	"kairokube/internal/transfer"
)

const usage = `usage:
  migration-manager checkpoint      -pod POD [flags]                   checkpoint every container
  migration-manager checkpoint-push -pod POD [-target-node NODE] [flags] checkpoint, build & push (+ pull on NODE)
  migration-manager stop            -pod POD [flags]                   stop the source Pod (delete, wait until gone)
  migration-manager migrate         -pod POD -target-node NODE [flags] checkpoint -> build & push -> pull -> stop
Run "migration-manager <command> -h" for flags.`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
	cmd := os.Args[1]
	steps, ok := map[string]stepSet{
		"checkpoint":      {checkpoint: true},
		"checkpoint-push": {checkpoint: true, push: true},
		"stop":            {stop: true},
		"migrate":         {checkpoint: true, push: true, pull: true, stop: true},
	}[cmd]
	if !ok {
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
	if err := run(cmd, os.Args[2:], steps); err != nil {
		fmt.Fprintln(os.Stderr, "migration-manager:", err)
		os.Exit(1)
	}
}

type stepSet struct{ checkpoint, push, pull, stop bool }

// report is printed as JSON. Step names follow requirements §7.3.
type report struct {
	CheckpointCreation *checkpoint.PodCheckpoint `json:"checkpoint_creation,omitempty"`
	CheckpointTransfer *transferReport           `json:"checkpoint_transfer,omitempty"`
	ServiceStop        *stop.Result              `json:"service_stop,omitempty"`
	TotalMs            int64                     `json:"totalMs"`
}

type transferReport struct {
	Pushed     []transfer.Result     `json:"pushed"`
	Pulled     []transfer.PullResult `json:"pulled,omitempty"`
	DurationMs int64                 `json:"durationMs"`
}

func run(name string, args []string, steps stepSet) error {
	fs := flag.NewFlagSet(name, flag.ExitOnError)
	namespace := fs.String("namespace", "default", "namespace of the Pod")
	pod := fs.String("pod", "", "name of the Pod to migrate (required)")
	targetNode := fs.String("target-node", "", "node to pull the checkpoint images on (required for migrate)")
	kubeconfig := fs.String("kubeconfig", "", "kubeconfig file (default: in-cluster, $KUBECONFIG or ~/.kube/config)")
	kubecontext := fs.String("context", "", "kubeconfig context to use")
	timeout := fs.Duration("timeout", 5*time.Minute, "overall timeout")
	grace := fs.Int64("grace-period", -1, "seconds the source Pod gets to exit on stop (-1: the Pod's own setting)")
	pullRegistry := fs.String("pull-registry", "localhost:5001", "registry name as the nodes' runtime resolves it (empty: same as -registry)")
	var cfg transfer.Config
	fs.StringVar(&cfg.Namespace, "job-namespace", "default", "namespace for Image Manager Jobs")
	fs.StringVar(&cfg.ImageManagerImage, "image-manager-image", "localhost:5001/kairokube/image-manager:dev", "Image Manager container image")
	fs.StringVar(&cfg.Registry, "registry", "kind-registry:5000", "registry checkpoint images are pushed to")
	fs.BoolVar(&cfg.InsecureRegistry, "insecure-registry", true, "allow plain HTTP to the registry")
	_ = fs.Parse(args)

	if *pod == "" {
		return errors.New("-pod is required")
	}
	if steps.push && *targetNode != "" {
		steps.pull = true
	}
	if steps.pull && *targetNode == "" {
		return errors.New("-target-node is required")
	}

	cs, err := kube.NewClientset(*kubeconfig, *kubecontext)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()
	start := time.Now()
	var rep report

	if steps.checkpoint {
		if rep.CheckpointCreation, err = checkpoint.CheckpointPod(ctx, cs, *namespace, *pod); err != nil {
			return err
		}
		if steps.pull {
			if err := checkTargetNode(ctx, cs, *targetNode, rep.CheckpointCreation.Node); err != nil {
				return err
			}
		}
	}
	if steps.push {
		if rep.CheckpointTransfer, err = transferAll(ctx, cs, cfg, rep.CheckpointCreation, steps.pull, *targetNode, *pullRegistry); err != nil {
			return err
		}
	}
	if steps.stop {
		o := stop.Options{}
		if *grace >= 0 {
			o.GracePeriod = grace
		}
		if rep.ServiceStop, err = stop.StopPod(ctx, cs, *namespace, *pod, o); err != nil {
			return err
		}
	}

	rep.TotalMs = time.Since(start).Milliseconds()
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(rep)
}

// checkTargetNode makes sure the target exists and is not the source.
func checkTargetNode(ctx context.Context, cs kubernetes.Interface, target, source string) error {
	if target == source {
		return fmt.Errorf("target node %s is the source node", target)
	}
	if _, err := cs.CoreV1().Nodes().Get(ctx, target, metav1.GetOptions{}); err != nil {
		return fmt.Errorf("target node %s: %w", target, err)
	}
	return nil
}

// transferAll is the Checkpoint Transfer step: build & push one image per
// container on the source node, then (if pull) pull each on the target node.
func transferAll(ctx context.Context, cs kubernetes.Interface, cfg transfer.Config, cp *checkpoint.PodCheckpoint,
	pull bool, targetNode, pullRegistry string) (*transferReport, error) {
	start := time.Now()
	out := &transferReport{}
	for _, c := range cp.Containers {
		r, err := transfer.BuildPush(ctx, cs, cfg, transfer.Request{
			Node:      cp.Node,
			Namespace: cp.Namespace,
			Pod:       cp.Pod,
			Container: c.Container,
			Archive:   c.ArchivePath,
		})
		if err != nil {
			return nil, err
		}
		out.Pushed = append(out.Pushed, *r)
	}
	if pull {
		for _, r := range out.Pushed {
			ref, err := transfer.PullImageRef(r.Image, cfg.Registry, pullRegistry)
			if err != nil {
				return nil, err
			}
			p, err := transfer.Pull(ctx, cs, cfg, targetNode, r.Container, ref)
			if err != nil {
				return nil, err
			}
			out.Pulled = append(out.Pulled, *p)
		}
	}
	out.DurationMs = time.Since(start).Milliseconds()
	return out, nil
}
