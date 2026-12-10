// Package imagepull is the Image Manager side of the Checkpoint Pull Request
// (S3 Checkpoint Transfer, requirements FR-2, paper Fig. 4): it makes the
// node's container runtime pull the checkpoint image into the node's own image
// store, so the later restore does not have to download it.
//
// Kubernetes has no "pull image on node X" API, so the Image Manager runs as a
// Job on the target node and calls the CRI ImageService over the runtime
// socket (CRI-O: unix:///var/run/crio/crio.sock).
package imagepull

import (
	"context"
	"errors"
	"fmt"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	runtimeapi "k8s.io/cri-api/pkg/apis/runtime/v1"
)

// Result describes a completed pull.
type Result struct {
	Image string `json:"image"`
	// ImageRef is the image ID the runtime reports for the pulled image.
	ImageRef string `json:"imageRef"`
}

// Pull asks the container runtime at endpoint (e.g.
// unix:///var/run/crio/crio.sock) to pull image.
func Pull(ctx context.Context, endpoint, image string) (*Result, error) {
	if endpoint == "" || image == "" {
		return nil, errors.New("endpoint and image are required")
	}
	conn, err := grpc.NewClient(endpoint, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return nil, fmt.Errorf("connect to runtime %s: %w", endpoint, err)
	}
	defer conn.Close()

	resp, err := runtimeapi.NewImageServiceClient(conn).PullImage(ctx, &runtimeapi.PullImageRequest{
		Image: &runtimeapi.ImageSpec{Image: image},
	})
	if err != nil {
		return nil, fmt.Errorf("pull %s: %w", image, err)
	}
	return &Result{Image: image, ImageRef: resp.ImageRef}, nil
}
