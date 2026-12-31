// Package engine detects a local Ollama, LM Studio, vLLM or llama.cpp llama-server and lists its
// models.
package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/past5/communitytokens.org/internal/proto"
)

const (
	OllamaURL    = "http://127.0.0.1:11434"
	LMStudioURL  = "http://127.0.0.1:1234"
	VLLMURL      = "http://127.0.0.1:8000"
	LlamaURL     = "http://127.0.0.1:8080"
	probeTimeout = 2 * time.Second
)

// The names an OpenAI-shaped server can take.
const (
	NameLMStudio = proto.EngineLMStudio
	NameVLLM     = proto.EngineVLLM
	NameLlama    = proto.EngineLlama
	NameStrata   = proto.EngineStrata
	NameGeneric  = proto.EngineGeneric
)

// Detected is one engine found during discovery, with its model list and whether it currently has
// a model loaded or serving. Remote names the models Ollama lists and another computer answers for
// (OllamaModel.Remote): Models holds none of them (ADR 0103).
type Detected struct {
	Info      proto.EngineInfo
	Models    []proto.Model
	HasLoaded bool
	Remote    []string
}

// keyContext is the context key under which WithKey stores the engine key.
type keyContext struct{}

// WithKey returns ctx carrying key, which every detection request made with the returned context
// sends to the engine as "Authorization: Bearer key" (ADR 0022). An empty key sends no header.
// Only DetectAt reads it: DetectAll and Detect scan the usual ports of engines nobody named, and
// a key is for the one engine its producer named.
func WithKey(ctx context.Context, key string) context.Context {
	return context.WithValue(ctx, keyContext{}, key)
}

// SetKey sets req's Authorization header to the engine key ctx carries, if any.
func SetKey(ctx context.Context, req *http.Request) {
	if k, _ := ctx.Value(keyContext{}).(string); k != "" {
		req.Header.Set("Authorization", "Bearer "+k)
	}
}

// DetectAll probes Ollama (11434), LM Studio (1234), vLLM (8000) and llama-server / OpenAI-compatible
// servers (8080) concurrently and returns every answering engine in port order.
func DetectAll(ctx context.Context) ([]Detected, error) {
	ctx = WithKey(ctx, "")
	return detectAll(ctx, OllamaURL, LMStudioURL, VLLMURL, LlamaURL)
}

// Detect probes Ollama (11434), LM Studio (1234), vLLM (8000) and llama-server (8080), in that
// order, on their default loopback ports and takes the first that answers.
func Detect(ctx context.Context) (proto.EngineInfo, []proto.Model, error) {
	ctx = WithKey(ctx, "")
	return detect(ctx, OllamaURL, LMStudioURL, VLLMURL, LlamaURL)
}

// DetectAt is Look's engine and models.
func DetectAt(ctx context.Context, base string) (proto.EngineInfo, []proto.Model, error) {
	d, err := Look(ctx, base)
	return d.Info, d.Models, err
}

// Look probes base, the engine address a producer's agent was enrolled with, as Ollama and
// then as an OpenAI-shaped server. A server that none of the replies names is LM Studio on its
// own port (1234) and an OpenAI-compatible server anywhere else. An Ollama that fails to give its
// own list is an error: its OpenAI-shaped list has no mark for a cloud model (ADR 0103).
func Look(ctx context.Context, base string) (Detected, error) {
	d, oerr := detectOllama(ctx, base)
	if oerr == nil || errors.Is(oerr, errOllamaList) {
		return d, oerr
	}
	fallback := NameGeneric
	if strings.HasSuffix(strings.TrimSuffix(base, "/"), ":1234") {
		fallback = NameLMStudio
	}
	info, models, oaerr := detectOpenAI(ctx, base, fallback)
	if oaerr == nil {
		return Detected{Info: info, Models: models, HasLoaded: len(models) > 0}, nil
	}
	return Detected{}, fmt.Errorf("no engine answers at %s: as Ollama (%w); as an OpenAI-compatible server (%w)", base, oerr, oaerr)
}

// NoEngineError says in plain words that no model server answered. The four probe errors stay in
// Causes and on the Unwrap chain for a caller that wants the detail; Error never prints them.
type NoEngineError struct {
	Looked string
	Causes []error
}

