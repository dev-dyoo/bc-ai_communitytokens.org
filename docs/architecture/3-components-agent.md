# ct-agent components

ct-agent is the small program a producer runs on their own computer, beside the engine that runs the local model (Ollama, LM Studio, vLLM, Strata, llama.cpp's llama-server, or an OpenAI-compatible image, audio or video server). It opens one connection out to the Community Tokens gateway and keeps it open; consumers' requests arrive back down that connection. The agent's allowlist passes the engine only eight OpenAI endpoints: `GET /v1/models`, `POST /v1/chat/completions`, `POST /v1/images/generations`, `POST /v1/audio/speech`, `POST /v1/audio/transcriptions`, `POST /v1/videos`, `GET /v1/videos/{id}` and `GET /v1/videos/{id}/content`, for the shared models only. The gateway answers `GET /v1/models` itself from the box's card and relays the other seven endpoints to the agent. This page names the parts inside the agent, the commands a producer types, and the settings file it keeps.

Community Tokens, an initiative under the Economy of Wisdom Foundation, runs the gateway at communitytokens.org. This page is C4 level 3 for the agent. The level above it is [2-containers.md](2-containers.md), the gateway's own parts are in [3-components-gateway.md](3-components-gateway.md), and the order of messages is in [5-dynamic-enrollment.md](5-dynamic-enrollment.md) and [5-dynamic-chat-call.md](5-dynamic-chat-call.md). The index is [README.md](README.md).

## How the agent reaches the network

1. **Outbound only.** We haven't found a listening socket in the agent's code: a search of its five packages (`cmd/ct-agent`, `internal/agent`, `internal/engine`, `internal/hw`, `internal/proto`) for `net.Listen`, `ListenAndServe` and `http.Serve` outside the tests comes back empty. Every connection the agent makes, it opens itself.
2. **One WebSocket.** `ct-agent run` dials `wss://<server host>/agent/connect` within 15 s, with two headers: `Authorization: Bearer <box token>` and `User-Agent: ct-agent/<version>` (`internal/agent/agent.go:1322-1330`). Caddy on the AWS host terminates TLS and passes the connection to the gateway on `127.0.0.1:8080` with `flush_interval -1` (`deploy/Caddyfile:38-42`, `:50-57`); the gateway serves the route at `/agent/connect` (`internal/gateway/api.go:158`).
3. **Hello, then chat requests come down.** The agent's first frame is `hello` with its card; it waits for `welcome` (`agent.go:1347-1358`). From then on the gateway sends each consumer chat call, `POST /v1/chat/completions`, down the same connection as a `req` frame (`internal/gateway/proxy.go:258`, `:404-405`, `:351`, `:513`; `internal/gateway/hub.go:685`; `agent.go:1437-1453`). A consumer's `GET /v1/models` stops at the gateway: it answers from the shared models on the box's latest card, takes no slot and sends the agent nothing (`internal/gateway/proxy.go:322-323`, `:443-459`; `internal/gateway/hub.go:212-220`).
4. **The engine on the same computer.** The agent checks each request against its allowlist (`agent.go:1577-1598`), then calls the engine through a client whose dialer refuses any address that is not a loopback IP, with no proxy and no redirects (`agent.go:283-295`).
5. **The answer goes back up.** The agent streams the engine's answer up the same connection as `head`, then `body` frames of up to 32 KiB as the bytes arrive, then `end`, which carries the agent's own times to the engine request and to the engine's first answer byte (`agent.go:1887-1916`, `timing.go:26-99`). Frames are JSON text messages (`internal/proto/frame.go:281-290`).
6. **Plain HTTPS for setup.** Besides the WebSocket, `enroll` and `status` make ordinary HTTPS calls to the gateway's API (`agent.go:298-325`, `:765`, `:877-912`, `:962`).

## Component diagram

Blue boxes are systems outside the agent; sand-coloured cylinders are files on disk. Thick arrows leave the producer's computer. The unlabelled arrows from the commands to the setup parts are function calls; the table under the diagram names each one with its code.

```mermaid
flowchart LR
  producer["Producer<br/>types commands in a terminal"]

  subgraph laptop["Producer's computer, macOS, Linux or Windows"]
    subgraph agent["ct-agent, one Go binary"]
      subgraph cmds["Commands"]
        cli["CLI commands<br/>gateways, enroll, run,<br/>status, version, help"]
        gateways["Gateways<br/>reads and checks the<br/>hub's list, times each"]
        enroll["Enroll<br/>trades the code<br/>for a box token"]
        status["Status<br/>box, engine and<br/>box status"]
        runloop["Run loop and connection<br/>lock, start-up, hello,<br/>heartbeat, reconnect,<br/>new enrollment, one<br/>goroutine per request"]
      end
      subgraph setup["Setup parts"]
        checks["Address checks<br/>checkServer,<br/>checkEngineURL"]
        edetect["Engine detection<br/>Ollama, LM Studio, vLLM, llama-server"]
        hwdetect["Hardware detection<br/>chip, memory, GPU,<br/>OS, hostname"]
        store["Config store<br/>load, atomic save,<br/>mode 0600"]
        lock["Run lock<br/>one run per config file"]
        apiclient["Gateway API client<br/>HTTPS, 30 s,<br/>no redirects"]
      end
      subgraph serving["Serving path"]
        ws["WebSocket client<br/>coder/websocket v1.8.14"]
        codec["Frame codec<br/>JSON text frames,<br/>one writer at a time"]
        allow["Request allowlist<br/>GET /v1/models, POST /v1/chat/completions,<br/>/v1/images/generations, /v1/audio/speech,<br/>/v1/audio/transcriptions, /v1/videos,<br/>GET /v1/videos/{id}, /v1/videos/{id}/content<br/>(shared models only)"]
        pass["Ollama passthrough<br/>the engine's /v1 API"]
        native["Native chat translation<br/>to Ollama /api/chat,<br/>think false"]
        eclient["Engine client<br/>loopback IPs only,<br/>no proxy, no redirects"]
      end
    end
    engine["Engine<br/>Ollama at 127.0.0.1:11434, LM Studio at :1234,<br/>vLLM at :8000 or llama-server at :8080"]
    osinfo["Operating system probes<br/>sysctl, system_profiler,<br/>sw_vers, scutil, /proc,<br/>/etc/os-release, nvidia-smi"]
    cfg[("config.json<br/>holds the box token,<br/>a secret")]
    lockfile[("config.json.lock<br/>holder's process id<br/>and box")]
  end

  subgraph aws["communitytokens.org on AWS"]
    caddy["Caddy<br/>TLS and reverse proxy"]
    gw["ct-gateway<br/>127.0.0.1:8080"]
  end

  producer -->|"types a command"| cli
  cli -->|"enroll CODE"| enroll
  cli -->|"gateways"| gateways
  cli -->|"status"| status
  enroll -->|"--gateway ID"| gateways
  gateways --> checks
  gateways ==>|"GET /api/constellation;<br/>one timing request to each<br/>online gateway"| caddy
  cli -->|"run"| runloop

  enroll --> checks
  status --> checks
  runloop --> checks
  enroll --> edetect
  status --> edetect
  runloop -->|"at start, and again when a<br/>new enrollment changes the<br/>models or the address"| edetect
  enroll --> hwdetect
  runloop --> hwdetect
  enroll -->|"reads, saves"| store
  status -->|"reads"| store
  runloop -->|"reads"| store
  runloop -->|"takes"| lock
  enroll -->|"redeem, token polls"| apiclient
  status -->|"box status"| apiclient
  enroll -->|"/api/show"| eclient
  runloop -->|"/api/show, native check;<br/>on Ollama, /api/ps reads,<br/>the preload and idle refreshes"| eclient

  runloop -->|"dials, 15 s"| ws
  runloop -->|"hello, ping, pong, loaded,<br/>reads frames"| codec
  codec -->|"text messages"| ws
  runloop -->|"each req frame"| allow
  allow -->|"model list, other chats,<br/>chats with fields the<br/>native chat drops"| pass
  allow -->|"native model chat that<br/>the native chat can carry"| native
  allow -->|"refusals"| codec
  pass -->|"/v1/models,<br/>/v1/chat/completions;<br/>on Ollama, /api/generate<br/>after the answer"| eclient
  native -->|"/api/chat"| eclient
  pass -->|"head, body, end, error"| codec
  native -->|"head, body, end, error"| codec

  eclient -->|"HTTP on loopback"| engine
  edetect -->|"probes, 2 s each"| engine
  hwdetect -->|"runs or reads"| osinfo
  store -->|"reads, writes"| cfg
  lock -->|"flock, process id"| lockfile

  apiclient ==>|"HTTPS"| caddy
  ws ==>|"wss /agent/connect,<br/>Bearer box token"| caddy
  caddy -->|"reverse_proxy,<br/>flush_interval -1"| gw

  classDef ext fill:#e8eef8,stroke:#4a6a9a,color:#1c1814
  classDef data fill:#f6ecd6,stroke:#a07a2a,color:#1c1814
  classDef person fill:#efe8dc,stroke:#6b5a48,color:#1c1814
  class engine,osinfo,caddy,gw ext
  class cfg,lockfile data
  class producer person
```

### What each box is

| Box | What it does | Code |
|---|---|---|
| CLI commands | Reads the command and its flags, turns SIGTERM (Ctrl-Break on Windows) into run's drain request and Ctrl-C into a cancelled context, and calls Enroll, Run or Status | `cmd/ct-agent/main.go` (`main`, `watchStops`); `cmd/ct-agent/stop_notwindows.go`; `cmd/ct-agent/stop_windows.go` |
| Enroll | Detects the engine and the hardware, asks which model to share, redeems the code, prints the confirmation code, polls for the box token, saves the config | `internal/agent/agent.go:673-798` |
| Gateways | Reads the hub's list of community gateways, checks each address, cleans each name and place, and every other text a gateway sends, and leaves out an entry that breaks the rules. `ct-agent gateways` times one HTTPS request to each online gateway and marks the quickest; `enroll --gateway ID` takes the address of the chosen one from the list. It changes no configuration (ADR 0063) | `internal/agent/gateways.go` |
| Status | Prints the saved box, server, API address, shared models, the engine's state, the cloud models left out and the box's status on the gateway | `internal/agent/agent.go:916-977` |
| Run loop and connection | Loads the config, takes the lock, detects the engine at start and builds the card (`prepare`), dials, sends `hello`, serves frames, pings every 15 s, reconnects with backoff, rereads the config after a refused token and takes a new enrollment for the same box from it (`reload`, which reads the engine again when the models or the engine address changed, and puts changed controls, `allow_tools`, `allow_endpoints` and `vouched_only`, on the relay and the card without a read). On Ollama, while connected, it preloads the first shared model, keeps it loaded while idle and reports the loaded models in `loaded` frames (`warm`; [Preloading the first shared model](#preloading-the-first-shared-model)) | `internal/agent/agent.go:1001-1037`, `:1078-1172`, `:1208-1302`, `:1320-1468` |
| Address checks | `checkServer` accepts `https` with a DNS name, or loopback (`http` or `https`), refusing non-loopback IP literals (ADR 0097); `checkEngineURL` accepts `http` to a loopback IP and refuses host names, `localhost` included | `internal/agent/agent.go` |
| Gateway API client | `Env.call` through an `http.Client` with a 30 s timeout and no redirects; sets `User-Agent: ct-agent/<version>`; reads at most 1 MiB of an answer | `internal/agent/agent.go:182-184`, `:229`, `:298-325` |
| WebSocket client | `websocket.Dial` from `github.com/coder/websocket` v1.8.14 with the two headers and no redirects, so the box token goes to the saved server alone; read limit 4 MiB | `go.mod:10`; `internal/agent/agent.go:1326-1344` |
| Frame codec | `proto.Codec`: `Send` writes one JSON text message under a mutex, so frames from many goroutines stay whole; `Recv` decodes one, and a malformed message ends the connection | `internal/proto/frame.go:256-300`; `internal/agent/agent.go:1423-1424` |
| Request allowlist | Matches the frame's method and path exactly; for chat, checks the body is a JSON object, names the model once as `model`, and names a shared model | `internal/agent/agent.go:1576-1597`, `:1691-1715`; `internal/proto/frame.go:160-188` |
| Ollama passthrough | Model list cut to the shared models; chat body forwarded byte for byte to the engine's `/v1/chat/completions`, answer streamed back in reads of up to 32 KiB; serves LM Studio, vLLM and llama-server the same way, and a native model's chat whose body holds a field the native chat would drop. On Ollama, once a call's answer has gone out whole, it sends a keep-alive refresh ([Keeping a model loaded](#keeping-a-model-loaded)) | `internal/agent/agent.go:1614-1677`, `:1729-1739`, `:1775-1834`; `internal/agent/keepalive.go` |
| Native chat translation | For an Ollama model whose card turns thinking off, when the body holds only fields the native chat carries (`uncarried` finds nothing): rebuilds the body for Ollama's `/api/chat` with `think: false`, the tools, and the turns' tool calls and tool results, then turns Ollama's answer, tool calls included, back into OpenAI chat completion JSON or server-sent events | `internal/agent/ollama_native.go:102-441`, `:539-586`, `:666-787`, `:820-842`, `:857-1027` |
| Engine client | `engineClient`: its dialer refuses any address that is not a loopback IP; `Proxy: nil`; no redirects; 5 s dial timeout | `internal/agent/agent.go:281-295` |
| Engine detection | `engine.DetectAll` probes Ollama at `127.0.0.1:11434`, LM Studio at `:1234`, vLLM at `:8000` and llama-server or other OpenAI-compatible servers at `:8080` concurrently; `engine.Look` probes one saved or `--engine` loopback address as Ollama, then as an OpenAI-shaped server, naming vLLM, llama-server or Strata from its own replies (`owned_by` or `Server` header; LM Studio on port 1234, an OpenAI-compatible server elsewhere) and reading `max_model_len` or `context_length` when reported; LM Studio reports neither there, so `engine.ListedContexts` reads its `GET /api/v1/models`, and asks a server without a name for it too: the context of a loaded instance is `served` (the smallest when several are loaded), and a model that is not loaded has its `model maximum`; Ollama models loaded in `/api/ps` sort ahead of unloaded models; every call has its own 2 s timeout | `internal/engine/engine.go` |
| Hardware detection | `hw.Detect` reads chip, memory, GPU (enumerating every NVIDIA GPU with VRAM on Linux and Windows, ordered by total VRAM descending), OS and architecture on macOS, Linux or Windows, and refuses other systems; `hw.Hostname` reads the computer's name; `hw.MachineID` reads the operating system's machine id, which stays on the computer, and gives none in a container it recognizes (ADR 0076) | `internal/hw/hw_darwin.go`, `hw_linux.go`, `hw_windows.go`, `hw_other.go`, `hw.go`, `machineid.go` |
| Config store | Finds the default path, reads the file, writes it through a temporary file renamed into place; each command that saves takes an exclusive lock on `<config>.update.lock`, reads the file again under it and changes only its own fields before saving | `internal/agent/agent.go` (`LoadConfig`, `SaveConfig`, `updateConfig`) |
| Run lock | Takes an exclusive, non-blocking `flock` on `<config>.lock` on macOS and Linux, or `LockFileEx` on Windows, and writes the holder's process id and box into it | `internal/agent/lock_unix.go:14-35`; `internal/agent/lock_windows.go`; `internal/agent/lock_other.go:1-7` |
| Update lock | Takes an exclusive blocking `flock` on `<config>.update.lock` on macOS and Linux, or `LockFileEx` on Windows, around each read, change and save of `config.json` | `internal/agent/lock_unix.go` (`lockUpdate`); `internal/agent/lock_windows.go`; `internal/agent/lock_other.go` |
| Engine | Ollama, LM Studio, vLLM or llama.cpp's llama-server, at the addresses detection probes | `internal/engine/engine.go:22-25` |
| Operating system probes | `sysctl`, `system_profiler`, `sw_vers`, `scutil` and `ioreg` on macOS; `/proc/cpuinfo`, `/proc/meminfo`, `/etc/os-release`, `/etc/machine-id` and `nvidia-smi` on Linux; the registry's `ProcessorNameString` and `MachineGuid`, `GlobalMemoryStatusEx`, `RtlGetVersion` and `nvidia-smi` on Windows | `internal/hw/hw_darwin.go:21-36`; `internal/hw/hw_linux.go:18-39`; `internal/hw/hw_windows.go`; `internal/hw/hw.go:171` |
| config.json | The settings file | `internal/agent/agent.go:92-99` |
| config.json.lock | The run lock's file | `internal/agent/agent.go:1023`; `internal/agent/lock_unix.go:19` |
| config.json.update.lock | The update lock's file; it holds no data | `internal/agent/agent.go` (`updateConfig`); `internal/agent/lock_unix.go` (`lockUpdate`) |
| Caddy | Terminates TLS for `communitytokens.org` and the box hosts | `deploy/Caddyfile:38-42`, `:50-57` |
| ct-gateway | Serves the enrollment and box routes and accepts the agent's WebSocket | `internal/gateway/api.go:119-126`, `:158`; `internal/gateway/hub.go:417-499` |

### Where each arrow comes from

| From | To | What passes | Code |
|---|---|---|---|
| Producer | CLI commands | `ct-agent gateways`, `enroll CODE`, `run`, `status`, `version`, `help` | `cmd/ct-agent/main.go:61-78` |
| CLI commands | Enroll, Status, Run loop | the command | `cmd/ct-agent/main.go:67-80` |
| Enroll | Address checks | server and engine address | `internal/agent/agent.go:681`, `:699` |
| CLI commands | Gateways | `gateways`; `enroll --gateway ID`, through Enroll | `cmd/ct-agent/main.go`; `internal/agent/gateways.go` |
| Gateways | Address checks | the hub's address and each listed one | `internal/agent/gateways.go` (`listedAddress`) |
| Status | Address checks | engine address | `internal/agent/agent.go:945` |
| Run loop | Address checks | saved server and engine address | `internal/agent/agent.go:1010-1016` |
| Enroll | Engine detection | `engine.Detect` | `internal/agent/agent.go:695`, `:571`, `:577` |
| Status | Engine detection | `engine.Look` | `internal/agent/agent.go:947` |
| Run loop | Engine detection | `engine.Look`, at start and again for a new enrollment that changes the models or the engine address | `internal/agent/agent.go:1081`, `:1032`, `:1298` |
| Enroll | Hardware detection | `hw.Detect`, `hw.Hostname` | `internal/agent/agent.go:705-709` |
| Run loop | Hardware detection | `hw.Detect`, `hw.Hostname` | `internal/agent/agent.go:1105`, `:1169` |
| Enroll | Gateway API client | redeem, then token polls every 2 s | `internal/agent/agent.go:765`, `:877-912` |
| Status | Gateway API client | `GET /api/boxes/{box}` | `internal/agent/agent.go:962` |
| Enroll | Config store | reads an old token, saves the new config | `internal/agent/agent.go:762`, `:787-788` |
| Status | Config store | reads | `internal/agent/agent.go:921` |
| Run loop | Config store | reads at start and after a refused token | `internal/agent/agent.go:1006`, `:1269`, `:1276` |
| Run loop | Run lock | takes before serving, naming the box and the gateway in the lock file | `internal/agent/agent.go:1023-1031` |
| Enroll, Run loop | Engine client | `/api/show`; the native chat check, in `run` only | `internal/agent/agent.go:726-733`, `:726`, `:1097`, `:1149`; `internal/agent/ollama_native.go:824-842` |
| Run loop | Engine client | on Ollama, while connected: `GET /api/ps`, the preload and the idle refreshes, both `POST /api/generate` | `internal/agent/warm.go:44-78`, `:80-160`; `internal/agent/keepalive.go:78-123` |
| Run loop | WebSocket client | dials within 15 s | `internal/agent/agent.go:1326-1330` |
| Run loop | Frame codec | `hello`, `ping`, `pong`, `loaded`; reads every frame | `internal/agent/agent.go:1347-1350`, `:1404`, `:1433`, `:1423`; `internal/agent/warm.go:135` |
| Frame codec | WebSocket client | one frame per text message | `internal/proto/frame.go:285-291` |
| Run loop | Request allowlist | each `req` frame, in its own goroutine | `internal/agent/agent.go:1437-1453` |
| Request allowlist | Ollama passthrough | model list; chat for other shared models, and for a native model whose body holds a field the native chat drops | `internal/agent/agent.go:1583-1586`, `:1819-1830` |
| Request allowlist | Native chat translation | chat for a native model, tools included, when the native chat carries every field of the body | `internal/agent/agent.go:1820-1825` |
| Request allowlist | Frame codec | refusals as `head`, `body`, `end` | `internal/agent/agent.go:1595`, `:1600-1611`, `:1693-1713` |
| Ollama passthrough | Engine client | `GET /v1/models`, `POST /v1/chat/completions`; on Ollama, `POST /api/generate` after a call's answer | `internal/agent/agent.go:1617-1622`, `:1788-1796`, `:1830`, `:1839`, `:1862`, `:1922-1934`; `internal/agent/keepalive.go:70-98` |
| Native chat translation | Engine client | `POST /api/chat` | `internal/agent/ollama_native.go:874-880` |
| Ollama passthrough, Native chat translation | Frame codec | `head`, `body`, `end` or `error` | `internal/agent/agent.go:1373-1377`, `:1644-1652`, `:1686`, `:1802-1832`; `internal/agent/ollama_native.go:895-1017` |
| Engine client | Engine | HTTP on a loopback address | `internal/agent/agent.go:283-295` |
| Engine detection | Engine | `/api/version`, `/api/tags`, `/api/ps`, `/api/show`, or `/v1/models` on the other three (and `/version`, `/props` or `/api/v1/models`) | `internal/engine/engine.go:192`, `:208`, `:275`, `:322`, `:400`, `:420`, `:430` |
| Hardware detection | Operating system probes | runs or reads | `internal/hw/hw_darwin.go:21-31`; `internal/hw/hw_linux.go:18-32`; `internal/hw/hw.go:171` |
| Config store | config.json | reads and writes under the update lock | `internal/agent/agent.go` (`LoadConfig`, `updateConfig`, `SaveConfig`) |
| Run lock | config.json.lock | `flock`, writes the process id | `internal/agent/lock_unix.go:19-33` |
| Commands | config.json.update.lock | take the lock around each read, change and save | `internal/agent/agent.go` (`updateConfig`); `internal/agent/lock_unix.go` (`lockUpdate`) |
| Gateway API client | Caddy | HTTPS | `internal/agent/agent.go:318`; `deploy/Caddyfile:38-42` |
| WebSocket client | Caddy | `wss /agent/connect` with the box token | `internal/agent/agent.go:1322-1329` |
| Caddy | ct-gateway | `reverse_proxy 127.0.0.1:8080`, `flush_interval -1` | `deploy/Caddyfile:39-40`, `:54-55` |

## What the allowlist passes to the engine

Every request from the gateway goes through these checks before the engine sees it. Red boxes are answers the agent writes itself; the engine never receives those requests. The gateway sends `POST /v1/chat/completions` alone, so the dotted `GET /v1/models` branch is agent code the gateway never reaches: the gateway answers a consumer's model list itself and sends the agent nothing for it (`internal/gateway/proxy.go:322-323`, `:404-405`, `:443-444`).

```mermaid
flowchart TB
  req["req frame from the gateway<br/>id, method, path, body"]
  route{"method and path"}
  list["Engine GET /v1/models<br/>answer cut to the shared models"]
  r404["404 not found<br/>prints refused method and path"]
  obj{"body is a JSON object?"}
  once{"model key appears once,<br/>spelled model?"}
  named{"model named?"}
  shared{"model is shared?"}
  nat{"model in the native map?"}
  carried{"body holds only fields<br/>the native chat carries?"}
  fwd["Engine POST /v1/chat/completions<br/>body forwarded byte for byte"]
  tr["Translate for Ollama /api/chat<br/>think false, tools, listed fields only"]
  api["Engine POST /api/chat"]
  r400a["400 request body must be a JSON object"]
  r400b["400 request must name the model once"]
  r400c["400 model is required"]
  r400d["400 model not shared"]
  r400e["400 with the translation's reason"]
  eng["Engine on a loopback address<br/>through the engine client"]

  req --> route
  route -.->|"GET /v1/models,<br/>never sent by the gateway"| list
  route -->|"POST /v1/chat/completions"| obj
  route -->|"anything else"| r404
  obj -->|"no"| r400a
  obj -->|"yes"| once
  once -->|"no"| r400b
  once -->|"yes"| named
  named -->|"no"| r400c
  named -->|"yes"| shared
  shared -->|"no"| r400d
  shared -->|"yes"| nat
  nat -->|"no"| fwd
  nat -->|"yes"| carried
  carried -->|"yes"| tr
  carried -->|"no: response_format, a<br/>tool_choice that forces a call,<br/>think, remote images and the like"| fwd
  tr -->|"refused"| r400e
  tr -->|"translated"| api
  list -.-> eng
  fwd --> eng
  api --> eng

  classDef ext fill:#e8eef8,stroke:#4a6a9a,color:#1c1814
  classDef refuse fill:#f6e0de,stroke:#9a1c1d,color:#1c1814
  class eng ext
  class r404,r400a,r400b,r400c,r400d,r400e refuse
```

| Method and path in the `req` frame | Engine call | Conditions | Code |
|---|---|---|---|
| `GET /v1/models`, which the gateway never sends | `GET <engine>/v1/models` | The answer keeps only entries whose `id` is a shared model; other fields stay | `internal/agent/agent.go:1614-1677`; `internal/gateway/proxy.go:322-323` |
| `POST /v1/chat/completions`, model in the native map | `POST <engine>/api/chat`, body rebuilt | Body is a JSON object; `model` appears once, spelled `model`; the model is non-empty and shared; every field of the body is one the native chat carries (`uncarried` finds nothing) | `internal/agent/agent.go:1691-1715`, `:1820-1825`; `internal/agent/ollama_native.go:857-880` |
| `POST /v1/chat/completions`, other shared models | `POST <engine>/v1/chat/completions`, body byte for byte, `Content-Type: application/json` | Same checks; a native model's chat comes here when its body holds a field the native chat drops, and the agent prints `request N: <model>, through Ollama's OpenAI-compatible API: the native chat cannot carry <what>`. `<what>` names a field the OpenAI or Ollama chat API defines, quoted (`"response_format"`, `"tool_choice"`), or a message's field (`a message's "name"`), or says `an image_url part` or `a content part`; any other key is `an unknown field` or `an unknown message field`, so no text a caller chose reaches the output | `internal/agent/agent.go:1820-1830`; `internal/agent/ollama_native.go:82-215` |
| `POST /v1/images/generations`, `POST /v1/audio/speech`, `POST /v1/audio/transcriptions`, `POST /v1/videos`, `GET /v1/videos/{id}`, `GET /v1/videos/{id}/content` | Same method and path on `<engine>` | Allowed by `--allow-endpoints`; for `POST` calls, body names a shared model once (`model`); for `GET /v1/videos/{id}` and `/content`, job id is a single safe segment | `internal/agent/agent.go` |
| Anything else | none | Prints `refused "<m>" "<p>": endpoint not shared`; answers 404 `not found` | `internal/agent/agent.go` |

The agent reads `id`, `m`, `p` and `b` of a `req` frame and ignores `h` (`internal/agent/agent.go:1577-1598`, `:1692-1716`). The exact refusal messages are in `internal/agent/agent.go:1694-1714`; `request must name the model once, as "model"` is the full text of the second.

### Which models take the native path

An Ollama model goes native when Ollama's `/api/show` lists the capability `thinking`, which puts `think_off: {"think":false}` on its card (`internal/agent/agent.go:347-376`; `internal/agent/ollama_native.go:779-787`). When `run` starts with at least one native model, the agent asks the engine once whether it serves native chat: `POST /api/chat` with the body `{}`, which names no model, within 5 s (`internal/agent/agent.go:1147-1150`; `internal/agent/ollama_native.go:824-842`). A 4xx answer whose JSON body carries an `error` text counts as "native chat served". When the engine gives no answer, a closed connection or silence for 5 s, the agent asks once more after 1 s (`internal/agent/agent.go:1179-1185`). Any other answer gets no second check. The one result applies to every native model at once: unless the check counts as served, every native model leaves the native map and uses the passthrough (`internal/agent/agent.go:1151-1164`, `:1186-1192`). A rescan that shares a model which goes native makes the same check, for the models that rescan shares ([Rescan on an interval](#rescan-on-an-interval)). `enroll` asks no such question: its card's context is the figure engine detection read, the Modelfile's `num_ctx` or `/api/ps` for a model already loaded, else the model's maximum, which is also what `run`'s first `hello` carries (`internal/agent/agent.go:732-739`, `:1151-1160`). LM Studio, vLLM and llama-server models always use the passthrough (`internal/agent/ollama_native.go:782`; `internal/agent/agent.go:349-351`). For those engines `enroll` and `run` find out what turns each shared model's thinking off, within 5 s a model and without generating a token, and put it on the card as `think_switch`: llama-server (`/apply-template`), vLLM (`/tokenize`) and other servers (`/v1/tokenize`) render one line with the template variable `enable_thinking`, then `thinking`, on and off, and a difference names the switch; LM Studio lists each model's reasoning options in `/api/v1/models`, and options with neither `off` nor `none` give `always`, for a model that reasons on every call (`thinkSwitch`, `internal/agent/thinkswitch.go`; ADR 0050). A comment records why the native path exists: in the Ollama version the team tested (0.40.21), `/v1/chat/completions` ignored `{"think":false}` while `/api/chat` honoured `"think": false` (`internal/agent/ollama_native.go:3-13`).

The translation writes every top-level key of the native body itself: `model`; each message's `role` and text content, an assistant's `tool_calls` (each with its `id`, the function's name, and the arguments turned from a JSON string into the object it holds, keys in their order), and a tool result's `tool_call_id` and `tool_name` (the message's `name`, or the function of the latest call its `tool_call_id` names, as Ollama's own `/v1` finds it), with the result's text parts merged with nothing between them, or, when an image is among them, a message a part, as Ollama's `/v1` builds it; `tools` as the caller sent them, as Ollama's `/v1` hands them to the same chat, unless `tool_choice` is `"none"`; `stream`, `think: false`, `options` (`num_predict` from the smaller valid `max_tokens` or `max_completion_tokens`, else 4096; `num_ctx` only when the model's own Modelfile sets one, and none otherwise, which leaves the size to Ollama, since a larger figure would reload the model with a bigger cache than the computer may hold; `temperature`, `top_p`, `seed`, `stop` when present) and `keep_alive` from `--keep-alive` (`internal/agent/ollama_native.go:46`, `:292-441`, `:868-870`). Other caller keys are dropped. A content part the translation cannot read is refused with 400 (`internal/agent/ollama_native.go:490-525`), and so are tool call arguments that are not a JSON object, with Ollama's own message, `invalid tool call arguments` (`internal/agent/ollama_native.go:375-412`).

A chat for a native model takes this path only when its body holds nothing the translation would drop. `uncarried` accepts `model`, `messages`, `max_tokens`, `max_completion_tokens`, `temperature`, `top_p`, `seed`, `stop` and `stream`; `tools` when each is a `function` tool with a named function; `tool_choice` `"auto"`, which is what Ollama does with tools anyway, and `"none"`, which sends no tools, so the model cannot call one; three more fields in the form the native chat gives anyway (`stream_options` asking for usage alone, `n` of 1 and `think: false`, which the gateway adds from the card unless the caller asks for thinking); and messages made of a role and text, text parts or base64 data-URI images, an assistant's function `tool_calls`, and a tool result's `tool_call_id` and `name`. A null counts as left out. Any other field sends the request through the passthrough, unchanged except that `think: false` becomes `reasoning_effort: "none"` on Ollama 0.12.4 and later, whose `/v1` ignores the first and reads the second (`effortOff`, `internal/agent/agent.go`): `response_format`, a `tool_choice` of `"required"` or one that names a function (Ollama's chat cannot force a call, on either API), `parallel_tool_calls`, the legacy `functions` and `function_call`, a `think` of true or a `reasoning_effort` the caller set, and `logprobs` among them, or a remote image URL (`internal/agent/ollama_native.go:102-280`; `internal/agent/agent.go:1820-1830`). `integrations` and `mcp_servers` stay refused before any of this, and so do `tools`, `tool_choice`, `functions` and `function_call` on a box without `--allow-tools` (ADR 0012). A body the translation refuses as malformed counts as carried, so the caller gets the translation's 400. Qwen-family models sometimes open an answer with a stray `</think>` or an empty `<think></think>` block; the agent strips both, and the space after them, and passes a thinking block with words in it through (`internal/agent/ollama_native.go:601-664`).

The answer comes back in the shape Ollama's own `/v1` gives (ADR 0033). A tool call in Ollama's native answer has its arguments as a JSON object, and may have no id, as Ollama's API documentation shows. It becomes an OpenAI tool call: `id` (Ollama's, or `call_` and eight random characters), `index` (its place among the answer's calls, counted across a stream's lines, so a client that gathers deltas by index keeps two calls apart), `type: "function"`, and `function` with the name and the arguments as a JSON string, keys in the model's order. A streamed call goes out in its own delta with empty content. An answer that called a tool and stopped finishes with `tool_calls`; one cut at the token limit finishes with `length` (`internal/agent/ollama_native.go:539-586`, `:666-732`, `:857-1027`).

### Keeping a model loaded

Ollama unloads a model 5 minutes after its last call unless a call sets another keep-alive, and Ollama's OpenAI-compatible endpoints take none. A call that names no keep-alive leaves a loaded model's keep-alive as it is. A native chat carries `keep_alive` from `--keep-alive` (`internal/agent/ollama_native.go:868-870`). A call through the passthrough on Ollama gets a refresh: once a chat, or a call to another `/v1` endpoint for a shared model, has its whole answer with a 2xx status, the agent sends Ollama `POST /api/generate` with `{"model":"<model>","keep_alive":"<--keep-alive>"}` and nothing else. While the model is loaded, Ollama answers a call with no prompt at once and keeps the model for that keep-alive. The refresh carries no options, so Ollama keeps the model as it is loaded (`internal/agent/keepalive.go:1-43`, `:78-106`; `internal/agent/agent.go:1830`, `:1839`, `:1862`, `:1922-1934`).

The same call loads a model that Ollama has unloaded, a full load nobody asked for, and Ollama then keeps that model for the keep-alive. The refresh goes out as the answer ends, while the model is still loaded, so Ollama most often finds it loaded. A box that shares two models too large to load together, with 2 slots, can see the other case. Ollama's scheduler takes one call at a time and starts a load in the background. A call for the other model waits for this model's memory; once this answer ends, Ollama unloads this model, starts the other's load and then takes the refresh, about a second later. The refresh makes Ollama unload the other model when its call ends and load this one again. Reading `/api/ps` before the refresh misses this case, since the model is still listed when the refresh goes out, and so does a shorter `refreshWait` (`internal/agent/keepalive.go:14-22`).

The agent settles whether a refresh is due before the call's `end` frame, and sends the refresh after it, in the call's own goroutine. The refresh may take up to 30 s (`refreshWait`), so the caller has the whole answer first and a stop cuts the refresh short. A model gets at most one refresh in half the keep-alive, counted from its last refresh or from its last native chat that Ollama answered with 200 (`internal/agent/keepalive.go:45-76`; `internal/agent/agent.go:1922-1934`; `internal/agent/ollama_native.go:929-931`). With `--keep-alive 0` the agent sends none, and LM Studio, vLLM, llama-server and Strata get none. A refresh prints one line with the model's name and no prompt or answer text: `<model>: asked Ollama to keep it loaded for 30 minutes`, or when it fails, `<model>: asking Ollama to keep it loaded failed: Ollama answered <status>` or `... got no answer ...`. A failed refresh changes nothing else: the window counts from it as from one that worked.

### Preloading the first shared model

A chat that reaches an unloaded model waits for the load: a median 10.2 s for a 64k-context Qwen4 on a producer's laptop, measured on 18 December 2026, against a 3-second target for the first answer word. So on Ollama, with a keep-alive above 0 and without `--no-preload`, `run` loads the box's first shared model once the gateway has welcomed it. It sends the call a refresh sends, `POST /api/generate` with `{"model":"<first model>","keep_alive":"<--keep-alive>"}` and no prompt, and waits up to 5 minutes for it (`preloadWait`), since Ollama answers once the model is loaded. The preload runs in a goroutine of its own, so calls are served while it loads. Its window counts from when it goes out, and again from Ollama's answer, so a call through the passthrough in the next half keep-alive gets no refresh (`internal/agent/agent.go:1210-1217`; `internal/agent/warm.go:94-112`).

The start lines name the model: `<model>: loads once connected and stays loaded while idle (--no-preload turns this off)` (`internal/agent/agent.go:1262`). The preload prints one line with the model's name and no other text: `<model>: asked Ollama to load it ahead of calls and keep it loaded for 30 minutes`, or when it fails, `<model>: asking Ollama to load it ahead of calls failed: Ollama answered <status>` or `... got no answer ...` (`internal/agent/keepalive.go:86-103`). The run's first connection sends one preload. A later connection sends one when its first read of `/api/ps` lists no model at all, as after a sleep that outlasted the keep-alive, so the load pushes no other model out. When Ollama lists another model, the agent leaves the first one to load when a call needs it (`internal/agent/warm.go:125-132`). A preload that a stop or a dropped connection cuts short goes out again after the next welcome, and a new enrollment that changes the models sends one for its first model (`prepare`). A run that starts with no shared model sends no preload, and a model a rescan shares later loads when a call needs it.

While connected, the agent refreshes the preloaded model, also when no call comes: when Ollama's `/api/ps` lists it and half the keep-alive has passed since its last refresh, preload or native chat. It reads `/api/ps` every 10 s, or every quarter keep-alive under a 40 s keep-alive, at least 1 s apart, so the refresh lands before the keep-alive ends (`internal/agent/warm.go:114-143`). Once `/api/ps` no longer lists the model, the agent sends nothing for it on this connection: Ollama unloads a model to make room for another one's call, and loading it back would push that one out. It also drops the model's last refresh, so a call that loads the model again gets its refresh at once, through the passthrough's refresh or the next read that finds the model loaded. Without that, a model a `/v1` call loaded again would unload after Ollama's own 5 minutes (`internal/agent/warm.go:125-132`; `internal/agent/keepalive.go:52-58`). An unload and a reload that both fall between two reads go unseen, and the model may then unload 5 minutes after that call. The other shared models load when a call needs them, and get the refresh after a call through the passthrough as above. LM Studio, vLLM, llama-server and Strata get no preload.

### Sharing hours

A producer sets weekly hours with `--online`, such as `"Mo-Fr 18:00-08:00; Sa,Su 00:00-24:00"`, on the computer's own clock (ADR 0026). `config.json` holds them as `online`. A box without hours serves whenever `run` does. `status` prints the hours, whether the box serves now and when that changes.

While connected, one goroutine (`follow`, `internal/agent/avail.go`) looks at the hours at each change and at least every 2 s. Each look reads `config.json` and the computer's time zone again, so an edit, a sleep past a change and a trip to another zone all count within 2 s. A file that does not read leaves the hours as they are, and one line names the fault.

- **The hours end.** The agent sends `avail` with `paused`, then answers new calls with 503 `box is outside its sharing hours` and `Retry-After`. Reads of a video job the box took still pass. Calls in flight get 2 minutes (`PauseGrace`); then the agent ends them with an `error` frame whose reason is `schedule`. Once the last has ended, it asks Ollama to unload each model it sent a keep-alive for in the last keep-alive and a half, and leaves any other. While paused it refreshes and preloads none.
- **The hours begin.** The agent takes calls, sends `avail` with `serving`, and preloads again when Ollama has no model loaded.
- **The producer pauses by hand** (`ct-agent pause`, ADR 0107). The same look finds `paused` in `config.json`. The agent sends `avail` with `paused`, the reason `producer` and no time, then answers new calls with 503 `the producer paused this box` and `Retry-After: 30`. Calls in flight have no limit, unless the hours end too; the models are unloaded as at the end of the hours. The agent sends at most 8 changes a minute (`tellPerMinute`), under the gateway's limit of 10, and then the latest state. The pause outranks the hours and outlasts a restart, until `ct-agent resume` hands the box back to them.
- **A drain** wins: the state is the drain's from then on, and it unloads none.

The websocket stays open throughout. The public card keeps the hours while the box is offline.

A `ct-agent configure` from before 0.1.39 drops `online` when it saves, so going back a version opens the box all day. One from before 0.1.41 drops `paused` the same way. On Windows, and where `/etc/localtime` is a copied file, the agent sees a new time zone only after a restart.

### Reporting the loaded models

While connected to Ollama, the agent reads `GET /api/ps` within 5 s (`psWait`) once the gateway welcomes it, after each request it serves, and every 10 s. It sends the gateway a `loaded` frame with the shared models Ollama lists, in card order, when the list differs from the last one it sent on this connection; the first read on each connection always sends one. A read that fails sends nothing (`internal/agent/warm.go:44-78`, `:118-159`; `internal/agent/agent.go:1501`, `:1567`). The frame carries model names alone. The gateway picks the model for `auto` by it and keeps it in memory, on no page and in no table (ADR 0034; [3-components-gateway.md](3-components-gateway.md)).

## One chat request inside the agent

This follows one streamed chat through the agent's parts. [5-dynamic-chat-call.md](5-dynamic-chat-call.md) follows the same call from the consumer's side through the gateway.

```mermaid
sequenceDiagram
  autonumber
  participant gw as Gateway, through Caddy
  participant codec as Frame codec
  participant serve as Run loop, serve
  participant allow as Request allowlist
  participant path as Passthrough or native translation
  participant ec as Engine client
  participant eng as Engine on a loopback address

  gw->>codec: req frame with id, method, path, body
  codec->>serve: decoded frame
  serve->>allow: new goroutine with its own context, stored by id
  allow->>path: allowed path, shared model
  path->>ec: POST /v1/chat/completions or POST /api/chat
  ec->>eng: HTTP, loopback IPs only
  eng-->>path: status, then the answer as it is generated
  path->>codec: head frame with status and Content-Type
  codec->>gw: head
  loop each piece of the answer
    path->>codec: body frame
    codec->>gw: body
  end
  path->>codec: end frame
  codec->>gw: end
  Note over path,codec: Native path: one body frame per server-sent event, closing with data: [DONE]
  opt the gateway closes the call before the agent finished
    gw->>codec: cancel frame with the same id
    codec->>serve: decoded frame
    serve->>path: cancels that request's context
    path->>ec: aborts the engine call, which closes the engine connection
  end
```

| Step | Code |
|---|---|
| 1 to 3: frame read, goroutine started, context stored by `id`; a reused `id` cancels the older request | `internal/agent/agent.go:1421-1453` |
| 4: allowlist | `internal/agent/agent.go:1576-1597`, `:1691-1715` |
| 5 to 7: engine call through the loopback-only client, and the engine's answer | `internal/agent/agent.go:1780-1801`, `:283-295`; `internal/agent/ollama_native.go:874-885` |
| 8 to 13: `head`, `body` reads of up to 32 KiB, `end`; each write has a 10 s timeout and the codec's mutex | `internal/agent/agent.go:1373-1377`, `:1802-1832`; `internal/proto/frame.go:285-291` |
| Native note: `head` 200 `text/event-stream`, one `body` per event, `data: [DONE]`, `end` | `internal/agent/ollama_native.go:973-1015` |
| 14 to 17, cancel: the gateway sends it when it closes a stream the agent is still working on | `internal/gateway/hub.go:851-871`; `internal/agent/agent.go:1454-1460` |
| An engine failure sends an `error` frame instead, unless the request was cancelled | `internal/agent/agent.go:1679-1687` |

Each request runs in its own goroutine; the agent sets no limit of its own on how many run at once, and the gateway's two slots per box bound them (`internal/agent/agent.go:1446-1453`; `internal/gateway/hub.go:108`). The agent prints model names, status codes, token counts and timings for each request; prompt and answer text, tool names, arguments and results stay off its output (`internal/agent/agent.go:1783`, `:1834`; `internal/agent/ollama_native.go:872`, `:893`).

## Frames the agent sends and reads

One frame per WebSocket text message, as JSON; every key except `t` is left out when empty (`internal/proto/frame.go:20-30`, `:256-300`).

| Type | Direction | Carries | Agent code |
|---|---|---|---|
| `hello` | agent to gateway | `card`: hostname, hardware, engine, shared models, agent version; and beside it `computer_id`, a hash of this computer's machine id for this gateway alone, left out when there is none (`computerID`, ADR 0076) | `internal/agent/agent.go:1169`, `:1347` |
| `hello` (later) | agent to gateway | `card` with the shared models a rescan found; sent after a rescan (a `--rescan-every` tick, every 30 s by default) when the set changed, or a context on LM Studio, at least 10 s after the last card | `internal/agent/agent.go` (`serve`, `rescan`) |
| `welcome` | gateway to agent | `h: {"box": <name>}` and optional `notice` for an advisory update message | `internal/agent/agent.go` |
| `notice` | gateway to agent | `notice`: advisory or required update notice (`level`, `code`, `current_version`, `min_version`, `latest_version`, `message`, `update_command`, `docs_url`), delivered live or before closing an unsupported agent | `internal/agent/agent.go`; `internal/gateway/notice.go` |
| `req` | gateway to agent | `id`, `m` (method), `p` (path), `h`, `b` (body, base64 in JSON); the gateway sends `m` `POST`, `p` `/v1/chat/completions` and `h: {"Content-Type": "application/json"}` | `internal/agent/agent.go:1437-1453`; `internal/gateway/proxy.go:404-405` |
| `head` | agent to gateway | `id`, `s` (status), `h: {"Content-Type": ...}`, with the engine's `Retry-After` when the status is 503 or 429 and the value is whole seconds (`proto.RetryAfter`) | `internal/agent/agent.go:2461-2470`; `internal/agent/ollama_native.go:906`, `:924-927`; `internal/proto/frame.go:305-316` |
| `body` | agent to gateway | `id`, `b` | `internal/agent/agent.go:1816`; `internal/agent/ollama_native.go:976` |
| `end` | agent to gateway | `id`; `timing` when the request reached the engine: `engine_sent_ms` and `engine_first_byte_ms`, milliseconds from the `req` frame's arrival to the request sent to the engine and to the first byte of the engine's answer body, on the agent's clock. A refusal the agent answers itself ends without `timing`, and so does every `end` from an agent before this field (ADR 0035) | `internal/agent/agent.go:1914`; `internal/agent/ollama_native.go:1013`; `internal/agent/timing.go:31-36`, `:51-66` |
| `error` | agent to gateway | `id`, `e`: `engine unavailable`, `engine stopped mid-answer`, or `engine sent an answer ct-agent cannot read`; or `the box's sharing hours are over`, with `reason` `schedule`, for a call the agent ended after its hours | `internal/agent/agent.go:1686`; `internal/agent/ollama_native.go:983`, `:934` |
| `cancel` | gateway to agent | `id` | `internal/agent/agent.go:1454-1460` |
| `ping` | both ways | `t` | `internal/agent/agent.go:1404`, `:1428` |
| `pong` | both ways | `t` | `internal/agent/agent.go:1433` |
| `avail` | agent to gateway | `avail`: `state` (`serving` or `paused`), optional `reason` (`schedule`, `producer` or `drain`), `until` and `schedule` (`spec`, `zone`). With sharing hours, or paused by hand, the first `hello` carries it too. A pause and a drain send `paused` before the agent refuses a call (ADR 0026) | `internal/agent/avail.go` |
| `loaded` | agent to gateway | `loaded`: the shared models Ollama has loaded, in card order, left out when none is; on Ollama, at each connection's start and whenever the list changes | `internal/agent/warm.go:134-139` |

The card holds no secret (`internal/proto/frame.go:109-158`). Frame types the agent does not handle are ignored (`internal/agent/agent.go:1427-1461`).

## Commands and flags

`cmd/ct-agent/main.go` reads the command from the first argument (`cmd/ct-agent/main.go:58`, `:66`). Flags may come before or after the positional argument: `enroll CODE --model NAME` and `enroll --model NAME CODE` both work (`cmd/ct-agent/main.go:199-213`). The installer runs `ct-agent enroll "<code>" --server "<server>"`, then `exec ct-agent run`, both with standard input from `/dev/null` (`deploy/install.sh:210`, `:212`); [4-deployment.md](4-deployment.md) covers the installer.

| Command | Positional arguments | Flags | What it does | Network calls | Code |
|---|---|---|---|---|---|
| `enroll CODE` | exactly 1 | `--config`, `--server`, `--engine`, `--model`, `--no-save-token`, `--token-stdin`, `--token-fd`, `--online`, `--engine-key-fd`, `--json` | Enrolls this computer with the code from the page; [5-dynamic-enrollment.md](5-dynamic-enrollment.md) has the steps | `POST /api/enroll/redeem`, `GET /api/enroll/token` every 2 s; the engine on loopback | `cmd/ct-agent/main.go:65-66`, `:248-252`; `internal/agent/agent.go:713-850` |
| `configure` | none | `--config`, `--engine`, `--model`, `--online`, `--engine-key-fd`, `--json` | With `--online` alone, saves the sharing hours and nothing else. Otherwise updates the saved `engine_base_url`, `models` and `share_all` in `config.json` while keeping `server`, `box` and `token` unchanged, requiring no new enrollment code; its save keeps changes another command made meanwhile to fields it does not set; the next `ct-agent run` publishes the refreshed card in its opening `hello` | the engine on loopback | `cmd/ct-agent/main.go:67`, `:253-257`; `internal/agent/agent.go` (`Configure`) |
| `run` | none | `--config`, `--keep-alive`, `--no-preload`, `--rescan-every`, `--token-stdin`, `--token-fd`, `--online`, `--engine-key-fd`, `--events` | Serves the box until Ctrl-C, or until the calls in flight end after SIGTERM | WebSocket `/agent/connect`; the engine on loopback | `cmd/ct-agent/main.go:68`, `:153`, `:258-259`; `internal/agent/agent.go:1063-1114` |
| `status` | none | `--config` | Prints the box, agent version, server, API address, sharing summary, engine, box status on the gateway and file permission warnings | `GET /api/boxes/<box>`; the engine on loopback | `cmd/ct-agent/main.go`; `internal/agent/agent.go` |
| `stop` | none | `--config` | Reads the lock file's holder PID and sends `SIGTERM`, so a running `ct-agent run` drains (on Windows it ends the process), and waits up to 5 s for the lock to go | none | `cmd/ct-agent/main.go`; `internal/agent/lifecycle.go` |
| `pause` | none | `--config` | Saves `paused` in the configuration, which a running agent takes up within 2 s: it stays connected, refuses new calls and lets those in flight finish. Says whether an agent runs | none | `cmd/ct-agent/main.go`; `internal/agent/pause.go` |
| `resume` | none | `--config` | Clears `paused`, and prints what the sharing hours say when the box has any | none | `cmd/ct-agent/main.go`; `internal/agent/pause.go` |
| `service <install\|remove>` | exactly 1 (`install` or `remove`) | `--config` | Writes or removes an opt-in macOS launchd plist or Linux systemd user unit and prints the load/enable hint | none | `cmd/ct-agent/main.go`; `internal/agent/lifecycle.go` |
| `update` | none | `--server`, `--check`, `--no-restart`, `--json`, `--config` | Checks `/dl/SHA256SUMS`, downloads and verifies the platform binary and its executable header, swaps atomically (with Windows `.old` rollback), drains and restarts a user service that was running (launchd or systemd), leaves a stopped one alone, stops an agent run by hand, and prints the command for whatever is left to the producer | `GET /dl/SHA256SUMS`, `GET /dl/ct-agent-<os>-<arch>` | `cmd/ct-agent/main.go`; `internal/agent/update.go`; `internal/hw/service.go` |
| `recommend` | none | `--modality`, `--json`, `--config` | Profiles this enrolled compute provider's hardware offline, classifies OS and memory architecture, and recommends inference backends and open-weights multimodal or single-modality models | none | `cmd/ct-agent/main.go`; `internal/agent/recommend.go`; `internal/recommend/` |
| `leave` | none | `--token-stdin`, `--token-fd`, `--config` | Takes the box off its gateway for good (ADR 0069): says what stays public, reads the owner key on the terminal with the echo off, asks for the box's name, stops a running agent, asks the gateway, then removes the user service unit that runs this configuration and offers to delete the local files as `uninstall` does. Until the gateway says the box has left, the files and the unit stay | `POST /api/boxes/<box>/leave` | `cmd/ct-agent/main.go`; `cmd/ct-agent/hidden.go`; `internal/agent/leave.go` |
| `uninstall` | none | `--yes`, `--config` | Stops a running agent, removes the user service unit that runs this configuration, deletes local files under `~/.communitytokens` (this configuration alone when that folder, or one below it, holds another box's configuration or a `ct-exec` node's token or secrets, or when another box's service runs from there) and prints what stays public on the network | none | `cmd/ct-agent/main.go`; `internal/agent/lifecycle.go` |
| `version`, `--version` | | | Prints `ct-agent <Version> (<Revision>)` | none | `cmd/ct-agent/main.go:91-93` |
| `help`, `-h`, `-help`, `--help` | | | Prints the usage text to standard output | none | `cmd/ct-agent/main.go:88-90` |
| (no command) | | | Prints the usage text to standard error, exit 2 | none | `cmd/ct-agent/main.go:82-85` |
| anything else | | | Prints `ct-agent: unknown command "<x>"` and the usage text, exit 2 | none | `cmd/ct-agent/main.go:94-97` |

| Flag | Commands | Default | Meaning | Code |
|---|---|---|---|---|
| `--config PATH` | every command but version and help | `~/.communitytokens/config.json` | The settings file | `cmd/ct-agent/main.go`; `internal/agent/agent.go` |
| `--server URL` | enroll | `https://communitytokens.org` | The gateway's address: `https` with a DNS name, or loopback (`http` or `https`), refusing non-loopback IP literals; no user, query, fragment, or path other than `/` | `cmd/ct-agent/main.go`; `internal/agent/agent.go` |
| `--engine URL` | enroll, configure | empty | Loopback port (`8080`, `:8080`) or address (`http://127.0.0.1:<port>` or `http://[::1]:<port>`) of the local engine; host names are refused, because `ct-agent` forwards only to loopback IPs on this computer | `cmd/ct-agent/main.go`; `internal/agent/agent.go` |
| `--model NAME` | enroll, configure | empty | The model to share, matching exact name or `<name>:latest` when `<name>` carries no tag; without it the command lists the engine's models (loaded models first) and asks `Share which model? [1]`. A model that Ollama passes on to another computer is refused ([Models that run on another computer](#models-that-run-on-another-computer)) | `cmd/ct-agent/main.go`; `internal/agent/agent.go` |
| `--engine-key-fd N` | enroll, configure, run | none | Reads the engine's key from the first line of inherited descriptor `N` (on Windows, an inherited handle's value) and sends it as `Authorization: Bearer <key>` on every request to the engine, from detection and from the relay, and on no other request; never printed or saved; enroll and configure need `--engine` with it; descriptors 1 and 2 (on Windows, the standard output and error handles) exit 2; `status` has no such flag and probes without a key (ADR 0022) | `cmd/ct-agent/main.go:123-126`, `:198-200`, `:223-225`; `cmd/ct-agent/secret.go:27-28`, `:49-57`; `internal/agent/agent.go:304-331`, `:608`, `:1007`, `:1158`; `internal/engine/engine.go:49-62` |
| `--keep-alive DURATION` | run | `30m` | How long Ollama keeps a shared model loaded after each call: a native chat carries it, and after a call through Ollama's passthrough the agent sends it in a refresh of its own ([Keeping a model loaded](#keeping-a-model-loaded)); `0` sends none and leaves Ollama's own setting; other engines keep their own setting; the start lines say how long each model stays; a negative value exits 2 | `cmd/ct-agent/main.go:143-146`, `:160-164`; `internal/agent/agent.go:60`; `internal/agent/ollama_native.go:868-870`; `internal/agent/keepalive.go:60-76` |
| `--no-preload` | run | off | Leaves the first shared model unloaded until a call needs it, and sends no idle refresh. Without it, on Ollama with a keep-alive above 0, the agent loads that model once connected and keeps it loaded while idle ([Preloading the first shared model](#preloading-the-first-shared-model)); a large model holds the computer's memory while it stays loaded | `cmd/ct-agent/main.go:150-153`, `:243`; `internal/agent/agent.go:164`, `:1210-1217` |
| `--online SCHEDULE` | enroll, configure, run | none | Saves the weekly hours the box shares in ([Sharing hours](#sharing-hours)); `24/7` clears them; one it cannot read exits 2 | `cmd/ct-agent/main.go`; `internal/schedule`; `internal/agent/hours.go` |
| `--no-save-token` | enroll | off | Saves `config.json` without the box token, with `token_from_supervisor: true`, and prints the token once on standard output, on its own line, as `ct-box-token: <token>`, for the program that ran enroll to keep (ADR 0021) | `cmd/ct-agent/main.go:138-141`; `internal/agent/agent.go:98`, `:832-834`, `:841-845` |
| `--token-stdin` | enroll, run, leave | off | Reads the box token from the first line of standard input, trimmed. `leave` sends it as `box_token`, one of its two proofs. `run` serves with it in place of a saved token; `enroll` sends it as `box_token`, the proof of possession for a taken name. The token stays in memory: the agent writes it to no file and prints it nowhere (ADR 0021) | `cmd/ct-agent/main.go:133-134`, `:214-219`; `cmd/ct-agent/secret.go:33-46`; `internal/agent/agent.go:803-804`, `:1082-1085` |
| `--token-fd N` | enroll, run, leave | unset | As `--token-stdin`, from the first line of inherited descriptor `N`, which the agent then closes. On Windows `N` is the value of an inherited handle. Descriptors 1 and 2 (on Windows, the standard output and error handles) exit 2; a descriptor or handle that is not open exits 1. macOS, Linux and Windows; another system exits 1 and names `--token-stdin` | `cmd/ct-agent/main.go:135-136`, `:195-197`, `:220-221`; `cmd/ct-agent/secret_fd_unix.go`; `cmd/ct-agent/secret_fd_windows.go`; `cmd/ct-agent/secret_fd_other.go` |
| `--json` | enroll, configure, update | off | Writes the command's result, or an error line with a stable code, as JSON lines on standard output, and the human lines on standard error; asks nothing, as with no terminal. [Reports for a program that runs ct-agent](#reports-for-a-program-that-runs-ct-agent) has the lines | `cmd/ct-agent/main.go`; `internal/agent/event/event.go` |
| `--events json` | run | off | Writes one JSON line per event on standard output, and the human lines on standard error; any other value exits 2 | `cmd/ct-agent/main.go`; `internal/agent/event/event.go` |
| `-h`, `-help`, `--help` after a command | enroll, run, status | | Prints that command's usage to standard output, exit 0 | `cmd/ct-agent/main.go:102-104`, `:154-156` |

A flag given to a command that does not define it fails with `flag provided but not defined`, exit 2 (`cmd/ct-agent/main_test.go:119`).

| Case | Exit code | Code |
|---|---|---|
| Success, help, version | 0 | `cmd/ct-agent/main.go:88-93`, `:270` |
| Ctrl-C during `run` (on Windows also closing the console, logging off or shutting down): the WebSocket closes with reason `ct-agent stopped`, engine calls are aborted, and `run` returns | 0 | `cmd/ct-agent/main.go` (`watchStops`); `internal/agent/agent.go` (`serve`) |
| SIGTERM during `run` (on Windows, Ctrl-Break): a drain. The agent tells the gateway that the box is paused (`avail`), a call that still comes gets 503 `box is shutting down` with `Retry-After: 30`, the calls in flight finish, then the WebSocket closes with reason `ct-agent stopped` and `run` returns. The gateway's call limits end a call that runs long with a `cancel` frame, so the drain lasts no longer than the gateway would wait. Not connected, `run` returns at once | 0 | `cmd/ct-agent/main.go` (`watchStops`); `internal/agent/agent.go` (`Run`, `serve`) |
| SIGTERM or Ctrl-Break to `enroll`, `configure` or `status` | stops it as Ctrl-C does | `cmd/ct-agent/main.go` (`watchStops`) |
| A signal during a drain, or a second Ctrl-C | stops at once; one more ends the program at once | `cmd/ct-agent/main.go` (`watchStops`) |
| Missing or unknown command, flag error, wrong count of positional arguments, negative keep-alive, both `--token-stdin` and `--token-fd`, `--token-fd` below 0 or naming standard output or error | 2 | `cmd/ct-agent/main.go:84`, `:97`, `:158`, `:163`, `:204`, `:209` |
| `status` with no configuration | 1 | `cmd/ct-agent/main.go:262-264` |
| Any other error from enroll, run or status, printed as `ct-agent: <error>` | 1 | `cmd/ct-agent/main.go:266-269` |

The exit codes are the same with `--json` and `--events json`; the error line's code tells the failures apart.

## Reports for a program that runs ct-agent

A program that starts `ct-agent` for its user, such as a desktop model manager that runs the engine as well, reads JSON lines on standard output: `--json` on `gateways`, `enroll` and `configure`, and `--events json` on `run`. Standard output then holds JSON lines alone, and the human lines that are no report go to standard error. Each report is one value of `internal/agent/event/event.go`, written once: as its JSON line under those flags, and otherwise as the human lines it always printed, which `internal/agent/output_test.go` pins word for word. `internal/agent/event/event_test.go` pins every line, and checks this page has a row for each type and code. ADR 0038 records the decision.

Every line is one JSON object that opens with three fields:

| Field | Meaning |
|---|---|
| `v` | The schema version, 1. A later release may add fields, types and codes under version 1; a rename or a removal takes version 2 |
| `type` | The line's type, from the tables below |
| `time` | When the line was written: RFC 3339 in UTC with milliseconds |

A list is written as `[]` when empty. An optional field is left out when it has no value. Prompt and answer text appear in no line.

### Results of gateways, enroll and configure

`gateways --json` writes `gateways` or `error`. `enroll --json` writes `confirm` as soon as the gateway gives the confirmation code, then waits for Confirm as it does without the flag, and writes `enrolled` or `error`. `configure --json` writes `configured` or `error`. With `--json` neither asks anything: without `--model` they share model 1, as with no terminal.

| Type | Fields |
|---|---|
| `confirm` | `confirm_code` (`XXX-XXX`, for the producer to type on the page), `expires_at` (10 minutes after redeem) |
| `enrolled` | `box`, `server`, `api`, `config`, and with `--no-save-token` `box_token`, which the line carries in place of the `ct-box-token: ` line (ADR 0021) |
| `configured` | `box`, `config` |
| `gateways` | `hub`; `gateways`, each with `id`, `name`, optional `location`, `url`, `status` (`online` or `offline`), optional `online_boxes` and `total_boxes`, `open_to_members`, optional `round_trip_ms` and `quickest`; `left_out`, each entry with an optional `id` and its `reason` (ADR 0063) |
| `updated` | `current_version`, optional `new_version`, `binary_path`, `sha256`, `updated`, `up_to_date`, optional `check_only`, optional `restarted` (the user service runs again on the new binary), optional `service` (`launchd` or `systemd`, when a unit is installed) |
| `error` | `error` (a code below), `message` (the text a person reads); the last line of a command that failed, `run` included |

### Events of run

| Type | When | Fields |
|---|---|---|
| `starting` | `run` took the configuration's lock | `box`, `server`, `agent_version` |
| `engine_detected` | `run` read the engine at start or after a new enrollment that changed the models or the engine address, or a call or a rescan reached the engine again after `engine_lost` | `engine` (`name`, optional `version`, `url`), `models` (the shared models the engine has), `capabilities` (the endpoints on the card) |
| `engine_lost` | a call, or a rescan of the engine's models, could not reach the engine; written once until a call or a rescan reaches it again. An engine that answers with an error, as one still loading does, is up | `engine_url`, `reason` |
| `models_changed` | a rescan withdrew or shared models while `run` serves; the next `hello` carries the set. In the human output, its lines are `rescan: <model> is no longer served; withdrawn` and `rescan: <model> is served again; shared` | `models` (the models shared now, `[]` for none) |
| `connected` | the gateway welcomed the agent: the box is online | `box`, `api`, `models` |
| `update_notice` | the gateway sent an advisory or required update message, or an operator notice | `level` (`info`, `advisory`, or `required`), optional `code` (`update_available`, `unsupported_version`), optional `current_version`, optional `min_version`, optional `latest_version`, `message`, optional `update_command`, optional `docs_url` |
| `disconnected` | the connection ended, or could not open | `reason`, `was_connected`, `token_refused` (`run` reads `config.json` again first), `retry_in_ms` |
| `call` | one relayed call ended | `endpoint` (such as `/v1/chat/completions`), optional `model`, optional `status` (the HTTP status sent back), `outcome` (`completed`: the engine's answer went back; `refused`: the agent answered itself, as for a model not shared or a call during a drain; `failed`: an error frame, with optional `error`, such as `engine unavailable`; `cancelled`: the gateway or a stop ended it first), optional `tokens_in` and `tokens_out` (the engine's counts, left out when it reported none), `duration_ms` |
| `shutting_down` | `run` began to stop | `mode` (`drain` after SIGTERM or Ctrl-Break, `abort` otherwise), `in_flight` |
| `stopped` | `run` returns without an error: its last line | `box`, `reason` (`stopped`, `drained`, or `already_serving`: another run serves this box from this configuration) |

### Error codes

| Code | Meaning |
|---|---|
| `usage` | a command, flag or argument is wrong. A flag the parser refuses prints its human error alone, exit 2 |
| `not_enrolled` | there is no `config.json` |
| `config_invalid` | `config.json` cannot be read or lacks what the command needs, such as the box token for `run` |
| `engine_address` | the engine address is not a loopback address |
| `engine_unavailable` | no engine answers |
| `model_unavailable` | the engine lacks the model, or has none |
| `gateway_unreachable` | the gateway cannot be reached |
| `gateway_refused` | the gateway answered with an error, such as an unknown enrollment code |
| `token_refused` | the gateway no longer accepts the box token |
| `box_disabled` | the operator disabled the box |
| `unsupported_version` | the gateway requires a newer `ct-agent` version and sent the reason and update command |
| `confirm_timeout` | nobody pressed Confirm within 10 minutes |
| `locked` | another run holds this configuration, and serves another box or gateway or does not say which |
| `stopped` | a signal stopped the command before it finished |
| `internal` | anything else |

A code keeps its meaning; a later release may add codes.

## The configuration file

| Property | Value | Code |
|---|---|---|
| Default path | `~/.communitytokens/config.json` | `internal/agent/agent.go:104-110` |
| Override | `--config PATH` | `cmd/ct-agent/main.go:105` |
| File mode | `0600`, set on the temporary file before anything is written | `internal/privfile/privfile.go:62-75` |
| Folder mode | `0700` when the folder is created | `internal/privfile/privfile.go:30` |
| Write method | JSON with two-space indent and a trailing newline, written to `.config-*.json` in the same folder, synced to disk, then renamed over the target | `internal/agent/agent.go:131-137`; `internal/privfile/privfile.go:28-42`, `:62-88` |
| Written by | `enroll`, after the producer presses Confirm | `internal/agent/agent.go:830-837` |
| Read by | `run` at start and after a refused token; `status`; `enroll`, to find an old token for the same server | `internal/agent/agent.go:1068`, `:1353`, `:1360`, `:973`, `:730` |
| Missing file | `not enrolled: no configuration at <path>; run the command from your gateway's page, such as communitytokens.org, to enroll this computer` | `internal/agent/agent.go:116-118` |
| Incomplete file | `run` refuses one with an empty `box` or `models`. With no `token` and none from `--token-stdin` or `--token-fd`, `run` says how to supply one, naming `--no-save-token` when `token_from_supervisor` is set | `internal/agent/agent.go:1079-1093` |

| JSON key | Type | Secret | Meaning | Code |
|---|---|---|---|---|
| `server` | string | no | The gateway's address, as `scheme://host[:port]` | `internal/agent/agent.go:84`, `:830` |
| `box` | string | no | The box name the gateway assigned | `internal/agent/agent.go:85`, `:830` |
| `token` | string, left out when empty | **yes: the box token.** It lets this computer serve the box, and the agent prints it only once, at `enroll --no-save-token`, which leaves it out of the file | Sent as `Authorization: Bearer` on the WebSocket dial, and as `box_token` at a later redeem to the same server | `internal/agent/agent.go:80-86`, `:803-806`, `:832-834`, `:1413` |
| `online` | string, left out when empty | no | The weekly sharing hours, as `--online` takes them; empty shares whenever `run` serves | `internal/agent/agent.go`; `internal/agent/hours.go` |
| `paused` | boolean, left out when false | no | The producer's own pause (`ct-agent pause`): the box takes no call until `ct-agent resume` | `internal/agent/agent.go`; `internal/agent/pause.go` |
| `token_from_supervisor` | boolean, left out when false | no | Set by `enroll --no-save-token`: the file holds no `token`, and the supervisor of `ct-agent run` supplies it at each start. `status` then prints `Box token: supplied by the supervisor to ct-agent run (--token-stdin or --token-fd); not saved`, and `configure` accepts the file | `internal/agent/agent.go:87`, `:832-834`, `:864`, `:987-988` |
| `models` | list of strings | no | The shared model names; enroll writes one | `internal/agent/agent.go:88`, `:830` |
| `engine_base_url` | string | no | The engine address enroll found, such as `http://127.0.0.1:11434` | `internal/agent/agent.go:89`, `:830` |

`status` and `enroll` print the config path and the box name; the token stays off the screen (`internal/agent/agent.go:838-847`, `:982-992`, `:1035`). `enroll --no-save-token` is the one exception, and prints it once for a supervisor (below).

### A supervisor keeps the box token

A program that starts and stops `ct-agent`, such as a desktop model manager, can keep the box token in its own secret store (ADR 0021):

1. It runs `ct-agent enroll CODE --no-save-token` and reads standard output. The one line that starts with `ct-box-token: ` carries the token to the end of the line; every other line is the usual enrollment text. `config.json` holds the rest of the configuration and `token_from_supervisor: true`.
2. At each start it runs `ct-agent run --token-stdin` and writes the token and a newline to the child's standard input, or passes a pipe as descriptor `N` and runs `ct-agent run --token-fd N`. On Windows it makes the pipe's read handle inheritable, starts the agent with handle inheritance on, and passes the handle's value as `N`.
3. When the gateway refuses that token, `run` exits 1 with `the gateway refused the box token from the supervisor for <box>: enroll again, then restart ct-agent run with the new token`. It reads no token from the file in its place.
4. To enroll the same box again, the supervisor passes the token with `--token-stdin` or `--token-fd` to `enroll`, which sends it as `box_token`.

The agent takes no token from an environment variable, since another process of the same user can read a process's environment.

### On Windows

ct-agent ships for windows/amd64 and windows/arm64 as `ct-agent-windows-<arch>.exe` (ADR 0031). It works as on macOS and Linux, with these differences:

| Topic | On Windows | Code |
|---|---|---|
| Stopping `run` | Ctrl-Break drains the run as SIGTERM does elsewhere. Go turns Ctrl-C and Ctrl-Break alike into `os.Interrupt`, so a console control handler of the agent's own, which Windows calls before Go's, takes Ctrl-Break. Ctrl-C, and closing the console, logging off and shutting down, which Go turns into `SIGTERM`, stop at once. A supervisor starts the agent with `CREATE_NEW_PROCESS_GROUP` and sends `CTRL_BREAK_EVENT` to that group: a new group ignores Ctrl-C, and the event reaches the agent alone. A second `CTRL_BREAK_EVENT` stops at once. The event reaches processes that share the sender's console; a supervisor with no console of its own attaches to the agent's with `AttachConsole` first | `cmd/ct-agent/stop_windows.go`; `cmd/ct-agent/main.go` (`watchStops`); `cmd/ct-agent/stop_test.go` |
| `--token-fd N`, `--engine-key-fd N` | `N` is the decimal value of an inherited handle, such as the read end of an anonymous pipe made inheritable. A Go supervisor sets `SysProcAttr.AdditionalInheritedHandles`; another sets `bInheritHandles` in `CreateProcess`, ideally with `PROC_THREAD_ATTRIBUTE_HANDLE_LIST` naming that handle alone | `cmd/ct-agent/secret_fd_windows.go` |
| The prompts | `enroll`, `configure`, `leave` and `uninstall` ask on the console's input buffer, `CONIN$`, in place of `/dev/tty` | `cmd/ct-agent/main.go` |
| `config.json` | Mode 0600 grants nothing on Windows. The file gets a protected access list with one entry, full access for the user who wrote it, so it inherits no entry from its folder. An administrator can still take ownership of it, as root can read a 0600 file. The folder keeps the access list it inherits from the user's profile | `internal/privfile/restrict_windows.go` |
| Hardware | The processor's name from the registry, memory from `GlobalMemoryStatusEx`, the Windows version from `RtlGetVersion` (build 22000 and later reads as Windows 11), and NVIDIA GPUs from `nvidia-smi` when it is on `PATH` | `internal/hw/hw_windows.go`; `internal/hw/hw.go` |
| Install | `install.sh` is for macOS and Linux. On Windows, the producer downloads `ct-agent-windows-<arch>.exe` and `SHA256SUMS` from `/dl/`, checks the checksum and runs `enroll` and `run` by hand, as [docs/windows.md](../windows.md) shows | `docs/windows.md` |

### The run lock file

| Property | Value | Code |
|---|---|---|
| Path | `<config path>.lock` | `internal/agent/agent.go:1023` |
| Mode | `0600`, created when missing | `internal/agent/lock_unix.go:19` |
| Lock | `flock` exclusive and non-blocking, held until `run` returns or the process ends. On Windows, `LockFileEx` exclusive and failing at once, on one byte far past the contents, since a Windows lock also stops other handles reading the bytes it covers | `internal/agent/lock_unix.go:23`, `:34`; `internal/agent/lock_windows.go` |
| Contents | The holder's process id, box name and gateway, as `PID BOX SERVER`; a reader takes up to 1024 bytes. `run` empties it when it ends. `ct-agent` before 0.1.23 wrote `PID BOX` | `internal/agent/lock_unix.go:26`, `:31-33` |
| Taken already, for the same box on the same gateway | `another ct-agent run (process <pid>) is already serving <box> from <path> and takes any new enrollment saved there, so this run ends here`, and the run returns success, so a second install command ends with exit 0 while the open run reads the new enrollment (`reload`) | `internal/agent/agent.go:1023-1026`, `:1046-1065` |
| Taken already, for another box or gateway | `another ct-agent run (process <pid>) is serving <old box> on <old gateway>. <path> now names <box> on <gateway>. To serve that, restart ct-agent:`, then the commands: `ct-agent stop`, and the installed service's restart (`launchctl kickstart -k ...` or `systemctl --user restart ct-agent.service`) or `ct-agent run`. The run fails with the code `locked`. `enroll` prints the same after it saves the configuration | `lockedOut` in `internal/agent/agent.go`; `restartText` and `restartCommands` in `internal/agent/lifecycle.go` |
| Taken already, with no gateway in the lock | As above, with `is serving <box>, and its lock file does not say on which gateway (ct-agent before 0.1.23 leaves that out)`; with no box either, `is open, and its lock file does not say which box it serves`. The open run may serve another gateway, so the run fails for the same box too | `restartText` in `internal/agent/lifecycle.go` |
| Platforms | macOS, Linux and Windows; a build for another system takes no lock | `internal/agent/lock_unix.go:1`; `internal/agent/lock_windows.go:1`; `internal/agent/lock_other.go:1-7` |

### Secrets the agent handles

| Item | Marker | Where it lives | How it travels | Code |
|---|---|---|---|---|
| Box token | **secret** | `token` in the config file, mode 0600; or, after `enroll --no-save-token`, the supervisor's own store, and the agent's memory while it runs | `Authorization: Bearer` header on the WebSocket dial; `box_token` in the redeem body when `--token-stdin` or `--token-fd` supplies it or the saved config is for the same server; the `ct-box-token:` line on standard output, once, at `enroll --no-save-token` | `internal/agent/agent.go:803-806`, `:832-834`, `:843`, `:1413` |
| Enrollment code (`CODE`) | **secret** | Command-line argument | `code` in the redeem JSON body; `X-Enroll-Code` header on each token poll, kept out of the URL | `cmd/ct-agent/main.go:251`; `internal/agent/agent.go:801`, `:932` |
| Redeem secret | **secret** | Memory only, from the redeem answer | `X-Redeem-Secret` header on each token poll | `internal/agent/agent.go:815-821`, `:932` |
| Confirmation code | sensitive, short-lived | Printed as `XXX-XXX` for the producer to type on the page | Screen only | `internal/agent/agent.go:496-502`, `:822` |

Caddy's log filter deletes `Authorization`, `X-Redeem-Secret`, `X-Enroll-Code` and a `code` query parameter from logged requests (`deploy/Caddyfile:21-35`). [6-security-privacy-and-limits.md](6-security-privacy-and-limits.md) covers the whole system's secrets.

## Timers and limits inside the agent

| Name | Value | Meaning | Code |
|---|---|---|---|
| `dialTimeout` | 15 s | WebSocket dial | `internal/agent/agent.go:65`, `:1326` |
| `welcomeTimeout` | 10 s | Send `hello` and receive `welcome` | `internal/agent/agent.go:66`, `:1346` |
| `sendTimeout` | 10 s | Each frame write while serving | `internal/agent/agent.go:67`, `:1373-1377` |
| `PingEvery` | 15 s | Heartbeat `ping` | `internal/agent/agent.go:197-199`, `:1390-1410` |
| `Silence` | 45 s | A gateway silent this long is treated as gone; the check runs at each heartbeat, so the close comes 45 to 60 s after the last frame | `internal/agent/agent.go:200-202`, `:1398-1402` |
| Reconnect delay | 1 s, doubling to a ceiling of 30 s | Resets to 1 s only after a connection that was welcomed and lasted 15 s | `internal/agent/agent.go:63`, `:73`, `:1222-1234` |
| `readLimit` | 4 MiB | Largest WebSocket message read | `internal/agent/agent.go:64`, `:1344` |
| `apiTimeout` | 30 s | Each gateway API call | `internal/agent/agent.go:68`, `:183` |
| `maxAPIBody` | 1 MiB | Gateway API answer read cap | `internal/agent/agent.go:69`, `:323` |
| `chunkSize` | 32 KiB | Passthrough read buffer, native reader buffer | `internal/agent/agent.go:72`, `:1811`; `internal/agent/ollama_native.go:977` |
| `maxEngineJSON` | 4 MiB | Read cap on engine JSON the agent parses: an `/api/show` answer, the model list (a branch the gateway does not reach), a native error answer, and a native non-streamed answer, which past the cap gets 502 `engine sent an answer ct-agent cannot read`. On the passthrough it limits the token meter's copy of a JSON answer; the passthrough forwards the whole answer whatever its size | `internal/agent/agent.go:70`, `:369`, `:1628`, `:1811-1820`, `:1858-1862`; `internal/agent/ollama_native.go:907`, `:932-941` |
| `maxSSELine` | 1 MiB | Longest line of a native stream; a longer line ends the answer with an `error` frame, `engine stopped mid-answer`. On the passthrough the token meter drops an unfinished line past this size; the passthrough forwards the stream whatever its line length | `internal/agent/agent.go:71`, `:1811-1820`, `:1874-1876`; `internal/agent/ollama_native.go:979`, `:1019-1024`, `:1033-1040` |
| `ShowWait` | 5 s | `/api/show` and the native chat check | `internal/agent/agent.go:203-205` |
| Engine dial timeout | 5 s | Engine client connect | `internal/agent/agent.go:284` |
| `probeTimeout` | 2 s | Each engine detection call | `internal/engine/engine.go:26`, `:164` |
| `PollEvery` | 2 s | Token polls during enroll | `internal/agent/agent.go:194-196` |
| `enrollWait` | 10 minutes | Token polling deadline | `internal/agent/agent.go:62`, `:878` |
| `nativeMaxTokens` | 4096 | `num_predict` when the request has no usable maximum; the gateway sets one, at most its answer cap | `internal/agent/ollama_native.go:46` |
| `DefaultKeepAlive` | 30 minutes | `run`'s default `--keep-alive` | `internal/agent/agent.go:60` |
| `refreshWait` | 30 s | A keep-alive refresh to Ollama, after a call through the passthrough | `internal/agent/keepalive.go:36` |
| Refresh window | half the keep-alive, 15 minutes by default | At most one refresh per model in it, counted from the model's last refresh, native chat or preload; for the preloaded model it ends once `/api/ps` no longer lists the model | `internal/agent/keepalive.go:52-76`; `internal/agent/warm.go:125-132` |
| `preloadWait` | 5 minutes | The preload, which Ollama answers once the model is loaded | `internal/agent/warm.go:41` |
| `loadedEvery` | 10 s | Reads of Ollama's `/api/ps` while connected; every quarter keep-alive, at least 1 s apart, when a keep-alive under 40 s keeps the preloaded model loaded | `internal/agent/warm.go:36`, `:114-117` |
| `hoursEvery` | 2 s | The longest wait between two looks at the sharing hours and the pause | `internal/agent/avail.go` |
| `PauseGrace` | 2 minutes | What a call in flight gets once the sharing hours end | `internal/agent/agent.go` |
| `psWait` | 5 s | One read of `/api/ps` | `internal/agent/warm.go:38` |

## Where the messages and the code differ

The code decides in each case.

| Message or comment says | Code does | Code |
|---|---|---|
| A missing model "is not shared until it is back" | The engine is read at start, and again when a new enrollment changes the models or the engine address, so a model that comes back stays unshared until `run` starts again or such an enrollment arrives | `internal/agent/agent.go:1092` against `:1081`, `:1087-1101` |
| The engine must be "on 127.0.0.1" | Both the address check and the dialer accept any loopback IP: `127.0.0.0/8` and `::1` | `internal/agent/agent.go:273`, `:286` |
| The package comment says Run relays the two calls to the engine | For a native model the engine receives `POST /api/chat`, and on Ollama a call through the passthrough is followed by the agent's own `POST /api/generate`, a keep-alive refresh with no prompt. On Ollama, while connected, the agent also reads `GET /api/ps` and sends the preload and the idle refreshes, each a `POST /api/generate` with no prompt. The agent accepts the two listed routes, and the gateway sends it the chat route alone, since it answers `GET /v1/models` itself | `internal/agent/agent.go:4-6` against `internal/agent/ollama_native.go:874`, `internal/agent/keepalive.go:78-106` and `internal/gateway/proxy.go:322-323` |

## Source of truth

- `cmd/ct-agent/main.go`
- `cmd/ct-agent/main_test.go`
- `internal/agent/agent.go`
- `internal/agent/ollama_native.go`
- `internal/agent/keepalive.go`
- `internal/agent/warm.go`
- `internal/agent/timing.go`
- `internal/agent/event/event.go`
- `internal/agent/lock_unix.go`
- `internal/agent/lock_other.go`
- `internal/proto/frame.go`
- `internal/engine/engine.go`
- `internal/hw/hw.go`
- `internal/hw/hw_darwin.go`
- `internal/hw/hw_linux.go`
- `internal/hw/hw_other.go`
- `internal/hw/machineid.go`
- `internal/hw/service.go`
- `go.mod`
- `deploy/Caddyfile`
- `deploy/install.sh`
- `internal/gateway/api.go`
- `internal/gateway/hub.go`
- `internal/gateway/proxy.go`

## Rescan on an interval

`ct-agent run` reads the engine's models when it starts. Most engines (vLLM, llama-server, Ollama run on its own) tell no one when their served models change, so `run` reads them again every `--rescan-every DURATION`, 30 s when the flag is left out, on every platform ([ADR 0030](../adr/0030-run-polls-the-engine-models-and-sends-them-in-a-later-hello.md)). Each tick reads the engine's `/v1/models`, or Ollama's `/api/tags`, once and shares the configured models it lists now. An engine that has not sent the whole list within 5 s (`Env.ShowWait`) counts as one that does not answer, and the next tick reads it again (`rescan` and `serve` in `internal/agent/agent.go`; `defaultRescanEvery` in `cmd/ct-agent/main.go`).

- A configured model the engine no longer lists is withdrawn. The agent refuses its calls with 400 `model not shared: <name>`, and calls already running finish.
- A configured model the engine lists again returns, with the details engine detection reads and the thinking setting `run` reads at start. On Ollama, a model that thinks, such as Qwen4, gets `think_off` on the card. When Ollama serves its native chat, the model's chats go through it with thinking off, and the log says `rescan: <name>: thinking off, through Ollama's native chat`; otherwise the log says why thinking stays on, and it stays on until the model leaves and returns or `run` restarts. A model that starts serving after `run` started gets the same.
- LM Studio can list a model in `/v1/models` whether it is loaded or not. When the engine answered `GET /api/v1/models` at start, each tick reads that list too, and a context that changed goes on the card and in the log as `rescan: <name>: context <N> (served)`.
- A model the configuration does not name stays unshared.
- When the set or a context changed, the agent sends the new card in a later `hello`. The gateway takes such a hello at most once every 10 s (`Hub.CardEvery`), so the agent waits out the rest of those 10 s after the last card first.
- With no shared model left, the box stays online with no models and the log says so; the next rescan can bring them back.
- `run` starts the same way when the engine has none of the configured models at start: it logs `<engine> at <address> has none of the shared models (<names>)`, goes online with no models, and the next rescan after a model loads shares it.
- `enroll` and `configure` save the box when the engine answers but serves no model yet. They print `<engine> serves no model yet, so the box is saved with no models served` with what happens next. `enroll` sends a card with no models; the configured models are the names `--model` gives, unchecked, or none. `configure` without `--model` keeps the configured models. `run` with no configured models goes online with none and says to name them with `configure --model`. An engine that does not answer at all still stops both commands.
- When the engine does not answer, the shared set stays as it was; the log says why once, and once more when the engine answers again.
- With `--events json`, a rescan that withdraws or shares a model writes `models_changed`. A new context alone writes none, since no event carries a context: its line stays in the log. A rescan that cannot reach the engine writes `engine_lost`, once per outage, as a call does, and the first call or rescan that reaches it again writes `engine_detected`. A model list that is late writes neither.
- A rescan that finds the same shared set and contexts sends no card and logs nothing.
- `--model all` on `enroll` or `configure` saves `"share_all": true` in `config.json`: `run` shares every model the engine lists, at start and on each rescan, and withdraws those it stops listing, even when the engine served none at enrolment. `models` still holds what the engine served then, which an agent that predates `share_all` shares instead. Every other pick saves no such choice and clears one: names given with `--model`, an answer at the "Share which model?" prompt, and model 1 taken with no terminal to ask. A `configure` that makes no pick keeps it: one with no `--model` while the engine serves no model.
- `--rescan-every` takes any Go duration of 0 or more, and 0 turns polling off; it refuses a negative value or a non-duration with the reason. It has no floor of its own: however often it ticks, the agent sends at most one card every 10 s. It is a `run` flag only, as `--keep-alive` and `--slots` are; `configure` does not save it.

## Models that run on another computer

Ollama lists cloud models beside the local ones and passes their calls on to another computer. The agent leaves such a model out when it enrolls, configures, starts and rescans, and with `--model all` ([ADR 0103](../adr/0103-a-box-shares-only-models-that-run-on-its-computer.md)). It goes by `remote_host` and `remote_model` in `/api/tags`, and on Ollama 0.18.0 or later by a tag that is `cloud` or ends in `-cloud` as well (`OllamaModel.Remote` in `internal/engine/engine.go`).

- `enroll`, `configure` and `status` print `Left out <names>: Ollama's cloud models run on another computer, and your box shares models that run on this one.` `run` logs the same at start, and a rescan logs it for a name that the last read did not have.
- `--model` with such a name ends `enroll` and `configure` with `<name> stays off your box:`, the same reason and the local models to choose from (code `model_unavailable`).
- A shared model whose name comes to stand for a cloud model is withdrawn at the next rescan, and its calls get 400 `model not shared: <name>` from the moment the list is read (`withdraw` in `internal/agent/agent.go`). The agent then asks Ollama neither to load it nor to keep it loaded (`ask` in `internal/agent/keepalive.go`).
- An Ollama that answers `/api/version` and fails to give `/api/tags` is asked once more. When that fails too, `enroll`, `configure` and `run` end with the reason, since its `/v1/models` has no mark (`listFailed` in `internal/engine/engine.go`).
- With `--json` and `--events json` the line goes to standard error, as every human line that is no report does.
