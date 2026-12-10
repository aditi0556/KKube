# CLAUDE.md

## Project overview

**KairoKube** is a Go prototype of **live migration of StatefulSet Pods in Kubernetes**. It is based on MS2M (Message-based Stateful Microservice Migration) and Kubernetes Forensic Container Checkpointing (FCC).

A migration:
1. checkpoints the Pod's containers
2. moves the checkpoints as OCI images through a registry
3. stops the source Pod
4. restores the Pod on the target node
5. replays queued messages up to the **cutoff message ID**

## Sources of truth

- **The paper:** `docs/KKube.pdf`. Dinh-Tuan & Jiang, *"Optimizing Stateful Microservice Migration in Kubernetes with MS2M and Forensic Checkpointing"*, arXiv:2509.05794.
- **The requirements:** `requirements.md`. Every requirement cites the paper (§ / Fig. / Eq.). Open questions are in §9, and project decisions and deviations in §10.
- When `requirements.md` is unclear, go back to the paper.
- Facts in `requirements.md` Appendix A come from **outside** the paper. Check them against the actual cluster versions before relying on them.

## Implementation scope: S3 only

- **Build:** the paper's strategy **S3, MS2M for StatefulSet Pods** (paper §III.C, Fig. 4).
- **The S3 cutoff message ID is in scope.** It is a different thing from the `T_cutoff` threshold.
- **Don't build:**
  - the cold (stop-and-copy) baseline
  - MS2M for individual Pods
  - the Threshold-Based Cutoff and its `T_cutoff` formula (Eq. 5)
  - anything in `requirements.md` §3.2: Deployment migration, a custom stateful controller, ML tuning, non-Kubernetes orchestrators

## Non-negotiable technical constraints

- **Don't assume anything the paper doesn't say.** If a decision isn't covered by the paper or `requirements.md`, ask the user, then record the answer in `requirements.md` §10.
- **Go everywhere it fits:** Go 1.22, module `kairokube`.
  - **Never shell out** to a tool that has a Go library: `client-go` for Kubernetes, the Buildah Go library for images, `x/crypto/ssh` + `pkg/sftp` for file transfer, `amqp091-go` for RabbitMQ.
  - Confirm with the user before swapping a library.
  - Only infrastructure stays non-Go: Kubernetes, CRI-O, CRIU, the RabbitMQ server, the registry, and YAML manifests.
- **Everything goes through the Kubernetes API Server.** No direct SSH or host calls from the Migration Manager.
- **Respect the paper's step order** (Fig. 4): Checkpoint Creation → Checkpoint Transfer → Service Stop → Service Restoration → Message Replay.
- **The source and target Pods must never run at the same time** (StatefulSet identity).
- **Use the paper's names** for steps, messages and metrics (e.g. `checkpoint_transfer`, *Replay Start Request*).
- **Platform:** a kind cluster with Kubernetes v1.30, nodes running CRI-O + CRIU (not containerd), cgroup v2.
  - Images come from the local registry `localhost:5001`. `kind load` doesn't work with CRI-O nodes.

## Development workflow

- **Build one feature at a time:** one component or migration step. Check with the user before starting the next one.
- **When unsure about anything, ask the user. Don't guess.**
- **Before finishing a feature:** run `make fmt vet test build`, then verify it on the kind cluster.
- After changing the Image Manager, run `make image-manager-image` and remove the cached `:dev` image from the nodes.
- **Keep the docs current:** record new decisions in `requirements.md` §10, and verified pitfalls in `docs/implementation-notes.md`.
- Cite requirement IDs (FR-x, K-x, OQ-x, D-x) in commit messages or code comments where it helps.
- Commit only when the user asks.

## Detailed documentation

| Document | Contents |
|----------|----------|
| `requirements.md` | Requirements, open questions, decisions and deviations |
| `docs/architecture.md` | Components, the S3 sequence and downtime windows, metrics, paper vs. prototype versions, traceability |
| `docs/development.md` | Local environment, host prerequisites, repository layout, `make` targets, Migration Manager commands |
| `docs/implementation-notes.md` | Verified pitfalls: checkpoint API path, Buildah in a Job, image naming, pull and stop behaviour |
| `docs/KKube.pdf` | The paper |