func (e *NoEngineError) Error() string {
	return "no AI model is running on this computer.\n" +
		"Start Ollama, LM Studio, vLLM or llama.cpp's llama-server with a model, then run this command again.\n" +
		"(Looked for " + e.Looked + ".)"
}

func (e *NoEngineError) Unwrap() []error { return e.Causes }

func detect(ctx context.Context, ollamaURL, lmURL, vllmURL, llamaURL string) (proto.EngineInfo, []proto.Model, error) {
	found, err := detectAll(ctx, ollamaURL, lmURL, vllmURL, llamaURL)
	if err != nil {
		return proto.EngineInfo{}, nil, err
	}
	return found[0].Info, found[0].Models, nil
}

func detectAll(ctx context.Context, ollamaURL, lmURL, vllmURL, llamaURL string) ([]Detected, error) {
	type result struct {
		det Detected
		err error
	}
	results := make([]result, 4)
	var wg sync.WaitGroup
	wg.Add(4)
	go func() {
		defer wg.Done()
		d, err := detectOllama(ctx, ollamaURL)
		results[0] = result{d, err}
	}()
	go func() {
		defer wg.Done()
		info, models, err := detectOpenAI(ctx, lmURL, NameLMStudio)
		results[1] = result{Detected{Info: info, Models: models, HasLoaded: len(models) > 0}, err}
	}()
	go func() {
		defer wg.Done()
		info, models, err := detectOpenAI(ctx, vllmURL, NameGeneric)
		results[2] = result{Detected{Info: info, Models: models, HasLoaded: len(models) > 0}, err}
	}()
	go func() {
		defer wg.Done()
		info, models, err := detectOpenAI(ctx, llamaURL, NameGeneric)
		results[3] = result{Detected{Info: info, Models: models, HasLoaded: len(models) > 0}, err}
	}()
	wg.Wait()

	var found []Detected
	for _, r := range results {
		if r.err == nil {
			found = append(found, r.det)
		}
	}
	if len(found) > 0 {
		return found, nil
	}
	port := func(u string) string { return u[strings.LastIndex(u, ":")+1:] }
	return nil, &NoEngineError{
		Looked: fmt.Sprintf("Ollama on port %s, LM Studio on %s, vLLM on %s, llama-server on %s",
			port(ollamaURL), port(lmURL), port(vllmURL), port(llamaURL)),
		Causes: []error{
			fmt.Errorf("looking for Ollama at %s: %w", strings.TrimPrefix(ollamaURL, "http://"), results[0].err),
			fmt.Errorf("looking for LM Studio at %s: %w", strings.TrimPrefix(lmURL, "http://"), results[1].err),
			fmt.Errorf("looking for vLLM at %s: %w", strings.TrimPrefix(vllmURL, "http://"), results[2].err),
			fmt.Errorf("looking for llama-server at %s: %w", strings.TrimPrefix(llamaURL, "http://"), results[3].err),
		},
	}
}

// get fetches path under base and decodes JSON into out, within the probe timeout.
func get(ctx context.Context, base, path string, out any) error {
	_, err := doWithHeader(ctx, http.MethodGet, base+path, nil, out)
	return err
}

func do(ctx context.Context, method, url string, body io.Reader, out any) error {
	_, err := doWithHeader(ctx, method, url, body, out)
	return err
}

// statusError is an engine's answer other than 200.
type statusError struct {
	url  string
	code int
}

func (e *statusError) Error() string { return fmt.Sprintf("%s: status %d", e.url, e.code) }

// errOllamaList is what detectOllama says of a server that gave a version and then no list.
var errOllamaList = errors.New("it answers as Ollama and did not give its model list")

// listFailed reports whether err says that the server has a list and could not give it: no answer,
// half of one, none in time, or a status of 500 or more. Any other answer is another engine's.
func listFailed(err error) bool {
	var status *statusError
	if errors.As(err, &status) {
		return status.code >= http.StatusInternalServerError
	}
	var unanswered *url.Error
	return errors.As(err, &unanswered) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, io.ErrUnexpectedEOF)
}

