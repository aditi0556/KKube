BINARIES := migration-manager image-manager producer consumer experiment

.PHONY: build vet test fmt
build:
	@mkdir -p bin
	@for b in $(BINARIES); do go build -o bin/$$b ./cmd/$$b || exit 1; done

vet:
	go vet ./...

test:
	go test ./...

fmt:
	gofmt -l -w .

# --- Local kind cluster (CRI-O + CRIU nodes) ---
NODE_IMAGE := kairokube/kind-node-crio:v1.30.13
CLUSTER    := kairokube

.PHONY: node-image cluster-up cluster-down
node-image:
	docker build -t $(NODE_IMAGE) deploy/kind/node-image

cluster-up:
	kind create cluster --config deploy/kind/cluster.yaml

cluster-down:
	kind delete cluster --name $(CLUSTER)
