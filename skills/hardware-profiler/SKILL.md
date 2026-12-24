---
name: hardware-profiler
description: Standalone compute-provider skill that profiles OS and hardware (CPU, GPU, discrete VRAM vs unified memory), classifies the machine, recommends the optimal local inference backend, and selects the best open-weights multimodal and single-modality models using Artificial Analysis rankings.
---

# Hardware Profiler Skill (Compute Providers Only)

Use this skill when onboarding or tuning a compute provider's computer so it serves the strongest open-weights multimodal or single-modality model that fits its OS, GPU and memory budget cleanly.

## Access boundary

This workflow is scoped exclusively to Community Tokens compute providers:

- Local CLI inside an enrolled box: `ct-agent recommend` verifies `~/.communitytokens/config.json` before running.
- Gateway fleet-aware API: `GET /api/boxes/{name}/recommendations` takes that box's own owner key, and `POST /api/recommend` any active box owner key (`Authorization: Bearer <owner-key>`); consumer keys receive HTTP `403`.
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

1. **OS & architecture detection:** identifies macOS, Linux or Windows, CPU architecture (`arm64` / `amd64`), chip/CPU, total RAM, GPU vendor (`apple`, `nvidia`, `amd`, `intel`, `cpu`), GPU count, discrete VRAM and, on a Mac, the GPU memory limit its owner set in `iogpu.wired_limit_mb`. A stock Mac answers 0, and the card then carries no limit.
2. **Computer classification:** assigns a memory topology (`unified`, `discrete`, `cpu-only`), usable GPU memory budget and tier (`cpu-only`, `entry-gpu`, `mid-gpu`, `unified-mid`, `high-memory`). The budget is the device's limit less 1 GiB per device. For a Mac with no limit set, the limit is an estimate of Metal's default, taken from logs, by macOS version. On macOS 15 and earlier, or with no version, it is two thirds of memory up to 32 GB and three quarters above. On macOS 26 and later it is two thirds under 16 GB, 74% from 16 GB, 78% from 32 GB, 81% from 64 GB and 84% from 128 GB; ADR 0043 names the logs. Pass the version to `ct-profile` as `--os "macOS 26.2"`. The report marks a unified-memory budget `estimated` or `detected` (`usable_gpu_memory_basis` in the JSON). A CPU-only machine gets half of its memory. The budget covers the model's download; a long context needs more, so treat a `tight` pick with care.
3. **Inference backend recommendation:** selects primary and alternative OpenAI-compatible local runners per OS and GPU stack (Ollama Metal / MLX / LM Studio on Apple Silicon; Ollama / vLLM / llama-server on Linux CUDA, with Ollama first because the catalog sizes picks on its 4-bit pulls; llama-server / Ollama / vLLM ROCm on AMD; Ollama / LM Studio / llama-server on Windows; media bridges for images, speech, transcriptions and video).
4. **Multimodal & specific-modality models:** selects the highest-ranked fitting open-weights models from the dated catalog (`internal/recommend/catalog.json`), whose scores come from Artificial Analysis, across `multimodal`, `chat`, `coding`, `images`, `speech`, `transcriptions` and `videos` without exceeding the machine's memory budget. The text report prints each pick's licence and the command for the primary backend that serves it, and names the modalities no catalog model fits (`modalities_without_fit` in the JSON). Ollama download sizes, the Fish Audio S2 Pro weights, licences, parameter counts and every artifact a command names are checked against registry.ollama.ai and huggingface.co (`internal/recommend/catalog_facts_test.go`); other bridge models keep hand-set minimums.

## Step 4: Refresh scores and research new models

The catalog maintainer sets each entry's licence, footprint, runner commands and starting `quality_tier` in `internal/recommend/catalog.json` by hand. `internal/recommend/catalog_facts_test.go` checks the licences, parameter counts, download sizes and each artifact a command names against Hugging Face and the Ollama library; it has no tier check. Scores come from Artificial Analysis through the refresh, which runs as below and leaves every `quality_tier` as the maintainer set it.

1. **Weekly refresh:** `.github/workflows/refresh-catalog.yml` runs `cmd/ct-catalog-refresh` every Monday at 11:23 UTC with the `ARTIFICIAL_ANALYSIS_API_KEY` repository secret (free tier), and proposes the changed catalog with the refresh report for review. To run it by hand:

   ```bash
   ARTIFICIAL_ANALYSIS_API_KEY=<key> go run ./cmd/ct-catalog-refresh \
     --catalog internal/recommend/catalog.json --report-out /tmp/refresh.md
   ```

   It reads the five free boards and nothing else: language (every page, up to 20), text-to-image, text-to-speech, text-to-video and speech-to-text, which feeds `transcriptions`. It prints one line, `ct-catalog-refresh: N scores updated, M cleared, catalog written` (or `unchanged`).
2. **Pinned rows:** an entry takes a score only from the row its `aa_id` pins, a UUID chosen as the row that matches how ct-agent serves the model, with thinking off. The refresh fills `score`, `score_metric` (for example `Artificial Analysis Intelligence Index v5.1`), `score_fetched_at` and `aa_name`. When a pinned row leaves its board, or the board gives it no score, the refresh clears the score, its metric and its date. An entry without `aa_id` keeps its curated tier; the report lists rows whose name or slug equals one of its `aa_match_names` as suggested pins, which a maintainer checks and pins by hand.
3. **Ordinal tiers:** tiers stay on the curated scale. When the profiler ranks picks, the entries on one board that hold a score on the same metric share out the `quality_tier` values they hold, in score order: the highest tier to the best score, which on speech-to-text is the lowest AA-WER. An entry without a score ranks on its own `quality_tier`, so an entry whose score clears ranks on the maintainer's tier again, and its pick says the tier is curated. The report shows each pinned entry's ranked tier, the tier it ranked on before the run, and its curated tier when that differs.
4. **Fail closed:** a board that answers with an HTTP error (a 429 names its rate-limit headers), times out, sends JSON the refresh cannot read or sends no `data` array fails the whole run: the command exits 1, leaves the catalog untouched, and the report names each failure. A run that changes no score, `aa_name` or metric leaves the file byte for byte as it was, `fetched_at` included.
5. **Review the report:** it opens with the attribution line and the non-endorsement notice, and shows every string Artificial Analysis supplies inside a code span. It lists each pinned entry's row, score and ranked tier, and up to eight unmapped leaders per board: the best-scored rows no entry pins, whose open-weights status is unknown on the free tier.
6. **Add a model:** for a leader worth serving, read its licence, total and active parameters, quantized download size and runner commands from Hugging Face and the Ollama library, record them in `catalog_facts_test.go`, set a curated `quality_tier`, and pin its `aa_id`. Test the catalog with `go run ./cmd/ct-profile --catalog /path/to/catalog.json` and `go test -race ./internal/recommend/...`.
7. **Roll out to compute providers:** match each newly added or upgraded box to the optimal backend and model for its tier and live fleet gaps (its owner reads `GET /api/boxes/{name}/recommendations` or HardwareProfiler.exe on the box's hero profile; with your own owner key, post the box's profile to `POST /api/recommend`), verify TTFT and decode speed on live hardware, and announce the new capability on the network.