func doWithHeader(ctx context.Context, method, url string, body io.Reader, out any) (http.Header, error) {
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, url, body)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	SetKey(ctx, req)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return resp.Header, &statusError{url, resp.StatusCode}
	}
	return resp.Header, json.NewDecoder(resp.Body).Decode(out)
}

// OllamaModel is one entry of Ollama's GET /api/tags.
type OllamaModel struct {
	Name        string `json:"name"`
	RemoteModel string `json:"remote_model"` // the model's name on the other computer
	RemoteHost  string `json:"remote_host"`  // the address Ollama passes its calls on to
	Details     struct {
		ParameterSize     string `json:"parameter_size"`
		QuantizationLevel string `json:"quantization_level"`
		ContextLength     int    `json:"context_length"`
	} `json:"details"`
}

// Remote reports whether an Ollama of this version passes the model's calls on to another computer
// (ADR 0103). Its list marks such a model from 0.12.0 on, whatever the model's name. From 0.18.0
// Ollama also passes on every call whose model has the tag "cloud" or a tag that ends in "-cloud",
// marked or not (parseSourceSuffix, internal/modelref/modelref.go).
func (m OllamaModel) Remote(version string) bool {
	tag := strings.ToLower(m.Name[strings.LastIndex(m.Name, ":")+1:])
	tagged := strings.Contains(m.Name, ":") && !strings.Contains(tag, "/") && (tag == "cloud" || strings.HasSuffix(tag, "-cloud"))
	return m.RemoteHost != "" || m.RemoteModel != "" || tagged && AtLeast(version, 0, 18, 0)
}

// AtLeast reports whether version, as an engine names its release, is major.minor.patch or later.
// It is false for a version it cannot read.
func AtLeast(version string, major, minor, patch int) bool {
	version, _, _ = strings.Cut(version, "-") // a release candidate counts as its release
	var got [3]int
	parts := strings.Split(version, ".")
	if len(parts) != len(got) {
		return false
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil {
			return false
		}
		got[i] = n
	}
	return slices.Compare(got[:], []int{major, minor, patch}) >= 0
}

// detectOllama reads the version, the model list and each model's /api/show. Models currently
// loaded in /api/ps are placed ahead of unloaded models so the default choice prefers an active
// model. A model another computer answers for goes to Remote alone. A field neither /api/tags nor
// /api/show gives stays empty: the card shows only what the engine says.
func detectOllama(ctx context.Context, base string) (Detected, error) {
	var ver struct {
		Version string `json:"version"`
	}
	if err := get(ctx, base, "/api/version", &ver); err != nil {
		return Detected{}, err
	}
	if ver.Version == "" { // some other server on Ollama's port
		return Detected{}, errors.New("no version in the /api/version reply")
	}
	var tags struct {
		Models []OllamaModel `json:"models"`
	}
	err := get(ctx, base, "/api/tags", &tags)
	if listFailed(err) { // once more: an Ollama that is waking may be slow the first time
		err = get(ctx, base, "/api/tags", &tags)
	}
	if listFailed(err) {
		return Detected{}, fmt.Errorf("%s: %w: %w", base, errOllamaList, err)
	}
	if err != nil {
		return Detected{}, err
	}
	loadedCtx, loadedNames := loadedModels(ctx, base)
	active := make([]proto.Model, 0, len(tags.Models))
	idle := make([]proto.Model, 0, len(tags.Models))
	var remote []string
	for _, t := range tags.Models {
		if t.Remote(ver.Version) { // before /api/show, which Ollama would pass on as well
			remote = append(remote, t.Name)
			continue
		}
		m := proto.Model{
			Name:          t.Name,
			Parameters:    t.Details.ParameterSize,
			Quantization:  t.Details.QuantizationLevel,
			ContextLength: t.Details.ContextLength,
		}
		served := 0
		if show, ok := showModel(ctx, base, t.Name); ok {
			// /api/tags leaves these empty for some builds (Qwen4's MLX nvfp4 on 0.40.21); /api/show has them.
			if n := contextLength(show.ModelInfo); n > 0 {
				m.ContextLength = n
			}
			if m.Parameters == "" {
				m.Parameters = show.Details.ParameterSize
			}
			if m.Parameters == "" {
				m.Parameters = parameterCount(show.ModelInfo)
			}
			if m.Quantization == "" {
				m.Quantization = show.Details.QuantizationLevel
			}
			served = NumCtx(show.Parameters)
		}
		if served == 0 {
			served = loadedCtx[t.Name]
		}
		switch {
		case served > 0:
			m.ContextLength, m.ContextLabel = served, ContextServed
		case m.ContextLength > 0:
			m.ContextLabel = ContextMaximum
		}
		if loadedNames[t.Name] {
			active = append(active, m)
		} else {
			idle = append(idle, m)
		}
	}
	return Detected{Info: proto.EngineInfo{Name: proto.EngineOllama, Version: ver.Version, BaseURL: base},
		Models: append(active, idle...), HasLoaded: len(active) > 0, Remote: remote}, nil
}

