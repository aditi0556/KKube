// Command image-manager is the KairoKube Image Manager (requirements §4.1 C2).
// It builds an OCI checkpoint image from a kubelet checkpoint archive and
// pushes it to the registry (S3 Phase 2, FR-2).
//
// It runs as a short-lived Job created by the Migration Manager on the node
// that holds the archive (D-6, build location "source").
//
//	image-manager build-push -archive /var/lib/kubelet/checkpoints/x.tar \
//	    -container app -image kind-registry:5000/checkpoint/x:tag -insecure-registry
//
// On success the last line on stdout is a JSON object {"image":..,"digest":..}.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"

	"github.com/containers/buildah"

	"kairokube/internal/imagebuild"
)

func main() {
	// Buildah re-executes itself for some operations; this must run first.
	if buildah.InitReexec() {
		return
	}
	if len(os.Args) < 2 || os.Args[1] != "build-push" {
		fmt.Fprintln(os.Stderr, "usage: image-manager build-push -archive FILE -container NAME -image REF [-insecure-registry]")
		os.Exit(2)
	}

	fs := flag.NewFlagSet("build-push", flag.ExitOnError)
	o := imagebuild.Options{Log: os.Stderr}
	fs.StringVar(&o.Archive, "archive", "", "checkpoint archive (.tar) written by the kubelet")
	fs.StringVar(&o.Container, "container", "", "name of the checkpointed container")
	fs.StringVar(&o.Image, "image", "", "destination image reference (registry/repo:tag)")
	fs.BoolVar(&o.InsecureRegistry, "insecure-registry", false, "allow plain HTTP / unverified TLS to the registry")
	fs.StringVar(&o.StorageRoot, "storage-root", "/var/lib/containers/storage", "local image store")
	fs.StringVar(&o.RunRoot, "run-root", "/run/containers/storage", "local image store run directory")
	_ = fs.Parse(os.Args[2:])

	res, err := imagebuild.BuildAndPush(context.Background(), o)
	if err != nil {
		fmt.Fprintln(os.Stderr, "image-manager:", err)
		os.Exit(1)
	}
	_ = json.NewEncoder(os.Stdout).Encode(res)
}
