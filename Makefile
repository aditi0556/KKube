BINARIES := migration-manager image-manager producer consumer experiment

# Buildah (image-manager) build tags: no gpgme, btrfs or devicemapper C libraries.
GO_TAGS := containers_image_openpgp exclude_graphdriver_btrfs exclude_graphdriver_devicemapper
export CGO_ENABLED := 0
export GOTOOLCHAIN := local

.PHONY: build vet test fmt
build:
	@mkdir -p bin
	@for b in $(BINARIES); do go build -tags "$(GO_TAGS)" -o bin/$$b ./cmd/$$b || exit 1; done

vet:
	go vet -tags "$(GO_TAGS)" ./...

test:
	go test -tags "$(GO_TAGS)" ./...

fmt:
	gofmt -l -w .

# --- Local kind cluster (CRI-O + CRIU nodes) ---
NODE_IMAGE := kairokube/kind-node-crio:v1.30.13
CLUSTER    := kairokube

.PHONY: node-image cluster-up cluster-down registry-up registry-down
node-image:
	docker build -t $(NODE_IMAGE) deploy/kind/node-image

cluster-up:
	kind create cluster --config deploy/kind/cluster.yaml
	$(MAKE) registry-up

cluster-down:
	kind delete cluster --name $(CLUSTER)

# --- Local registry (OQ-7): localhost:5001 on the host, kind-registry:5000 inside the kind network ---
REGISTRY_NAME  := kind-registry
REGISTRY_IMAGE := registry:3.1.4

registry-up:
	@if [ -z "$$(docker ps -aq -f name=^$(REGISTRY_NAME)$$)" ]; then \
		docker run -d --restart=always -p 127.0.0.1:5001:5000 --name $(REGISTRY_NAME) $(REGISTRY_IMAGE); \
	else docker start $(REGISTRY_NAME) >/dev/null; fi
	@if docker network inspect kind >/dev/null 2>&1 && \
	    [ -z "$$(docker network inspect kind -f '{{range .Containers}}{{.Name}} {{end}}' | grep -w $(REGISTRY_NAME))" ]; then \
		docker network connect kind $(REGISTRY_NAME); \
	fi
	@echo "registry: localhost:5001 (host) -> $(REGISTRY_NAME):5000 (kind network)"

registry-down:
	docker rm -f $(REGISTRY_NAME)

# --- Image Manager container image (pushed to the local registry, D-5/D-6) ---
IMAGE_MANAGER_IMAGE := localhost:5001/kairokube/image-manager:dev

.PHONY: image-manager-image
image-manager-image:
	go build -tags "$(GO_TAGS)" -o deploy/images/image-manager/image-manager ./cmd/image-manager
	docker build -t $(IMAGE_MANAGER_IMAGE) deploy/images/image-manager
	rm -f deploy/images/image-manager/image-manager
	docker push $(IMAGE_MANAGER_IMAGE)