// The labels of a model's ContextLength.
const (
	ContextServed  = "served"        // the context the engine serves the model with
	ContextMaximum = "model maximum" // the longest context the model takes; the engine may serve less
)

// loadedModels reads /api/ps: the context each loaded model was loaded with, and the set of
// loaded model names. Both are empty when Ollama does not say (an older Ollama, or nothing loaded).
func loadedModels(ctx context.Context, base string) (map[string]int, map[string]bool) {
	var ps struct {
		Models []struct {
			Name          string          `json:"name"`
			Model         string          `json:"model"`
			ContextLength json.RawMessage `json:"context_length"`
		} `json:"models"`
	}
	ctxs := map[string]int{}
	names := map[string]bool{}
	if get(ctx, base, "/api/ps", &ps) != nil {
		return ctxs, names
	}
	for _, m := range ps.Models {
		n := wholeNumber(m.ContextLength)
		for _, name := range []string{m.Model, m.Name} {
			if name != "" {
				names[name] = true
				if n > 0 {
					ctxs[name] = n
				}
			}
		}
	}
	return ctxs, names
}

// NumCtx reads num_ctx from /api/show's parameters, which Ollama writes one per line as
// "name<spaces>value"; the last one wins, as Ollama applies them. 0 when it is not set.
func NumCtx(params string) int {
	n := 0
	for _, line := range strings.Split(params, "\n") {
		f := strings.Fields(line)
		if len(f) == 2 && f[0] == "num_ctx" {
			v, err := strconv.Atoi(f[1])
			if err != nil || v <= 0 {
				v = 0
			}
			n = v
		}
	}
	return n
}

type ollamaShow struct {
	Details struct {
		ParameterSize     string `json:"parameter_size"`
		QuantizationLevel string `json:"quantization_level"`
	} `json:"details"`
	ModelInfo  map[string]json.RawMessage `json:"model_info"`
	Parameters string                     `json:"parameters"`
}

// showModel asks /api/show about one model. ok is false when the call fails.
func showModel(ctx context.Context, base, name string) (ollamaShow, bool) {
	reqBody, _ := json.Marshal(map[string]string{"model": name})
	var show ollamaShow
	err := do(ctx, http.MethodPost, base+"/api/show", strings.NewReader(string(reqBody)), &show)
	return show, err == nil
}

// contextLength reads model_info's "<general.architecture>.context_length". Without an
// architecture it takes a context_length key only when there is exactly one; otherwise 0.
func contextLength(mi map[string]json.RawMessage) int {
	var arch string
	if json.Unmarshal(mi["general.architecture"], &arch) == nil && arch != "" {
		return wholeNumber(mi[arch+".context_length"])
	}
	n, found := 0, 0
	for k, v := range mi {
		if strings.HasSuffix(k, ".context_length") {
			n, found = wholeNumber(v), found+1
		}
	}
	if found != 1 {
		return 0
	}
	return n
}

// wholeNumber is raw as a positive int, or 0 when it is anything else.
func wholeNumber(raw json.RawMessage) int {
	var n int64
	if json.Unmarshal(raw, &n) != nil || n <= 0 || n > math.MaxInt32 {
		return 0
	}
	return int(n)
}

