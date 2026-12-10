// Command image-manager is the KairoKube Image Manager (requirements §4.1 C2).
// It handles the image side of the S3 Checkpoint Transfer (FR-2):
//
//   - build-push: build an OCI checkpoint image from a kubelet checkpoint
//     archive and push it to the registry (runs on the source node).
//   - pull: make the node's container runtime pull a checkpoint image (runs on
//     the target node).
//
// It runs as a short-lived Job created by the Migration Manager (D-6).
//
//	image-manager build-push -archive /var/lib/kubelet/checkpoints/x.tar \
//	    -container app -image kind-registry:5000/checkpoint/x:tag -insecure-registry
//	image-manager pull -image localhost:5001/checkpoint/x:tag
//
// On success the last line on stdout is a JSON result object.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"

	"github.com/containers/buildah"

	"kairokube/internal/imagebuild"
	"kairokube/internal/imagepull"
)

const usage = `usage:
  image-manager build-push -archive FILE -container NAME -image REF [-insecure-registry]
  image-manager pull -image REF [-runtime-endpoint unix:///var/run/crio/crio.sock]`

func main() {
	// Buildah re-executes itself for some operations; this must run first.
	if buildah.InitReexec() {
		return
	}
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}

	var res any
	var err error
	switch os.Args[1] {
	case "build-push":
		res, err = buildPush(os.Args[2:])
	case "pull":
		res, err = pull(os.Args[2:])
	default:
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "image-manager:", err)
		os.Exit(1)
	}
	_ = json.NewEncoder(os.Stdout).Encode(res)
}

func buildPush(args []string) (any, error) {
	fs := flag.NewFlagSet("build-push", flag.ExitOnError)
	o := imagebuild.Options{Log: os.Stderr}
	fs.StringVar(&o.Archive, "archive", "", "checkpoint archive (.tar) written by the kubelet")
	fs.StringVar(&o.Container, "container", "", "name of the checkpointed container")
	fs.StringVar(&o.Image, "image", "", "destination image reference (registry/repo:tag)")
	fs.BoolVar(&o.InsecureRegistry, "insecure-registry", false, "allow plain HTTP / unverified TLS to the registry")
	fs.StringVar(&o.StorageRoot, "storage-root", "/var/lib/containers/storage", "local image store")
	fs.StringVar(&o.RunRoot, "run-root", "/run/containers/storage", "local image store run directory")
	_ = fs.Parse(args)
	return imagebuild.BuildAndPush(context.Background(), o)
}

func pull(args []string) (any, error) {
	fs := flag.NewFlagSet("pull", flag.ExitOnError)
	image := fs.String("image", "", "image reference as the node's runtime resolves it")
	endpoint := fs.String("runtime-endpoint", "unix:///var/run/crio/crio.sock", "CRI runtime socket")
	_ = fs.Parse(args)
	return imagepull.Pull(context.Background(), *endpoint, *image)
}
