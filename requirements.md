# KairoKube — Requirements (Prototype)

**Source document:** `docs/KKube.pdf` — H. Dinh-Tuan, J. Jiang, *"Optimizing Stateful Microservice Migration in Kubernetes with MS2M and Forensic Checkpointing"*, arXiv:2509.05794v1 (6 Sep 2025).

**Purpose:** Build a working prototype, **written in Go**, of **MS2M migration for StatefulSet Pods (strategy S3)** in Kubernetes, as described in the paper. S3 uses MS2M (Message-based Stateful Microservice Migration) together with Kubernetes Forensic Container Checkpointing (FCC).

---

## 0. How to read this document

This document follows one rule: **write down only what the paper states.** Every requirement says where it comes from (§ = section, Fig. = figure, Eq. = equation). Anything the paper does not specify goes into one of three places:

- **§9 Open Questions:** decisions we have to make, because the paper is silent or unclear.
- **§10 Project decisions and deviations:** choices that differ from the paper or narrow its scope. Each one is marked.
- **Appendix A — External platform notes:** Kubernetes and CRI-O facts that come from outside the paper. They are needed to build the prototype, but they are not paper requirements and **must be checked** against the cluster versions we actually use.

Keywords: **MUST** means the paper requires or describes it, or it is a recorded project decision (§10). **SHOULD** means we propose it and it is not in the paper.

---

## 1. Problem statement (§I, §II, §III.C)

- Stateless microservices can be restarted anywhere. Stateful microservices hold **in-memory state**, and that state has to survive migration.
- Kubernetes has no native support for **live** migration of stateful services.
- Stop-and-copy (cold) migration causes long downtime.
- MS2M's idea: a microservice's state changes **only in response to messages/events**. Instead of copying memory incrementally, the target rebuilds the latest state by **replaying cached incoming messages** from a **secondary message queue** (§II, ref. [4]).
- **StatefulSet constraint (§III.C):** a StatefulSet gives every Pod a stable network identity, persistent storage, and ordered deployment and scaling. Each Pod has a permanent, unique identity and address, so **the source Pod cannot keep running while a copy is created**. The source Pod must be deleted before the target Pod can be created. Because of this, plain MS2M cannot be applied directly and needs the modified procedure in §5.

## 2. Goals

| ID | Goal | Source |
|----|------|--------|
| G1 | Integrate MS2M with Kubernetes, so that a Kubernetes-managed Pod can be migrated live. | §I contribution 1 |
| G2 | Extend FCC from single containers to **entire Pods managed by a StatefulSet**. | §I contribution 3 |
| G3 | Measure migration time, downtime, and the time spent in each phase for S3. | §IV |

## 3. Scope

### 3.1 In scope

- **S3 — MS2M for StatefulSet Pods** (§III.C, Fig. 4). This is the only migration strategy in this prototype.

### 3.2 Out of scope (project decision D-2)

The paper describes or evaluates these, but we will **not** build them:

| Item | Paper reference |
|------|-----------------|
| S0 — Stop-and-Copy (cold) baseline | §II, §IV.B, Fig. 5 |
| S1 — MS2M for individual Pods | §III.B, Fig. 2 |
| S2 — MS2M for individual Pods + Threshold-Based Cutoff Mechanism (incl. Eq. 1–5, `T_cutoff`) | §III.B, Fig. 3 |

Not in scope, from the paper's own *Future Work* (§V):

- A new custom controller built specifically for stateful microservices.
- Dynamic message routing or load-balancing algorithms.
- Machine-learning-based tuning of thresholds.
- Support for orchestrators other than Kubernetes.

Also not in scope:

- Migration of **Deployment**-managed Pods. The paper names Deployments (§III.C) but gives no migration procedure for them.

> Note: The S2 time-based **`T_cutoff`** (Eq. 5) is a different thing from the S3 **cutoff message ID** (§III.C). Only the cutoff message ID is in scope.

---

