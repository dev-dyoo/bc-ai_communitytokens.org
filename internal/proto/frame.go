// Package proto defines the frames exchanged between the gateway and a producer agent.
package proto

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
)

// Frame is one message on the agent connection. T is one of:
// hello welcome req head body end error cancel ping pong loaded notice avail.
type Frame struct {
	T      string            `json:"t"`
	ID     uint64            `json:"id,omitempty"`
	Method string            `json:"m,omitempty"`
	Path   string            `json:"p,omitempty"`
	Status int               `json:"s,omitempty"`
	Header map[string]string `json:"h,omitempty"`
	Body   []byte            `json:"b,omitempty"`
	Err    string            `json:"e,omitempty"`
	Card   *Card             `json:"card,omitempty"` // hello only
	// ComputerID is the agent's keyed hash of its computer's machine id for this gateway, 64 lowercase
	// hex digits, by which the gateway counts one computer's hardware once (ADR 0076). It is on a
	// connection's first hello only, and "" when the agent has none. It stands beside the card,
	// which is saved and read as a whole, so no view of a card can show it.
	ComputerID string  `json:"computer_id,omitempty"`
	Timing     *Timing `json:"timing,omitempty"` // end only, from agents that measure it
	// Loaded names the shared models the engine has loaded, in card order; loaded only, and empty
	// when none is. The gateway keeps it in memory to route "auto" and shows it on no page.
	Loaded []string `json:"loaded,omitempty"`
	// Notice carries a gateway-to-agent update or operator message on "welcome" (advisory) or on a
	// dedicated "notice" frame (live broadcast or unsupported-version refusal before closing).
	Notice *Notice `json:"notice,omitempty"`
	// Avail says whether the box takes new work: on the first hello, where none means serving, and on
	// avail, which carries the whole state each time. A later hello never changes it.
	Avail *Avail `json:"avail,omitempty"`
	// Reason is one of the Reason constants on an error frame, when the agent ended the call for a
	// pause. The gateway then blames the box for nothing. Empty when the call failed.
	Reason string `json:"reason,omitempty"`
}

// Avail is whether a connected box takes new work.
type Avail struct {
	State  string     `json:"state"`            // StateServing or StatePaused
	Reason string     `json:"reason,omitempty"` // why it is paused: one of the Reason constants
	Until  *time.Time `json:"until,omitempty"`  // when the state changes next, in UTC, when the agent knows
	// Schedule is the weekly hours the producer set, nil when they set none. The gateway puts them on
	// the box's public card.
	Schedule *ScheduleInfo `json:"schedule,omitempty"`
}

// ScheduleInfo is a box's weekly sharing hours, on the clock of the producer's computer.
type ScheduleInfo struct {
	Spec string `json:"spec"` // as internal/schedule writes them
	Zone string `json:"zone"` // the clock's IANA zone, or its offset from UTC, such as -07:00
}

// The values of Avail.State. A gateway leaves the state as it is for any other.
const (
	StateServing = "serving"
	StatePaused  = "paused"
)

// Why a box is paused, on Avail.Reason, or why a call was ended, on Frame.Reason. A paused box with a
// reason the gateway does not know is paused all the same.
const (
	ReasonDrain    = "drain"    // the agent is stopping
	ReasonSchedule = "schedule" // the producer's sharing hours are over
	ReasonProducer = "producer" // the producer paused the box, until they resume it
)

// Notice is a gateway-to-agent message explaining an available update, an unsupported agent
// version, or another operator notice so box providers and supervisors know why a node cannot
// serve and how to update.
type Notice struct {
	Level          string `json:"level"`                     // "info", "advisory", or "required"
	Code           string `json:"code,omitempty"`            // e.g. "update_available", "unsupported_version", "gateway_notice"
	CurrentVersion string `json:"current_version,omitempty"` // agent version reported in hello
	MinVersion     string `json:"min_version,omitempty"`     // minimum supported version when enforced
	LatestVersion  string `json:"latest_version,omitempty"`  // newest published agent version
	Message        string `json:"message"`                   // human-readable explanation
	UpdateCommand  string `json:"update_command,omitempty"`  // recommended command to update
	DocsURL        string `json:"docs_url,omitempty"`        // optional release or update link
}

