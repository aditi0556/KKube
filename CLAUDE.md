# CLAUDE.md

Guidance for Claude Code when working in this repository.

## Project

**KairoKube** is a Go prototype of **live migration of StatefulSet Pods in Kubernetes**. It implements strategy **S3 (MS2M for StatefulSet Pods)** from the paper in `docs/KKube.pdf`: Dinh-Tuan & Jiang, *"Optimizing Stateful Microservice Migration in Kubernetes with MS2M and Forensic Checkpointing"*, arXiv:2509.05794.

How it works: checkpoint the Pod's containers with Kubernetes Forensic Container Checkpointing (FCC), package the checkpoints as OCI images, move them through a registry, stop the source Pod, restore on the target node, then replay queued messages up to the **cutoff message ID**.

## Source of truth

1. `requirements.md`: what to build. Every requirement cites the paper (§/Fig./Eq.).
2. `docs/KKube.pdf`: the paper. Use it when `requirements.md` is unclear.

## Rules

- **Don't assume anything the paper doesn't say.** If an implementation needs a decision that the paper and `requirements.md` don't cover, check §9 *Open Questions* in `requirements.md`. If it is open, **ask the user** instead of picking silently. Once the user decides, record the decision in `requirements.md` §10 and remove or close the open question.
- **Scope is S3 only.** Do not build the cold (stop-and-copy) baseline, MS2M for individual Pods, or the Threshold-Based Cutoff / `T_cutoff` (Eq. 5). The S3 *cutoff message ID* is a different thing and is in scope.
- Do not build anything listed as out of scope in `requirements.md` §3.2 (Deployment migration, a custom stateful controller, ML tuning, non-Kubernetes orchestrators).
- Facts in `requirements.md` Appendix A (kubelet checkpoint API, CRI-O restore annotation, and so on) come from outside the paper. Check them against the actual cluster versions before relying on them.

## Language and stack

- **Use Go wherever it can be used** (requirements D-3, §8). All project code is Go: Migration Manager, Image Manager, Producer, Consumer, and the experiment runner.
- **Never shell out to a tool that has a Go library.** No `kubectl`, `buildah`, `rsync` or `skopeo` via `exec.Command`. Instead use:
  - Kubernetes: `k8s.io/client-go`
  - Image build and push: `github.com/containers/buildah` (Go library)
  - File transfer: `golang.org/x/crypto/ssh` + `github.com/pkg/sftp`
  - RabbitMQ: `github.com/rabbitmq/amqp091-go`

  These library choices are proposed in requirements §8.1. Confirm with the user before swapping one for another.