## 4. System architecture (§III.A, Fig. 1)

### 4.1 Components

| ID | Component | Location (per paper) | Responsibility |
|----|-----------|---------------------|----------------|
| C1 | **Migration Manager** (new, Go) | Kubernetes **master node** | Automates the migration. Talks to the control plane **via the API Server**. On a migration request it MUST (a) read the Pod's configuration, (b) gather information on its containers, (c) direct the control plane to checkpoint **each** container. It drives every phase in Fig. 4. |
| C2 | **Image Manager** (new, Go) | **Each worker node** | Builds checkpoint images from the checkpoints and **pushes** them to the container registry. On the target, the image is **pulled** from the registry. |
| C3 | **API Server** (existing Kubernetes) | Master node | All Migration Manager ↔ node interactions go through it (§III.B). |
| C4 | **kubelet** (existing Kubernetes) | Each worker node | Receives checkpoint and restore requests. Creates checkpoints per container (`*n` in Fig. 1 = one per container in the Pod). |
| C5 | **Container Registry** | External | Stores **container images** and **checkpoint images**. |
| C6 | **Message broker** | In cluster | RabbitMQ (§IV.A). Carries inter-service messages. Holds the queue(s) used for replay. |

### 4.2 Architectural requirements

- **AR-1** The Migration Manager MUST use the Kubernetes API Server for all interactions. It MUST NOT talk directly to source and target hosts (§III.B).
- **AR-2** Checkpoints MUST be packaged as **OCI-compliant images** and moved **through a container registry** (§III.B, §IV.A).
- **AR-3** The target node MUST be able to restore from the registry **without the source node being available** (§III.B).
- **AR-4** Checkpointing MUST use Kubernetes' **Forensic Container Checkpointing (FCC)** feature (§III.A).
- **AR-5** Every component written for this project MUST be in **Go** (D-1). Wherever the paper's setup uses an external tool or CLI that has a Go library equivalent, the project MUST call it from Go code and MUST NOT shell out to it (D-3, §8).

---

## 5. Functional requirements — S3: MS2M for StatefulSet Pods (§III.C, Fig. 4)

Actors (Fig. 4): Source Node, API Server, Migration Manager, Target Node.

| ID | Phase | Required behaviour | Downtime |
|----|-------|--------------------|----------|
| FR-1 | **Phase 1: Checkpoint Creation** | MM sends *Service Pause Request* (via the API Server) → *Service Pause Confirmation*. MM sends *Checkpoint Create Request*: the API Server locates the containers in the Pod and tells the source node to checkpoint them → *Checkpoint Create Confirmation*. MM sends *Service Continue Request* → *Service Continue Confirmation*. | **Downtime 1** |
| FR-2 | **Phase 2: Checkpoint Transfer** | *Checkpoint Build & Push Request* to the source node → the checkpoint image is built and pushed to the registry → *Checkpoint Push Confirmation*. *Checkpoint Pull Request* to the target node → *Checkpoint Pull Confirmation*. | — |
| FR-3 | **Phase 3: Service Stop** | *Service Stop Request* → the source service is **stopped after the checkpoint transfer** → *Service Stop Confirmation*. The **cutoff message ID** is recorded: the ID of the **last message the source Pod received before it stopped**. | **Downtime 2** |
| FR-4 | **Phase 4: Service Restoration** | *Service Restore Request* → the service is restored on the target node from the checkpoint image → *Service Restore Confirmation*. | **Downtime 3** |
| FR-5 | **Phase 5: Message Replay** | *Replay Start Request* → **only the target Pod** replays messages, **up to the cutoff message ID** → *Replay Status Update Request / Replay Status Update* → *Replay Stop Request*. | **Downtime 4** |

Further requirements:

