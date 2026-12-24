# Community Tokens demo: design

**Date:** 2026-12-10
**Status:** draft for Sev's approval. Items marked *proposed* are calls made while writing; each can change.
**Earlier work:** the architecture and private access one-pagers and their research registers, merged in past5/economyofwisdom.org (#286, #288) under `docs/superpowers/briefings/2026-12-10-community-tokens-one-pager/` and `docs/superpowers/specs/2026-12-10-community-tokens-*`.

## What and why

Sev, 2026-12-10: "We need a demo by next week, a working demo where, let's say, I run an LLM on my laptop. I go to [communitytokens.org]. I enroll my computer in it and then I have an API that anyone else can use. This is how my GPU is being used through this Community Tokens page. It has to be really simple. It almost has to be one click. The demo is that I enroll it and then how the user would be. I need a way to explain it as well. Nothing should be faked and everything should be tested well. I need to test this onboarding flow."

"There's a producer of tokens and there are consumers of tokens. Producers onboard their hardware. Consumers use my laptop and use my inference, and then a network and then a ledger of usage, a very simple ledger of usage. Also I need a nice card of my compute system: what it is and what I am providing, so then consumers can see it and they can choose it." The box's address should look like `sevslaptop.communitytokens.org`. The site "should indicate what's online and offline", and the producer flow lives on the communitytokens.org landing page itself.

A community token is "a piece of compute that is dedicated towards the community so that the community can use it": a bridge between the people who use compute and the people who provide it.

## Decided in conversation

1. **A working demo on Wednesday 16 December 2026, in person at the Vancouver AI Meetup.** Every request in the demo runs on a producer's own machine. Nothing is simulated.
2. **The portal is the communitytokens.org landing page.** It explains the idea, enrolls producers, lists their compute as cards and issues consumer keys.
3. **Each enrolled machine gets a public name**, `<box>.communitytokens.org`, that serves an OpenAI-compatible API. The first is Sev's laptop, `sevslaptop.communitytokens.org`.
4. **Producers connect with a small agent of our own.** It dials out over HTTPS 443 to a gateway we run, needs no administrator rights and opens no ports. (Chosen over Headscale with Tailscale and over frp for a one-week, one-command demo; the private access page's Headscale design stays the direction for production.)
5. **Anyone can get a consumer key** from the landing page, including the audience during the demo. Each key has a rate limit, every call a box answers lands in the ledger, and the producer's own calls go first. A call to an offline box gets a row too; a call the gateway refuses before it reaches a box (over a key's rate limit, to a disabled box, or with a body the gateway cannot pass on) gets none (final review, ruling (a)).
10. **Producers enroll with an invite code** that Sev hands out.
11. **The site stays up after the demo** as a public service with keys open. That needs the hardening listed under After the demo.
12. **Sev's laptop serves Qwen4-35B-A3B** (Sev, 2026-12-10: "the leading one on the intelligent analysis"). Artificial Analysis scores it 25 on Intelligence Index v5.0.2, first of 17 in the open-weights 4B to 40B class. Facts from economyofwisdom.org's `docs/superpowers/specs/2026-12-10-qwen4-local-workers-register.md` (#287), by row id:
    - Ollama's `qwen4:35b-a3b` (q4_K_M, 37 GB on disk) needs Ollama 0.40.21 or later (Q-35). The laptop has 0.40.19.
    - On 48 GB of unified memory the 4-bit build takes about 33 to 38 GiB for one to four requests at 32K to 64K context (Q-27).
    - Ollama has an open bug: a reply that stops without `</think>` comes back as thinking (#20230, Q-35). The demo runs with thinking off, and the conformance check tests it.
    - Ollama 0.40.21's OpenAI-compatible API ignores `"think": false`, so the agent serves a model that thinks through Ollama's native chat with thinking off. A request carrying a field that translation cannot carry (tools, `response_format`, the caller's own `think` or `reasoning_effort`, `logprobs`, an image) goes to the OpenAI-compatible API unchanged, with thinking on.
    - LM Studio 1.2.6 with the MLX build is the fallback engine on macOS (Q-36).
6. **Cards show what each machine is and offers, and whether it is online, paused or offline.** Paused means connected and taking no new work (ADR 0026).
7. **The code lives in the private repo past5/communitytokens.org.**
8. **AWS account 319027079032, region ca-central-1** (profile `communitytokens`, IAM user `sgcli`). The account holds the communitytokens.org hosted zone (Route 53, registered 2026-12-11 UTC).
9. **A signed receipt service can serve as the ledger** later: a signed, timestamped receipt per usage record. Out of the demo.

## Goals

- Sev enrolls his laptop live, from the landing page, with one command, and it shows online within ten seconds.
- A consumer on another machine gets a key and gets a streamed answer from Sev's laptop through `sevslaptop.communitytokens.org`, with curl, with the OpenAI Python SDK, and from a "Try it" box on the card.
- The ledger shows that call within seconds: box, model, tokens in and out, time to first token, duration.
- Stopping the agent turns the card offline within a minute, and calls get a clear "box offline" error.
- The whole flow passes an automated end-to-end test against the deployed site, and a browser test of the onboarding pages.

## Out of the demo

- Money, payments, credits or any token that can be bought, sold or transferred.
- Headscale, Tailscale, WireGuard or any VPN.
- Accounts with passwords or social login.
- Benchmarking beyond a reachability and streaming check at enrollment.
- A router that picks a box for the consumer. Consumers choose a card and call that box.
- Windows. Linux works because the agent builds for it, but the demo is a Mac.

## Failure even if it works (proposed)

- The demo depends on anything running on Sev's laptop besides Ollama and the agent, or on a port forwarded at home.
- A card shows a number the agent did not detect or the ledger did not count.
- A stranger's key exhausts Sev's laptop during the demo.
- A prompt is stored anywhere on the gateway.

## How it works

### Producer: share your computer

1. On communitytokens.org, the producer clicks **Share your computer**, types a box name (`sevslaptop`) and a display name, and enters the demo's producer invite code (*proposed*, see open decisions).
2. The page shows one command with a single-use enrollment code, valid for 30 minutes:
   `curl -fsSL https://communitytokens.org/install.sh | sh -s -- <code>`
3. The script downloads the agent for the machine's OS and chip into `~/.communitytokens/`, without sudo, and runs `ct-agent enroll <code>`.
4. The agent finds a local OpenAI-compatible engine (Ollama on port 11434, then LM Studio on 1234), lists its models, reads the hardware, exchanges the code for the box's own token (saved with mode 0600), sends the card, and connects.
5. The terminal prints the box's API address and card address. The card turns **online**. The agent stays in the foreground: closing it or pressing Ctrl-C takes the box offline, which is part of the demo.

### Consumer: use a box

1. On communitytokens.org, the consumer sees the cards, online first, and clicks **Get an API key**. The key is shown once.
2. They call the box they chose:
   `curl https://sevslaptop.communitytokens.org/v1/chat/completions -H "Authorization: Bearer <key>" -d '{"model":"qwen4:35b-a3b","messages":[...],"stream":true}'`
   or set `base_url="https://sevslaptop.communitytokens.org/v1"` in an OpenAI SDK.
3. The card's **Try it** box does the same from the browser with the consumer's key.
4. The page says, before a key is issued, that prompts are processed on the producer's own computer, which can read them.

### The network

```
consumer --HTTPS--> <box>.communitytokens.org (gateway on AWS, Canada)
                          |  checks the key and its rate limit, writes the ledger
                          v
            agent's outbound WebSocket (HTTPS 443, opened by the laptop)
                          |
                          v
          ct-agent on the laptop --> Ollama on 127.0.0.1:11434
```

The laptop opens no port and its home address appears in no DNS record. DNS for every box name points at the gateway.

### The ledger

One row per call: time, box, model, the consumer key's short label, prompt and completion tokens, media, time to first token, duration and status. Token counts come from the engine's own usage report (`prompt_tokens` and `completion_tokens`, or `input_tokens` and `output_tokens`); the gateway asks for it on streamed calls (`stream_options.include_usage`). When an engine reports no usage, the row records none: the token columns never estimate. An image or audio row carries, in a Media column of its own, the units the gateway measured on the call (images delivered, seconds of audio, or the characters of a speech request whose audio length it cannot read), or the duration the engine reported for a transcription whose upload the gateway cannot measure, and an equivalent in tokens at the rates the Ledger discloses, labelled eq. tokens (ADR 0014). A count below 0 or above 10,000,000 is recorded as none too, since no engine serving a capped call reports one. Prompts and answers are never stored. The ledger page is public and shows totals per box.

### Cards

| Block | Fields | Source |
|---|---|---|
| Box | name, address, status (online, paused or offline), last seen, hours online | gateway |
| Producer | display name, short description | declared by the producer |
| Hardware | chip, memory, GPU cores, OS | detected by the agent (on macOS: `sysctl`, `system_profiler`) |
| Engine | name and version | detected by the agent |
| Models | name, parameters, quantization, context length | detected from the engine |
| Usage | requests served, tokens served | the ledger |

Each block says whether it was declared or detected. A memory figure above 16 TB, or a GPU core count above 1,024, is no computer's: the card shows it blank and the shared totals leave it out. After the hello that opens a connection, the gateway takes a new card from the agent at most once every 10 seconds.

### Online and offline

A box is online while its agent's connection is up and answering a heartbeat every 15 seconds. The gateway marks it offline when the connection closes or after 45 seconds without a heartbeat. The agent reconnects by itself with backoff, so a short network drop shows as a brief offline.

## Parts

- **Gateway** (*proposed*: Go, one binary, SQLite) on one EC2 instance. It serves the landing page and API, the agent connection endpoint, the relay, keys, ledger, cards and an admin page for Sev to disable a key or a box.
- **Caddy** in front for HTTPS (*proposed*): a certificate for communitytokens.org, and one per enrolled box name on demand, approved by the gateway, so no DNS credentials sit on the server.
- **Agent** `ct-agent` (*proposed*: Go, one static binary for macOS and Linux, Apple and Intel chips). It forwards only `GET /v1/models` and `POST /v1/chat/completions` to the local engine, and nothing else on the machine.
- **Relay protocol** over the agent's WebSocket: requests multiplexed by id; frames for request, response head, body chunk, end, error and cancel; a consumer who disconnects cancels the request on the box. At most two requests run on a box at once; the third gets a 429 (*proposed*).
- **Landing page:** what a community token is, **Share your computer**, the cards with online and offline, **Get an API key**, and the ledger.
- **Infrastructure,** created by a script in the repo after Sev approves the list: one EC2 t4g.small running Ubuntu 24.04 (arm64), an Elastic IP, a security group with 80 and 443 open and 22 open only to Sev's current address, and Route 53 A records for `communitytokens.org` and `*.communitytokens.org` pointing at the Elastic IP.

## Calls made after the builder check

Three builders read this design on 2026-12-10 (workflow wf_bd6a4400-8f7). These answers are the builder's calls; each can change.

- **The producer chooses which models to share.** During enrollment the agent lists the engine's models in the terminal and shares the one picked, `qwen4:35b-a3b` for Sev. Ollama serves that model with the context it chooses for the computer: 32,768 tokens on Sev's laptop (`/api/ps`, 2026-12-11). The agent asks for a context only when the model's Modelfile sets one, which is the model's own default, so it never asks for more than the engine would use on its own. The card states what the engine serves, read from `/api/ps` when the model is loaded, and the model's maximum otherwise. The agent refuses requests for any other model, so a caller cannot load a large model and push the demo model out of memory.
- **The producer's machine is protected:**
  - Two requests run on a box at once. Up to 20 more wait, for 90 seconds at most, and the page shows the queue length; after that the caller gets 429 "box busy". The audience at the meetup can try it, so a second producer's box (by invite) would halve the wait.
  - The producer's own key goes ahead of the queue.
  - `max_tokens` is capped at 1,024 per request. Since 11 December the cap is an admin setting (`ct-gateway admin max-tokens N`, 1 to 8,192), with 1,024 as the default. On 11 December 2026 the default became 4,096 and the range 1 to 32,768.
  - Each address can get 5 keys an hour, and Sev's admin page can pause key issuance. The gateway keeps the address a key came from for that hour, then blanks it: each key issued, and each start, blanks the older ones.
- **Enrollment has two clicks:**
  - The code lives 10 minutes.
  - After the agent redeems it, the page shows the machine that redeemed it (name, chip, memory) and asks the producer to confirm.
  - The box goes live only after that confirmation. A code read off a projector is useless to anyone who cannot also click Confirm in the producer's browser.
- **One public site:**
  - Boxes named `test-...` are for automated tests. Cards and ledger totals hide them; their ledger rows are kept and marked test.
  - Rehearsal calls to `sevslaptop` are real calls and stay in the ledger.
  - Re-enrolling from the same machine keeps the box and its history, and the admin page can release a name. Re-enrolling while `ct-agent run` is open leaves that run serving: it takes the new token and models from the configuration, and the install command's own run sees it serving the same box and exits cleanly.
- **The operator named on the site** is "Community Tokens, an initiative under the Economy of Wisdom Foundation", as on its LinkedIn page. Before a key is issued, the page shows the notice (prompts are processed on the producer's computer, which can read them) and a one-line acceptable-use statement, and the consumer ticks a box to accept.
- **Who deploys:** Claude runs the infrastructure and the deploys from Sev's laptop with the `communitytokens` profile. SSH is open only to that laptop's current public address. Approving this design approves the infrastructure list under Parts.
- **Testing on hardware:**
  - The demo laptop is the producer test machine. The "fresh account" test runs the installer with an empty home folder and no sudo.
  - The consumer side is tested from curl, the OpenAI Python SDK and Sev's phone browser.
  - The Linux builds compile but are not demo-tested.

## Limits (proposed)

- Consumer keys: 20 requests a minute and 200 a day each. On 15 December 2026 the defaults became 120 calls a minute and 2,000 in any 24 hours, and `ct-gateway admin rate-limit` sets others (ADR 0039). `/api/site` gives the limits in force.
- Request body: 1 MB. Time to first byte: 5 minutes for a streamed answer; a batch answer waits up to the total (ADR 0010). Total: 10 minutes. Each write of the answer to the consumer: 30 seconds, so a consumer that stops reading frees the box's slot.
- Enrollment codes: single use, 30 minutes. Box names: 3 to 32 lowercase letters, digits and hyphens, unique, not a reserved word (`www`, `api`, `admin`, `mail`).

## Testing

- **Unit:** relay framing and multiplexing, cancel, heartbeat and offline timing, rate limits, ledger rows, card detection parsers, name validation.
- **Integration, local:** gateway, agent and a real Ollama with a small model (`qwen2.5:0.5b`), streamed and unstreamed. In CI, where no GPU engine runs, an OpenAI-compatible test engine stands in; it never appears in the demo.
- **End to end, deployed:** a script enrolls a box, waits for online, gets a key, streams a completion with curl and with the OpenAI SDK, finds the ledger row, stops the agent and waits for offline.
- **Onboarding in a browser:** the producer and consumer pages walked through in Chrome, with screenshots, on a fresh macOS user account to prove no sudo and nothing preinstalled beyond the engine.

## Explaining it

- The landing page explains producers, consumers, the network and the ledger in plain words, with the cards and the ledger live.
- A one-page explainer for the demo, in the Foundation's style, with one diagram of the flow above.
- A three-minute demo script for Sev: enroll the laptop, show the card online, call it from another device, show the ledger row, close the agent, show it offline.

## After the demo (the following week)

- The agent runs as a per-user launchd service on macOS (systemd user unit on Linux), so it survives sleep, logout and restarts. The producer can stop sharing with one command.
- A nightly copy of the SQLite database to an S3 bucket in ca-central-1, with a restore test.
- Alerts to Sev on gateway errors, a box going offline, and a key or address passing its limits.
- OS security updates on the instance (unattended-upgrades).
- Terms of use and the privacy notice reviewed by counsel, because the Foundation stays responsible for prompts it sends to producers' machines.

## Open for Sev

1. The display name and description on Sev's card.
2. Whether the ledger page is public (*proposed*: yes, with key labels, no prompts).

## Left to the builder

Code layout, libraries, the page's visual design within the Foundation's palette, the exact frame format, logging, and how the deploy script copies the binary.