- Only infrastructure stays non-Go: Kubernetes, CRI-O, CRIU, the RabbitMQ server, the registry, and YAML manifests (requirements §8.2).
- All Migration Manager ↔ node interaction goes **through the API Server** (requirements AR-1). No direct SSH or host calls from the Migration Manager.
- Target platform (from the paper): Kubernetes v1.30, CRI-O v1.28 + CRIU, cgroup v1, Buildah 1.37.0, RabbitMQ 3.13, Persistent Volumes.
- **Go 1.22**, module `kairokube`. Local cluster: **kind** with Kubernetes v1.30 node images (requirements D-4).
- kind nodes use a **custom node image with CRI-O + CRIU** (not containerd): kind v0.29.0, Kubernetes v1.30.13, CRI-O v1.30.14, CRIU 4.3.1 (built from source). See `deploy/kind/node-image/`.
- `kind load docker-image` does **not** work with CRI-O nodes (it imports into containerd). Use the **local registry** instead (D-5): tag and push as `localhost:5001/<image>:<tag>` and use that same name in manifests. From inside nodes it is also reachable as `http://kind-registry:5000`.
- Nodes run **cgroup v2** (deviation from the paper's v1, D-4).
- **When unsure about anything, ask the user. Don't guess.**

## Host prerequisites

- Raise the host's inotify limits, or CRIU checkpoints fail with `Can't create inotify: Too many open files`:
  `sudo sysctl -w fs.inotify.max_user_instances=512 fs.inotify.max_user_watches=524288`
  To make it permanent, put the same values in `/etc/sysctl.d/99-kairokube-kind.conf`.
- Verified checkpoint path (AR-1, K-3, K-4): `POST /api/v1/nodes/<node>/proxy/checkpoint/<ns>/<pod>/<container>` through the API Server. It writes `/var/lib/kubelet/checkpoints/checkpoint-<pod>_<ns>-<container>-<time>.tar` on that node.

## Layout

```
cmd/migration-manager/   Migration Manager (C1)
cmd/image-manager/       Image Manager (C2)
cmd/producer/            Producer test workload (E-1)
cmd/consumer/            Consumer StatefulSet workload (E-2, E-3)
cmd/experiment/          Experiment runner (§7)
deploy/kind/             kind cluster config + CRI-O/CRIU node image
deploy/images/           container images for our Go components (e.g. image-manager)
internal/kube/           client-go clientset construction
internal/checkpoint/     Phase 1 Checkpoint Create Request (nodes/proxy -> kubelet)
internal/transfer/       Phase 2 Build & Push: Migration Manager side (Image Manager Job)
internal/imagebuild/     Phase 2 Build & Push: Image Manager side (Buildah library)
deploy/manifests/        Kubernetes manifests
docs/KKube.pdf           The paper
```

Shared code goes under `internal/<pkg>/`. Create a package only when the first piece of code needs it.

## Commands

`make build` (binaries go to `bin/`), `make vet`, `make test`, `make fmt`. These pass the Buildah build tags (`GO_TAGS`) and build with `CGO_ENABLED=0`. When you call `go` directly, pass the same `-tags`.
`make image-manager-image`: build the static Image Manager and push `localhost:5001/kairokube/image-manager:dev`.
Dev run: `./bin/migration-manager checkpoint-push -context kind-kairokube -pod <pod>` (Phase 1 checkpoint + Phase 2 build & push).
`make node-image` (build the kind node image), `make cluster-up` / `make cluster-down` (cluster-up also runs `registry-up`), `make registry-up` / `make registry-down`.

## Implementation notes (verified)

- The Image Manager runs Buildah in a privileged Job pod with the **vfs** storage driver. Overlay doesn't work when nested this deep.
- It sets a no-op `NetworkInterface`, so Buildah doesn't look for netavark/CNI.
- It needs writable `/var/tmp`, `/tmp`, `/run` and `/var/lib/containers`, provided as emptyDirs.
- Checkpoint images are pushed as `kind-registry:5000/checkpoint/<ns>-<pod>-<container>:<time>`. Nodes pull the same repository as `localhost:5001/...` (D-5). Mapping the push name to the pull name is part of the Pull step (not built yet).

## Working style

Build **incrementally**: one component or phase at a time, and check with the user before starting the next. Don't scaffold or implement the whole project in one go.

## Components (requirements §4)

| Component | Runs on | Role |
|-----------|---------|------|
| Migration Manager | control-plane node | Drives the 5 S3 phases through the API Server |
| Image Manager | each worker node | Builds checkpoint OCI images (Buildah), pushes and pulls them through the registry |
| Producer | Pod | Sends messages to RabbitMQ at a configurable rate |
| Consumer | StatefulSet | Consumes messages with a configurable processing delay. This is the workload being migrated |

## S3 phases (requirements §5, paper Fig. 4)

1. Checkpoint Creation (pause → checkpoint every container → continue): Downtime 1
2. Checkpoint Transfer (build & push image → pull on target)
3. Service Stop (record the cutoff message ID): Downtime 2
4. Service Restoration on the target: Downtime 3
5. Message Replay on the target only, up to the cutoff message ID: Downtime 4

The source and target Pods must never run at the same time (StatefulSet identity).

## Metrics

Every migration must record: total migration time (from the pause request until the target is restored and synchronized), downtime (when the consumer cannot process messages), and the time for each phase (`checkpoint_creation`, `checkpoint_transfer`, `service_stop`, `service_restoration`, `message_replay`). See requirements §7.

## Conventions

- Name phases, messages and metrics as the paper does (e.g. `checkpoint_transfer`, *Replay Start Request*) so they can be traced back to `requirements.md`.
- Reference requirement IDs (FR-x, K-x, OQ-x) in commit messages or comments where it helps.