| ID | Requirement | Source |
|----|-------------|--------|
| FR-6 | Messages arriving during migration MUST be kept in a **secondary message queue** so they can be replayed at the target. | §II (MS2M [4]) |
| FR-7 | Migration MUST cover **every container in the Pod**. | Fig. 1 `*n`, §III.A |
| FR-8 | **Persistent Volumes** MUST be used for data consistency. | §IV.A |
| FR-9 | The source and target Pods MUST NOT run at the same time, because the StatefulSet identity is unique. | §III.C |
| FR-10 | The design MUST accept higher downtime than individual-Pod MS2M as the trade-off for StatefulSets. | §III.C |
| FR-11 | Queue topology: the paper says StatefulSet consumers may use **partitioned queues** or a **dedicated queue per Pod** (§III.C). The prototype MUST support the topology the test Consumer uses (OQ-9). | §III.C |

---

## 6. Kubernetes integration

### 6.1 Integration points stated in the paper

| ID | Integration point | Paper reference |
|----|-------------------|-----------------|
| K-1 | The **Migration Manager runs on the master (control-plane) node** and calls the **API Server** (Fig. 1: "Function Calls" MM → API Server). | §III.A |
| K-2 | The API Server is the intermediary for **pause, checkpoint, continue, stop, restore, and replay** requests. | §III.B, Fig. 4 |
| K-3 | **kubelet** on the source node performs *Create Checkpoint* for each container. kubelet on the target node handles *Request Restoration*. | Fig. 1 |
| K-4 | **Forensic Container Checkpointing (FCC)** is the checkpoint mechanism. The paper calls it "experimental" and extends it to whole Pods, including StatefulSet-managed Pods. | §I, §III.A |
| K-5 | **Container runtime: CRI-O v1.28** with **CRIU** enabled for checkpoint/restore. | §IV.A |
| K-6 | **Kubernetes v1.30**. | §IV.A |
| K-7 | Nodes use **cgroup v1** "for compatibility with checkpointing". | §IV.A |
| K-8 | Checkpoints are built into **OCI images with Buildah 1.37.0** and stored in a **container registry** (Google Cloud Artifact Registry in the paper). | §III.B, §IV.A |
| K-9 | Checkpoint files are transferred with **Rsync over SSH**. | §IV.A |
| K-10 | The **StatefulSet** workload kind; identity and storage rules in §1. | §III.C |
| K-11 | **Persistent Volumes** keep data consistent. | §IV.A |
| K-12 | The **kube-controller-manager** reconciles desired state, for example by recreating failed Pods. Migration must account for this. | §III.C |
| K-13 | **RabbitMQ v3.13** is deployed in the cluster as the message broker. | §IV.A |

### 6.2 Go ↔ Kubernetes integration (project decision D-1, not from the paper)

- The Migration Manager MUST use **`k8s.io/client-go`**, the official Kubernetes Go client, for all API Server calls (AR-1). No `kubectl` invocations.
- The Image Manager MUST build OCI checkpoint images with **Buildah's Go library** (`github.com/containers/buildah`) instead of the `buildah` CLI (K-8, D-3).
- Registry push and pull MUST be done from Go (D-3).
- Checkpoint file transfer (K-9) MUST be done from Go over SSH instead of the `rsync` binary (D-3).
- Producer and Consumer MUST talk to RabbitMQ through a Go AMQP client (D-3).

The full list is in §8, and the libraries are listed as proposed choices to confirm.

### 6.3 Gaps (not specified in the paper)

The paper says **what** goes through the API Server. It does **not** say **how** each step maps to a concrete Kubernetes API. Each gap is tracked in §9:

- How "Service Pause", "Service Continue" and "Service Stop" are carried out (OQ-1).
- How the target node is chosen and how the restored Pod is pinned to it (OQ-2).
- How the Pod is created from a checkpoint image on the target (OQ-3; see Appendix A).
- How the StatefulSet controller is made to recreate the Pod **on the target node from the checkpoint image** (OQ-4).
- How the Migration Manager receives a migration request (OQ-5).

---

## 7. Evaluation requirements (§IV, S3 only)

### 7.1 Test workload (§IV.A)