// Timing is the agent's own clock on one call, carried on its end frame: milliseconds from when
// the req frame arrived to when the agent sent the request to the engine, and to when the
// engine's first answer byte came. Each is a duration on the agent's clock, so the gateway's and
// the agent's clocks need not agree. A mark the agent did not take is nil; older agents send no
// Timing at all.
type Timing struct {
	EngineSentMS      *int `json:"engine_sent_ms,omitempty"`
	EngineFirstByteMS *int `json:"engine_first_byte_ms,omitempty"`
}

// Capability names reported on Card.Capabilities and exposed on /api/boxes and /_/status.
const (
	CapChat           = "chat"
	CapImages         = "images"
	CapSpeech         = "speech"
	CapTranscriptions = "transcriptions"
	CapVideos         = "videos"
)

var canonicalCapabilities = []string{CapChat, CapImages, CapSpeech, CapTranscriptions, CapVideos}

// ValidVideoJobPath reports whether path is an async video job status (/v1/videos/{id}) or
// content download (/v1/videos/{id}/content) route with a safe single-segment job ID.
func ValidVideoJobPath(path string) (jobID string, isContent, ok bool) {
	rest, cut := strings.CutPrefix(path, "/v1/videos/")
	if !cut || rest == "" {
		return "", false, false
	}
	if id, hasContent := strings.CutSuffix(rest, "/content"); hasContent {
		if !validVideoJobID(id) {
			return "", false, false
		}
		return id, true, true
	}
	if !validVideoJobID(rest) {
		return "", false, false
	}
	return rest, false, true
}

// IsVideoJobRead reports whether f is a request that reads a video job the box has taken: its status
// or its file. A paused box still answers one.
func (f Frame) IsVideoJobRead() bool {
	_, _, ok := ValidVideoJobPath(f.Path)
	return ok && f.Method == http.MethodGet
}

func validVideoJobID(id string) bool {
	if len(id) < 1 || len(id) > 128 {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		isAlphaNum := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
		if i == 0 && !isAlphaNum {
			return false
		}
		if !isAlphaNum && c != '-' && c != '_' && c != '.' {
			return false
		}
	}
	return !strings.Contains(id, "..")
}

// NormalizeCapabilities keeps only the known capability names, deduplicated in canonical order.
// Returns nil when none are present so omitempty stays clean on the wire.
func NormalizeCapabilities(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(in))
	for _, c := range in {
		seen[strings.ToLower(strings.TrimSpace(c))] = true
	}
	var out []string
	for _, c := range canonicalCapabilities {
		if seen[c] {
			out = append(out, c)
		}
	}
	return out
}

// Card describes a producer's computer, engine and shared models.
type Card struct {
	Hostname     string
	Hardware     Hardware
	Engine       EngineInfo
	Models       []Model
	AgentVersion string
	// Slots caps concurrent calls the gateway relays to this box (1 to Hub.Slots). 0 uses the
	// gateway's default.
	Slots int `json:"slots,omitempty"`
	// Capabilities lists the OpenAI endpoints this box's engine serves (chat, images, speech,
	// transcriptions). Empty from older agents.
	Capabilities []string `json:"capabilities,omitempty"`
	// AllowTools reports whether the producer opted into forwarding client-side OpenAI tool-calling
	// fields (tools, tool_choice, functions, function_call). Default false on ct-agent 0.1.8+.
	AllowTools bool `json:"allow_tools,omitempty"`
	// VouchedOnly reports whether the producer restricts callers to peer-vouched keys or active
	// enrolled box owners. Default false (open to every valid key).
	VouchedOnly bool `json:"vouched_only,omitempty"`
	// Schedule is the box's sharing hours on the card the gateway stores, from Avail.Schedule. An
	// agent sends none here, and the gateway drops one that comes.
	Schedule *ScheduleInfo `json:"schedule,omitempty"`
}

