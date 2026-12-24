# 0014. Record measured media units and disclosed equivalent tokens for image and audio calls

## Status

Proposed

Amended 2026-12-23 (#407): a transcript of unknown length records its kind, with no unit and no quantity. Transcribe Bot reads the kind.

## Context

ADR 0011 added OpenAI-compatible image generation (`/v1/images/generations`), text-to-speech (`/v1/audio/speech`), and speech-to-text (`/v1/audio/transcriptions`) endpoints, leaving `prompt_tokens` and `completion_tokens` as `NULL` whenever a media engine reported no token usage. Keeping engine-reported text tokens free of estimates remains essential for factual accounting, yet providers sharing image and audio rigs (such as Z-Image-Turbo, Kokoro-82M, and Whisper) had zero visible compute volume in ledger rows, box totals, and exported telemetry reports.

Sev ruled on pull request #97 on 2026-12-13: "the Ledger's token columns hold only engine-reported counts, and on a row where the engine reported none they show "none" as before #97. Media units and equivalent tokens go in their own labelled column, with the formula disclosed. The dashboard gains two aggregate figures counted by the gateway: images created and seconds transcribed. Every media figure the site shows must be one the gateway measured from the response or upload, or the engine reported."

The first version of #97 broke that ruling in six places: an image answer past the 1 MiB buffer recorded the requested `n`; a transcription preferred the engine's duration over the gateway's measurement of the upload; a transcription credited the upload's seconds on any answer with status 200, a JSON error included; a WAV header with a format tag other than PCM or IEEE float set its own byte rate; a speech call credited characters on a JSON error with status 200; and the Ledger wrote media units and equivalents into its token columns.

## Decision

- **Separate factual media columns in SQLite (`usage` table):**
  - `prompt_tokens` and `completion_tokens` stay strictly for engine-reported token counts.
  - The meter's `tokens()` reads `input_tokens` and `output_tokens` on every path, chat and streams included, when `prompt_tokens` and `completion_tokens` are absent. A media engine that reports usage in that shape therefore adds to the token counts, to the Ledger's token totals and to `tokens_all`, and its row records no equivalent.
  - Add four columns via `addedColumns`: `media_kind` (`image`, `video`, `speech`, `transcription`, or `""`), `media_unit` (`image`, `video`, `second`, `character`, or `""`), `media_qty` (`REAL`), and `equivalent_tokens` (`INTEGER`).
- **Gateway-measured media units (zero content stored).** Every unit is one the gateway measured on the call, or one the engine reported. The meter runs on every relayed response, binary image and audio included, and keeps no prompt or answer text.
  - **Images (`/v1/images/generations`, 2xx):** the images the answer delivered (`media_unit = "image"`). A JSON answer within the 1 MiB buffer gives its `data` items that hold an image: a non-empty `b64_json` or `url` string. An empty object, an error item, a null image or an item that is no object gives none. A binary `image/*` answer gives 1. A JSON answer past the buffer, and a stream, give the `"b64_json"` keys whose value is a string of one byte or more, counted as the body passes, a key cut across two frames included. Base64 holds no quote character, so the quoted name followed by a colon is a key. A key whose value is `null`, an empty string or any other value adds none, so an SDK-style answer that sets `"b64_json": null` beside a URL records no image units past the buffer. A stream line that names a partial image (`image_generation.partial_image`) adds none. A count outside 1 to `MaxImageN` (4), or an answer with no image the gateway can count, records no image units. The `n` the consumer asked for is never the count.
  - **Speech (`/v1/audio/speech`, 2xx):** credited only on an audio answer. A RIFF/WAVE header parsed from the first 4 KiB of the response gives seconds (`media_unit = "second"`, rounded to 0.1 s). Another `audio/*` answer, such as MP3 or Opus, gives the UTF-8 rune count of the request's `input` text (`media_unit = "character"`, integer only, text stays out of storage and logs). A JSON, text or `application/octet-stream` answer without a WAV header records no speech, which covers a chat-only box's JSON error with status 200.
  - **Transcription (`/v1/audio/transcriptions`, 2xx):** the RIFF/WAVE duration the gateway parses from the uploaded `file` part (`media_unit = "second"`, rounded to 0.1 s), whatever the engine reports. The engine's JSON `duration`, or its `usage.seconds`, counts only for an upload the gateway cannot measure, and only when plausible (up to 7,200 s). Plain-text and `.srt` caption answers count the upload's duration the same way. Seconds count only on a transcript: a JSON answer whose top-level `text` is a string, or a `text/plain`, SubRip or WebVTT answer. A chat-only box's JSON error, a chat answer, an HTML page, a stream, and a JSON answer past the 1 MiB buffer record no seconds. A transcript whose length neither the upload nor the engine gives, such as the Messenger's WebM recordings, records `media_kind = "transcription"` with an empty `media_unit`, no `media_qty` and no equivalent. The Media column stays blank on that row, and the totals gain no seconds.
  - **WAV durations:** only PCM (format tag 1) and IEEE float (format tag 3) headers give a duration: the byte rate comes from channels, sample rate and bits per sample, and a header whose stated byte rate differs is refused. Every other format tag gives none. The `data` chunk length is bounded by the bytes delivered. A forged header can still declare a lower rate than its audio holds, down to 4,000 bytes per second (8-bit mono at 4 kHz), so a measured duration is at most the delivered bytes at that rate, and at most 7,200 s.
- **Disclosed deterministic equivalent tokens (`v1`):**
  - Compute `equivalent_tokens` only when a successful media call has a measured `media_qty` and the engine reported no `prompt_tokens` or `completion_tokens` (or `input_tokens` or `output_tokens`):
    - `1,500` equivalent tokens per generated image
    - `15,000` equivalent tokens per generated video clip
    - `30` equivalent tokens per second of audio
    - `1` equivalent token per `4` speech characters (rounded up, used only when audio duration is unavailable)
  - The 1,500 per image, 15,000 per video and 30 per audio second are rates chosen for this ledger, to set image, video and audio calls on a scale beside text calls. They claim no alignment with Whisper's frame rate or with any audio codec's.
- **Explicit disclosure in API, JSON report, and dashboard:**
  - `/api/ledger` returns a top-level `equivalent_formula` object (`version`, `image_tokens`, `video_tokens`, `audio_second_tokens`, `speech_chars_per_token`) alongside separate raw token fields, measured media fields, and `equivalent_tokens` on rows and totals.
  - `totalsView` (on `/api/boxes`, `/api/boxes/{name}`, and `/api/ledger`) adds `omitempty` fields `images_generated`, `videos_generated`, `audio_seconds`, `speech_characters` (the characters of speech whose audio length the gateway cannot read), and `equivalent_tokens`, preserving full backward compatibility.
  - `/api/stats` adds `equivalent_tokens_all`, `images_created_all`, `videos_created_all` and `seconds_transcribed_all` (rounded to 0.1 s), summed from the media rows `tokens_all` counts: served calls, a released name's included, test and disabled boxes left out. Seconds of speech stay out of seconds transcribed.
  - The Ledger's token columns (Prompt tokens, Completion tokens, and the totals' Tokens) show only engine counts, and "none" on a row where the engine reported none. A Media column in both tables shows the measured units ("2 images", "4.5 s transcribed", "3.2 s of speech", "1,000 characters") and the equivalent labelled "eq. tokens", blank on chat rows. The totals' Media column sums images, seconds of audio (speech and transcription together) and characters of compressed speech, so every equivalent it shows sits beside the unit it came from. The hint under the Ledger discloses the `v1` rates.
  - Community Stats shows `Equivalent tokens, all time` in its own column (plain number, separate from engine-reported `Community Tokens served, all time`) and both measured media figures in one tile, `Media, all time`, as `N images · M s transcribed`. A field the API lacks shows a dash, and 0 shows only when the API says 0. Keeping images and transcription in one tile holds the stats row within three lines on the projector so the network drawing stays above its 160 px floor at 1920x1040 with the taskbar showing.
  - Box cards show the same media units beside "eq. tokens" in their served line. The downloadable JSON network report carries both the formula and per-row media fields.