// parameterCount writes model_info's general.parameter_count as Ollama writes parameter_size:
// 56.8B, 494.03M, 135K. "" when there is no positive whole count.
func parameterCount(mi map[string]json.RawMessage) string {
	var n uint64
	if json.Unmarshal(mi["general.parameter_count"], &n) != nil || n == 0 {
		return ""
	}
	whole := func(f float64) bool { return f == math.Floor(f) }
	switch f := float64(n); {
	case n >= 1e9:
		if f /= 1e9; whole(f) {
			return fmt.Sprintf("%.0fB", f)
		}
		return fmt.Sprintf("%.1fB", f)
	case n >= 1e6:
		if f /= 1e6; whole(f) {
			return fmt.Sprintf("%.0fM", f)
		}
		return fmt.Sprintf("%.2fM", f)
	case n >= 1e3:
		return fmt.Sprintf("%.0fK", f/1e3)
	}
	return strconv.FormatUint(n, 10)
}

// detectOpenAI lists the models of an OpenAI-shaped server from /v1/models and names it from its
// own replies. fallback names a server none of them identifies.
//
// The reply shapes, from the engines' own documentation and source:
//
//	vLLM (vllm-project/vllm): GET /version is {"version": ...} (vllm/entrypoints/serve/
//	instrumentator/basic.py); each /v1/models entry is a ModelCard with "owned_by": "vllm" and
//	"max_model_len", the context the server runs the model with (vllm/entrypoints/openai/protocol.py).
//	llama-server (ggml-org/llama.cpp, tools/server/README.md): each /v1/models entry has
//	"owned_by": "llamacpp"; GET /props has default_generation_settings.n_ctx, the context the
//	server runs with, and model_path.
//	LM Studio: /v1/models gives no context; ListedContexts reads it from LM Studio's own list.
func detectOpenAI(ctx context.Context, base, fallback string) (proto.EngineInfo, []proto.Model, error) {
	var list struct {
		Data []struct {
			ID               string `json:"id"`
			OwnedBy          string `json:"owned_by"`
			MaxModelLen      int    `json:"max_model_len"`
			ContextLength    int    `json:"context_length"`
			MaxContextLength int    `json:"max_context_length"`
		} `json:"data"`
	}
	hdr, err := doWithHeader(ctx, http.MethodGet, base+"/v1/models", nil, &list)
	if err != nil {
		return proto.EngineInfo{}, nil, err
	}
	if list.Data == nil {
		return proto.EngineInfo{}, nil, errors.New("no model list in /v1/models reply")
	}
	info := proto.EngineInfo{Name: fallback, BaseURL: base}
	ownedBy := ""
	if len(list.Data) > 0 {
		ownedBy = list.Data[0].OwnedBy
	}
	servedCtx := 0
	lowerOwned := strings.ToLower(ownedBy)
	switch {
	case lowerOwned == "vllm":
		info.Name = NameVLLM
		var ver struct {
			Version string `json:"version"`
		}
		if get(ctx, base, "/version", &ver) == nil {
			info.Version = ver.Version
		}
	case lowerOwned == "llamacpp":
		info.Name = NameLlama
		var props struct {
			Settings struct {
				NCtx int `json:"n_ctx"`
			} `json:"default_generation_settings"`
		}
		if get(ctx, base, "/props", &props) == nil && props.Settings.NCtx > 0 {
			servedCtx = props.Settings.NCtx
		}
	case strings.Contains(lowerOwned, "strata"):
		info.Name = NameStrata
		var ver struct {
			Version string `json:"version"`
		}
		if get(ctx, base, "/version", &ver) == nil {
			info.Version = ver.Version
		}
	default:
		if name, ver := parseServerHeader(hdr.Get("Server")); name != "" {
			info.Name = name
			info.Version = ver
		}
	}
	contexts := ListedContexts(ctx, info)
	models := make([]proto.Model, 0, len(list.Data))
	for _, d := range list.Data {
		m := proto.Model{Name: d.ID}
		n := servedCtx
		if n <= 0 {
			switch {
			case d.MaxModelLen > 0:
				n = d.MaxModelLen
			case d.ContextLength > 0:
				n = d.ContextLength
			case d.MaxContextLength > 0:
				n = d.MaxContextLength
			}
		}
		if n > 0 {
			m.ContextLength, m.ContextLabel = n, ContextServed
		}
		if c, ok := contexts[d.ID]; ok {
			m.ContextLength, m.ContextLabel = c.Length, c.Label
		}
		models = append(models, m)
	}
	return info, models, nil
}