| ID | Requirement |
|----|-------------|
| E-1 | **Producer** (Go): one instance in a **Pod**. Sends messages continuously (or on triggers) to RabbitMQ at a configurable rate. |
| E-2 | **Consumer** (Go): scalable, multi-instance, deployed as a **StatefulSet**. Consumes from RabbitMQ queues. This is the workload that gets migrated. |
| E-3 | Consumer processing time is **simulated with an artificial delay** that can be configured. |

### 7.2 Parameters

| Parameter | Paper value |
|-----------|-------------|
| Baseline message rate | 10 msg/s |
| Processing time | 50 ms per message (max ≈ 20 msg/s) |
| Message rates swept | 1, 4, 7, 10, 13, 16, 19, 22 msg/s (Fig. 8) |
| Detailed breakdown rates | 4, 10, 16 msg/s (Fig. 14) |
| Repetitions | 10 runs per test case |

### 7.3 Metrics

- **M-1 Total Migration Time**: from the *service pause request* at the source until the microservice is **fully restored and synchronized** on the target.
- **M-2 Downtime**: the time during which the consumer **cannot process messages**. For S3 this is the sum of Downtime 1–4 (Fig. 4).
- **M-3 Per-phase breakdown** (Fig. 14): `checkpoint_creation`, `checkpoint_transfer`, `service_stop`, `service_restoration`, `message_replay`.

### 7.4 Reference results for S3 (for comparison only, not acceptance targets)

Read from the paper's Fig. 8 / Fig. 14 and text:

- Migration time and downtime both grow moderately as the message rate rises (Fig. 8: roughly 50→80 s migration time and 30→57 s downtime across 1–22 msg/s).
- Service restoration is a large share of the total time (39.6% / 34.8% / 29.8% at 4 / 10 / 16 msg/s).
- Message replay grows with the rate (18.5% / 26.9% / 36.4% at 4 / 10 / 16 msg/s).
- At 16 msg/s, downtime is roughly the same as cold migration (only 0.242% lower).

### 7.5 Reference environment (paper)

Three Google Compute Engine **e2-medium** VMs (2 vCPU, 4 GB), **Ubuntu 20.04**, cgroup v1, Kubernetes v1.30, CRI-O v1.28, CRIU, Buildah 1.37.0, Google Artifact Registry, RabbitMQ 3.13.

---

## 8. Technology stack

Rule (D-3): **use Go wherever it can be used.** Anything the project writes or calls is Go. Only infrastructure that the prototype runs on, but does not implement, stays as it is.

### 8.1 Replaced by Go

