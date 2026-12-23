---
name: hardware-profiler
description: Standalone compute-provider skill that profiles OS and hardware (CPU, GPU, discrete VRAM vs unified memory), classifies the machine, recommends the optimal local inference backend, and selects the best open-weights multimodal and single-modality models using Artificial Analysis rankings.
---

# Hardware Profiler Skill (Compute Providers Only)

Use this skill when onboarding or tuning a compute provider's computer so it serves the strongest open-weights multimodal or single-modality model that fits its OS, GPU and memory budget cleanly.

## Access boundary

This workflow is scoped exclusively to Community Tokens compute providers:

- Local CLI inside an enrolled box: `ct-agent recommend` verifies `~/.communitytokens/config.json` before running.
- Gateway fleet-aware API: `GET /api/boxes/{name}/recommendations` and `POST /api/recommend` require an active box owner key (`Authorization: Bearer <owner-key>`); consumer keys receive HTTP `403`.
- Standalone offline profiler: `cmd/ct-profile` runs locally with zero network calls when evaluating a provider's own machine or planning new hardware.

## Step 1: Profile this computer (standalone, offline)

Run the standalone profiler directly from the repository root:

```bash
go run ./cmd/ct-profile
```

For structured machine-readable output:

```bash
go run ./cmd/ct-profile --json
```

On an already-enrolled compute provider box:

```bash
~/.communitytokens/bin/ct-agent recommend
~/.communitytokens/bin/ct-agent recommend --modality multimodal --json
```

## Step 2: Classify any target computer without SSHing into it

Pass hardware specs explicitly to classify another macOS, Linux or Windows rig:

```bash
# Example: Mac Studio M2 Max 32 GB unified memory
go run ./cmd/ct-profile --os "macOS 15.7" --arch arm64 --chip "Apple M2 Max" --memory-gb 32 --gpu "Apple M2 Max" --gpu-vendor apple --unified

# Example: Linux dual RTX 4090 (48 GB discrete VRAM)
go run ./cmd/ct-profile --os "Ubuntu 24.04" --arch amd64 --chip "AMD Threadripper" --memory-gb 128 --gpu "2× NVIDIA GeForce RTX 4090 (24 GB)" --gpu-vendor nvidia --gpu-count 2 --vram-gb 48

# Example: Windows RTX 3060 (12 GB VRAM) filtered to image generation
go run ./cmd/ct-profile --os "Windows 11" --arch amd64 --memory-gb 32 --gpu "NVIDIA GeForce RTX 3060 (12 GB)" --gpu-vendor nvidia --vram-gb 12 --modality images
```

## Step 3: Fleet-aware recommendations (active compute providers)

When you hold an active box owner key, query the gateway to combine hardware classification with live underserved modalities across the pool:

```bash
curl -fsS -H "Authorization: Bearer $CT_OWNER_KEY" \
  "https://communitytokens.org/api/boxes/<box>/recommendations"
```

## What the skill checks

1. **OS & architecture detection:** identifies macOS, Linux or Windows, CPU architecture (`arm64` / `amd64`), chip/CPU, total RAM, GPU vendor (`apple`, `nvidia`, `amd`, `intel`, `cpu`), GPU count, discrete VRAM and macOS `iogpu.wired_limit_mb` unified memory budget.
2. **Computer classification:** assigns a memory topology (`unified`, `discrete`, `cpu-only`), usable GPU memory budget (reserving OS and KV-cache headroom) and tier (`cpu-only`, `entry-gpu`, `mid-gpu`, `unified-mid`, `high-memory`).
3. **Inference backend recommendation:** selects primary and alternative OpenAI-compatible local runners per OS and GPU stack (Ollama Metal / MLX / LM Studio on Apple Silicon; Ollama / vLLM / llama-server on Linux CUDA, with Ollama first because the catalog sizes picks on its 4-bit pulls; llama-server / Ollama / vLLM ROCm on AMD; Ollama / LM Studio / llama-server on Windows; media bridges for images, speech, transcriptions and video).
4. **Multimodal & specific-modality models:** selects the highest-ranked fitting open-weights models from the dated Artificial Analysis snapshot (`internal/recommend/catalog.json`) across `multimodal`, `chat`, `coding`, `images`, `speech`, `transcriptions` and `videos` without exceeding the machine's memory budget. The text report prints each pick's licence and the command for the primary backend that serves it. Ollama download sizes, the Fish Audio S2 Pro weights, licences, parameter counts and every artifact a command names are checked against registry.ollama.ai and huggingface.co (`internal/recommend/catalog_facts_test.go`); other bridge models keep hand-set minimums.

## Step 4: Continuous frontier research & catalog refresh loop

New open-weights models and faster inference backends ship every week (for example Meta **Muse Glimmer 1.5 30B**, Apache-2.0, multimodal text+image+video, 1M context, fitting a single 24–32 GB GPU or 32–48 GB unified-memory Mac in 4-bit quantization). Follow this repeatable loop whenever refreshing the network or when `catalog_warning` flags a snapshot older than 30 days:

1. **Research public scoreboards:** query Artificial Analysis (`https://artificialanalysis.ai/api/v2` and open-weights leaderboards across Language/Coding, Multimodal, Image Arena, Speech Arena, Speech-to-Text AA-WER and Video Arena) to identify newly released open-weights leaders in each hardware memory tier (4–8 GB, 10–14 GB, 16–24 GB, 26–40 GB, 44–96+ GB).
2. **Verify local runnability & footprint:** check official Hugging Face repos, Ollama library, MLX community checkpoints, `llama.cpp` GGUFs and vLLM support. Record exact licence, total/active parameters, quantization, minimum and recommended memory (including KV-cache headroom), and working runner commands — never guess memory figures.
3. **Update & validate the catalog:** run the automated refresh CLI (`ARTIFICIAL_ANALYSIS_API_KEY=<key> go run ./cmd/ct-catalog-refresh`) or let `.github/workflows/refresh-catalog.yml` open a weekly PR updating verified scores and listing newly detected unmapped open-weights leaders. Test any local edits with `go run ./cmd/ct-profile --catalog /path/to/catalog.json` and `go test -race ./internal/recommend/...`.
4. **Roll out to compute providers:** match each newly added or upgraded box to the optimal backend + model for its tier and live fleet gaps (`GET /api/boxes/{name}/recommendations`), verify TTFT and decode speed on live hardware, and announce the new frontier capability on the network.