// Context is a model's context and what the figure is, ContextServed or ContextMaximum.
type Context struct {
	Length int
	Label  string
}

// ListedContexts reads the context of each model in LM Studio's own list, GET /api/v1/models
// (lmstudio.ai/docs/developer/rest/list), by the model's key and by the id of each loaded instance:
// what the instance runs with, the smallest when several are loaded, else the model's maximum. It
// loads no model. A server no reply names is asked too, since it can be LM Studio on another port.
// The answer is nil when the engine has no such list.
func ListedContexts(ctx context.Context, info proto.EngineInfo) map[string]Context {
	switch info.Name {
	case proto.EngineOllama, NameVLLM, NameLlama, NameStrata:
		return nil
	}
	var list struct {
		Models []struct {
			Key       string          `json:"key"`
			Max       json.RawMessage `json:"max_context_length"`
			Instances []struct {
				ID     string `json:"id"`
				Config struct {
					ContextLength json.RawMessage `json:"context_length"`
				} `json:"config"`
			} `json:"loaded_instances"`
		} `json:"models"`
	}
	if get(ctx, info.BaseURL, "/api/v1/models", &list) != nil || list.Models == nil {
		return nil
	}
	contexts := map[string]Context{}
	for _, m := range list.Models {
		c := Context{wholeNumber(m.Max), ContextMaximum}
		names := []string{m.Key}
		for _, i := range m.Instances {
			names = append(names, i.ID)
			if n := wholeNumber(i.Config.ContextLength); n > 0 && (c.Label == ContextMaximum || n < c.Length) {
				c = Context{n, ContextServed}
			}
		}
		if c.Length == 0 {
			continue
		}
		for _, name := range names {
			contexts[name] = c
		}
	}
	return contexts
}

// genericHTTPServers are common HTTP runtimes or proxies whose Server header names the web
// framework rather than the model engine behind it.
var genericHTTPServers = map[string]bool{
	"aiohttp": true, "apache": true, "caddy": true, "cloudflare": true, "daphne": true,
	"envoy": true, "go": true, "go-http-client": true, "gunicorn": true, "haproxy": true,
	"hypercorn": true, "nginx": true, "openresty": true, "python": true, "traefik": true,
	"uvicorn": true, "waitress": true, "werkzeug": true,
}

// parseServerHeader reads an RFC 9110 product/version token (such as "Warden/0.3.0" or
// "Strata/1.2.0") from an HTTP Server header, ignoring generic HTTP runtimes.
func parseServerHeader(raw string) (name, version string) {
	fields := strings.Fields(raw)
	if len(fields) == 0 {
		return "", ""
	}
	prod, ver, ok := strings.Cut(fields[0], "/")
	if !ok || prod == "" || len(prod) > 40 || len(ver) > 40 {
		return "", ""
	}
	if genericHTTPServers[strings.ToLower(prod)] {
		return "", ""
	}
	return prod, ver
}

var capabilityEndpoints = []struct {
	cap  string
	path string
}{
	{proto.CapChat, "/v1/chat/completions"},
	{proto.CapImages, "/v1/images/generations"},
	{proto.CapSpeech, "/v1/audio/speech"},
	{proto.CapTranscriptions, "/v1/audio/transcriptions"},
	{proto.CapVideos, "/v1/videos"},
}

// ProbeCapabilities dynamically checks which OpenAI-compatible endpoints the engine at
// info.BaseURL serves without running inference. Ollama exposes chat completions only. Other
// OpenAI-compatible servers are checked via GET /openapi.json, then lightweight OPTIONS probes
// (with a wildcard-CORS control check), falling back to a 1-byte malformed JSON POST probe only
// when OPTIONS is unsupported (501) or answered by a catch-all CORS handler.
func ProbeCapabilities(ctx context.Context, client *http.Client, info proto.EngineInfo) []string {
	if info.Name == proto.EngineOllama {
		return []string{proto.CapChat}
	}
	base := strings.TrimSuffix(info.BaseURL, "/")
	if base == "" {
		return nil
	}
	if client == nil {
		client = http.DefaultClient
	}
	if caps := probeOpenAPI(ctx, client, base); len(caps) > 0 {
		return caps
	}
	if caps, conclusive := probeOptions(ctx, client, base); conclusive {
		return caps
	}
	return probeInvalidPost(ctx, client, base)
}