## Consequences

- Image, Kokoro speech, and Whisper transcription boxes show verifiable measured work (`images`, `audio_seconds`) and transparent equivalent compute volume without mixing estimates into engine-reported text token counts.
- Text token totals now include the counts media engines report as `input_tokens` and `output_tokens`.
- Existing `ct-agent` binaries (`<= 0.1.8`) require zero changes; all measurement happens in `ct-gateway`.
- Future formula adjustments can bump `equivalent_formula.version` while historical `media_qty` rows stay exact.
- Trade-offs accepted: `usage` gains four nullable/defaulted columns; JSON image answers larger than `MaxBody` (1 MiB) are counted by their keys and skip trailing engine `usage`; an image answer that gives its images as URLs past the buffer, or on a stream, records no image units; non-WAV transcription uploads whose engine omits a duration record their kind and no seconds; streamed transcriptions and JSON transcripts past the buffer record no seconds; and a WAV header gives no duration when its format tag is other than PCM or IEEE float, WAVE_FORMAT_EXTENSIBLE (0xFFFE) included, or when its `byteRate` differs from the rate its channels, sample rate and bit depth give.

## Options turned down

- **Writing estimates into `prompt_tokens` or `completion_tokens`.** Mixing estimated numbers into engine-reported columns would corrupt factual text-token totals and obscure provenance.
- **Buffering full image or audio bodies in gateway memory.** Reading only the first 4 KiB of streamed WAV responses and counting delivered bytes keeps memory bounded and holds a WAV header's duration to the bytes delivered.
- **Recording the requested `n` when the images delivered cannot be counted.** The consumer's request states what was asked for, and the ruling counts what the gateway measured.
- **Preferring the engine's reported transcription duration.** An engine, or a modified agent, can report any duration up to 7,200 s for a 3 s upload; the gateway's own measurement of the upload cannot be moved that way.
