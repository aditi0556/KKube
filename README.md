# KairoKube

**KairoKube** is a **Kubernetes**-based project that enables live migration of stateful Pods across nodes using **CRIU (Checkpoint/Restore In Userspace)**. It aims to ***minimize application downtime*** and ***message loss*** while preserving application state during migration. It implements strategy **S3 (MS2M for StatefulSet Pods)** from the paper:

> Dinh-Tuan & Jiang, *"Optimizing Stateful Microservice Migration in Kubernetes with MS2M and Forensic Checkpointing"*, arXiv:2509.05794 ([`docs/KKube.pdf`](docs/KKube.pdf))

KairoKube checkpoints a running Pod with **Kubernetes Forensic Container Checkpointing**, packages each checkpoint as an **OCI image**, moves it through a container registry to a target node, and stops the source Pod. Every step goes through the **Kubernetes API Server**.

> **Status:** work in progress. The project is built one migration step at a time. See [Feature status](#feature-status).

## Key features

- **Checkpoint Creation:** checkpoints every container in a Pod through the kubelet checkpoint API, reached via the API Server (`nodes/proxy`).
- **Checkpoint Transfer:**
  - **Build & push:** a short-lived Kubernetes Job on the source node turns each checkpoint archive into an OCI image with the **Buildah Go library** and pushes it to the registry.
  - **Pull:** a Job on the target node pulls the image into CRI-O's image store through the **CRI ImageService** API.
- **Service Stop:** deletes the source Pod and waits until it is gone, so the source and target never run at the same time.
- **Single `migrate` command** that runs these steps in the paper's order and prints a **JSON report** with per-step timings in milliseconds.
- **Reproducible local platform:** a kind cluster whose nodes run **CRI-O + CRIU** instead of containerd, plus a local registry.

## Feature status

| S3 step (paper Fig. 4) | Status |
|------------------------|--------|
| 1. Checkpoint Creation | ✅ Checkpoint implemented. Pause/continue of the service is not yet (open question OQ-1) |
| 2. Checkpoint Transfer (build & push → pull) | ✅ Implemented |
| 3. Service Stop | ✅ First version (Pod deletion). StatefulSet-owned Pods are refused for now; cutoff message ID not recorded yet |
| 4. Service Restoration | ⏳ Not implemented |
| 5. Message Replay | ⏳ Not implemented |
| Producer, Consumer, experiment runner (`cmd/producer`, `cmd/consumer`, `cmd/experiment`) | ⏳ Placeholders only |

## Tech stack

| Area | Technology |
|------|------------|
| Language | Go 1.22, module `kairokube` (static builds, `CGO_ENABLED=0`) |
| Kubernetes client | `client-go` v0.30.14 |
| Image build | Buildah v1.37.6 Go library (`vfs` storage driver) |
| Image pull | `k8s.io/cri-api` v0.30.14 over gRPC to the CRI-O socket |
| Cluster | kind v0.29.0, Kubernetes v1.30.13, 1 control-plane + 2 workers |
| Container runtime | CRI-O v1.30.14 with CRIU 4.3.1 (built from source), cgroup v2 |
| Registry | `registry:3.1.4` (`localhost:5001` on the host, `kind-registry:5000` inside the cluster) |

## Architecture and workflow

**Components**
- **Migration Manager** (`cmd/migration-manager`): a CLI that drives the migration. It talks only to the Kubernetes API Server.
- **Image Manager** (`cmd/image-manager`): a container that the Migration Manager runs as a Kubernetes Job, one Job per build or pull. Its subcommands are `build-push` and `pull`.

**`migrate` flow**

```
Migration Manager
  │
  ├─1─► API Server ─► kubelet (source node): checkpoint each container
  │                    → /var/lib/kubelet/checkpoints/checkpoint-<pod>_<ns>-<container>-<time>.tar
  │
  ├─2─► Job on source node (Image Manager build-push)
  │       tar → OCI image (FROM scratch + checkpoint annotation) → push to registry
  │     Job on target node (Image Manager pull)
  │       registry → CRI-O image store, via the CRI socket
  │
  └─3─► API Server: delete the source Pod (UID precondition), wait until it is gone
```

Checkpoint images are named `<registry>/checkpoint/<namespace>-<pod>-<container>:<timestamp>`. Finished Jobs are deleted automatically.

More detail: [`docs/architecture.md`](docs/architecture.md).

## Project structure

```
cmd/
  migration-manager/   Migration Manager CLI (checkpoint, checkpoint-push, stop, migrate)
  image-manager/       Image Manager (build-push, pull); runs inside Jobs
  producer/            Producer workload (placeholder)
  consumer/            Consumer StatefulSet workload (placeholder)
  experiment/          Experiment runner (placeholder)
internal/
  kube/                client-go clientset (kubeconfig or in-cluster)
  checkpoint/          Checkpoint Creation via nodes/proxy → kubelet
  transfer/            Creates, watches and cleans up Image Manager Jobs (build & push, pull)
  imagebuild/          Checkpoint tar → OCI image with the Buildah library, then push
  imagepull/           Image pull through the CRI ImageService
  stop/                Service Stop (delete the source Pod, wait until gone)
deploy/
  kind/                kind cluster config and the CRI-O + CRIU node image
  images/              Image Manager container image
  manifests/test/      Test Pod (mm-smoke)
docs/                  Paper, architecture, development guide, implementation notes
requirements.md        Requirements, open questions and project decisions
```

## Prerequisites

- A Linux host with **cgroup v2**
- **Docker**
- **kind** v0.29.0
- **kubectl**
- **Go 1.22** and **make**
- Raised **inotify limits**. Without them, CRIU fails with `Can't create inotify: Too many open files`:
  ```bash
  sudo sysctl -w fs.inotify.max_user_instances=512 fs.inotify.max_user_watches=524288
  ```
  To keep these values after a reboot, put them in `/etc/sysctl.d/99-kairokube-kind.conf`.
- Enough free disk space for the node image build, the cluster and the checkpoint images.

## Setup

```bash
# 1. Build the kind node image (CRI-O + CRIU)
make node-image

# 2. Create the cluster and start the local registry
make cluster-up
kubectl --context kind-kairokube get nodes -o wide     # 3 nodes, runtime cri-o://1.30.14

# 3. Build the Go binaries (output in bin/) and run the checks
make fmt vet test build

# 4. Build and push the Image Manager image
make image-manager-image
```

> `kind load docker-image` does not work with CRI-O nodes. Push images to `localhost:5001` instead.

## Run a migration

```bash
# Push the test image to the local registry
docker pull busybox:1.36
docker tag busybox:1.36 localhost:5001/busybox:1.36
docker push localhost:5001/busybox:1.36

# Start the test Pod on the source node (kairokube-worker)
kubectl --context kind-kairokube apply -f deploy/manifests/test/mm-smoke.yaml
kubectl --context kind-kairokube wait --for=condition=Ready pod/mm-smoke --timeout=90s

# Migrate it to kairokube-worker2
./bin/migration-manager migrate -context kind-kairokube -namespace default \
  -pod mm-smoke -target-node kairokube-worker2 -grace-period 0
```

The JSON report has `checkpoint_creation`, `checkpoint_transfer` (`pushed` / `pulled`), `service_stop` and `totalMs`.

**Migration Manager commands**

| Command | What it does |
|---------|--------------|
| `checkpoint -pod <pod>` | Checkpoints every container |
| `checkpoint-push -pod <pod> [-target-node <node>]` | Checkpoints, builds and pushes, and pulls on the target if one is given |
| `stop -pod <pod>` | Runs Service Stop only |
| `migrate -pod <pod> -target-node <node>` | Checkpoint → build & push → pull → stop |

Run any command with `-h` to see its flags.

## Documentation

| Document | Contents |
|----------|----------|
| [`requirements.md`](requirements.md) | Requirements, open questions (§9), decisions and deviations (§10) |
| [`docs/architecture.md`](docs/architecture.md) | Components, S3 sequence, downtime windows, metrics |
| [`docs/development.md`](docs/development.md) | Local environment, `make` targets, commands |
| [`docs/implementation-notes.md`](docs/implementation-notes.md) | Verified pitfalls and fixes |
| [`docs/KKube.pdf`](docs/KKube.pdf) | The research paper |
