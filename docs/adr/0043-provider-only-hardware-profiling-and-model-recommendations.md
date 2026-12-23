# 0043. Provider-only hardware profiling, computer classification and model recommendations

## Status

Proposed

## Context

Compute providers contribute diverse machines across macOS Apple Silicon (unified memory), Linux and Windows discrete NVIDIA/AMD GPU rigs, multi-GPU workstations and CPU-only servers. Choosing an inference backend and an open-weights multimodal or single-modality model that fits within VRAM or macOS wired unified memory without swapping determines both answer quality and whether a box stays under the 3-second first-word target.

Issues #359, #360, #361 and #363 specify a structured hardware profile, a dated Artificial Analysis open-weights catalog, a local CLI recommender and a fleet-aware recommendation engine. Providers also asked for a standalone profiling skill that runs completely on its own and remains gated exclusively to compute providers on the gateway.

## Decision

- Extend `proto.Hardware` (`internal/proto/frame.go`) with optional, backward-compatible structured fields: `MemoryArchitecture` (`"unified"` or `"discrete"`), `GPUVendor`, `GPUCount`, `GPUVRAMGB` and `GPUAllocatableGB`. Populate them in `internal/hw` (`ParseDarwinWithWiredLimit` reading `sysctl -n iogpu.wired_limit_mb`, `ParseLinux` and `ParseWindows`), and read structured GPU counts and VRAM in `internal/gateway/api.go` (`countHardwareGPUs`) with fallback to the existing `GPU` string parser for older agents.
- Add `internal/recommend`, a pure, zero-network Go package carrying an embedded, dated Artificial Analysis open-weights snapshot (`internal/recommend/catalog.json`) validated by `ValidateCatalog`:
  - `Classify(proto.Hardware)` normalizes OS family, architecture, memory topology, GPU vendor, usable GPU memory budget (reserving OS and KV-cache headroom) and machine tier (`cpu-only`, `entry-gpu`, `mid-gpu`, `unified-mid`, `high-memory`).
  - `RecommendBackends(MachineClass)` recommends primary, alternative and media inference backends matched to the detected OS and GPU stack (Ollama, MLX, LM Studio, vLLM, llama-server and OpenAI-compatible media bridges). Ollama leads on every NVIDIA box: catalog picks are sized on 4-bit downloads, and vLLM stays an alternative until the catalog sizes its vLLM commands (#377).
  - `Recommend(proto.Hardware, Options)` filters strictly by usable memory budget and vendor compatibility, returns both the best multimodal model and the best single-modality pick per modality (`multimodal`, `chat`, `coding`, `images`, `speech`, `transcriptions`, `videos`), and prioritizes underserved modalities when live fleet supply counts are provided.
- Gate access strictly to compute providers:
  - `GET /api/boxes/{name}/recommendations` and `POST /api/recommend` authenticate via `Gateway.authOwnerBox` (active enabled box owner key required; unauthenticated callers get `401` and consumer keys, even peer-vouched ones, get `403`). Live fleet supply reads only aggregate online capability counts, preserving the content-blind gateway rule (ADR 0029).
  - `ct-agent recommend [--modality NAME] [--json] [--config PATH]` requires an enrolled `config.json` (`ErrNotEnrolled` otherwise) and runs fully offline.
- Ship `cmd/ct-profile` (a standalone offline profiler CLI supporting auto-detection and manual spec overrides) wrapped by `skills/hardware-profiler/SKILL.md`.
- Bump `agent.Version` to `0.1.15`.

## Consequences

- Compute providers can profile any macOS, Linux or Windows machine on its own (`go run ./cmd/ct-profile` or `ct-agent recommend`), classify its memory architecture and tier, pick the optimal local inference backend and select the best fitting multimodal or single-modality model.
- Active compute providers can query `/api/boxes/{name}/recommendations` or `/api/recommend` with their box owner key to incorporate live fleet modality gaps.
- External network calls stay zero inside `internal/recommend`, `cmd/ct-profile` and `ct-agent recommend`; each pick names the Artificial Analysis score, row and date it was read, or says its tier is curated (ADR 0053).

## Options turned down

- **Calling external benchmark APIs at runtime from `ct-agent` or the gateway.** Runtime third-party calls break offline operation, add latency and leak producer hardware details to external hosts.
- **Exposing the recommendation endpoints publicly without a box owner key.** Hardware profiling and fleet-gap optimization are compute-provider capabilities; gating them with `authOwnerBox` reserves the endpoints for active contributors.
- **Recommending models that rely on host-RAM offload by default.** Swapping weights across PCIe or past macOS wired limits degrades first-word latency; strict memory-budget filtering keeps picks responsive.