type Hardware struct {
	Chip               string
	MemoryGB           int
	GPU                string
	GPUCores           int
	OS                 string
	Arch               string
	MemoryArchitecture string `json:"memory_architecture,omitempty"` // "unified" or "discrete"
	GPUVendor          string `json:"gpu_vendor,omitempty"`          // "apple", "nvidia", "amd", "intel"
	GPUCount           int    `json:"gpu_count,omitempty"`           // number of detected GPUs
	GPUVRAMGB          int    `json:"gpu_vram_gb,omitempty"`         // total discrete GPU VRAM in GB
	GPUAllocatableGB   int    `json:"gpu_allocatable_gb,omitempty"`  // detected GPU memory limit in GB: discrete VRAM, or the limit a Mac's owner set; 0 when none was
}

// nvidiaErrors open the lines nvidia-smi prints in place of a list of GPUs.
var nvidiaErrors = []string{"no devices were found", "nvidia-smi has failed", "failed to initialize nvml", "nvml library version",
	"unable to determine the device handle"}

// NVIDIAError reports whether a line of nvidia-smi's output is one of its errors in place of a GPU.
// Agents up to 0.1.21 sent such a line on the card as a GPU's name.
func NVIDIAError(line string) bool {
	line = strings.ToLower(strings.TrimSpace(line))
	return slices.ContainsFunc(nvidiaErrors, func(e string) bool { return strings.HasPrefix(line, e) })
}

// The values of EngineInfo.Name that detection gives. A server that names itself in its Server
// header keeps that name.
const (
	EngineOllama   = "Ollama"
	EngineLMStudio = "LM Studio"
	EngineVLLM     = "vLLM"
	EngineLlama    = "llama.cpp llama-server"
	EngineStrata   = "Strata"
	EngineGeneric  = "OpenAI-compatible server"
)

type EngineInfo struct {
	Name    string // one of the Engine constants, or a server's own name
	Version string
	BaseURL string
}

type Model struct {
	Name         string
	Parameters   string
	Quantization string
	// ContextLength is the context the engine serves the model with when the agent can read it,
	// otherwise the model's maximum; ContextLabel says which ("served" or "model maximum"), and is
	// empty when ContextLength is 0.
	ContextLength int
	ContextLabel  string `json:"context_label,omitempty"`
	// ThinkOff holds JSON fields the gateway merges into a chat request for this model when the
	// caller does not ask for thinking, e.g. {"think":false} for Qwen4 on Ollama. On
	// Ollama the agent serves such a model through its native chat with thinking off.
	ThinkOff json.RawMessage `json:"think_off,omitempty"`
	// ThinkSwitch is what turns this model's thinking off on an engine other than Ollama, as the
	// agent found it by asking the engine: one of the Switch constants. Empty, or a value the
	// gateway does not know, means nobody knows; the gateway then goes by the engine and the name.
	ThinkSwitch string `json:"think_switch,omitempty"`
}

// The values of Model.ThinkSwitch.
const (
	SwitchEnableThinking = "enable_thinking" // the chat template reads the variable enable_thinking
	SwitchThinking       = "thinking"        // the chat template reads the variable thinking
	SwitchEffort         = "effort"          // the engine reads reasoning_effort "none"
	SwitchNone           = "none"            // the model has no switch: it never reasons, or the agent cannot tell that it always does
	SwitchAlways         = "always"          // the model reasons on every call and has no switch
)

// ModelKeyOnce reports whether a chat request body is a JSON object with at most one top-level key
// that matches "model" without regard to case, spelled exactly "model". Ollama decodes keys
// without regard to case and keeps the last value, while the gateway and the agent check the exact
// key; a second spelling, or the key twice, could otherwise run a model neither check saw. Both
// refuse such a body with 400 `request must name the model once, as "model"`.
func ModelKeyOnce(b []byte) bool {
	dec := json.NewDecoder(bytes.NewReader(b))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return false
	}
	n := 0
	for dec.More() {
		t, err := dec.Token()
		if err != nil {
			return false
		}
		if k, _ := t.(string); strings.EqualFold(k, "model") { // the folding encoding/json uses
			if k != "model" {
				return false
			}
			n++
		}
		var skip json.RawMessage
		if err := dec.Decode(&skip); err != nil {
			return false
		}
	}
	return n <= 1
}