| Concern | Paper | Prototype (Go) | Proposed library (to confirm) |
|---------|-------|----------------|-------------------------------|
| Migration Manager | Python 3.10 | Go (D-1) | — |
| Image Manager | not stated | Go (D-1) | — |
| Producer / Consumer | Java 17 + Spring Boot 3.1.5 | Go (D-1) | — |
| Kubernetes API access | not stated | Go library, no `kubectl` | `k8s.io/client-go` |
| Checkpoint image build | Buildah 1.37.0 (tool) | Buildah **Go library**, no CLI | `github.com/containers/buildah` (v1.37.x, matching the paper's version) |
| Registry push/pull | not stated | Go library | Buildah's push, or `github.com/containers/image/v5` |
| Checkpoint file transfer | Rsync over SSH | Go SSH/SFTP, no `rsync` binary (deviation) | `golang.org/x/crypto/ssh` + `github.com/pkg/sftp` |
| RabbitMQ client | not stated (Spring Boot) | Go AMQP client | `github.com/rabbitmq/amqp091-go` |
| Experiment runner (rate sweep, 10 runs, metric collection, §7) | not stated | Go | — |

### 8.2 Kept as is (infrastructure, not implemented by this project)

| Concern | Version (paper) | Why not Go-replaced |
|---------|-----------------|---------------------|
| Orchestrator | Kubernetes v1.30 | Platform under test (already written in Go) |
| Container runtime | CRI-O v1.28 | Platform under test (already written in Go) |
| Checkpoint/restore engine | CRIU | Required by CRI-O/FCC. A C program with no Go replacement |
| Message broker server | RabbitMQ 3.13 | Paper's broker (an Erlang server). Only its client is Go |
| Container registry | Google Artifact Registry | Local `registry:3.1.4` container (D-5), replacing Artifact Registry |
| Cluster config | Kubernetes manifests (YAML) | Declarative config, not code |
| Cluster | 3 GCE e2-medium VMs | **Local kind cluster** (D-4). Node image Kubernetes v1.30 |
| Go version / module | — | **Go 1.22**, module `kairokube` (D-4) |

---

## 9. Open questions (paper is silent or ambiguous)

| ID | Question |
|----|----------|
| OQ-1 | **Pause, continue and stop.** How is the service "paused", "continued" and "stopped"? Does it stop consuming messages, freeze the container, or something else? Not specified. |
| OQ-2 | **Target node selection.** Who picks the target node, and how is the restored Pod placed there? Not specified. |
| OQ-3 | **Restore mechanism.** How exactly is the Pod restored from the checkpoint image on the target node? Not specified beyond "pull image and restore". |
| OQ-4 | **StatefulSet recreation.** After the source StatefulSet Pod is stopped and deleted, how is its replacement (same identity) created on the target node *from the checkpoint image*, given that the StatefulSet controller recreates Pods from its own template? Not specified. |
| OQ-5 | **Trigger interface.** How does the Migration Manager receive a migration request (CLI, HTTP API, Kubernetes custom resource)? Not specified. |
| OQ-6 | **Pod deletion in S3.** §III.C says the source must be deleted before the target is created, but Fig. 4 shows only *Service Stop* and no explicit delete step. When and how the source Pod is deleted needs to be decided. |
| OQ-7 | ~~Registry.~~ **Resolved:** a local `registry:3.1.4` container, `kind-registry` (D-5). |
| OQ-8 | ~~Go version and module path.~~ **Resolved:** Go 1.22, module `kairokube` (D-4). |
| OQ-9 | **Secondary queue design.** How is the secondary queue created in RabbitMQ (separate queue, fan-out, per-Pod)? How are message IDs assigned so that the *cutoff message ID* can be recorded and replay can stop at it? How does replay skip messages already included in the checkpointed state? Not specified. |
| OQ-10 | **Replay messages.** Fig. 4 names *Replay Start / Status Update Request / Status Update / Stop*, but the paper does not define their transport or payloads. |
| OQ-11 | ~~Rsync vs registry.~~ **Resolved:** Rsync becomes an *optional* transfer, used only in builder-node mode (D-6). |
| OQ-12 | **Messages after the stop.** What happens to messages that arrive after the cutoff message ID? Which Pod processes them, and from which queue? Not specified for S3. |
| OQ-13 | ~~Image Manager deployment form.~~ **Resolved:** a Kubernetes Job per build (D-6). |
| OQ-15 | ~~Container runtime on kind.~~ **Resolved:** custom kind node image with **CRI-O + CRIU**, matching K-5 (D-4). |
| OQ-16 | ~~cgroup version.~~ **Resolved:** stay on **cgroup v2**, a deviation from K-7 (D-4). `criu check --all` passes on v2. |
| OQ-14 | **Multiple replicas.** Does a migration request target one StatefulSet replica (one Pod) or the whole StatefulSet? Fig. 4 shows one Source and one Target node. |

---

## 10. Project decisions and deviations

### D-1 — Go for all project code (deviation)

The paper uses Python 3.10 for the Migration Manager and Java 17/Spring Boot for the microservices. This project uses **Go** for the Migration Manager, the Image Manager, the Producer and the Consumer.

The paper's design does not depend on any language. The Migration Manager is defined only by what it does (§III.A). Go fits because Kubernetes, `client-go`, CRI-O and Buildah are all Go projects.

Impact: no effect on the S3 phases. Absolute timings, and in particular the Migration Manager's own overhead and Consumer behaviour, may differ from the paper's Java/Python setup.

### D-2 — Build S3 only (scope reduction)

Only **MS2M for StatefulSet Pods** is built. S0 (cold baseline), S1 (individual Pods) and S2 (Threshold-Based Cutoff) are out of scope.

Consequences:

- There is no in-project baseline. Results are compared against the paper's reported numbers (§7.4).
- Eq. 1–5 (`T_cutoff`) is not implemented.

### D-3 — Use Go wherever it can be used (deviation)

Every tool in the paper's setup that has a usable Go library is called from Go instead of as an external program (§8.1):

- Buildah: Go library instead of the CLI.
- Registry push/pull: Go.
- Rsync over SSH: Go SSH/SFTP.
- RabbitMQ: Go AMQP client.
- Kubernetes: `client-go` instead of `kubectl`.
- Experiment runner: Go.

Infrastructure the prototype runs on stays as in the paper (§8.2).

Impact:
- Checkpoint transfer timings may differ from the paper, because Rsync's delta transfer is not reproduced.
- Building with the Buildah Go library needs its system dependencies on the build host (see Appendix A).
- Where exactly the file transfer sits in the flow is still OQ-11.

---

### D-4 — Local kind cluster, Go 1.22 (deviation)

- **Cluster:** a local **kind** (Kubernetes-in-Docker) cluster replaces the paper's 3 GCE e2-medium VMs (§7.5). The kind node image uses Kubernetes **v1.30**, matching K-6. The cluster needs at least two worker nodes, so that there is a source node and a target node (Fig. 4).
- **Go:** version **1.22**, module path **`kairokube`**.
- **Runtime:** a **custom kind node image** that includes **CRI-O and CRIU**, replacing kind's default containerd. This keeps K-5.
- **Pinned versions** (`deploy/kind/node-image/Dockerfile`):
  - kind **v0.29.0**, with base image `kindest/node:v1.30.13` (Debian 12), pinned by digest.
  - **CRI-O v1.30.14** (official static bundle). This is a deviation from the paper's **v1.28**. CRI-O minor versions track Kubernetes, so 1.30 is the supported pairing for Kubernetes 1.30.
  - **CRIU 4.3.1**, compiled from source. The paper gives no CRIU version, and Debian bookworm only packages 3.17.1, which is too old for the host's 7.0 kernel.
- **cgroup v2** instead of the paper's cgroup v1 (K-7). The host runs v2, and switching it would affect the whole machine.
  - **Verified:** `criu check --all` reports "Looks good." on the host kernel (7.0, cgroup v2), run inside the node image as a privileged container.
- **Impact:** every node is a container on one host and they share its CPU, so absolute timings will not be comparable with the paper's. The registry is covered by D-5.

---

### D-5 — Local registry for kind (resolves OQ-7)

- A `registry:3.1.4` container named **`kind-registry`** replaces Google Artifact Registry (K-8). It is attached to kind's Docker network.
- **One image name everywhere:** `localhost:5001/<image>:<tag>`.
  - On the host, Docker pushes to `localhost:5001`.
  - On every node, CRI-O maps `localhost:5001` to `kind-registry:5000` over plain HTTP (`deploy/kind/node-image/registries.conf.d/50-kind-registry.conf`). This is fine for local development only.
- **Verified:**
  - An image pushed from the host was pulled by a pod on `kairokube-worker2`.
  - All 3 nodes can reach `http://kind-registry:5000/v2/`.
- Needed because `kind load` imports images into containerd, which CRI-O nodes don't use.

---

### D-6 — Image Manager as a Job; configurable build location (resolves OQ-11, OQ-13)

- **Form:** for each checkpoint, the Migration Manager creates a short-lived Kubernetes **Job** that runs the Image Manager. The Job builds the OCI checkpoint image, pushes it, and exits. Creating the Job goes through the API Server (AR-1).
- **Build location is a setting** (general solution, not specific to kind):
  - `source` (default, built first): the Job runs on the source node and reads the checkpoint `.tar` locally. The checkpoint crosses the network once (registry push, then pull).
    - Trade-off: the build uses the source node's resources while the service is running.
  - `builder:<node>` (later feature): the Job runs on a dedicated builder node. The `.tar` is first copied there with Go SSH/SFTP, which plays the part of the paper's Rsync (K-9).
    - Trade-off: one extra copy of the checkpoint (adds to `checkpoint_transfer`), in exchange for keeping build load off the source node.
- Both modes can be measured and compared once both exist.

---

### D-7 — Checkpoint Pull via the node's CRI socket

- Kubernetes has no API to make a node pull an image, and a normal Pod can't reference a checkpoint image without CRI-O trying to restore it. So the **Checkpoint Pull Request** (FR-2, Fig. 4) runs an Image Manager **Job on the target node**. It calls the CRI `ImageService.PullImage` over CRI-O's socket (`/var/run/crio/crio.sock`), using `k8s.io/cri-api` in Go.
- The image lands in the target node's own image store, so the restore step doesn't download it. Pull time is measured separately, as part of `checkpoint_transfer`.
- Push and pull names can differ: a `-pull-registry` setting rewrites the push registry prefix to the name the nodes resolve (in kind, `kind-registry:5000` → `localhost:5001`, D-5).
- **Interim, until OQ-2 is decided:** the target node is given by hand (`-target-node`). It must exist and differ from the source node.

### D-8 — Service Stop (first version)

- The source Pod is deleted **gracefully** through the API Server, with a UID precondition. The Migration Manager then waits until that Pod no longer exists. The time is recorded as `service_stop`.
- It runs **after** the checkpoint pull, in the paper's order (Fig. 4), so the transfer doesn't add to downtime.
- **Not yet covered:**
  - recording the cutoff message ID (OQ-9, needs the Consumer)
  - StatefulSet-owned Pods, which are refused with an error because the StatefulSet would recreate them at once (OQ-4)
  - deciding exactly when the source Pod is deleted (OQ-6)
- **Verified:** `migrate` moved the 2-container test Pod's checkpoints from `kairokube-worker` to `kairokube-worker2`:
  - The pulled image digests match the pushed ones.
  - The source Pod was removed.
  - No Jobs were left behind.

---

## Appendix A — External platform notes (NOT from the paper, verify before use)

These come from Kubernetes and CRI-O documentation, not from the paper. Confirm each one against the exact versions deployed.

- FCC is exposed as a **kubelet** API: `POST /checkpoint/{namespace}/{pod}/{container}`, behind the `ContainerCheckpoint` feature gate (beta in v1.30). It works **per container**. That is why the paper had to extend it to whole Pods (G2).
- The kubelet writes the checkpoint as a tar archive under the kubelet's checkpoint directory on the node (by default `/var/lib/kubelet/checkpoints/`).
- The kubelet API can be reached through the API Server's node proxy subresource (`/api/v1/nodes/{node}/proxy/...`). This matches the paper's "via API Server" flow (AR-1). It requires the matching RBAC permission. From Go: `clientset.CoreV1().RESTClient().Post().Resource("nodes").Name(node).SubResource("proxy").Suffix("checkpoint", ns, pod, container)`.
- The Buildah Go library needs cgo and the containers storage/system libraries (for example gpgme, btrfs/devmapper headers, or the build tags that disable them) on the machine where the Image Manager is compiled and run. Check against Buildah v1.37 install docs.
- CRI-O can restore a container when the Pod spec references an OCI image built from a checkpoint archive (with Buildah) that carries the CRI-O checkpoint annotation (`io.kubernetes.cri-o.annotations.checkpoint.name`). This is a likely answer to OQ-3, but it is not stated in the paper.
