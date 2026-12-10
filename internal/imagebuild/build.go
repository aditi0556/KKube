// Package imagebuild turns a kubelet checkpoint archive into an OCI checkpoint
// image and pushes it to a registry: the "Checkpoint Build & Push" step of S3
// Phase 2 (requirements FR-2, AR-2, K-8), done with Buildah's Go library (D-3).
//
// Image layout (requirements Appendix A, verify at restore time):
//   - built FROM scratch
//   - the archive's contents extracted at "/"
//   - annotation io.kubernetes.cri-o.annotations.checkpoint.name=<container>,
//     which CRI-O uses to recognise a checkpoint image on restore.
package imagebuild

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/containers/buildah"
	"github.com/containers/buildah/define"
	nettypes "github.com/containers/common/libnetwork/types"
	is "github.com/containers/image/v5/storage"
	"github.com/containers/image/v5/transports/alltransports"
	"github.com/containers/image/v5/types"
	"github.com/containers/storage"
)

// CheckpointAnnotation is the image annotation CRI-O reads to recognise a
// checkpoint image and the name of the checkpointed container.
const CheckpointAnnotation = "io.kubernetes.cri-o.annotations.checkpoint.name"

// Options configures one build-and-push.
type Options struct {
	// Archive is the checkpoint .tar written by the kubelet.
	Archive string
	// Container is the name of the checkpointed container.
	Container string
	// Image is the destination reference, e.g. kind-registry:5000/checkpoint/x:tag.
	Image string
	// InsecureRegistry allows plain HTTP / unverified TLS to the registry.
	InsecureRegistry bool
	// StorageRoot and RunRoot hold Buildah's local image store.
	StorageRoot, RunRoot string
	// Log receives progress output; may be nil.
	Log io.Writer
}

// Result describes the pushed image.
type Result struct {
	Image  string `json:"image"`
	Digest string `json:"digest"`
}

// BuildAndPush builds the checkpoint image and pushes it.
func BuildAndPush(ctx context.Context, o Options) (*Result, error) {
	if o.Archive == "" || o.Container == "" || o.Image == "" {
		return nil, errors.New("archive, container and image are required")
	}
	if o.Log == nil {
		o.Log = io.Discard
	}

	// vfs works everywhere, including nested inside a container (no
	// overlay-on-overlay), which matters because the build runs in a Pod.
	store, err := storage.GetStore(storage.StoreOptions{
		GraphRoot:       o.StorageRoot,
		RunRoot:         o.RunRoot,
		GraphDriverName: "vfs",
	})
	if err != nil {
		return nil, fmt.Errorf("open image store: %w", err)
	}
	defer func() { _, _ = store.Shutdown(true) }()

	sys := &types.SystemContext{}
	if o.InsecureRegistry {
		sys.DockerInsecureSkipTLSVerify = types.OptionalBoolTrue
	}

	b, err := buildah.NewBuilder(ctx, store, buildah.BuilderOptions{
		FromImage:       buildah.BaseImageFakeName, // scratch
		SystemContext:   sys,
		CommonBuildOpts: &define.CommonBuildOptions{},
		ReportWriter:    o.Log,
		// We never run commands inside the image, so no container networking.
		// Without NetworkInterface, Buildah looks for netavark/CNI binaries.
		ConfigureNetwork: define.NetworkDisabled,
		NetworkInterface: noNetwork{},
	})
	if err != nil {
		return nil, fmt.Errorf("new builder: %w", err)
	}
	defer func() { _ = b.Delete() }()

	// extract=true: a local .tar is unpacked into "/" (like `buildah add`).
	if err := b.Add("/", true, buildah.AddAndCopyOptions{}, o.Archive); err != nil {
		return nil, fmt.Errorf("add checkpoint archive %s: %w", o.Archive, err)
	}
	b.SetAnnotation(CheckpointAnnotation, o.Container)

	localRef, err := is.Transport.ParseStoreReference(store, o.Image)
	if err != nil {
		return nil, fmt.Errorf("local image reference: %w", err)
	}
	imageID, _, _, err := b.Commit(ctx, localRef, buildah.CommitOptions{
		PreferredManifestType: buildah.OCIv1ImageManifest,
		SystemContext:         sys,
		ReportWriter:          o.Log,
	})
	if err != nil {
		return nil, fmt.Errorf("commit image: %w", err)
	}

	dest, err := alltransports.ParseImageName("docker://" + o.Image)
	if err != nil {
		return nil, fmt.Errorf("destination reference %q: %w", o.Image, err)
	}
	_, dgst, err := buildah.Push(ctx, imageID, dest, buildah.PushOptions{
		Store:         store,
		SystemContext: sys,
		ManifestType:  buildah.OCIv1ImageManifest,
		ReportWriter:  o.Log,
	})
	if err != nil {
		return nil, fmt.Errorf("push %s: %w", o.Image, err)
	}
	return &Result{Image: o.Image, Digest: dgst.String()}, nil
}

// noNetwork satisfies Buildah's network interface without a network backend.
// Only RUN steps use it; checkpoint images have none, so its methods are never
// called (they would panic on the nil embedded interface).
type noNetwork struct{ nettypes.ContainerNetwork }
