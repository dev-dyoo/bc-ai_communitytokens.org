# 0043. Provider-only hardware profiling, computer classification and model recommendations

## Status

Proposed

## Context

Compute providers contribute diverse machines across macOS Apple Silicon (unified memory), Linux and Windows discrete NVIDIA/AMD GPU rigs, multi-GPU workstations and CPU-only servers. Choosing an inference backend and an open-weights multimodal or single-modality model that fits within VRAM or macOS wired unified memory without swapping determines both answer quality and whether a box stays under the 3-second first-word target.

Issues #359, #360, #361 and #363 specify a structured hardware profile, a dated Artificial Analysis open-weights catalog, a local CLI recommender and a fleet-aware recommendation engine. Providers also asked for a standalone profiling skill that runs completely on its own and remains gated exclusively to compute providers on the gateway.

## Decision

- Extend `proto.Hardware` (`internal/proto/frame.go`) with optional, backward-compatible structured fields: `MemoryArchitecture` (`"unified"` or `"discrete"`), `GPUVendor`, `GPUCount`, `GPUVRAMGB` and `GPUAllocatableGB`. Populate them in `internal/hw` (`ParseDarwinWithWiredLimit` reading `sysctl -n iogpu.wired_limit_mb`, `ParseLinux` and `ParseWindows`), and read structured GPU counts and VRAM in `internal/gateway/api.go` (`countHardwareGPUs`) with fallback to the existing `GPU` string parser for older agents.
- Add `internal/recommend`, a pure, zero-network Go package carrying an embedded, dated Artificial Analysis open-weights snapshot (`internal/recommend/catalog.json`) validated by `ValidateCatalog`:
  - `Classify(proto.Hardware)` normalizes OS family, architecture, memory topology, GPU vendor, usable GPU memory budget (below) and machine tier (`cpu-only`, `entry-gpu`, `mid-gpu`, `unified-mid`, `high-memory`).
  - `RecommendBackends(MachineClass)` recommends primary, alternative and media inference backends matched to the detected OS and GPU stack (Ollama, MLX, LM Studio, vLLM, llama-server and OpenAI-compatible media bridges). Ollama leads on every NVIDIA box: catalog picks are sized on 4-bit downloads, and vLLM stays an alternative until the catalog sizes its vLLM commands (#377).
  - `Recommend(proto.Hardware, Options)` filters strictly by usable memory budget and vendor compatibility, returns both the best multimodal model and the best single-modality pick per modality (`multimodal`, `chat`, `coding`, `images`, `speech`, `transcriptions`, `videos`), and prioritizes underserved modalities when live fleet supply counts are provided.
- Set the usable GPU memory budget from the device's limit, less a margin (#401):
  - A Mac's limit is `iogpu.wired_limit_mb` when its owner set one, in whole GiB rounded down. A stock Mac answers 0. The agent then leaves `gpu_allocatable_gb` out of the card, and `Classify` estimates Metal's default, `recommendedMaxWorkingSetSize`, from the macOS major version in the card's `OS` and the memory. A limit above the computer's memory counts as the memory.
  - Apple publishes no formula for that default, and it changed with macOS 26. The shares come from logs, where 1 MB is 1,000,000 bytes:

    | macOS | Memory | Share | Logs |
    |---|---|---|---|
    | 15 and earlier, or no readable version | up to 32 GB | two thirds | 22906.50 MB at 32 GB: [llama.cpp #16650](https://github.com/ggml-org/llama.cpp/pull/16650), [ollama #11795](https://github.com/ollama/ollama/issues/11795) (macOS 15.6). 11453.25 MB at 16 GB: [llama.cpp #18465](https://github.com/ggml-org/llama.cpp/pull/18465) |
    | 15 and earlier, or no readable version | above 32 GB | three quarters | 36 GiB measured on a 48 GB M4 Pro, macOS 15.7.4 |
    | 26 and later | under 16 GB | two thirds | 5726.63 MB at 8 GB: [voxtype #763](https://github.com/peteonrails/voxtype/issues/763) (build 25G83, macOS 26.6.2) |
    | 26 and later | 16 GB up to 32 GB | 74% | 12713.12 MB at 16 GB: [ollama #13460](https://github.com/ollama/ollama/issues/13460) (macOS 26.2). 19069.67 MB at 24 GB: [ollama #19757](https://github.com/ollama/ollama/issues/19757) (macOS 27.2) |
    | 26 and later | 32 GB up to 64 GB | 78% | 26800.60 MB at 32 GB: [ollama #15518](https://github.com/ollama/ollama/issues/15518), [llama.cpp #22049](https://github.com/ggml-org/llama.cpp/issues/22049) (macOS 26.4.1). 30150.67 MB at 36 GB: [ollama #19905](https://github.com/ollama/ollama/issues/19905) (macOS 27.2.1). 40200.90 MB at 48 GB: [llama.cpp #20141](https://github.com/ggml-org/llama.cpp/issues/20141) (macOS 26.4.1) |
    | 26 and later | 64 GB up to 128 GB | 81% | 55662.79 MB at 64 GB: [Handy #1578](https://github.com/cjpais/Handy/issues/1578) (macOS 26.5.2) |
    | 26 and later | 128 GB and more | 84% | 115448.73 MB at 128 GB: [llama.cpp #16475](https://github.com/ggml-org/llama.cpp/issues/16475), [llama.cpp #17607](https://github.com/ggml-org/llama.cpp/issues/17607) (both built on Darwin 25, which is macOS 26) |

    A size with no log takes the share of the next smaller logged size: 18 GB takes 74%, 96 GB takes 81%, 192 GB takes 84%. The memory size is inferred from the figure, and the log does not state it, at 64 GB, at 128 GB in both logs, and in llama.cpp #22049. [ollama #18770](https://github.com/ollama/ollama/issues/18770) states 128 GB with the same 115448.73 MB and names no macOS version. One log differs: [llama.cpp #24413](https://github.com/ggml-org/llama.cpp/issues/24413), a 32 GB Mac on macOS 26.3, shows 25769.80 MB, exactly 24 GiB, which may be an owner's limit. In these logs the macOS 26 share changes only at 16, 32, 64 and 128 GB. That is an observation: the steps rise by 4, 3 and 3 points, and we found no formula that gives them all.
  - The report marks a unified-memory budget `estimated` or `detected`, in the text and in the JSON field `usable_gpu_memory_basis`. `usable_gpu_memory_gb` keeps its name and type, and is rounded down.
  - 1 GiB stays free on each device, unified or discrete: two cards keep 2 GiB. This is the default of llama.cpp's [`--fit-target`](https://github.com/ggml-org/llama.cpp/blob/master/tools/server/README.md), 1024 MiB. A larger limit never gives a smaller budget.
  - Unified memory outside Apple (Strix Halo, DGX Spark) keeps its estimate of three quarters of memory, and takes the same 1 GiB margin. A CPU-only machine keeps half of its memory.
  - Agents before 0.1.21 sent 75% of memory, rounded, as a detected limit. The gateway reads that exact figure on an Apple card from such an agent, or from one whose version it cannot read, as unset. It does the same for a profile posted to `/api/recommend`, which names no agent version. An owner who set exactly that limit gets the estimate until the agent is updated.
- Gate access strictly to compute providers:
  - `GET /api/boxes/{name}/recommendations` and `POST /api/recommend` authenticate via `Gateway.authOwnerBox` (active enabled box owner key required; unauthenticated callers get `401` and consumer keys, even peer-vouched ones, get `403`). Since 23 December 2026 the first takes the owner key of the box in the address alone, with the refusals of the performance route (ADR 0056). The second reads the stored card of the caller's own box, or the profile they post. Live fleet supply reads only aggregate online capability counts, preserving the content-blind gateway rule (ADR 0029).
  - `ct-agent recommend [--modality NAME] [--json] [--config PATH]` requires an enrolled `config.json` (`ErrNotEnrolled` otherwise) and runs fully offline.
- Ship `cmd/ct-profile` (a standalone offline profiler CLI supporting auto-detection and manual spec overrides) wrapped by `skills/hardware-profiler/SKILL.md`.
- Bump `agent.Version` to `0.1.15`, and to `0.1.21` for the budget rule above.

## Consequences

- Compute providers can profile any macOS, Linux or Windows machine on its own (`go run ./cmd/ct-profile` or `ct-agent recommend`), classify its memory architecture and tier, pick the optimal local inference backend and select the best fitting multimodal or single-modality model.
- Active compute providers can query `/api/boxes/{name}/recommendations` or `/api/recommend` with their box owner key to incorporate live fleet modality gaps.
- External network calls stay zero inside `internal/recommend`, `cmd/ct-profile` and `ct-agent recommend`; each pick names the Artificial Analysis score, row and date it was read, or says its tier is curated (ADR 0053).
- An 8 GB Mac has 4 GB usable and gets no coding pick: Qwen 2.5 Coder 7B is a 4.36 GiB download on a 4.33 GiB budget.
- Catalog minimums cover the download and leave the context cache out. A 48 GB Mac on macOS 15 has 35 GB usable and is offered Qwen4 35B-A3B as a tight alternate. Its default Ollama download is 34.44 GiB, and its 10 full-attention layers need 0.63 GiB of cache at 32,768 tokens (from its Hugging Face `config.json`, at 16 bits), so 35.07 GiB in all: 0.07 GiB over the budget and 0.93 GiB under Metal's 36 GiB, before compute buffers. The build Ollama 0.40.21 pulled on the 48 GB demo Mac is 33.43 GiB, 34.05 GiB with that cache, which fits. On macOS 26 the same Mac has a 36.44 GiB budget, which holds either build.
- When no catalog model fits a requested modality, the text report names the modality in one line with the usable figure. The JSON lists it in `modalities_without_fit`, and `modalities` is an empty array where it used to be `null`.
- Two catalog figures moved with the margin. Fish Audio S2 Pro's minimum is 12 GB, which keeps it off 12 GB cards as before: its weights are 10.24 GiB and [its install guide](https://github.com/fishaudio/fish-speech/blob/main/docs/en/install.md) asks for at least 24 GB. Qwen 3.5 9B's recommended memory is 9 GB: 6.10 GiB of download and 1 GiB of cache at 32,768 tokens. That keeps it the top chat pick on a 16 GB Mac with macOS 15, which has 9 GB usable.

## Options turned down

- **Reading Metal's limit from the agent.** Ollama, llama.cpp and MLX ask Metal for it. `ct-agent` is built without cgo, so it cannot call Metal directly.
- **Reading `debug.iogpu.wired_limit`, the byte-valued key of macOS 12 and 13.** One third-party note documents it, and no such Mac was at hand to test. An owner who set it gets the estimate.

- **Calling external benchmark APIs at runtime from `ct-agent` or the gateway.** Runtime third-party calls break offline operation, add latency and leak producer hardware details to external hosts.
- **Exposing the recommendation endpoints publicly without a box owner key.** Hardware profiling and fleet-gap optimization are compute-provider capabilities; gating them with `authOwnerBox` reserves the endpoints for active contributors.
- **Recommending models that rely on host-RAM offload by default.** Swapping weights across PCIe or past macOS wired limits degrades first-word latency; strict memory-budget filtering keeps picks responsive.

