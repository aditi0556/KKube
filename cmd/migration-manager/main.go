// Command migration-manager is the KairoKube Migration Manager (requirements
// §4.1 C1). It drives the S3 migration phases through the Kubernetes API
// Server (AR-1).
//
// Implemented so far:
//   - Phase 1: Checkpoint Create Request (FR-1), without Service Pause /
//     Continue (OQ-1).
//   - Phase 2: Checkpoint Build & Push Request (FR-2), build location
//     "source" (D-6). The Checkpoint Pull Request is not implemented yet.
//
// The command-line interface is a development entry point only; how a
// migration is triggered is still open (OQ-5).
//
//	migration-manager checkpoint      -namespace default -pod consumer-0
//	migration-manager checkpoint-push -namespace default -pod consumer-0
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"time"

	"k8s.io/client-go/kubernetes"

	"kairokube/internal/checkpoint"
	"kairokube/internal/kube"
	"kairokube/internal/transfer"
)

const usage = `usage:
  migration-manager checkpoint      -namespace NS -pod POD [flags]   Phase 1: checkpoint every container
  migration-manager checkpoint-push -namespace NS -pod POD [flags]   Phase 1 + Phase 2 build & push
Run "migration-manager <command> -h" for flags.`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "checkpoint":
		err = run(os.Args[1], os.Args[2:], false)
	case "checkpoint-push":
		err = run(os.Args[1], os.Args[2:], true)
	default:
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "migration-manager:", err)
		os.Exit(1)
	}
}

// phaseResult is printed as JSON. Phase names follow requirements §7.3.
type phaseResult struct {
	CheckpointCreation *checkpoint.PodCheckpoint `json:"checkpoint_creation"`
	CheckpointTransfer *transferResult           `json:"checkpoint_transfer,omitempty"`
}

type transferResult struct {
	Images     []transfer.Result `json:"images"`
	DurationMs int64             `json:"durationMs"`
}

func run(name string, args []string, push bool) error {
	fs := flag.NewFlagSet(name, flag.ExitOnError)
	namespace := fs.String("namespace", "default", "namespace of the Pod")
	pod := fs.String("pod", "", "name of the Pod to migrate (required)")
	kubeconfig := fs.String("kubeconfig", "", "kubeconfig file (default: in-cluster, $KUBECONFIG or ~/.kube/config)")
	kubecontext := fs.String("context", "", "kubeconfig context to use")
	timeout := fs.Duration("timeout", 5*time.Minute, "overall timeout")
	var cfg transfer.Config
	fs.StringVar(&cfg.Namespace, "job-namespace", "default", "namespace for Image Manager Jobs")
	fs.StringVar(&cfg.ImageManagerImage, "image-manager-image", "localhost:5001/kairokube/image-manager:dev", "Image Manager container image")
	fs.StringVar(&cfg.Registry, "registry", "kind-registry:5000", "registry for checkpoint images")
	fs.BoolVar(&cfg.InsecureRegistry, "insecure-registry", true, "allow plain HTTP to the registry")
	_ = fs.Parse(args)
	if *pod == "" {
		return fmt.Errorf("-pod is required")
	}

	cs, err := kube.NewClientset(*kubeconfig, *kubecontext)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()

	var res phaseResult
	res.CheckpointCreation, err = checkpoint.CheckpointPod(ctx, cs, *namespace, *pod)
	if err != nil {
		return err
	}
	if push {
		res.CheckpointTransfer, err = buildPushAll(ctx, cs, cfg, res.CheckpointCreation)
		if err != nil {
			return err
		}
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(res)
}

// buildPushAll builds and pushes one checkpoint image per container, one
// after another.
func buildPushAll(ctx context.Context, cs kubernetes.Interface, cfg transfer.Config, cp *checkpoint.PodCheckpoint) (*transferResult, error) {
	start := time.Now()
	out := &transferResult{}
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
		out.Images = append(out.Images, *r)
	}
	out.DurationMs = time.Since(start).Milliseconds()
	return out, nil
}