// MultipartModel inspects a multipart/form-data body without mutating it, returning the single
// "model" form field and verifying a non-empty "file" part is present. Both the gateway and the
// agent call it before forwarding POST /v1/audio/transcriptions.
func MultipartModel(contentType string, body []byte) (string, error) {
	mt, params, err := mime.ParseMediaType(contentType)
	if err != nil || mt != "multipart/form-data" || params["boundary"] == "" {
		return "", errors.New("request must be multipart/form-data with a boundary")
	}
	const maxModelBytes = 512
	mr := multipart.NewReader(bytes.NewReader(body), params["boundary"])
	var model string
	var seenPart, seenModel, hasFile bool
	for {
		p, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", errors.New("malformed multipart request")
		}
		seenPart = true
		name := p.FormName()
		switch {
		case strings.EqualFold(name, "model"):
			if name != "model" || seenModel {
				_ = p.Close()
				return "", errors.New(`request must name the model once, as "model"`)
			}
			b, rerr := io.ReadAll(io.LimitReader(p, maxModelBytes+1))
			_ = p.Close()
			if rerr != nil {
				return "", errors.New("malformed multipart request")
			}
			if len(b) > maxModelBytes {
				return "", errors.New("model name too long")
			}
			model = strings.TrimSpace(string(b))
			seenModel = true
		case name == "file":
			var one [1]byte
			n, rerr := p.Read(one[:])
			_ = p.Close()
			if rerr != nil && !errors.Is(rerr, io.EOF) {
				return "", errors.New("malformed multipart request")
			}
			if n > 0 {
				hasFile = true
			}
		default:
			_ = p.Close()
		}
	}
	if !seenPart {
		return "", errors.New("malformed multipart request")
	}
	if model == "" {
		return "", errors.New("model is required")
	}
	if !hasFile {
		return "", errors.New("file is required")
	}
	return model, nil
}

// wire holds the websocket send and receive bodies that Codec and ToolCodec share: one JSON text
// message per frame, writes serialized.
type wire struct {
	conn *websocket.Conn
	mu   sync.Mutex
}

func (w *wire) send(ctx context.Context, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.conn.Write(ctx, websocket.MessageText, b)
}

func (w *wire) recv(ctx context.Context) ([]byte, error) {
	_, b, err := w.conn.Read(ctx)
	return b, err
}

// Codec sends and receives Frames as JSON text messages over a websocket.
type Codec struct{ w wire }

func NewCodec(c *websocket.Conn) *Codec { return &Codec{w: wire{conn: c}} }

// Send writes one frame. It is safe for concurrent use.
func (c *Codec) Send(ctx context.Context, f Frame) error { return c.w.send(ctx, f) }

// Recv reads the next frame. Only one goroutine should call it at a time.
func (c *Codec) Recv(ctx context.Context) (Frame, error) {
	b, err := c.w.recv(ctx)
	if err != nil {
		return Frame{}, err
	}
	return DecodeFrame(b)
}

// DecodeFrame decodes one websocket message. The other side may run modified code, so the message
// is untrusted: a malformed one is an error, and the receiver closes the connection.
func DecodeFrame(b []byte) (Frame, error) {
	var f Frame
	err := json.Unmarshal(b, &f)
	return f, err
}

// RetryAfter returns value, a Retry-After header, when status is 503 or 429 and value is whole
// seconds (RFC 9110 delta-seconds) of at most 10 digits, and "" otherwise (#298). The agent copies
// it into a head frame, and the gateway reads it from one; an HTTP date stays out of both.
func RetryAfter(status int, value string) string {
	if status != http.StatusServiceUnavailable && status != http.StatusTooManyRequests {
		return ""
	}
	if value == "" || len(value) > 10 || strings.Trim(value, "0123456789") != "" {
		return ""
	}
	return value
}