func probeOpenAPI(ctx context.Context, client *http.Client, base string) []string {
	pctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(pctx, http.MethodGet, base+"/openapi.json", nil)
	if err != nil {
		return nil
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return nil
	}
	var spec struct {
		Paths map[string]json.RawMessage `json:"paths"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&spec) != nil || len(spec.Paths) == 0 {
		return nil
	}
	var caps []string
	for _, ep := range capabilityEndpoints {
		if _, ok := spec.Paths[ep.path]; ok {
			caps = append(caps, ep.cap)
		}
	}
	return proto.NormalizeCapabilities(caps)
}

func probeOptions(ctx context.Context, client *http.Client, base string) ([]string, bool) {
	doOpt := func(path string) (int, string, error) {
		pctx, cancel := context.WithTimeout(ctx, probeTimeout)
		defer cancel()
		req, err := http.NewRequestWithContext(pctx, http.MethodOptions, base+path, nil)
		if err != nil {
			return 0, "", err
		}
		resp, err := client.Do(req)
		if err != nil {
			return 0, "", err
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
		return resp.StatusCode, resp.Header.Get("Allow"), nil
	}
	var caps []string
	var ok2xx []string
	saw501 := false
	for _, ep := range capabilityEndpoints {
		status, allow, err := doOpt(ep.path)
		if err != nil {
			return nil, false
		}
		switch status {
		case http.StatusMethodNotAllowed:
			if allow == "" || strings.Contains(strings.ToUpper(allow), "POST") {
				caps = append(caps, ep.cap)
			}
		case http.StatusOK, http.StatusNoContent:
			ok2xx = append(ok2xx, ep.cap)
		case http.StatusNotImplemented:
			saw501 = true
		}
	}
	if saw501 || (len(caps) == 0 && len(ok2xx) == 0) {
		return nil, false
	}
	// Distinguish per-route OPTIONS handlers from catch-all middleware (CORS 200/204 or global 405).
	ctrl, _, err := doOpt("/v1/_ct_capability_probe")
	if err != nil || ctrl == http.StatusOK || ctrl == http.StatusNoContent || ctrl == http.StatusMethodNotAllowed {
		return nil, false
	}
	caps = append(caps, ok2xx...)
	return proto.NormalizeCapabilities(caps), true
}

func probeInvalidPost(ctx context.Context, client *http.Client, base string) []string {
	doPost := func(path, payload string) (int, error) {
		pctx, cancel := context.WithTimeout(ctx, probeTimeout)
		defer cancel()
		req, err := http.NewRequestWithContext(pctx, http.MethodPost, base+path, strings.NewReader(payload))
		if err != nil {
			return 0, err
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		if err != nil {
			return 0, err
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
		return resp.StatusCode, nil
	}
	isMounted := func(status int) bool {
		return status == http.StatusBadRequest ||
			status == http.StatusUnsupportedMediaType ||
			status == http.StatusUnprocessableEntity
	}

	// Control check against an unknown path: servers with global JSON body-parser middleware
	// (such as LM Studio / Express) reject malformed JSON "{" with 400 before route matching.
	// When that happens, switch to valid empty JSON "{}" so unmounted paths fall through to 404.
	payload := "{"
	if ctrl, err := doPost("/v1/_ct_capability_probe", payload); err == nil && isMounted(ctrl) {
		payload = "{}"
		if ctrl2, err2 := doPost("/v1/_ct_capability_probe", payload); err2 != nil || isMounted(ctrl2) {
			return []string{proto.CapChat}
		}
	}

	var caps []string
	for _, ep := range capabilityEndpoints {
		status, err := doPost(ep.path, payload)
		if err != nil {
			continue
		}
		if isMounted(status) {
			caps = append(caps, ep.cap)
		}
	}
	return proto.NormalizeCapabilities(caps)
}
