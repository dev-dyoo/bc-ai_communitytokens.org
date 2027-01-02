// Package agent is ct-agent, the program a producer runs on their own computer.
//
// Enroll trades the enrollment code from communitytokens.org for the box's token once the producer
// confirms in the browser. Run keeps one outbound websocket to the gateway and relays only
// GET /v1/models, POST /v1/chat/completions, POST /v1/images/generations, POST /v1/audio/speech,
// POST /v1/audio/transcriptions, POST /v1/videos, GET /v1/videos/{id}, and
// GET /v1/videos/{id}/content, for the shared models only, to the engine on loopback. Every other
// path and address on the computer stays unreachable through it.
package agent

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/coder/websocket"
	"github.com/past5/communitytokens.org/internal/agent/event"
	"github.com/past5/communitytokens.org/internal/engine"
	"github.com/past5/communitytokens.org/internal/hw"
	"github.com/past5/communitytokens.org/internal/privfile"
	"github.com/past5/communitytokens.org/internal/proto"
	"github.com/past5/communitytokens.org/internal/schedule"
)

// Version is the agent version on the card, and Revision the commit it was built from.
// scripts/build.sh stamps both with
// -ldflags "-X github.com/past5/communitytokens.org/internal/agent.Version=... -X ...agent.Revision=...".
var (
	Version  = "0.1.40"
	Revision = "dev"
)

// serverSideToolWarning reminds producers to share only a plain model server without server-side
// MCP or tool execution enabled on the shared loopback port.
const serverSideToolWarning = "Note: point ct-agent at a plain model server with server-side MCP and tool execution disabled."

// DefaultServer is the gateway an agent enrolls with unless told otherwise.
const DefaultServer = "https://communitytokens.org"

// DefaultKeepAlive is how long run asks Ollama to keep a shared model loaded after each call, so
// a box that sits idle between calls answers without loading the model again (about 11 s for
// Qwen4). Ollama's own default is 5 minutes. A native chat carries the keep-alive; a call through
// Ollama's /v1 passthrough carries none, so a refresh sends it after the answer (keepalive.go).
// Other engines keep their own setting.
const DefaultKeepAlive = 30 * time.Minute

const (
	enrollWait     = 10 * time.Minute // an enrollment's life: Confirm comes within it
	maxBackoff     = 30 * time.Second
	readLimit      = 16 << 20 // a req frame carries up to 10 MiB of multipart audio in base64
	dialTimeout    = 15 * time.Second
	welcomeTimeout = 10 * time.Second
	sendTimeout    = 10 * time.Second
	apiTimeout     = 30 * time.Second
	maxAPIBody     = 1 << 20
	maxConfigBytes = 1 << 20
	maxEngineJSON  = 4 << 20 // a model list, or a non-streamed answer read for its token counts
	maxSSELine     = 1 << 20
	chunkSize      = 32 << 10
	stableAfter    = 15 * time.Second // a connection this old starts the reconnect delays again at 1 s
	// cardEvery is how often the gateway takes a hello after a connection's first (Hub.CardEvery):
	// it drops one sooner, so run waits this long after the last card before sending the next.
	cardEvery = 10 * time.Second
)

// ErrNotEnrolled means there is no configuration: this computer has not been enrolled.
var ErrNotEnrolled = errors.New("not enrolled")

// Config is what enroll saves and run reads, at ~/.communitytokens/config.json with mode 0600.
// Token is the box token: it lets this computer serve the box, and it is never printed. It is
// empty when the producer enrolled with --no-save-token; TokenFromSupervisor then records that the
// program supervising ct-agent run holds the token and supplies it at each start (ADR 0021).
type Config struct {
	Server              string   `json:"server"`
	Box                 string   `json:"box"`
	Token               string   `json:"token,omitempty"`
	TokenFromSupervisor bool     `json:"token_from_supervisor,omitempty"`
	Models              []string `json:"models"`
	// ShareAll is --model all saved as a lasting choice: run shares every model the engine serves,
	// on each rescan too, and withdraws those it stops serving. Models then holds what the engine
	// served when it was saved, which an agent that predates the field shares instead.
	ShareAll       bool     `json:"share_all,omitempty"`
	EngineBaseURL  string   `json:"engine_base_url"`
	AllowTools     bool     `json:"allow_tools,omitempty"`
	AllowEndpoints []string `json:"allow_endpoints,omitempty"`
	VouchedOnly    bool     `json:"vouched_only,omitempty"`
	// Online is the weekly hours the box shares in, as internal/schedule writes them. "" is always.
	Online string `json:"online,omitempty"`
	// Paused is ct-agent pause: the box takes no call until ct-agent resume, whatever its hours.
	Paused bool `json:"paused,omitempty"`
}

// TokenLinePrefix starts the one line enroll --no-save-token prints with the new box token, so the
// supervisor that ran enroll can read the token from standard output and keep it (ADR 0021).
const TokenLinePrefix = event.TokenLinePrefix

// supervisorFlags is how a supervisor hands run its box token.
const supervisorFlags = "--token-stdin or --token-fd N"

// DefaultConfigPath is ~/.communitytokens/config.json.
func DefaultConfigPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".communitytokens", "config.json"), nil
}

// LoadConfig reads the configuration at path. ErrNotEnrolled (wrapped) when there is none. On
// macOS and Linux a file whose mode lets group or others read or write it is refused with a
// *privfile.ModeError, since it holds the box token.
func LoadConfig(path string) (Config, error) {
	var c Config
	b, err := readConfigFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return c, event.WithCode(event.CodeNotEnrolled, fmt.Errorf("%w: no configuration at %s; run the command from "+
			"your gateway's page, such as %s, to enroll this computer", ErrNotEnrolled, path, enrollPage("")))
	}
	var me *privfile.ModeError
	if errors.As(err, &me) {
		return c, fmt.Errorf("%s: %w; run chmod 600 %s", path, me, path)
	}
	if errors.Is(err, privfile.ErrTooLarge) {
		return c, fmt.Errorf("%s: larger than %d bytes", path, maxConfigBytes)
	}
	if err != nil {
		return c, err
	}
	if err := json.Unmarshal(b, &c); err != nil {
		return c, event.WithCode(event.CodeConfigInvalid, fmt.Errorf("reading %s: %w", path, err))
	}
	return c, nil
}

// readConfigFile reads path, enforcing mode 0600 through privfile.Read on Unix systems. On
// Windows every writable file reports mode 0666 and access is protected by the file's ACL
// (privfile/restrict_windows.go), so readConfigFile reads path with the same size limit there.
func readConfigFile(path string) ([]byte, error) {
	if runtime.GOOS != "windows" {
		return privfile.Read(path, maxConfigBytes)
	}
	f, err := os.Open(path) //nolint:gosec // G304: path is the producer's own configuration file, from --config or the default
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, maxConfigBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > maxConfigBytes {
		return nil, privfile.ErrTooLarge
	}
	return b, nil
}

// SaveConfig writes c to path with mode 0600 through a temporary file renamed into place, so a
// crash never leaves half a configuration. A missing folder is made with mode 0700, and an
// existing folder on Unix is tightened to mode 0700.
func SaveConfig(path string, c Config) error {
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	if err := privfile.Write(path, append(b, '\n')); err != nil {
		return err
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(filepath.Dir(path), 0o700); err != nil { //nolint:gosec // G302: owner-only directory requires 0700 execute bit
			return err
		}
	}
	return nil
}

// updateConfig takes the short update lock beside path, reads the configuration there, gives it to
// change and saves it before releasing the lock. Each writer changes only its own fields, so a
// save another command made while this one waited is kept. When create is true and there is no
// configuration yet, change starts from an empty one.
func updateConfig(path string, create bool, change func(*Config) error) error {
	if create {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return fmt.Errorf("saving %s: %w", path, err)
		}
	} else if _, statErr := os.Stat(path); errors.Is(statErr, fs.ErrNotExist) {
		_, loadErr := LoadConfig(path)
		return loadErr
	}
	lock := path + ".update.lock"
	release, err := lockUpdate(lock)
	if err != nil {
		return fmt.Errorf("locking %s: %w", lock, err)
	}
	defer release()
	cfg, err := LoadConfig(path)
	if errors.Is(err, ErrNotEnrolled) && create {
		cfg, err = Config{}, nil
	}
	if err != nil {
		return err
	}
	if err := change(&cfg); err != nil {
		return err
	}
	if err := SaveConfig(path, cfg); err != nil {
		return fmt.Errorf("saving %s: %w", path, err)
	}
	return nil
}

// shareSummary holds the live settings reported by enroll, run and status through one formatter.
type shareSummary struct {
	Models         []string
	AllowEndpoints []string
	AllowTools     bool
	VouchedOnly    bool
}

// shareSummaryLines formats what this box shares and how to stop it, in one place for enroll, run
// and status. When live is true (ct-agent run's timestamped log), labels use lowercase and enabled
// opt-in flags are named beside their values.
func shareSummaryLines(s shareSummary, live bool) []string {
	eps := proto.NormalizeCapabilities(s.AllowEndpoints)
	endpoints := "all (chat, images, speech, transcriptions, videos)"
	if len(eps) > 0 {
		endpoints = strings.Join(eps, ", ")
	}
	tools := "disabled (pass --allow-tools to enable)"
	if s.AllowTools {
		if live {
			tools = "enabled (--allow-tools)"
		} else {
			tools = "enabled"
		}
	}
	access := "any valid key"
	if s.VouchedOnly {
		if live {
			access = "vouched keys and box owners only (--vouched-only)"
		} else {
			access = "vouched keys and box owners only"
		}
	}
	shared := strings.Join(s.Models, ", ")
	if shared == "" { // the engine serves none of them yet; run shares them once it does
		shared = "none yet"
	}
	rows := []struct{ label, value string }{
		{"Shared models", shared},
		{"Allowed endpoints", endpoints},
		{"Tool calls", tools},
		{"Access", access},
		{"Prompt privacy", "the local engine reads every prompt"},
		{"Network", "outbound connection only; zero listening ports"},
		{"Stop", "press Ctrl-C or run ct-agent stop"},
	}
	lines := make([]string, len(rows))
	for i, row := range rows {
		label := row.label
		if live {
			label = strings.ToLower(label)
		}
		lines[i] = label + ": " + row.value
	}
	return lines
}

// checkConfigPermissions prints warnings and chmod fix commands when the configuration file or its
// parent folder grants group or other access on Unix systems.
func checkConfigPermissions(env Env, configPath string) {
	if runtime.GOOS == "windows" {
		return
	}
	if fi, err := os.Stat(configPath); err == nil {
		if perm := fi.Mode().Perm(); perm&0o077 != 0 {
			env.printf("Warning: %s has mode %04o (expected 0600); run: chmod 600 %s\n", configPath, perm, configPath)
		}
	}
	dir := filepath.Dir(configPath)
	if di, err := os.Stat(dir); err == nil {
		if perm := di.Mode().Perm(); perm&0o077 != 0 {
			env.printf("Warning: %s has mode %04o (expected 0700); run: chmod 700 %s\n", dir, perm, dir)
		}
	}
}

// Env is what the agent uses of the computer it runs on. A zero field means the real thing; tests
// stand in for each.
type Env struct {
	ConfigPath string                                        // "" is ~/.communitytokens/config.json
	Out        io.Writer                                     // status lines; nil is standard output
	In         io.Reader                                     // the answer to "Share which model?"; nil takes model 1
	ReadSecret func(context.Context) (string, error)         // reads one line from the terminal without showing it; leave asks for the owner key with it
	HTTP       *http.Client                                  // calls to the gateway's API
	Hub        string                                        // whose list of gateways the agent reads; "" is DefaultServer, and tests alone set another
	Gateway    string                                        // the id on the hub's list that enroll joins, in place of a server's address
	EngineURL  string                                        // the engine enroll uses; "" finds Ollama, LM Studio, vLLM or llama-server, in that order, on their usual ports
	Hardware   func(context.Context) (proto.Hardware, error) // nil is hw.Detect
	Hostname   func() string                                 // nil is LocalHostName on macOS, os.Hostname elsewhere
	MachineID  func(context.Context) (string, error)         // nil is hw.MachineID; the agent sends a hash of it, never the id (computerID)
	Sleep      func(context.Context, time.Duration) error    // the waits between reconnects and token polls
	PollEvery  time.Duration                                 // token polls during enroll; 0 is 2 s
	PingEvery  time.Duration                                 // heartbeat; 0 is 15 s
	Silence    time.Duration                                 // a gateway silent this long is gone; 0 is 45 s
	ShowWait   time.Duration                                 // how long to wait for the engine's model list on a rescan, and for a model's details; 0 is 5 s
	Now        func() time.Time
	After      func(time.Duration) <-chan time.Time // the heartbeat's waits, on Now's clock; nil is time.After
	// KeepAlive is how long Ollama keeps a shared model loaded after each call: each native chat
	// carries it, and a refresh sends it after a call through /v1. 0 sends none, which leaves
	// Ollama's own setting; ct-agent run passes DefaultKeepAlive unless --keep-alive says otherwise.
	KeepAlive time.Duration
	// Preload loads the box's first shared model on Ollama once run is connected, and keeps it
	// loaded while Ollama lists it, also when no call comes (warm.go). It needs a keep-alive above
	// 0. ct-agent run sets it unless --no-preload.
	Preload bool
	// WarmAfter is the wait between reads of Ollama's loaded models while connected, on Now's
	// clock; nil is time.After.
	WarmAfter func(time.Duration) <-chan time.Time
	// Slots caps concurrent calls the gateway relays to this box (1..2); 0 uses the gateway default.
	Slots int
	// AllowTools opts into forwarding client-side OpenAI tool-calling fields (tools, tool_choice,
	// functions, function_call). Default false: ct-agent refuses tool fields locally.
	AllowTools bool
	// AllowToolsSet records that AllowTools was explicitly passed (e.g. --allow-tools=false on
	// configure or run), overriding a saved Config.AllowTools value.
	AllowToolsSet bool
	// AllowEndpoints restricts which endpoints ct-agent relays (subset of chat, images, speech,
	// transcriptions, videos). Empty means allow every endpoint detected on the engine.
	AllowEndpoints []string
	// AllowEndpointsSet records that AllowEndpoints was explicitly passed, overriding Config.AllowEndpoints.
	AllowEndpointsSet bool
	// VouchedOnly restricts relayed calls on this box to peer-vouched consumer keys or enrolled
	// box owners. Default false (open to all keys).
	VouchedOnly bool
	// VouchedOnlySet records that VouchedOnly was explicitly passed on the command line, overriding
	// Config.VouchedOnly.
	VouchedOnlySet bool
	// Online is --online, the box's weekly sharing hours, and OnlineSet records that it was passed.
	// Enroll, configure and run save it in Config.Online; "24/7" clears what is saved.
	Online    string
	OnlineSet bool
	// HoursAfter is the wait until run looks at its sharing hours again, on Now's clock; nil is time.After.
	HoursAfter func(time.Duration) <-chan time.Time
	// PauseGrace is how long a call in flight may go on after the sharing hours end; 0 is 2 minutes.
	PauseGrace time.Duration
	// Zone reads this computer's time zone and its IANA name, "" when it gives none; nil is localZone.
	Zone func() (*time.Location, string)
	// RescanEvery is how often run reads the engine's model list again and sends the gateway the
	// models it shares now, since most engines tell no one their models changed. 0 polls nothing;
	// ct-agent run passes 30 s unless --rescan-every says otherwise.
	RescanEvery time.Duration
	// Ticker starts RescanEvery's ticks and returns a function that stops them; nil is time.NewTicker.
	Ticker func(time.Duration) (<-chan time.Time, func())
	// Token is the box token a supervisor supplied through --token-stdin or --token-fd. It takes
	// the place of the token in the configuration, for enroll's proof of possession and for run,
	// and is never written to disk or printed.
	Token string
	// NoSaveToken makes enroll save the configuration without the box token and print the token
	// once, on a line that starts with TokenLinePrefix, for the supervisor to keep.
	NoSaveToken bool
	// EngineKey is the key a supervisor gave this one process through --engine-key-fd (ADR 0022).
	// Every request to the engine carries it as "Authorization: Bearer EngineKey": detection's,
	// the model reads and every relayed call. It goes on no other request, and the agent neither
	// prints nor saves it. Enroll and configure take it only with EngineURL. Status sends none.
	EngineKey string
	// Events takes the reports of package event as JSON lines, for a program that runs ct-agent:
	// enroll's and configure's results, and run's events. Each report then goes there alone, and
	// Out keeps the lines that are no report. nil prints each report's human text on Out.
	Events *event.Writer
	// Drain closes when the program that runs ct-agent asks run to stop once the calls in flight
	// end (SIGTERM). Run then answers new calls with 503 and returns when none is in flight. nil
	// never closes; the end of run's context still stops it at once.
	Drain <-chan struct{}
}

func (e Env) withDefaults() (Env, error) {
	if e.ConfigPath == "" {
		p, err := DefaultConfigPath()
		if err != nil {
			return e, err
		}
		e.ConfigPath = p
	}
	// In full, so it matches the path a service unit holds.
	path, err := filepath.Abs(e.ConfigPath)
	if err != nil {
		return e, err
	}
	e.ConfigPath = path
	if e.Out == nil {
		e.Out = os.Stdout
	}
	e.Out = &lockedWriter{w: e.Out}
	if e.HTTP == nil {
		e.HTTP = &http.Client{Timeout: apiTimeout, CheckRedirect: noRedirect}
	}
	if e.Hardware == nil {
		e.Hardware = hw.Detect
	}
	if e.Hostname == nil {
		e.Hostname = hw.Hostname
	}
	if e.MachineID == nil {
		e.MachineID = hw.MachineID
	}
	if e.Sleep == nil {
		e.Sleep = sleep
	}
	if e.PollEvery <= 0 {
		e.PollEvery = 2 * time.Second
	}
	if e.PingEvery <= 0 {
		e.PingEvery = 15 * time.Second
	}
	if e.Silence <= 0 {
		e.Silence = 45 * time.Second
	}
	if e.ShowWait <= 0 {
		e.ShowWait = 5 * time.Second
	}
	if e.Now == nil {
		e.Now = time.Now
	}
	if e.After == nil {
		e.After = time.After
	}
	if e.Zone == nil {
		e.Zone = localZone
	}
	if e.HoursAfter == nil {
		e.HoursAfter = time.After
	}
	if e.PauseGrace <= 0 {
		e.PauseGrace = 2 * time.Minute
	}
	if e.WarmAfter == nil {
		e.WarmAfter = time.After
	}
	if e.Ticker == nil {
		e.Ticker = func(d time.Duration) (<-chan time.Time, func()) {
			t := time.NewTicker(d)
			return t.C, t.Stop
		}
	}
	return e, nil
}

func (e Env) printf(format string, args ...any) { _, _ = fmt.Fprintf(e.Out, format, args...) }

// report writes ev once: as its JSON line when Events reads them, and otherwise as its human text.
func (e Env) report(ev event.Event) {
	if e.Events != nil {
		_ = e.Events.Write(ev)
	} else if text := ev.Text(); text != "" {
		e.printf("%s\n", text)
	}
}

// lockedWriter keeps lines from goroutines whole: fmt.Fprintf makes one Write per call.
type lockedWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}

func noRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func loopbackHost(h string) bool {
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// numericIPLiteral reports whether h is a numeric IP address spelling (dotted decimal, octal,
// hexadecimal, or single integer), which net.ParseIP misses in non-canonical forms.
func numericIPLiteral(h string) bool {
	if net.ParseIP(h) != nil {
		return true
	}
	if h == "" {
		return false
	}
	parts := strings.Split(h, ".")
	for _, p := range parts {
		if p == "" {
			return false
		}
		if strings.HasPrefix(p, "0x") || strings.HasPrefix(p, "0X") {
			if len(p) == 2 {
				return false
			}
			for _, r := range p[2:] {
				if (r < '0' || r > '9') && (r < 'a' || r > 'f') && (r < 'A' || r > 'F') {
					return false
				}
			}
			continue
		}
		for _, r := range p {
			if r < '0' || r > '9' {
				return false
			}
		}
	}
	return true
}

// checkServer accepts the gateway's address: https with a DNS name, or loopback (http or https)
// for local runs. It returns the address as scheme://host[:port].
func checkServer(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" ||
		(u.Path != "" && u.Path != "/") {
		return "", fmt.Errorf("server %q must be an address such as %s", raw, DefaultServer)
	}
	host := u.Hostname()
	loopback := loopbackHost(host)
	switch {
	case u.Scheme == "https":
		if !loopback && numericIPLiteral(host) {
			return "", fmt.Errorf("server %q must name a host by DNS, such as %s", raw, DefaultServer)
		}
	case u.Scheme == "http" && loopback:
	default:
		return "", fmt.Errorf("server %q must use https", raw)
	}
	return u.Scheme + "://" + u.Host, nil
}

// checkEngineURL accepts only http://<loopback address>[:port]: an engine on this computer.
// Host names are refused, localhost included, since a name can resolve anywhere.
func checkEngineURL(raw string) error {
	u, err := url.Parse(raw)
	if err == nil && u.Scheme == "http" && u.User == nil && u.Opaque == "" && u.RawQuery == "" && !u.ForceQuery &&
		u.Fragment == "" && (u.Path == "" || u.Path == "/") {
		if ip := net.ParseIP(u.Hostname()); ip != nil && ip.IsLoopback() {
			return nil
		}
	}
	return fmt.Errorf("engine address %q is not on 127.0.0.1: ct-agent forwards only to an engine on this computer, such as %s",
		raw, engine.OllamaURL)
}

// keyTransport sends the engine key on every request through rt.
type keyTransport struct {
	rt  http.RoundTripper
	key string
}

func (k keyTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context()) // a RoundTripper must not change the caller's request
	req.Header.Set("Authorization", "Bearer "+k.key)
	return k.rt.RoundTrip(req)
}

// engineClient calls the engine, sending key, when there is one, as a bearer token on every
// request. Its dialer connects only to loopback addresses, and it follows no redirect and uses no
// proxy, so a relayed call, and the key, reach nothing but the engine on this computer.
func engineClient(key string) *http.Client {
	d := &net.Dialer{Timeout: 5 * time.Second, Control: func(_, address string, _ syscall.RawConn) error {
		host, _, err := net.SplitHostPort(address)
		if ip := net.ParseIP(host); err != nil || ip == nil || !ip.IsLoopback() {
			return fmt.Errorf("refusing to connect to %s: the engine must be on 127.0.0.1", address)
		}
		return nil
	}}
	var rt http.RoundTripper = &http.Transport{Proxy: nil, DialContext: d.DialContext, MaxIdleConnsPerHost: 4, IdleConnTimeout: 90 * time.Second}
	if key != "" {
		rt = keyTransport{rt: rt, key: key}
	}
	return &http.Client{Transport: timedTransport{rt: rt}, CheckRedirect: noRedirect}
}

// call sends one request to the gateway's API and returns its status and body.
func (e Env) call(ctx context.Context, method, u string, body any, hdr map[string]string) (int, []byte, error) {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return 0, nil, err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, rd)
	if err != nil {
		return 0, nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("User-Agent", "ct-agent/"+Version)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := e.HTTP.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxAPIBody))
	return resp.StatusCode, b, err
}

// apiError is the gateway's error message, cleaned for a terminal (cleanMessage).
func apiError(status int, body []byte) error {
	var e struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(body, &e) == nil {
		if msg := cleanMessage(e.Error.Message); msg != "" {
			return errors.New(msg)
		}
	}
	return fmt.Errorf("the gateway answered %d", status)
}

// enrollPage names the page of the gateway at server, where a person enrolls: its host, and an http
// address whole. "" is the page of DefaultServer.
func enrollPage(server string) string {
	if server == "" {
		server = DefaultServer
	}
	return strings.TrimPrefix(server, "https://")
}

// thinkOff is {"think":false} for an Ollama model whose capabilities include thinking, which the
// gateway puts into calls that do not ask for thinking. Otherwise nil. Ollama
// 0.40.21's /v1/chat/completions ignores think (probed 2026-12-11: Qwen4 still reasons), so the
// relay serves a model with ThinkOff through Ollama's native /api/chat with "think": false
// (ollama_native.go). numCtx is the model's own num_ctx parameter from the same reply, 0 when it
// sets none. read is false when Ollama's /api/show failed or took longer than wait: then nobody
// knows whether the model thinks, its calls keep the /v1 passthrough, and the caller says so.
func thinkOff(ctx context.Context, client *http.Client, info proto.EngineInfo, model string,
	wait time.Duration) (off json.RawMessage, numCtx int, read bool) {
	if info.Name != proto.EngineOllama {
		return nil, 0, true
	}
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	body, _ := json.Marshal(map[string]string{"model": model})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, info.BaseURL+"/api/show", bytes.NewReader(body))
	if err != nil {
		return nil, 0, false
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, false
	}
	defer func() { _ = resp.Body.Close() }()
	var show struct {
		Capabilities []string `json:"capabilities"`
		Parameters   string   `json:"parameters"`
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, maxEngineJSON)).Decode(&show) != nil {
		return nil, 0, false
	}
	if slices.Contains(show.Capabilities, "thinking") {
		off = json.RawMessage(`{"think":false}`)
	}
	return off, engine.NumCtx(show.Parameters), true
}

func modelNames(ms []proto.Model) []string {
	names := make([]string, len(ms))
	for i, m := range ms {
		names[i] = m.Name
	}
	return names
}

func hardwareLine(h proto.Hardware) string {
	var parts []string
	if h.Chip != "" {
		parts = append(parts, h.Chip)
	}
	if h.MemoryGB > 0 {
		parts = append(parts, fmt.Sprintf("%d GB memory", h.MemoryGB))
	}
	if h.GPU != "" && h.GPU != h.Chip {
		parts = append(parts, h.GPU)
	}
	if h.GPUCores > 0 {
		parts = append(parts, fmt.Sprintf("%d GPU cores", h.GPUCores))
	}
	for _, s := range []string{h.OS, h.Arch} {
		if s != "" {
			parts = append(parts, s)
		}
	}
	return strings.Join(parts, ", ")
}

func engineLine(info proto.EngineInfo) string {
	s := info.Name
	if info.Version != "" {
		s += " " + info.Version
	}
	return s + " at " + info.BaseURL
}

// contextText is "context N (label)", "context N" without a label, or "" without a context.
func contextText(m proto.Model) string {
	if m.ContextLength <= 0 {
		return ""
	}
	c := fmt.Sprintf("context %d", m.ContextLength)
	if m.ContextLabel != "" {
		c += " (" + m.ContextLabel + ")"
	}
	return c
}

func modelLine(m proto.Model) string {
	var parts []string
	for _, s := range []string{m.Parameters, m.Quantization, contextText(m)} {
		if s != "" {
			parts = append(parts, s)
		}
	}
	if len(parts) == 0 {
		return m.Name
	}
	return m.Name + ": " + strings.Join(parts, ", ")
}

// apiAddress is the box's OpenAI-compatible base URL: https://<box>.<domain>/v1. A gateway on
// this computer has no box names, so there the box is named in a header.
func apiAddress(server, box string) string {
	u, err := url.Parse(server)
	if err != nil {
		return server
	}
	host := u.Hostname()
	if loopbackHost(host) || net.ParseIP(host) != nil {
		return server + "/v1 (with the header X-CT-Box: " + box + ")"
	}
	h := box + "." + host
	if p := u.Port(); p != "" {
		h = net.JoinHostPort(h, p)
	}
	return u.Scheme + "://" + h + "/v1"
}

// formatConfirm shows a six-character confirmation code as XXX-XXX.
func formatConfirm(c string) string {
	if len(c) == 6 {
		return c[:3] + "-" + c[3:]
	}
	return c
}

// matchModelIndex finds want in models by exact name, or by want+":latest" when want carries no tag.
func matchModelIndex(models []proto.Model, want string) int {
	if i := slices.IndexFunc(models, func(m proto.Model) bool { return m.Name == want }); i >= 0 {
		return i
	}
	if !strings.Contains(want, ":") {
		if i := slices.IndexFunc(models, func(m proto.Model) bool { return m.Name == want+":latest" }); i >= 0 {
			return i
		}
	}
	return -1
}

// whyLeftOut is why a model that Ollama passes on to another computer stays off the box (ADR 0103).
const whyLeftOut = "Ollama's cloud models run on another computer, and your box shares models that run on this one."

// printLeftOut tells the owner which models stay off the box, and why.
func (e Env) printLeftOut(remote []string) {
	if len(remote) > 0 {
		e.printf("Left out %s: %s\n", strings.Join(remote, ", "), whyLeftOut)
	}
}

// without is names less those in out.
func without(names, out []string) []string {
	return slices.DeleteFunc(slices.Clone(names), func(n string) bool { return slices.Contains(out, n) })
}

// refuseRemote is the error for a --model that names a model d passes on to another computer, and
// nil otherwise. Ollama answers for a cloud model before its list has it, so the name counts too.
func refuseRemote(d engine.Detected, want string) error {
	if d.Info.Name != proto.EngineOllama {
		return nil
	}
	for _, name := range unservedPicks(want) {
		if matchModelIndex(d.Models, name) >= 0 {
			continue
		}
		if slices.Contains(d.Remote, name+":latest") {
			name += ":latest"
		}
		if !slices.Contains(d.Remote, name) && !(engine.OllamaModel{Name: name}).Remote(d.Info.Version) {
			continue
		}
		next := "Get a model that runs on this computer, then run this command again."
		if len(d.Models) > 0 {
			next = "Choose from: " + strings.Join(modelNames(d.Models), ", ")
		}
		return event.WithCode(event.CodeModelUnavailable, fmt.Errorf("%s stays off your box: %s %s", name, whyLeftOut, next))
	}
	return nil
}

// chooseEngine picks one engine when discovery finds more than one. When wantModel is set and
// matches a model on one engine, that engine wins; when Ollama passes it on and no engine runs it
// here, it is refused. With no terminal, an engine that currently has a model loaded or serving
// wins; with a terminal, the producer chooses from the list.
func chooseEngine(env Env, found []engine.Detected, wantModel string) (engine.Detected, error) {
	if len(found) == 0 {
		return engine.Detected{}, errors.New("no engine found")
	}
	if wantModel != "" && !isAll(wantModel) {
		for _, d := range found {
			if _, err := resolveModelList(d.Info, d.Models, wantModel, false); err == nil {
				return d, nil
			}
		}
		for _, d := range found {
			if err := refuseRemote(d, wantModel); err != nil {
				return engine.Detected{}, err
			}
		}
	}
	if len(found) == 1 {
		return found[0], nil
	}
	defIdx := 0
	defEngine := found[0]
	for i, d := range found {
		if d.HasLoaded {
			defIdx = i
			defEngine = d
			break
		}
	}
	env.printf("Engines found on this computer:\n")
	for i, d := range found {
		env.printf("  %d. %s\n", i+1, engineLine(d.Info))
	}
	if env.In == nil {
		env.printf("Use which engine? [%d] %d (no terminal to ask; pass --engine URL to pick another)\n", defIdx+1, defIdx+1)
		return defEngine, nil
	}
	r := bufio.NewReader(env.In)
	for {
		env.printf("Use which engine? [%d] ", defIdx+1)
		line, err := r.ReadString('\n')
		ans := strings.TrimSpace(line)
		if err != nil && !errors.Is(err, io.EOF) {
			return engine.Detected{}, err
		}
		if ans == "" {
			return defEngine, nil
		}
		if n, e := strconv.Atoi(ans); e == nil && n >= 1 && n <= len(found) {
			return found[n-1], nil
		}
		env.printf("Type a number from 1 to %d, or press Enter for %d.\n", len(found), defIdx+1)
		if err != nil {
			return engine.Detected{}, errors.New("no engine chosen")
		}
	}
}

// normalizeEngineURL accepts either a bare loopback port ("8080" or ":8080") or an explicit
// loopback URL ("http://127.0.0.1:8080"), returning the normalized loopback URL without a trailing
// slash. Host names and non-loopback addresses are refused by checkEngineURL.
func normalizeEngineURL(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	portStr := strings.TrimPrefix(s, ":")
	if portStr != "" && allDigits(portStr) {
		p, err := strconv.Atoi(portStr)
		if err != nil || p < 1 || p > 65535 {
			return "", fmt.Errorf("engine port %q must be between 1 and 65535", raw)
		}
		return fmt.Sprintf("http://127.0.0.1:%d", p), nil
	}
	if err := checkEngineURL(s); err != nil {
		return "", err
	}
	return strings.TrimSuffix(s, "/"), nil
}

func allDigits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// detectEngine resolves the engine and model list for enroll and configure: env.EngineURL when
// given (loopback port or IP only), otherwise every engine answering on the default loopback ports.
func detectEngine(ctx context.Context, env Env, wantModel string) (engine.Detected, error) {
	if env.EngineURL != "" {
		base, err := normalizeEngineURL(env.EngineURL)
		if err != nil {
			return engine.Detected{}, event.WithCode(event.CodeEngineAddress, err)
		}
		d, err := engine.Look(engine.WithKey(ctx, env.EngineKey), base)
		if err != nil {
			return engine.Detected{}, event.WithCode(event.CodeEngineUnavailable, fmt.Errorf("%w: start Ollama, LM Studio, vLLM, llama.cpp's llama-server or another OpenAI-compatible server on this computer and run the command again", err))
		}
		return d, refuseRemote(d, wantModel)
	}
	if env.EngineKey != "" {
		return engine.Detected{}, event.WithCode(event.CodeUsage,
			errors.New("an engine key goes only to the engine it is for: name that engine with --engine"))
	}
	found, err := engine.DetectAll(ctx)
	if err != nil {
		var none *engine.NoEngineError
		if errors.As(err, &none) {
			return engine.Detected{}, event.WithCode(event.CodeEngineUnavailable, err)
		}
		return engine.Detected{}, event.WithCode(event.CodeEngineUnavailable, fmt.Errorf("%w: start Ollama, LM Studio, vLLM or llama.cpp's llama-server on this computer and run the command again", err))
	}
	return chooseEngine(env, found, wantModel)
}

// resolveModelList resolves a model specification ("name", "a,b", "all", or when allowNumbers is
// set, 1-based indices such as "1" or "1,2") against models, deduplicating in selection order.
func resolveModelList(info proto.EngineInfo, models []proto.Model, raw string, allowNumbers bool) ([]proto.Model, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, errors.New("no model chosen")
	}
	if i := matchModelIndex(models, trimmed); i >= 0 {
		return []proto.Model{models[i]}, nil
	}
	if strings.EqualFold(trimmed, "all") {
		return slices.Clone(models), nil
	}
	parts := strings.Split(trimmed, ",")
	seen := map[int]bool{}
	var picked []proto.Model
	for _, p := range parts {
		tok := strings.TrimSpace(p)
		if tok == "" {
			return nil, fmt.Errorf("empty model name in %q", raw)
		}
		idx := -1
		if allowNumbers {
			if n, err := strconv.Atoi(tok); err == nil && n >= 1 && n <= len(models) {
				idx = n - 1
			}
		}
		if idx < 0 {
			idx = matchModelIndex(models, tok)
		}
		if idx < 0 {
			return nil, fmt.Errorf("model %s is not in %s, which has: %s", tok, info.Name, strings.Join(modelNames(models), ", "))
		}
		if !seen[idx] {
			seen[idx] = true
			picked = append(picked, models[idx])
		}
	}
	return picked, nil
}

// chooseModels returns the models to share: want when it is given (a single name, comma-separated
// names, or "all"), otherwise the producer's answer to "Share which model? [1]" (Enter takes 1;
// comma-separated numbers like "1,2" or "all" share multiple models).
func chooseModels(env Env, info proto.EngineInfo, models []proto.Model, want string) ([]proto.Model, error) {
	if want != "" {
		return resolveModelList(info, models, want, false)
	}
	if env.In == nil {
		env.printf("Share which model? [1] 1 (no terminal to ask)\n")
		return []proto.Model{models[0]}, nil
	}
	r := bufio.NewReader(env.In)
	for {
		env.printf("Share which model? [1] ")
		line, err := r.ReadString('\n')
		ans := strings.TrimSpace(line)
		if err != nil && !errors.Is(err, io.EOF) {
			return nil, err
		}
		if ans == "" {
			return []proto.Model{models[0]}, nil
		}
		if picked, rerr := resolveModelList(info, models, ans, true); rerr == nil {
			return picked, nil
		}
		env.printf("Type a number from 1 to %d, or press Enter for 1.\n", len(models))
		if err != nil {
			return nil, errors.New("no model chosen")
		}
	}
}

// Enroll enrolls this computer with the gateway at server ("" is communitytokens.org) using code,
// the enrollment code the page showed. It prints the machine and its models, shares model (or
// asks which), redeems the code, prints the confirmation code for the producer to type on the
// page, waits for Confirm, and saves the box token with mode 0600.
//
// When the saved configuration holds a box token for this same server, it goes along at redeem as
// box_token: that proves possession when the code re-enrolls the box this computer serves. The
// gateway compares it with the enrollment's own box only.
func Enroll(ctx context.Context, env Env, code, server, model string) error {
	env, err := env.withDefaults()
	if err != nil {
		return err
	}
	if err := env.readOnline(); err != nil {
		return err
	}
	if env.Gateway != "" && server != "" {
		return event.WithCode(event.CodeUsage, errors.New("name the gateway with one of --gateway and --server"))
	}
	if server == "" {
		server = DefaultServer
	}
	if server, err = checkServer(server); err != nil {
		return event.WithCode(event.CodeUsage, err)
	}
	code = strings.TrimSpace(code)
	if code == "" || len(code) > 128 || strings.ContainsAny(code, " \t\r\n/?#&%") {
		page := enrollPage(server)
		if env.Gateway != "" { // its address comes from the hub's list, which is read only for a good code
			page = "the gateway's own page"
		}
		return event.WithCode(event.CodeUsage, errors.New("the enrollment code is missing or malformed: copy the whole command from "+page))
	}
	// A config.json that exists but cannot be read stops enroll before the code is redeemed: taking
	// the flags' defaults in its place would turn off the producer controls it holds.
	old, oldErr := LoadConfig(env.ConfigPath)
	if oldErr != nil && !errors.Is(oldErr, ErrNotEnrolled) {
		return event.WithCode(event.CodeConfigInvalid,
			fmt.Errorf("%w: fix the file and enroll again; it holds this computer's box token and producer controls", oldErr))
	}
	// The person chose the gateway: say its id, its name and its address before anything goes there. The
	// gateway declares its own name, which may read like an address, so the address has its own line.
	// The code is redeemed at that address alone.
	if env.Gateway != "" {
		g, err := env.chosenGateway(ctx, env.Gateway)
		if err != nil {
			return err
		}
		server = g.URL
		env.printf("Enrolling on %s (%s)\nIts address: %s\n", g.ID, g.Name, g.URL)
	}
	// A box token, saved or from the supervisor, goes to the server saved beside it alone. With
	// --gateway and no configuration nobody has said which server the supervisor's token is for, so it
	// stays here; with --server the supervisor named the server itself.
	elsewhere := oldErr == nil && old.Server != server
	keepToken := elsewhere || (env.Gateway != "" && oldErr != nil)
	if elsewhere {
		env.printf("%s holds %s on %s. Enrolling on %s replaces it; to keep both, stop here and pass another --config.\n",
			env.ConfigPath, old.Box, old.Server, server)
	}
	if keepToken && env.Token != "" {
		env.printf("The supervisor's box token stays here: %s does not name %s as its server.\n", env.ConfigPath, server)
	}

	found, err := detectEngine(ctx, env, model)
	if err != nil {
		return err
	}
	info, models := found.Info, found.Models
	if err := checkEngineURL(info.BaseURL); err != nil {
		return event.WithCode(event.CodeEngineAddress, err)
	}
	hwInfo, err := env.Hardware(ctx)
	if err != nil {
		return fmt.Errorf("reading this computer's hardware: %w", err)
	}
	host := env.Hostname()
	if host == "" {
		return errors.New("could not read this computer's name")
	}

	env.printf("This computer: %s\n", host)
	env.printf("  %s\n", hardwareLine(hwInfo))
	env.printf("Engine: %s\n", engineLine(info))
	env.printf("%s\n", serverSideToolWarning)
	env.printLeftOut(found.Remote)
	var chosen []proto.Model
	picks, shareAll := unservedPicks(model), isAll(model)
	switch {
	case len(models) == 0 && shareAll:
		env.printf("%s\n", noModelServedAll(info))
	case len(models) == 0:
		env.printf("%s\n", noModelServed(info, picks))
	default:
		env.printf("Models:\n")
		for i, m := range models {
			env.printf("  %d. %s\n", i+1, modelLine(m))
		}
		if chosen, err = chooseModels(env, info, models, model); err != nil {
			return event.WithCode(event.CodeModelUnavailable, err)
		}
		picks = modelNames(chosen)
	}
	client := engineClient(env.EngineKey)
	for i := range chosen {
		var read bool
		if chosen[i].ThinkOff, _, read = thinkOff(ctx, client, info, chosen[i].Name, env.ShowWait); !read {
			env.printf("Could not read %s's details; thinking stays on.\n", chosen[i].Name)
		}
		chosen[i].ThinkSwitch = thinkSwitch(ctx, client, info, chosen[i].Name, env.ShowWait)
		// The card keeps the context detection read, as run's first hello does: what the engine serves
		// (the Modelfile's num_ctx, or /api/ps for a loaded model), else the model's maximum. The native
		// chat asks for no other context, so the two agree whenever the model's load state is the same.
		if c := contextText(chosen[i]); c != "" {
			env.printf("Sharing %s: %s.\n", chosen[i].Name, c)
		} else {
			env.printf("Sharing %s.\n", chosen[i].Name)
		}
	}

	// A re-enrollment keeps each producer control saved in config.json unless this command passed
	// its flag, as configure and run do, so enrolling again without --vouched-only leaves a
	// vouched-only box vouched-only. A computer with no configuration takes the flags as given.
	allowTools, allowEndpoints, vouchedOnly := env.AllowTools, proto.NormalizeCapabilities(env.AllowEndpoints), env.VouchedOnly
	if oldErr == nil {
		allowTools = old.AllowTools || env.AllowTools
		if env.AllowToolsSet {
			allowTools = env.AllowTools
		}
		if !env.AllowEndpointsSet {
			allowEndpoints = proto.NormalizeCapabilities(old.AllowEndpoints)
		}
		vouchedOnly = old.VouchedOnly || env.VouchedOnly
		if env.VouchedOnlySet {
			vouchedOnly = env.VouchedOnly
		}
	}
	for _, line := range shareSummaryLines(shareSummary{
		Models:         modelNames(chosen),
		AllowEndpoints: allowEndpoints,
		AllowTools:     allowTools,
		VouchedOnly:    vouchedOnly,
	}, false) {
		env.printf("%s\n", line)
	}
	caps := filterCapabilities(engine.ProbeCapabilities(ctx, client, info), allowEndpoints)
	card := proto.Card{Hostname: host, Hardware: hwInfo, Engine: info, Models: chosen, AgentVersion: Version, Capabilities: caps, AllowTools: allowTools, VouchedOnly: vouchedOnly}
	body := map[string]any{"code": code, "card": card}
	switch {
	case keepToken:
	case env.Token != "":
		body["box_token"] = env.Token
	case oldErr == nil && old.Token != "":
		body["box_token"] = old.Token
	}
	status, resp, err := env.call(ctx, http.MethodPost, server+"/api/enroll/redeem", body, nil)
	if err != nil {
		return event.WithCode(event.CodeGatewayUnreachable, fmt.Errorf("reaching %s: %w", server, err))
	}
	if status != http.StatusOK {
		return event.WithCode(event.CodeGatewayRefused, apiError(status, resp))
	}
	var rd struct {
		RedeemSecret string `json:"redeem_secret"`
		ConfirmCode  string `json:"confirm_code"`
	}
	if json.Unmarshal(resp, &rd) != nil || rd.RedeemSecret == "" || rd.ConfirmCode == "" {
		return event.WithCode(event.CodeGatewayRefused, errors.New("the gateway's answer to the code lacks a secret or a confirmation code"))
	}
	if !confirmCodeRE.MatchString(rd.ConfirmCode) {
		return event.WithCode(event.CodeGatewayRefused, errors.New("the gateway's answer holds a malformed confirmation code"))
	}
	env.report(&event.Confirm{ConfirmCode: formatConfirm(rd.ConfirmCode),
		ExpiresAt: env.Now().Add(enrollWait).UTC().Format(event.TimeFormat)})

	box, token, err := pollToken(ctx, env, server, code, rd.RedeemSecret)
	if err != nil {
		return err
	}
	cfg := Config{Server: server, Box: box, Token: token, Models: picks, ShareAll: shareAll, EngineBaseURL: info.BaseURL}
	env.setOnline(&cfg)
	if env.NoSaveToken {
		cfg.Token, cfg.TokenFromSupervisor = "", true
	}
	if err := updateConfig(env.ConfigPath, true, func(latest *Config) error {
		latest.Server, latest.Box, latest.Token, latest.TokenFromSupervisor = cfg.Server, cfg.Box, cfg.Token, cfg.TokenFromSupervisor
		latest.Models, latest.ShareAll, latest.EngineBaseURL = cfg.Models, cfg.ShareAll, cfg.EngineBaseURL
		if env.OnlineSet {
			latest.Online = cfg.Online
		}
		if env.AllowToolsSet {
			latest.AllowTools = env.AllowTools
		} else {
			latest.AllowTools = latest.AllowTools || env.AllowTools
		}
		if env.AllowEndpointsSet {
			latest.AllowEndpoints = proto.NormalizeCapabilities(env.AllowEndpoints)
		} else {
			latest.AllowEndpoints = proto.NormalizeCapabilities(latest.AllowEndpoints)
		}
		if env.VouchedOnlySet {
			latest.VouchedOnly = env.VouchedOnly
		} else {
			latest.VouchedOnly = latest.VouchedOnly || env.VouchedOnly
		}
		return nil
	}); err != nil {
		return err
	}
	enrolled := &event.Enrolled{Box: box, Server: server, API: apiAddress(server, box), Config: env.ConfigPath}
	if env.NoSaveToken {
		enrolled.BoxToken = token // printed once, for the supervisor to keep (ADR 0021)
	}
	env.report(enrolled)
	// A run that is open with another box or gateway keeps serving that one.
	if held, running, err := lockHolder(env.ConfigPath + ".lock"); err == nil && running && !held.serves(box, server) {
		text := held.restartText(env, box, server, env.NoSaveToken)
		env.printf("\n%s%s\n", strings.ToUpper(text[:1]), text[1:])
	}
	return nil
}

// Configure updates the saved engine address and shared model for an already-enrolled box without
// burning a new enrollment code. Server, box name and box token stay unchanged; the next ct-agent
// run sends the refreshed hardware, engine and model card to the gateway in its opening hello. With
// --online and no other setting it saves the hours alone and reads no engine.
func Configure(ctx context.Context, env Env, model string) error {
	env, err := env.withDefaults()
	if err != nil {
		return err
	}
	if err := env.readOnline(); err != nil {
		return err
	}
	cfg, err := LoadConfig(env.ConfigPath)
	if err != nil {
		return err
	}
	if cfg.Box == "" || (cfg.Token == "" && !cfg.TokenFromSupervisor) || cfg.Server == "" {
		return event.WithCode(event.CodeConfigInvalid,
			fmt.Errorf("%s lacks a box, token or server: enroll again from %s", env.ConfigPath, enrollPage(cfg.Server)))
	}
	if env.onlineAlone(model) {
		box := cfg.Box
		if err := updateConfig(env.ConfigPath, false, func(latest *Config) error {
			if latest.Box == "" || (latest.Token == "" && !latest.TokenFromSupervisor) || latest.Server == "" {
				return event.WithCode(event.CodeConfigInvalid,
					fmt.Errorf("%s lacks a box, token or server: enroll again from %s", env.ConfigPath, enrollPage(latest.Server)))
			}
			env.setOnline(latest)
			box = latest.Box
			return nil
		}); err != nil {
			return err
		}
		env.report(&event.Configured{Box: box, Config: env.ConfigPath, HoursAlone: true})
		return nil
	}
	found, err := detectEngine(ctx, env, model)
	if err != nil {
		return err
	}
	info, models := found.Info, found.Models
	if err := checkEngineURL(info.BaseURL); err != nil {
		return event.WithCode(event.CodeEngineAddress, err)
	}
	hwInfo, err := env.Hardware(ctx)
	if err != nil {
		return fmt.Errorf("reading this computer's hardware: %w", err)
	}
	host := env.Hostname()
	if host == "" {
		return errors.New("could not read this computer's name")
	}

	env.printf("Box: %s\n", cfg.Box)
	env.printf("This computer: %s\n", host)
	env.printf("  %s\n", hardwareLine(hwInfo))
	env.printf("Engine: %s\n", engineLine(info))
	env.printf("%s\n", serverSideToolWarning)
	env.printLeftOut(found.Remote)
	if len(models) == 0 {
		// Without --model the configured models stay; they are shared once the engine loads them.
		if model != "" {
			cfg.Models, cfg.ShareAll = unservedPicks(model), isAll(model)
		}
		if cfg.ShareAll {
			env.printf("%s\n", noModelServedAll(info))
		} else {
			env.printf("%s\n", noModelServed(info, without(cfg.Models, found.Remote)))
		}
	} else {
		env.printf("Models:\n")
		for i, m := range models {
			env.printf("  %d. %s\n", i+1, modelLine(m))
		}
		chosen, err := chooseModels(env, info, models, model)
		if err != nil {
			return event.WithCode(event.CodeModelUnavailable, err)
		}
		for _, shared := range chosen {
			if c := contextText(shared); c != "" {
				env.printf("Sharing %s: %s.\n", shared.Name, c)
			} else {
				env.printf("Sharing %s.\n", shared.Name)
			}
		}
		// Every pick here is explicit, at the prompt, by --model, or model 1 with no terminal to
		// ask, so it replaces a saved share-all choice; --model all alone saves one.
		cfg.Models, cfg.ShareAll = modelNames(chosen), isAll(model)
	}

	cfg.EngineBaseURL = info.BaseURL
	if env.AllowToolsSet || env.AllowTools {
		cfg.AllowTools = env.AllowTools
	}
	if env.AllowEndpointsSet {
		cfg.AllowEndpoints = proto.NormalizeCapabilities(env.AllowEndpoints)
	}
	if env.VouchedOnlySet || env.VouchedOnly {
		cfg.VouchedOnly = env.VouchedOnly
	}
	env.keepSwitches(&cfg)
	env.setOnline(&cfg)
	setModels := len(models) > 0 || model != ""
	if err := updateConfig(env.ConfigPath, false, func(latest *Config) error {
		if setModels {
			latest.Models, latest.ShareAll = cfg.Models, cfg.ShareAll
		}
		latest.EngineBaseURL = cfg.EngineBaseURL
		if env.AllowToolsSet || env.AllowTools {
			latest.AllowTools = env.AllowTools
		}
		if env.AllowEndpointsSet {
			latest.AllowEndpoints = cfg.AllowEndpoints
		}
		if env.VouchedOnlySet || env.VouchedOnly {
			latest.VouchedOnly = env.VouchedOnly
		}
		if env.OnlineSet {
			latest.Online = cfg.Online
		}
		return nil
	}); err != nil {
		return err
	}
	env.report(&event.Configured{Box: cfg.Box, Config: env.ConfigPath})
	return nil
}

// unservedPicks returns the models --model names (comma-separated, deduplicated) for an engine
// that serves none yet, so nothing can check them. "all" names none: it means what the engine
// serves, and that is nothing.
func unservedPicks(want string) []string {
	var picks []string
	for _, p := range strings.Split(want, ",") {
		p = strings.TrimSpace(p)
		if p != "" && !strings.EqualFold(p, "all") && !slices.Contains(picks, p) {
			picks = append(picks, p)
		}
	}
	return picks
}

// isAll reports whether --model is "all": share every model the engine serves, now and later.
func isAll(want string) bool { return strings.EqualFold(strings.TrimSpace(want), "all") }

// noModelServedAll is noModelServed for a box saved to share every model the engine serves.
func noModelServedAll(info proto.EngineInfo) string {
	return info.Name + " serves no model yet, so the box is saved with no models served; ct-agent run shares every model it serves once one loads, on its next rescan."
}

// noModelServed is the line enroll and configure print when the engine answers but serves no
// model yet: the box is saved anyway, and ct-agent run shares the configured models once they load.
func noModelServed(info proto.EngineInfo, picks []string) string {
	line := info.Name + " serves no model yet, so the box is saved with no models served"
	if len(picks) == 0 {
		return line + "; name the models to share with ct-agent configure --model NAME once the engine loads them."
	}
	return line + "; ct-agent run shares " + strings.Join(picks, ", ") + " once the engine loads them, on its next rescan."
}

// pollToken asks for the box token every PollEvery until Confirm (202 until then), for up to the
// enrollment's 10 minutes. The code goes in the X-Enroll-Code header, which Caddy keeps out of its
// logs, never in the URL.
func pollToken(ctx context.Context, env Env, server, code, redeem string) (box, token string, err error) {
	deadline := env.Now().Add(enrollWait)
	u := server + "/api/enroll/token"
	hdr := map[string]string{"X-Enroll-Code": code, "X-Redeem-Secret": redeem}
	warned := false
	for {
		status, body, err := env.call(ctx, http.MethodGet, u, nil, hdr)
		switch {
		case ctx.Err() != nil:
			return "", "", event.WithCode(event.CodeStopped, errors.New("enrollment stopped before Confirm"))
		case err != nil:
			if !warned {
				env.printf("Cannot reach %s (%v); trying again.\n", server, err)
				warned = true
			}
		case status == http.StatusOK:
			var tk struct {
				Box   string `json:"box"`
				Token string `json:"token"`
			}
			if json.Unmarshal(body, &tk) != nil || tk.Box == "" || tk.Token == "" {
				return "", "", event.WithCode(event.CodeGatewayRefused, errors.New("the gateway's answer lacks the box token"))
			}
			if !gatewayIDRE.MatchString(tk.Box) || !boxTokenRE.MatchString(tk.Token) {
				return "", "", event.WithCode(event.CodeGatewayRefused, errors.New("the gateway's answer holds a malformed box name or box token"))
			}
			return tk.Box, tk.Token, nil
		case status == http.StatusAccepted:
		default:
			return "", "", event.WithCode(event.CodeGatewayRefused, apiError(status, body))
		}
		if !env.Now().Before(deadline) {
			return "", "", event.WithCode(event.CodeConfirmTimeout, errors.New("no Confirm within 10 minutes: start again on "+enrollPage(server)))
		}
		if err := env.Sleep(ctx, env.PollEvery); err != nil {
			return "", "", event.WithCode(event.CodeStopped, errors.New("enrollment stopped before Confirm"))
		}
	}
}

// Status prints the saved configuration (never the token), whether the engine answers with the
// shared models, and the box's status on the gateway.
func Status(ctx context.Context, env Env) error {
	env, err := env.withDefaults()
	if err != nil {
		return err
	}
	cfg, err := LoadConfig(env.ConfigPath)
	if errors.Is(err, ErrNotEnrolled) {
		env.printf("Not enrolled: no configuration at %s.\n", env.ConfigPath)
		env.printf("Run the command from your gateway's page, such as %s, to enroll this computer.\n", enrollPage(""))
		return ErrNotEnrolled
	}
	var me *privfile.ModeError
	if errors.As(err, &me) {
		env.printf("Agent version: %s (%s)\n", Version, Revision)
		checkConfigPermissions(env, env.ConfigPath)
		return err
	}
	if err != nil {
		return err
	}
	env.printf("Box: %s\n", cfg.Box)
	env.printf("Agent version: %s (%s)\n", Version, Revision)
	env.printf("Server: %s\n", cfg.Server)
	switch {
	case cfg.Token != "":
		env.printf("Box token: saved in the configuration\n")
	case cfg.TokenFromSupervisor:
		env.printf("Box token: supplied by the supervisor to ct-agent run (--token-stdin or --token-fd); not saved\n")
	default:
		env.printf("Box token: missing; enroll again or supply it with --token-stdin or --token-fd\n")
	}
	env.printf("API: %s\n", apiAddress(cfg.Server, cfg.Box))
	var found engine.Detected
	engineErr := checkEngineURL(cfg.EngineBaseURL)
	badAddress := engineErr != nil
	if !badAddress {
		found, engineErr = engine.Look(ctx, strings.TrimSuffix(cfg.EngineBaseURL, "/"))
	}
	configured := without(cfg.Models, found.Remote)
	for _, line := range shareSummaryLines(shareSummary{
		Models:         configured,
		AllowEndpoints: cfg.AllowEndpoints,
		AllowTools:     cfg.AllowTools,
		VouchedOnly:    cfg.VouchedOnly,
	}, false) {
		env.printf("%s\n", line)
	}
	env.printHours(cfg)
	switch {
	case badAddress:
		env.printf("Engine: %v\n", engineErr)
	case engineErr != nil:
		env.printf("Engine: not answering at %s\n", cfg.EngineBaseURL)
	default:
		line := engineLine(found.Info)
		if missing := without(configured, modelNames(found.Models)); len(missing) > 0 {
			line += "; missing " + strings.Join(missing, ", ")
		}
		env.printf("Engine: %s\n", line)
		env.printLeftOut(found.Remote)
	}
	status, body, err := env.call(ctx, http.MethodGet, cfg.Server+"/api/boxes/"+url.PathEscape(cfg.Box), nil, nil)
	switch {
	case err != nil:
		env.printf("Box status: cannot reach %s (%v)\n", cfg.Server, err)
	case status == http.StatusOK:
		var card struct {
			Status string `json:"status"`
		}
		_ = json.Unmarshal(body, &card)
		env.printf("Box status: %s\n", cleanText(card.Status))
	default:
		env.printf("Box status: %v\n", apiError(status, body))
	}
	env.printf("Configuration: %s\n", env.ConfigPath)
	checkConfigPermissions(env, env.ConfigPath)
	return nil
}

// errLocked: another process holds the run lock of this configuration.
var errLocked = errors.New("configuration in use by another run")

// fatalError ends Run: trying again cannot help.
type fatalError struct{ msg string }

func (e *fatalError) Error() string { return e.msg }

// errTokenRefused: the gateway answered 401 to the box token.
var errTokenRefused = errors.New("box token refused")

// errStopped: run was stopped while it waited to read the configuration again.
var errStopped = errors.New("stopped")

// Run serves the box until ctx ends. It takes the configuration's run lock, checks the engine,
// connects to the gateway, says hello with the card, and relays requests. When the connection
// drops it reconnects after 1, 2, 4 ... up to 30 s; a connection that lived 15 s starts the delays
// again at 1 s. When the gateway refuses the box token, run reads the configuration after the
// reconnect delay and, while it still holds the refused token, twice more, each after the
// enrollment poll interval plus 1 s; it carries on with a new token found there. It returns nil
// when ctx ends, and an error when another run holds the configuration, the configuration or
// engine is unusable, or the gateway refuses the box token and the configuration holds no new one.
// A box token in env.Token, from the supervisor, takes the place of the saved one; a refusal of it
// ends run at once, since the file holds no token the supervisor chose (ADR 0021). When env.Drain
// closes, run lets the calls in flight finish, answers new calls with 503, and then returns nil as
// it does when ctx ends; the end of ctx during a drain stops the calls in flight at once.
func Run(ctx context.Context, env Env) error {
	env, err := env.withDefaults()
	if err != nil {
		return err
	}
	if err := env.readOnline(); err != nil {
		return err
	}
	cfg, err := LoadConfig(env.ConfigPath)
	if err != nil {
		return err
	}
	server, err := checkServer(cfg.Server)
	if err != nil {
		return event.WithCode(event.CodeConfigInvalid, fmt.Errorf("%s: %w", env.ConfigPath, err))
	}
	if err := checkEngineURL(cfg.EngineBaseURL); err != nil {
		return event.WithCode(event.CodeEngineAddress, err)
	}
	if cfg.Box == "" {
		return event.WithCode(event.CodeConfigInvalid,
			fmt.Errorf("%s lacks a box: enroll again from %s", env.ConfigPath, enrollPage(server)))
	}
	// The hours go in the file before the lock is asked for, so an open run takes up those of a run that
	// ends here, and before a supervisor's token is in cfg, which the file must not hold.
	if env.OnlineSet {
		env.setOnline(&cfg)
		online := cfg.Online
		if err := updateConfig(env.ConfigPath, false, func(latest *Config) error {
			latest.Online = online
			return nil
		}); err != nil {
			return err
		}
	}
	sharing, err := savedHours(cfg)
	if err != nil {
		return event.WithCode(event.CodeConfigInvalid,
			fmt.Errorf("%s: %w; set the hours again with ct-agent configure --online", env.ConfigPath, err))
	}
	supervised := env.Token != ""
	switch {
	case supervised:
		cfg.Token = env.Token
	case cfg.Token != "":
	case cfg.TokenFromSupervisor:
		return event.WithCode(event.CodeConfigInvalid, fmt.Errorf("%s holds no box token: this computer was enrolled with "+
			"--no-save-token, so pass the token to ct-agent run with %s", env.ConfigPath, supervisorFlags))
	default:
		return event.WithCode(event.CodeConfigInvalid, fmt.Errorf("%s holds no box token: pass it to ct-agent run with %s, "+
			"or enroll again from %s", env.ConfigPath, supervisorFlags, enrollPage(server)))
	}
	// One run per configuration: two on one box token take turns replacing each other's
	// connection, and every call in flight fails with "box went offline". The lock file names the
	// holder's process, box and gateway.
	release, held, err := lockRun(env.ConfigPath+".lock", cfg.Box, server)
	if errors.Is(err, errLocked) {
		return lockedOut(env, cfg, server, held)
	}
	if err != nil {
		return fmt.Errorf("locking %s.lock: %w", env.ConfigPath, err)
	}
	defer release()
	// From here ctx ends at a drain as well as at a stop, so each wait and dial of run ends then.
	// The calls in flight end at aborted, which a stop alone closes, and so a drain lets them finish.
	aborted := ctx.Done()
	ctx, endWaits := context.WithCancel(ctx)
	defer endWaits()
	if env.Drain != nil {
		go func() {
			select {
			case <-env.Drain:
				endWaits()
			case <-ctx.Done():
			}
		}()
	}
	r := &runner{env: env, cfg: cfg, server: server, supervised: supervised, aborted: aborted, sharing: sharing, paused: cfg.Paused}
	r.report(&event.Starting{Box: cfg.Box, Server: server, AgentVersion: Version})
	if err := r.prepare(ctx); err != nil {
		if ctx.Err() != nil {
			return r.stopped() // a stop or a drain while run reads the engine is a clean exit, as in loop
		}
		return err
	}
	if supervised {
		r.say("box token: supplied by the supervisor, not saved")
	}
	r.say("%s: connecting to %s", cfg.Box, server)
	return r.loop(ctx)
}

// lockedOut is what Run does when another run holds the configuration's lock, which says held.
// Running the install command again while run is open enrolls the box again and then starts a second
// run. When the open run serves the box the configuration names on the gateway it names, it reads
// the new enrollment from the configuration itself (runner.reload), so the second run says so and
// returns nil, and install.sh exits 0. Otherwise the open run goes on with the box and gateway it
// has, since that gateway still accepts its token, so the second run fails and says how to restart.
// It fails as well when the lock names no gateway, as one from an older agent does: that run may
// serve another gateway, and success here would hide it.
func lockedOut(env Env, cfg Config, server string, held lockHeld) error {
	if held.serves(cfg.Box, server) {
		env.report(&event.Stopped{Box: cfg.Box, Reason: event.ReasonAlreadyServing, Holder: held.String(), Config: env.ConfigPath})
		return nil
	}
	return event.WithCode(event.CodeLocked, errors.New(held.restartText(env, cfg.Box, server, cfg.TokenFromSupervisor || env.Token != "")))
}

// validBox reports whether s has a box name's characters, as the gateway names boxes: lowercase
// letters, digits and hyphens.
func validBox(s string) bool {
	return s != "" && len(s) <= 63 && strings.Trim(s, "abcdefghijklmnopqrstuvwxyz0123456789-") == ""
}

// prepare reads the engine at the configuration's address for the shared models and builds the
// relay and the card the hello carries. Run calls it at start, and reload again when a new
// enrollment changes more than the token and the controls, such as the models or the engine
// address; no session is open then, so nothing reads the relay or the card while prepare replaces
// them. Request numbers carry on.
func (r *runner) prepare(ctx context.Context) error {
	env, cfg := r.env, r.cfg
	base := strings.TrimSuffix(cfg.EngineBaseURL, "/")
	found, err := engine.Look(engine.WithKey(ctx, env.EngineKey), base)
	if err != nil {
		return event.WithCode(event.CodeEngineUnavailable, fmt.Errorf("%w: start the engine and run ct-agent run again", err))
	}
	info, models := found.Info, found.Models
	r.sayLeftOut(found.Remote)
	configured := without(cfg.Models, found.Remote)
	info.BaseURL = base
	client := engineClient(env.EngineKey)
	var shared []proto.Model
	numCtx := map[string]int{} // each model's own num_ctx parameter
	for _, name := range without(sharedNames(cfg, modelNames(models)), found.Remote) {
		i := slices.IndexFunc(models, func(m proto.Model) bool { return m.Name == name })
		if i < 0 {
			env.printf("%s is not in %s at %s; it is not shared until it is back.\n", name, info.Name, base)
			continue
		}
		m := models[i]
		var read bool
		if m.ThinkOff, numCtx[m.Name], read = thinkOff(ctx, client, info, m.Name, env.ShowWait); !read {
			r.say("could not read %s's details; thinking stays on", m.Name) // so a slow or failing engine shows
		}
		m.ThinkSwitch = thinkSwitch(ctx, client, info, m.Name, env.ShowWait)
		shared = append(shared, m)
	}
	if cfg.ShareAll && len(shared) == 0 {
		r.say("%s at %s serves no model yet; the box goes online with no models, and a rescan shares every model it serves once one loads",
			info.Name, base)
	} else if len(configured) == 0 && !cfg.ShareAll {
		r.say("%s names no model to share; the box goes online with no models: name them with ct-agent configure --model NAME",
			env.ConfigPath)
	} else if len(shared) == 0 { // run still serves, with no models, until a rescan finds one loaded
		r.say("%s at %s has none of the shared models (%s); the box goes online with no models, and a rescan shares them once they load",
			info.Name, base, strings.Join(configured, ", "))
	}
	hwInfo, err := env.Hardware(ctx)
	if err != nil {
		return fmt.Errorf("reading this computer's hardware: %w", err)
	}
	machine, err := env.MachineID(ctx)
	if err != nil {
		r.say("this box counts as a computer of its own in the network's totals: %v", err)
	}
	r.computerID = computerID(machine, r.server)
	c := r.controls()
	old := r.relay
	keep := "" // the model to preload: the first shared one, if any, on Ollama with a keep-alive (warm.go)
	if env.Preload && info.Name == proto.EngineOllama && env.KeepAlive > 0 && len(shared) > 0 {
		keep = shared[0].Name
	}
	r.relay = &relay{base: base, client: client, shared: map[string]bool{}, native: nativeModels(info, shared, numCtx),
		keepAlive: env.KeepAlive, ollama: info.Name == proto.EngineOllama, v1Off: info.Name == proto.EngineOllama && engine.AtLeast(info.Version, 0, 12, 4), warm: keep, now: env.Now, allowTools: c.allowTools,
		endpoints: c.endpointSet(), say: r.say, keptAt: map[string]time.Time{}}
	r.preload = keep
	if old != nil {
		r.relay.seq.Store(old.seq.Load())
	}
	for _, m := range shared {
		r.relay.shared[m.Name] = true
	}
	r.say("engine: %s", engineLine(info))
	r.say("%s", serverSideToolWarning)
	r.sayShared(c, shared)
	served, why := true, ""
	if len(r.relay.native) > 0 {
		served, why = nativeChat(ctx, env, r.say, client, info, base)
	}
	for _, m := range shared { // every model keeps the context detection read: what the engine serves
		if _, native := r.relay.native[m.Name]; native {
			r.say("%s", nativeLine(info, m, served, why))
			if !served {
				delete(r.relay.native, m.Name)
			}
		}
		switch m.ThinkSwitch {
		case "", proto.SwitchNone:
		case proto.SwitchAlways:
			r.say("%s: reasons on every call, since %s lists no way to turn that off", m.Name, info.Name)
		default:
			r.say("%s: thinking off unless a caller asks for it", m.Name)
		}
		r.say("%s: %s", m.Name, loadedFor(info.Name, env.KeepAlive))
	}
	if keep != "" {
		r.say("%s: loads once connected and stays loaded while idle (--no-preload turns this off)", keep)
	}
	r.probed = engine.ProbeCapabilities(ctx, client, info)
	r.contexts = engine.ListedContexts(engine.WithKey(ctx, env.EngineKey), info) != nil
	r.card = proto.Card{Hostname: env.Hostname(), Hardware: hwInfo, Engine: info, Models: shared, AgentVersion: Version,
		Slots: env.Slots, Capabilities: filterCapabilities(r.probed, c.endpoints), AllowTools: c.allowTools, VouchedOnly: c.vouchedOnly}
	r.engineMu.Lock()
	r.engineDown, r.goneAt = false, time.Time{} // the engine_detected below reports it
	r.engineMu.Unlock()
	r.report(engineDetected(r.card))
	return nil
}

// controls are the producer's choices of who may call the box and for what: the configuration's,
// or run's own flags where they were passed.
type controls struct {
	allowTools  bool
	endpoints   []string // normalized; empty allows every endpoint
	vouchedOnly bool
}

// controls reads them from the configuration run holds and run's flags.
func (r *runner) controls() controls {
	env, cfg := r.env, r.cfg
	c := controls{allowTools: cfg.AllowTools || env.AllowTools, endpoints: proto.NormalizeCapabilities(cfg.AllowEndpoints),
		vouchedOnly: cfg.VouchedOnly || env.VouchedOnly}
	if env.AllowToolsSet {
		c.allowTools = env.AllowTools
	}
	if env.AllowEndpointsSet {
		c.endpoints = proto.NormalizeCapabilities(env.AllowEndpoints)
	}
	if env.VouchedOnlySet {
		c.vouchedOnly = env.VouchedOnly
	}
	return c
}

// endpointSet is the endpoints as the relay looks them up.
func (c controls) endpointSet() map[string]bool {
	set := map[string]bool{}
	for _, ep := range c.endpoints {
		set[ep] = true
	}
	return set
}

// applyControls puts the controls on the relay and the card prepare built, with no read of the
// engine. As for prepare, no session is open then.
func (r *runner) applyControls() {
	c := r.controls()
	r.relay.allowTools, r.relay.endpoints = c.allowTools, c.endpointSet()
	r.card.Capabilities = filterCapabilities(r.probed, c.endpoints)
	r.card.AllowTools, r.card.VouchedOnly = c.allowTools, c.vouchedOnly
	r.sayShared(c, r.card.Models)
}

// sayShared prints what the box shares, and under which controls.
func (r *runner) sayShared(c controls, shared []proto.Model) {
	for _, line := range shareSummaryLines(shareSummary{
		Models:         modelNames(shared),
		AllowEndpoints: c.endpoints,
		AllowTools:     c.allowTools,
		VouchedOnly:    c.vouchedOnly,
	}, true) {
		r.say("%s", line)
	}
}

// engineDetected is the engine_detected report for card.
func engineDetected(card proto.Card) *event.EngineDetected {
	return &event.EngineDetected{Engine: event.Engine{Name: card.Engine.Name, Version: card.Engine.Version, URL: card.Engine.BaseURL},
		Models: modelNames(card.Models), Capabilities: card.Capabilities}
}

// nativeChat asks the engine whether it serves Ollama's native chat, once more after a second when
// the first check gets no answer, which say reports. why says what stopped it otherwise.
func nativeChat(ctx context.Context, env Env, say func(format string, args ...any), client *http.Client,
	info proto.EngineInfo, base string) (served bool, why string) {
	wait := env.ShowWait
	served, err := servesNativeChat(ctx, client, base, wait)
	if err != nil && ctx.Err() == nil {
		say("the native chat check got no answer from %s at %s %s; asking again in 1s", info.Name, base, noAnswer(err, wait))
		if env.Sleep(ctx, time.Second) == nil {
			served, err = servesNativeChat(ctx, client, base, wait)
		}
	}
	switch {
	case err != nil:
		return false, "did not answer the native chat check " + noAnswer(err, wait)
	case !served:
		return false, "does not serve its native chat"
	}
	return true, ""
}

// nativeLine is the status line for m, a model that thinks on Ollama: its thinking is off when the
// engine serves the native chat, and otherwise stays on, for why.
func nativeLine(info proto.EngineInfo, m proto.Model, served bool, why string) string {
	if !served {
		return fmt.Sprintf("%s: %s at %s %s, so thinking stays on", m.Name, info.Name, info.BaseURL, why)
	}
	line := m.Name + ": thinking off, through " + info.Name + "'s native chat"
	if c := contextText(m); c != "" {
		line += ", " + c
	}
	return line
}

type runner struct {
	env    Env
	cfg    Config
	server string
	card   proto.Card
	// computerID goes to the gateway beside the card, in each connection's first hello. Neither the
	// output nor an event holds it.
	computerID string
	probed     []string // the endpoints the engine serves, before the producer's allowlist
	relay      *relay
	// contexts records that the engine lists its models' contexts (engine.ListedContexts), so each
	// rescan reads them again.
	contexts bool
	mu       sync.Mutex // card's models, while a session reads the card and rescan replaces them
	// listDown records that the last rescan could not read the engine's models; only the rescan
	// loop of the one session at a time touches it.
	listDown bool
	// leftOut is the models the last read of Ollama's list gave to another computer (sayLeftOut).
	leftOut []string
	// preload is the model to load once the gateway welcomes the agent (warm.go): the first shared
	// model, when Env.Preload is on. It is "" once the preload was sent, and when none is due; a
	// later connection then preloads only when Ollama has no model loaded.
	preload string
	// supervised: the box token came from the supervisor (Env.Token). A refusal of it ends run,
	// since the configuration holds no token to take in its place.
	supervised bool
	// aborted closes when run's own context ends, a stop: the calls in flight end then. The
	// context the rest of run takes ends at a drain too (Run).
	aborted <-chan struct{}
	// stopping records that shutting_down went out: serve sets it, and loop reads it after serve
	// returned.
	stopping   bool
	engineMu   sync.Mutex // held over a change of engineDown and its report, so the reports keep its order
	engineDown bool       // engine_lost went out, and no engine_detected since
	goneAt     time.Time  // when a call or a rescan last failed to reach the engine
	seenAt     time.Time  // when the engine last answered one
	// sharing is the box's hours and paused the producer's own pause, as last read from the configuration,
	// and badHours what kept the latest read from replacing them (readHours). A session and its goroutine for the state use them in turn.
	sharing    schedule.Schedule
	paused     bool
	badHours   string
	lastNotice string // avoids repeating the same advisory notice across reconnects
}

// sayLeftOut says once which models Ollama passes on to another computer, and why they stay off
// the box: a rescan names those the last read of the list did not have.
func (r *runner) sayLeftOut(remote []string) {
	if fresh := without(remote, r.leftOut); len(fresh) > 0 {
		r.say("left out %s: %s", strings.Join(fresh, ", "), whyLeftOut)
	}
	r.leftOut = remote
}

// say prints one timestamped status line.
func (r *runner) say(format string, args ...any) {
	r.env.printf("%s %s\n", r.env.Now().Format("15:04:05"), fmt.Sprintf(format, args...))
}

// report writes ev once: as its JSON line when Events reads them, and otherwise as its human
// text, each line timestamped as say does.
func (r *runner) report(ev event.Event) {
	if r.env.Events != nil {
		_ = r.env.Events.Write(ev)
		return
	}
	if text := ev.Text(); text != "" {
		for _, line := range strings.Split(text, "\n") {
			r.say("%s", line)
		}
	}
}

// stoppedAtOnce reports whether a stop, which ends the calls in flight, came.
func (r *runner) stoppedAtOnce() bool {
	select {
	case <-r.aborted:
		return true
	default:
		return false
	}
}

// stopped reports the end of run after a stop or a drain, a clean exit: shutting_down, unless
// serve reported it, then stopped.
func (r *runner) stopped() error {
	mode, why := event.ModeDrain, event.ReasonDrained
	if r.stoppedAtOnce() {
		mode, why = event.ModeAbort, event.ReasonStopped
	}
	if !r.stopping {
		r.report(&event.ShuttingDown{Mode: mode})
	}
	r.report(&event.Stopped{Box: r.cfg.Box, Reason: why})
	return nil
}

func (r *runner) loop(ctx context.Context) error {
	var delay time.Duration
	for {
		welcomedAt, err := r.session(ctx)
		if ctx.Err() != nil {
			return r.stopped() // a stop or a drain (ctx ended) is a clean exit
		}
		var fatal *fatalError
		if errors.As(err, &fatal) {
			return err
		}
		refused := errors.Is(err, errTokenRefused)
		if refused && r.supervised { // the configuration holds no token to read in its place
			return event.WithCode(event.CodeTokenRefused, &fatalError{"the gateway refused the box token from the supervisor for " +
				r.cfg.Box + ": enroll again, then restart ct-agent run with the new token"})
		}
		// Only a connection that lasted resets the delays: one replaced right after welcome, by
		// another agent on the same token, say, keeps them growing.
		if !welcomedAt.IsZero() && r.env.Now().Sub(welcomedAt) >= stableAfter {
			delay = 0
		}
		if delay == 0 {
			delay = time.Second
		} else {
			delay = min(2*delay, maxBackoff)
		}
		why := reason(err)
		if refused {
			why = "the gateway refused the box token"
		}
		r.report(&event.Disconnected{Reason: why, WasConnected: !welcomedAt.IsZero(), TokenRefused: refused,
			RetryInMS: delay.Milliseconds(), Box: r.cfg.Box, Config: r.env.ConfigPath})
		if err := r.env.Sleep(ctx, delay); err != nil || ctx.Err() != nil {
			return r.stopped() // a stop or a drain during the wait is a clean exit
		}
		if refused {
			if err := r.reload(ctx); errors.Is(err, errStopped) {
				return r.stopped()
			} else if err != nil {
				return err
			}
			r.say("%s has a new box token; connecting with it", r.env.ConfigPath)
		}
	}
}

// rereads is how many more times reload reads a configuration that still holds the refused token.
const rereads = 2

// reload reads the configuration after the gateway refused the box token. Enrolling the box again
// while run is open saves a new token there at enroll's next poll after Confirm, and Confirm drops
// this connection; the wait before reload covers that poll. When the file still holds the refused
// token, the poll may be late, so reload reads it again after the poll interval plus 1 s, at most
// rereads times. Run takes the whole new enrollment for the same box on the same server, so it
// serves as a restart would: a new token alone changes nothing else, changed controls go on the
// relay and the card (applyControls), and any other change reads the engine again (prepare), a
// field added to Config later included. It ends when the file names another box or server. It
// returns errStopped when ctx ends, or the wait fails, while it waits or reads the engine.
func (r *runner) reload(ctx context.Context) error {
	gone := "the gateway no longer accepts this computer's box token for " + r.cfg.Box
	cfg, err := LoadConfig(r.env.ConfigPath)
	for n := 0; err == nil && cfg.Token == r.cfg.Token && n < rereads; n++ {
		wait := r.env.PollEvery + time.Second
		r.say("%s still holds the refused box token; reading it again in %s", r.env.ConfigPath, wait)
		if err := r.env.Sleep(ctx, wait); err != nil || ctx.Err() != nil {
			return errStopped
		}
		cfg, err = LoadConfig(r.env.ConfigPath)
	}
	refused := func(why string) error { return event.WithCode(event.CodeTokenRefused, &fatalError{gone + ": " + why}) }
	switch {
	case err != nil:
		return refused(err.Error())
	case cfg.Token == "" || cfg.Token == r.cfg.Token:
		return refused("the box was enrolled again or its name released; enroll again from " + enrollPage(r.server))
	case !r.sameServer(cfg.Server) || cfg.Box != r.cfg.Box:
		return refused(r.env.ConfigPath + " now names another box or server; start ct-agent run again")
	}
	was := r.cfg // takes the new fields one kind at a time; once it equals cfg, that kind is all that changed
	was.Server, was.Token, was.TokenFromSupervisor = cfg.Server, cfg.Token, cfg.TokenFromSupervisor
	was.Online, was.Paused = cfg.Online, cfg.Paused // the open connection's own poll follows them
	if slices.Equal(was.Models, cfg.Models) {
		was.Models = cfg.Models // [] and null both share no model, and DeepEqual tells them apart
	}
	if reflect.DeepEqual(was, cfg) {
		r.cfg = cfg
		return nil
	}
	was.AllowTools, was.AllowEndpoints, was.VouchedOnly = cfg.AllowTools, cfg.AllowEndpoints, cfg.VouchedOnly
	if reflect.DeepEqual(was, cfg) {
		r.say("%s holds a new enrollment for %s with other controls", r.env.ConfigPath, cfg.Box)
		r.cfg = cfg
		r.applyControls()
		return nil
	}
	if err := checkEngineURL(cfg.EngineBaseURL); err != nil {
		return event.WithCode(event.CodeEngineAddress, &fatalError{r.env.ConfigPath + ": " + err.Error()})
	}
	r.say("%s holds a new enrollment for %s, sharing %s; reading the engine again", r.env.ConfigPath, cfg.Box,
		strings.Join(cfg.Models, ", "))
	r.cfg = cfg
	if err := r.prepare(ctx); err != nil {
		if ctx.Err() != nil {
			return errStopped
		}
		return event.WithCode(event.Code(err), &fatalError{"the new enrollment in " + r.env.ConfigPath + ": " + err.Error()})
	}
	return nil
}

// sameServer reports whether raw, from the configuration, is the gateway run serves. A second run
// compares its own gateway with the lock's in the same form (lockedOut).
func (r *runner) sameServer(raw string) bool {
	server, err := checkServer(raw)
	return err == nil && server == r.server
}

// currentCard returns a copy of the card the next hello carries.
func (r *runner) currentCard() proto.Card {
	r.mu.Lock()
	defer r.mu.Unlock()
	c := r.card
	c.Models = slices.Clone(c.Models)
	return c
}

// sharedText names the shared models, or says there are none.
func sharedText(ms []proto.Model) string {
	if len(ms) == 0 {
		return "none until a shared model is served again"
	}
	return strings.Join(modelNames(ms), ", ")
}

// rescan reads the engine's model list once and shares the configured models it lists now. A model
// the engine stopped serving is withdrawn, and one it serves again returns, with the card details
// detection reads and the thinking setting run reads at start. On LM Studio, which lists a model
// whether it is loaded or not, a model that stays gets the context it has now. Models the
// configuration does not name stay unshared. With none left the box stays online with no models, so
// the gateway refuses their calls with its reason and the next rescan can bring them back. It
// reports whether the card's models changed; when the engine does not answer, it keeps the set and
// says why, once until it answers again. A change of the shared set reports models_changed. A rescan
// that cannot reach the engine reports engine_lost, and the next one that reaches it
// engine_detected, as calls do.
func (r *runner) rescan(ctx context.Context) bool {
	base := strings.TrimSuffix(r.cfg.EngineBaseURL, "/")
	listed, remote, err := r.listed(ctx, base)
	at := time.Now()
	if err != nil {
		if !r.listDown { // once per outage, not on every tick
			r.say("rescan: could not read the engine's models, so the shared models stay as they were: %v", err)
		}
		r.listDown = true
		var unreached *url.Error // the request got no answer; an error status or body is an answer
		switch {
		case ctx.Err() != nil: // a stop or a drain cut the read off
		case errors.Is(err, context.DeadlineExceeded): // no answer in time: busy or gone, so it says neither
		case errors.As(err, &unreached):
			r.engineGone(at, "a rescan could not reach the engine")
		default:
			r.engineBack(at)
		}
		return false
	}
	defer r.engineBack(at) // reported once the card has the engine's models
	if r.listDown {
		r.say("rescan: the engine's models can be read again")
		r.listDown = false
	}
	r.sayLeftOut(remote)
	r.relay.withdraw(remote) // now, before the reads below: each of them may take seconds
	card := r.currentCard()
	old := card.Models
	var contexts map[string]engine.Context
	if r.contexts {
		contexts = engine.ListedContexts(engine.WithKey(ctx, r.env.EngineKey), card.Engine)
	}
	var shared []proto.Model
	var detected []proto.Model // read once, for a model that returns
	native := sync.OnceValues(func() (bool, string) {
		return nativeChat(ctx, r.env, r.say, r.relay.client, card.Engine, base)
	})
	for _, name := range sharedNames(r.cfg, listed) {
		if !slices.Contains(listed, name) {
			continue
		}
		m := proto.Model{Name: name}
		if j := slices.IndexFunc(old, func(o proto.Model) bool { return o.Name == name }); j >= 0 {
			m = old[j] // keep what was read before, thinking setting included
		} else {
			if detected == nil {
				_, detected, _ = engine.DetectAt(engine.WithKey(ctx, r.env.EngineKey), base) // without it the card names the model only
			}
			if i := slices.IndexFunc(detected, func(d proto.Model) bool { return d.Name == name }); i >= 0 {
				m = detected[i]
			}
			m.ThinkOff = r.thinkOffAgain(ctx, card.Engine, m, native)
			m.ThinkSwitch = thinkSwitch(ctx, r.relay.client, card.Engine, name, r.env.ShowWait)
		}
		if c, ok := contexts[name]; ok {
			m.ContextLength, m.ContextLabel = c.Length, c.Label
		}
		shared = append(shared, m)
	}
	if ctx.Err() != nil { // a stop or a drain cut the reads off, so the card stays as it is
		return false
	}
	if slices.EqualFunc(shared, old, func(a, b proto.Model) bool {
		return a.Name == b.Name && contextText(a) == contextText(b)
	}) { // quiet: run polls every 30 s by default
		return false
	}
	r.relay.setShared(shared)
	r.mu.Lock()
	r.card.Models = shared
	r.mu.Unlock()
	changed := &event.ModelsChanged{Models: modelNames(shared)}
	for _, m := range old {
		if !slices.Contains(changed.Models, m.Name) {
			changed.Withdrawn = append(changed.Withdrawn, m.Name)
		}
	}
	var contextLines []string
	for _, m := range shared {
		if i := slices.IndexFunc(old, func(o proto.Model) bool { return o.Name == m.Name }); i < 0 {
			changed.Returned = append(changed.Returned, m.Name)
		} else if c := contextText(m); c != contextText(old[i]) {
			contextLines = append(contextLines, m.Name+": "+c)
		}
	}
	if len(changed.Withdrawn)+len(changed.Returned) > 0 { // a new context or order leaves the set as it was
		r.report(changed)
	}
	for _, line := range contextLines {
		r.say("rescan: %s", line)
	}
	return true
}

// thinkOffAgain reads the thinking setting of m, a model a rescan is about to share, as prepare
// reads it at start, and returns it for the card. On Ollama, a model that thinks is served through
// the native chat with thinking off when native, which asks the engine for that chat, says it is
// there.
func (r *runner) thinkOffAgain(ctx context.Context, info proto.EngineInfo, m proto.Model, native func() (bool, string)) json.RawMessage {
	off, numCtx, read := thinkOff(ctx, r.relay.client, info, m.Name, r.env.ShowWait)
	if !read && ctx.Err() == nil {
		r.say("rescan: could not read %s's details; thinking stays on", m.Name)
	}
	served := false
	if len(off) > 0 {
		var why string
		if served, why = native(); ctx.Err() == nil {
			r.say("rescan: %s", nativeLine(info, m, served, why))
		}
	}
	r.relay.setNative(m.Name, numCtx, served)
	return off
}

// sharedNames is the models cfg shares out of those the engine serves: every one with ShareAll,
// otherwise the configured names (prepare and rescan skip those the engine does not serve).
func sharedNames(cfg Config, served []string) []string {
	if cfg.ShareAll {
		return served
	}
	return cfg.Models
}

// listed reads the model names the engine lists now, in its order: from /v1/models, and on Ollama
// from /api/tags, which alone marks the models Ollama passes on to another computer. Those go to
// remote (ADR 0103). It gives up after ShowWait: rescans run one at a time and a session waits for
// its last one, so an engine that takes the request and never finishes the answer would stop every
// later rescan and hold up the reconnect.
func (r *runner) listed(ctx context.Context, base string) (names, remote []string, err error) {
	ctx, cancel := context.WithTimeout(ctx, r.env.ShowWait)
	defer cancel()
	late := func(err error) error {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return fmt.Errorf("the engine did not send its model list within %s: %w", r.env.ShowWait, ctx.Err())
		}
		return err
	}
	path := "/v1/models"
	if r.relay.ollama {
		path = "/api/tags"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+path, nil)
	if err != nil {
		return nil, nil, err
	}
	resp, err := r.relay.client.Do(req)
	if err != nil {
		return nil, nil, late(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, nil, fmt.Errorf("the engine answered %d", resp.StatusCode)
	}
	var list struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
		Models []engine.OllamaModel `json:"models"` // Ollama's; llama-server sends one beside data
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxEngineJSON)).Decode(&list); err != nil {
		return nil, nil, late(errors.New("the engine sent a model list ct-agent cannot read"))
	}
	if !r.relay.ollama {
		for _, d := range list.Data {
			if !slices.Contains(names, d.ID) {
				names = append(names, d.ID)
			}
		}
		return names, nil, nil
	}
	version := r.currentCard().Engine.Version
	for _, m := range list.Models {
		if m.Remote(version) {
			remote = append(remote, m.Name)
		} else {
			names = append(names, m.Name)
		}
	}
	return names, remote, nil
}

// reason says in a few words why a connection ended.
func reason(err error) string {
	var ce websocket.CloseError
	switch {
	case err == nil, errors.Is(err, io.EOF), errors.Is(err, net.ErrClosed):
		return "connection closed"
	case errors.As(err, &ce) && cleanMessage(ce.Reason) != "":
		return "the gateway closed the connection: " + cleanMessage(ce.Reason)
	case errors.As(err, &ce):
		return "the gateway closed the connection"
	}
	return err.Error()
}

// session dials the gateway, says hello, waits for welcome and serves until the connection ends.
// It returns when the gateway welcomed the agent, or the zero time when it did not.
func (r *runner) session(ctx context.Context) (time.Time, error) {
	var never time.Time
	wsURL := "wss://" + strings.TrimPrefix(r.server, "https://") + "/agent/connect"
	if strings.HasPrefix(r.server, "http://") {
		wsURL = "ws://" + strings.TrimPrefix(r.server, "http://") + "/agent/connect"
	}
	dctx, cancel := context.WithTimeout(ctx, dialTimeout)
	//nolint:bodyclose // coder/websocket: "You never need to close resp.Body yourself."
	ws, resp, err := websocket.Dial(dctx, wsURL, &websocket.DialOptions{HTTPClient: &http.Client{CheckRedirect: noRedirect}, HTTPHeader: http.Header{
		"Authorization": {"Bearer " + r.cfg.Token}, "User-Agent": {"ct-agent/" + Version}}})
	cancel()
	if err != nil {
		if resp != nil {
			switch resp.StatusCode {
			case http.StatusUnauthorized:
				return never, errTokenRefused // loop reads the configuration once more before it gives up
			case http.StatusForbidden:
				return never, event.WithCode(event.CodeBoxDisabled, &fatalError{"the operator has disabled " + r.cfg.Box})
			case http.StatusUpgradeRequired:
				msg := cleanMessage(readUpgradeBody(resp))
				if msg == "" {
					msg = "this ct-agent version (" + Version + ") is no longer supported; run ct-agent update"
				}
				return never, event.WithCode(event.CodeUnsupportedVersion, &fatalError{msg})
			}
			return never, fmt.Errorf("the gateway answered %d", resp.StatusCode)
		}
		return never, err
	}
	defer func() { _ = ws.CloseNow() }()
	ws.SetReadLimit(readLimit)
	codec := proto.NewCodec(ws)
	hctx, hcancel := context.WithTimeout(ctx, welcomeTimeout)
	card := r.currentCard()
	r.readHours()
	hours := r.hoursNow()
	hello := proto.Frame{T: "hello", Card: &card, ComputerID: r.computerID}
	if hours.info != nil || hours.paused { // without either the box serves, as a hello without avail says
		hello.Avail = hours.avail()
	}
	err = codec.Send(hctx, hello)
	var w proto.Frame
	if err == nil {
		w, err = codec.Recv(hctx)
	}
	hcancel()
	if err != nil {
		return never, err
	}
	if w.T == "notice" && w.Notice != nil {
		return never, r.handleNotice(w.Notice)
	}
	if w.T != "welcome" {
		return never, fmt.Errorf("the gateway answered hello with %q", w.T)
	}
	welcomedAt := r.env.Now()
	r.report(&event.Connected{Box: r.cfg.Box, API: apiAddress(r.server, r.cfg.Box), Models: modelNames(card.Models)})
	if hours.info != nil || hours.paused {
		r.say("%s", hours.line())
	}
	if w.Notice != nil {
		if fatalErr := r.handleNotice(w.Notice); fatalErr != nil {
			return welcomedAt, fatalErr
		}
	}
	return welcomedAt, r.serve(ctx, ws, codec, hours)
}

func readUpgradeBody(resp *http.Response) string {
	if resp == nil || resp.Body == nil {
		return ""
	}
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	return string(b)
}

// handleNotice reports the gateway's update notice, each text cleaned for a terminal, and returns the
// error that ends run when the notice requires an update.
func (r *runner) handleNotice(sent *proto.Notice) error {
	if sent == nil {
		return nil
	}
	c := *sent
	for _, s := range []*string{&c.Level, &c.Code, &c.CurrentVersion, &c.MinVersion, &c.LatestVersion, &c.Message, &c.UpdateCommand, &c.DocsURL} {
		*s = cleanMessage(*s)
	}
	n := &c
	required := strings.EqualFold(n.Level, "required") || n.Code == "unsupported_version"
	key := n.Level + "|" + n.Code + "|" + n.MinVersion + "|" + n.LatestVersion + "|" + n.Message
	if required || key != r.lastNotice {
		r.lastNotice = key
		r.report(&event.UpdateNotice{
			Level:          n.Level,
			Code:           n.Code,
			CurrentVersion: n.CurrentVersion,
			MinVersion:     n.MinVersion,
			LatestVersion:  n.LatestVersion,
			Message:        n.Message,
			UpdateCommand:  n.UpdateCommand,
			DocsURL:        n.DocsURL,
		})
	}
	if !required {
		return nil
	}
	msg := strings.TrimSpace(n.Message)
	if msg == "" {
		msg = "this ct-agent version (" + Version + ") is no longer supported"
	}
	if n.UpdateCommand != "" && !strings.Contains(msg, n.UpdateCommand) {
		msg += " (update with: " + n.UpdateCommand + ")"
	}
	return event.WithCode(event.CodeUnsupportedVersion, &fatalError{msg})
}

// serve reads the gateway's frames until the connection ends or ctx does: it answers pings, relays
// each req in its own goroutine and aborts one on cancel. It pings every PingEvery and closes the
// connection after Silence with no frame. Beside them, follow keeps the box to its sharing hours, which
// the hello said were at hours, and ends the connection on a stop or a drain (avail.go). When serve
// returns, every engine call it started has ended or been aborted, and has returned, so nothing keeps
// generating on this computer.
func (r *runner) serve(ctx context.Context, ws *websocket.Conn, codec *proto.Codec, hours hoursState) error {
	// Frames and reads take ctx's values without its cancellation: a stop closes the websocket
	// cleanly (below), which ends the read, and an interrupted write would close it at once.
	noCancel := context.WithoutCancel(ctx)
	send := func(f proto.Frame) error {
		c, cancel := context.WithTimeout(noCancel, sendTimeout)
		defer cancel()
		return codec.Send(c, f)
	}
	// The engine calls take ctx's values, and end when r.aborted closes: a stop aborts them too,
	// and a drain, which ends ctx alone, lets them finish.
	reqCtx, cancelReqs := context.WithCancel(context.WithoutCancel(ctx))
	defer cancelReqs()
	go func() {
		select {
		case <-r.aborted:
			cancelReqs()
		case <-reqCtx.Done():
		}
	}()
	var (
		door     = newGate(hours)
		reqs, bg sync.WaitGroup
		lastSeen atomic.Int64
		pongBusy atomic.Bool
		stop     = make(chan struct{})
		poke     = make(chan struct{}, 1) // a call has ended: warm reads the loaded models
	)
	lastSeen.Store(r.env.Now().UnixNano())
	bg.Add(3)
	go func() { // the sharing hours, then a stop or a drain
		defer bg.Done()
		r.follow(ctx, reqCtx, &following{hours: hours, door: door, codec: codec, stop: stop,
			warm:  func(c context.Context) { r.warm(c, send, poke) },
			close: func() { _ = ws.Close(websocket.StatusNormalClosure, "ct-agent stopped") }})
	}()
	go func() { // rescan: read the engine's list on each tick and send a new card in a later hello
		defer bg.Done()
		var tick <-chan time.Time // nil, which never fires, unless run polls
		if r.env.RescanEvery > 0 {
			var stopTick func()
			tick, stopTick = r.env.Ticker(r.env.RescanEvery)
			defer stopTick()
		}
		lastCard := r.env.Now()
		for {
			select {
			case <-stop:
				return
			case <-tick:
			}
			if !r.rescan(ctx) {
				continue
			}
			if wait := cardEvery - r.env.Now().Sub(lastCard); wait > 0 {
				select {
				case <-stop:
					return
				case <-r.env.After(wait):
				}
			}
			card := r.currentCard()
			if err := send(proto.Frame{T: "hello", Card: &card}); err != nil {
				r.say("sending the new model list failed: %v", err)
				continue
			}
			lastCard = r.env.Now()
			r.say("sent the gateway the shared models: %s", sharedText(card.Models))
		}
	}()
	go func() { // heartbeat; a close it decides on carries its reason, which the gateway's log shows
		defer bg.Done()
		for {
			select {
			case <-stop:
				return
			case <-r.env.After(r.env.PingEvery):
			}
			if quiet := r.env.Now().Sub(time.Unix(0, lastSeen.Load())); quiet >= r.env.Silence {
				why := fmt.Sprintf("no word from the gateway for %s", quiet.Round(time.Second))
				r.say("%s", why)
				_ = ws.Close(websocket.StatusGoingAway, why)
				return
			}
			if err := send(proto.Frame{T: "ping"}); err != nil {
				r.say("sending a ping failed: %v", err)
				_ = ws.Close(websocket.StatusGoingAway, "sending a ping failed")
				return
			}
		}
	}()
	var err error
	for {
		var f proto.Frame
		if f, err = codec.Recv(noCancel); err != nil {
			break
		}
		lastSeen.Store(r.env.Now().UnixNano())
		switch f.T {
		case "ping":
			if pongBusy.CompareAndSwap(false, true) {
				bg.Add(1)
				go func() {
					defer bg.Done()
					_ = send(proto.Frame{T: "pong"})
					pongBusy.Store(false)
				}()
			}
		case "req":
			rc, cancel := context.WithCancelCause(reqCtx)
			rc, sendTimed, rec := timed(rc, send) // the end frame carries the engine's timing (timing.go)
			c := &call{cancel: cancel, jobRead: f.IsVideoJobRead()}
			if no := door.enter(f.ID, c); no != nil {
				cancel(nil)
				reqs.Add(1)
				go func() {
					defer reqs.Done()
					no.answer(sendTimed, f.ID, r.env.Now())
					r.callEnded(rec, f.Path)
				}()
				continue
			}
			reqs.Add(1)
			go func() {
				defer reqs.Done()
				r.relay.serve(rc, sendTimed, f) // reload replaces relay only between sessions
				if errors.Is(context.Cause(rc), errHoursOver) && !rec.closed() {
					_ = sendTimed(proto.Frame{T: "error", ID: f.ID, Err: errHoursOver.Error(), Reason: proto.ReasonSchedule})
				}
				cancel(nil)
				r.callEnded(rec, f.Path)
				door.leave(f.ID, c)
				select {
				case poke <- struct{}{}:
				default: // a read is due already
				}
			}()
		case "cancel":
			door.cancel(f.ID)
		case "notice":
			if fatalErr := r.handleNotice(f.Notice); fatalErr != nil {
				err = fatalErr
				_ = ws.Close(websocket.StatusNormalClosure, "update required")
				goto done
			}
		}
	}
done:
	cancelReqs()
	reqs.Wait()
	close(stop)
	bg.Wait()
	return err
}

// callEnded reports the end of one relayed call, and engine_lost or engine_detected when the call
// found the engine gone, or back after it was gone.
func (r *runner) callEnded(rec *callRecord, endpoint string) {
	r.report(rec.call(endpoint))
	if at := rec.reachedEngine(); !at.IsZero() {
		r.engineBack(at)
	} else if at := rec.lostEngine(); !at.IsZero() {
		r.engineGone(at, "a call could not reach the engine")
	}
}

// engineGone notes that the engine could not be reached at at, and reports engine_lost, with why,
// unless the engine is already reported gone. Calls and rescans both report through it and
// engineBack, so an outage writes one engine_lost. A call reports when it ends, which can be long
// after at, so a failure older than the engine's last answer says nothing of the engine now.
func (r *runner) engineGone(at time.Time, why string) {
	r.engineMu.Lock()
	defer r.engineMu.Unlock()
	if at.After(r.goneAt) {
		r.goneAt = at
	}
	if !r.engineDown && r.goneAt.After(r.seenAt) {
		r.engineDown = true
		r.report(&event.EngineLost{EngineURL: r.currentCard().Engine.BaseURL, Reason: why})
	}
}

// engineBack notes that the engine answered at at, and reports engine_detected, with the card's
// shared models, when the engine was reported gone before that. An older answer, such as the start
// of a stream that ends during the outage, says nothing of the engine now.
func (r *runner) engineBack(at time.Time) {
	r.engineMu.Lock()
	defer r.engineMu.Unlock()
	if at.After(r.seenAt) {
		r.seenAt = at
	}
	if r.engineDown && r.seenAt.After(r.goneAt) {
		r.engineDown = false
		r.report(engineDetected(r.currentCard()))
	}
}

// relay answers the gateway's requests from the engine at base, for the shared models only.
// Chats for the models in native go to Ollama's /api/chat with thinking off (ollama_native.go),
// tools included, unless they carry a field that translation would drop (uncarried): those, and
// chats for every other model, go to /v1/chat/completions unchanged. On Ollama, a call through
// /v1 is followed by a keep-alive refresh (keepalive.go).
type relay struct {
	base       string
	client     *http.Client
	sharedMu   sync.RWMutex
	shared     map[string]bool  // replaced whole by setShared and withdraw, read through isShared
	native     map[string]int   // model: the num_ctx its calls ask for; under sharedMu once run serves
	keepAlive  time.Duration    // sent with each native chat and in each refresh; 0 sends none
	ollama     bool             // the engine is Ollama, so a call through its /v1 gets a refresh
	v1Off      bool             // Ollama's /v1 reads reasoning_effort "none", as it does from 0.12.4
	warm       string           // the preloaded model, refreshed while idle and loaded (warm.go); "" for none
	now        func() time.Time // the agent's clock, which times the refreshes
	allowTools bool             // producer opt-in for client-side OpenAI tool-calling fields
	endpoints  map[string]bool  // empty allows all endpoints; otherwise only listed capability names
	say        func(format string, args ...any)
	seq        atomic.Int64
	keptMu     sync.Mutex
	keptAt     map[string]time.Time // model: when Ollama last took its keep-alive from the agent
	resting    atomic.Bool          // the box is paused: a call gets no refresh
}

// filterCapabilities intersects probed capabilities with a producer's endpoint allowlist.
// When allow is empty, probed is returned unchanged. When probed is empty, nil is returned
// so the agent never advertises endpoints the engine did not report.
func filterCapabilities(probed, allow []string) []string {
	allowed := proto.NormalizeCapabilities(allow)
	if len(allowed) == 0 {
		return probed
	}
	if len(probed) == 0 {
		return nil
	}
	set := make(map[string]bool, len(allowed))
	for _, c := range allowed {
		set[c] = true
	}
	var out []string
	for _, c := range probed {
		if set[c] {
			out = append(out, c)
		}
	}
	return proto.NormalizeCapabilities(out)
}

func endpointCapability(path string) string {
	switch path {
	case "/v1/chat/completions":
		return proto.CapChat
	case "/v1/images/generations":
		return proto.CapImages
	case "/v1/audio/speech":
		return proto.CapSpeech
	case "/v1/audio/transcriptions":
		return proto.CapTranscriptions
	case "/v1/videos":
		return proto.CapVideos
	default:
		if _, _, ok := proto.ValidVideoJobPath(path); ok {
			return proto.CapVideos
		}
		return ""
	}
}

var (
	agentBlockedIntegrationKeys = []string{"integrations", "mcp_servers"}
	agentToolKeys               = []string{"tools", "tool_choice", "functions", "function_call"}
)

// checkChatPolicy enforces the producer's local security policy on a raw JSON chat completion body.
// Scanning the raw token stream catches duplicate top-level keys (such as "tools":[...],"tools":null)
// that map unmarshaling would overwrite. Vendor server-side MCP/integration keys are always refused
// with highest priority, and client-side tool-calling keys are refused unless --allow-tools is set.
// A JSON null value counts as absent for tool keys.
func (rl *relay) checkChatPolicy(rawBody []byte) string {
	dec := json.NewDecoder(bytes.NewReader(rawBody))
	tok, err := dec.Token()
	if err != nil || tok != json.Delim('{') {
		return ""
	}
	var toolErr string
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return "request body must be a JSON object"
		}
		k, ok := keyTok.(string)
		if !ok {
			return "request body must be a JSON object"
		}
		var val json.RawMessage
		if err := dec.Decode(&val); err != nil {
			return "request body must be a JSON object"
		}
		for _, b := range agentBlockedIntegrationKeys {
			if strings.EqualFold(k, b) {
				return "server-side tool integrations are not permitted on this box"
			}
		}
		if !rl.allowTools && toolErr == "" {
			for _, tk := range agentToolKeys {
				if strings.EqualFold(k, tk) && !bytes.Equal(bytes.TrimSpace(val), []byte("null")) {
					toolErr = "tool calls are disabled on this box"
				}
			}
		}
	}
	return toolErr
}

func (rl *relay) serve(ctx context.Context, send func(proto.Frame) error, req proto.Frame) {
	if capName := endpointCapability(req.Path); capName != "" && len(rl.endpoints) > 0 && !rl.endpoints[capName] {
		rl.say("refused %q %q: endpoint disabled by producer", req.Method, req.Path)
		reply(send, req.ID, http.StatusNotFound, "endpoint not shared on this box")
		return
	}
	switch {
	case req.Method == http.MethodGet && req.Path == "/v1/models":
		rl.models(ctx, send, req.ID)
	case req.Method == http.MethodPost && req.Path == "/v1/chat/completions":
		rl.chat(ctx, send, req)
	case req.Method == http.MethodPost && (req.Path == "/v1/images/generations" || req.Path == "/v1/audio/speech" || req.Path == "/v1/videos"):
		rl.jsonPost(ctx, send, req)
	case req.IsVideoJobRead():
		rl.forwardMethod(ctx, send, req.ID, http.MethodGet, req.Path, "", nil, req.Path, "")
	case req.Method == http.MethodPost && req.Path == "/v1/audio/transcriptions":
		rl.transcription(ctx, send, req)
	default:
		rl.say("refused %q %q: endpoint not shared", req.Method, req.Path)
		reply(send, req.ID, http.StatusNotFound, "not found")
	}
}

// reply answers a request with a JSON error in the gateway's own shape.
func reply(send func(proto.Frame) error, id uint64, status int, msg string) {
	replyWith(send, id, status, msg, nil)
}

// replyWith is reply with more headers.
func replyWith(send func(proto.Frame) error, id uint64, status int, msg string, more map[string]string) {
	b, _ := json.Marshal(map[string]map[string]string{"error": {"message": msg}})
	header := map[string]string{"Content-Type": "application/json"}
	maps.Copy(header, more)
	for _, f := range []proto.Frame{
		{T: "head", ID: id, Status: status, Header: header},
		{T: "body", ID: id, Body: b},
		{T: "end", ID: id},
	} {
		if send(f) != nil {
			return
		}
	}
}

// models answers GET /v1/models with the engine's list, cut to the shared models.
func (rl *relay) models(ctx context.Context, send func(proto.Frame) error, id uint64) {
	n := rl.seq.Add(1)
	rl.say("request %d: model list", n)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rl.base+"/v1/models", nil)
	if err != nil {
		reply(send, id, http.StatusInternalServerError, "internal error")
		return
	}
	resp, err := rl.client.Do(req)
	if err != nil {
		rl.fail(ctx, send, id, n, "engine unavailable", err)
		return
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxEngineJSON))
	if err != nil {
		rl.fail(ctx, send, id, n, "engine unavailable", err)
		return
	}
	if resp.StatusCode != http.StatusOK {
		rl.say("request %d failed: the engine answered %d", n, resp.StatusCode)
		reply(send, id, http.StatusBadGateway, fmt.Sprintf("engine answered %d", resp.StatusCode))
		return
	}
	rl.sharedMu.RLock()
	shared := rl.shared
	rl.sharedMu.RUnlock()
	list, err := filterModels(body, shared)
	if err != nil {
		rl.say("request %d failed: %v", n, err)
		reply(send, id, http.StatusBadGateway, "engine sent a model list ct-agent cannot read")
		return
	}
	for _, f := range []proto.Frame{
		{T: "head", ID: id, Status: http.StatusOK, Header: map[string]string{"Content-Type": "application/json"}},
		{T: "body", ID: id, Body: list},
		{T: "end", ID: id},
	} {
		if send(f) != nil {
			return
		}
	}
	rl.say("request %d done: 200", n)
}

// isShared reports whether model is shared now.
func (rl *relay) isShared(model string) bool {
	rl.sharedMu.RLock()
	defer rl.sharedMu.RUnlock()
	return rl.shared[model]
}

// setShared makes models the shared set. Calls already past the check carry on.
func (rl *relay) setShared(models []proto.Model) {
	m := make(map[string]bool, len(models))
	for _, x := range models {
		m[x.Name] = true
	}
	rl.sharedMu.Lock()
	rl.shared = m
	rl.sharedMu.Unlock()
}

// withdraw takes names out of the shared set. Calls already past the check carry on.
func (rl *relay) withdraw(names []string) {
	rl.sharedMu.Lock()
	defer rl.sharedMu.Unlock()
	rl.shared = maps.Clone(rl.shared)
	for _, n := range names {
		delete(rl.shared, n)
	}
}

// nativeCtx reports whether model's chats go through Ollama's native chat, and the num_ctx they ask
// for.
func (rl *relay) nativeCtx(model string) (numCtx int, ok bool) {
	rl.sharedMu.RLock()
	defer rl.sharedMu.RUnlock()
	numCtx, ok = rl.native[model]
	return numCtx, ok
}

// setNative sends model's chats through Ollama's native chat with numCtx when on, and through /v1
// otherwise. Calls already past the check carry on.
func (rl *relay) setNative(model string, numCtx int, on bool) {
	rl.sharedMu.Lock()
	defer rl.sharedMu.Unlock()
	if on {
		rl.native[model] = numCtx
	} else {
		delete(rl.native, model)
	}
}

// filterModels keeps the entries of an OpenAI model list whose id is shared; other fields stay.
func filterModels(body []byte, shared map[string]bool) ([]byte, error) {
	var list map[string]json.RawMessage
	if err := json.Unmarshal(body, &list); err != nil || list == nil {
		return nil, errors.New("the engine's model list is not a JSON object")
	}
	var data []json.RawMessage
	if err := json.Unmarshal(list["data"], &data); err != nil {
		return nil, errors.New("the engine's model list has no data")
	}
	kept := []json.RawMessage{}
	for _, d := range data {
		var m struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(d, &m) == nil && shared[m.ID] {
			kept = append(kept, d)
		}
	}
	list["data"], _ = json.Marshal(kept)
	return json.Marshal(list)
}

// fail ends a request whose engine call failed, quietly when the request was cancelled.
func (rl *relay) fail(ctx context.Context, send func(proto.Frame) error, id uint64, n int64, msg string, err error) {
	if ctx.Err() != nil {
		rl.say("request %d cancelled", n)
		return
	}
	rl.say("request %d failed: %s (%v)", n, msg, err)
	_ = send(proto.Frame{T: "error", ID: id, Err: msg})
}

// checkSharedJSON verifies a JSON request body names a single shared model and returns both the
// parsed object and model name. On failure it writes the 400 error reply and returns ok=false.
func (rl *relay) checkSharedJSON(ctx context.Context, send func(proto.Frame) error, req proto.Frame) (map[string]json.RawMessage, string, bool) {
	var body map[string]json.RawMessage
	if err := json.Unmarshal(req.Body, &body); err != nil || body == nil {
		reply(send, req.ID, http.StatusBadRequest, "request body must be a JSON object")
		return nil, "", false
	}
	if !proto.ModelKeyOnce(req.Body) { // the gateway refuses these first; the agent checks for itself
		reply(send, req.ID, http.StatusBadRequest, `request must name the model once, as "model"`)
		return nil, "", false
	}
	var model string
	if raw, ok := body["model"]; ok {
		_ = json.Unmarshal(raw, &model)
	}
	if model == "" {
		reply(send, req.ID, http.StatusBadRequest, "model is required")
		return nil, "", false
	}
	callOf(ctx).setModel(model)
	if !rl.isShared(model) {
		rl.say("refused a call for %q: not shared", model)
		reply(send, req.ID, http.StatusBadRequest, "model not shared: "+model)
		return nil, "", false
	}
	return body, model, true
}

// chat relays POST /v1/chat/completions to the engine for a shared model and streams the answer
// back as it comes. It prints the model and, when done, the engine's token counts; never text.
func (rl *relay) chat(ctx context.Context, send func(proto.Frame) error, req proto.Frame) {
	body, model, ok := rl.checkSharedJSON(ctx, send, req)
	if !ok {
		return
	}
	if msg := rl.checkChatPolicy(req.Body); msg != "" {
		rl.say("refused chat for %s: %s", model, msg)
		reply(send, req.ID, http.StatusBadRequest, msg)
		return
	}
	via := ""
	if numCtx, ok := rl.nativeCtx(model); ok {
		gap := uncarried(body)
		if gap == "" {
			rl.serveNative(ctx, send, req, body, model, numCtx)
			return
		}
		// A field the native chat would drop: the body goes to /v1, so the field works as it does for
		// every other model. The line names it. /v1 ignores think, so "off" goes as an effort.
		if rl.v1Off {
			req.Body = effortOff(req.Body, body)
		}
		via = ", through Ollama's OpenAI-compatible API: the native chat cannot carry " + gap
	}
	rl.forward(ctx, send, req.ID, "/v1/chat/completions", "application/json", req.Body, model+via, model)
}

// jsonPost relays POST /v1/images/generations and POST /v1/audio/speech for a shared model.
func (rl *relay) jsonPost(ctx context.Context, send func(proto.Frame) error, req proto.Frame) {
	_, model, ok := rl.checkSharedJSON(ctx, send, req)
	if !ok {
		return
	}
	rl.forward(ctx, send, req.ID, req.Path, "application/json", req.Body, model+" ("+req.Path+")", model)
}

// transcription relays multipart/form-data POST /v1/audio/transcriptions for a shared model,
// preserving the Content-Type boundary and raw body bytes.
func (rl *relay) transcription(ctx context.Context, send func(proto.Frame) error, req proto.Frame) {
	var ct string
	for k, v := range req.Header {
		if http.CanonicalHeaderKey(k) == "Content-Type" {
			ct = v
			break
		}
	}
	model, err := proto.MultipartModel(ct, req.Body)
	if err != nil {
		reply(send, req.ID, http.StatusBadRequest, err.Error())
		return
	}
	callOf(ctx).setModel(model)
	if !rl.isShared(model) {
		rl.say("refused a call for %q: not shared", model)
		reply(send, req.ID, http.StatusBadRequest, "model not shared: "+model)
		return
	}
	rl.forward(ctx, send, req.ID, req.Path, ct, req.Body, model+" ("+req.Path+")", model)
}

// forward streams one validated POST call to rl.base+path and relays its response in chunks. keep
// is the shared model the call names, which a whole 2xx answer may keep loaded (forwardMethod).
func (rl *relay) forward(ctx context.Context, send func(proto.Frame) error, id uint64, path, contentType string, body []byte, label, keep string) {
	rl.forwardMethod(ctx, send, id, http.MethodPost, path, contentType, body, label, keep)
}

// forwardMethod streams one validated HTTP call to rl.base+path and relays its response in chunks.
// When keep names a model and the engine's answer goes out whole with a 2xx status, it settles
// before the end frame whether a keep-alive refresh is due (refreshDue), and sends the refresh
// after it (keepalive.go). An empty keep sends none.
func (rl *relay) forwardMethod(ctx context.Context, send func(proto.Frame) error, id uint64, method, path, contentType string, body []byte, label, keep string) {
	n := rl.seq.Add(1)
	start := time.Now()
	rl.say("request %d: %s", n, label)
	var bodyReader io.Reader
	if len(body) > 0 {
		bodyReader = bytes.NewReader(body)
	}
	hreq, err := http.NewRequestWithContext(ctx, method, rl.base+path, bodyReader)
	if err != nil {
		reply(send, id, http.StatusInternalServerError, "internal error")
		return
	}
	if contentType != "" {
		hreq.Header.Set("Content-Type", contentType)
	}
	resp, err := rl.client.Do(hreq)
	if err != nil {
		rl.fail(ctx, send, id, n, "engine unavailable", err)
		return
	}
	defer func() { _ = resp.Body.Close() }() // before EOF this closes the engine connection, which ends the generation
	head := proto.Frame{T: "head", ID: id, Status: resp.StatusCode, Header: map[string]string{}}
	if ct := resp.Header.Get("Content-Type"); ct != "" {
		head.Header["Content-Type"] = ct
	}
	if ra := proto.RetryAfter(resp.StatusCode, resp.Header.Get("Retry-After")); ra != "" {
		head.Header["Retry-After"] = ra // the gateway rests the box this long (#298)
	}
	if len(head.Header) == 0 {
		head.Header = nil
	}
	if send(head) != nil {
		rl.say("request %d cancelled", n)
		return
	}
	m := newMeter(resp.Header.Get("Content-Type"))
	buf := make([]byte, chunkSize)
	for {
		k, rerr := resp.Body.Read(buf)
		if k > 0 {
			m.feed(buf[:k])
			if send(proto.Frame{T: "body", ID: id, Body: buf[:k]}) != nil {
				rl.say("request %d cancelled", n)
				return
			}
		}
		if errors.Is(rerr, io.EOF) {
			break
		}
		if rerr != nil {
			rl.fail(ctx, send, id, n, "engine stopped mid-answer", rerr)
			return
		}
	}
	// Settled before the end frame, so a call that ends after this one sees its place in the window.
	// An end frame that fails leaves the place taken, as a refresh a dropped connection cuts short does.
	due := keep != "" && resp.StatusCode >= 200 && resp.StatusCode < 300 && rl.refreshDue(keep)
	if send(proto.Frame{T: "end", ID: id}) != nil {
		return
	}
	m.finish()
	if m.have {
		callOf(ctx).setTokens(m.prompt, m.completion)
	}
	rl.say("request %d done: %d%s, %.1f s", n, resp.StatusCode, m.tokens(), time.Since(start).Seconds())
	if due {
		rl.refresh(ctx, keep)
	}
}

// meter reads the engine's token counts beside the relay: the last "usage" object in an SSE
// stream, or the top-level usage of a JSON answer. It keeps at most one line or one JSON answer.
type meter struct {
	sse        bool
	buf        []byte
	overflow   bool
	have       bool
	prompt     int
	completion int
}

func newMeter(contentType string) *meter {
	mt, _, _ := mime.ParseMediaType(contentType)
	return &meter{
		sse:      mt == "text/event-stream",
		overflow: mt != "text/event-stream" && mt != "application/json",
	}
}

func (m *meter) feed(b []byte) {
	if !m.sse {
		if !m.overflow && len(m.buf)+len(b) <= maxEngineJSON {
			m.buf = append(m.buf, b...)
		} else {
			m.buf, m.overflow = nil, true
		}
		return
	}
	m.buf = append(m.buf, b...)
	for {
		i := bytes.IndexByte(m.buf, '\n')
		if i < 0 {
			break
		}
		m.line(m.buf[:i])
		m.buf = m.buf[i+1:]
	}
	if len(m.buf) > maxSSELine {
		m.buf = nil
	}
	m.buf = append([]byte(nil), m.buf...) // let the consumed part go
}

func (m *meter) line(l []byte) {
	data, ok := bytes.CutPrefix(bytes.TrimRight(l, "\r"), []byte("data:"))
	if ok && bytes.Contains(data, []byte(`"usage"`)) {
		m.usage(bytes.TrimSpace(data))
	}
}

func (m *meter) usage(b []byte) {
	var v struct {
		Usage *struct {
			Prompt     int `json:"prompt_tokens"`
			Completion int `json:"completion_tokens"`
		} `json:"usage"`
	}
	if json.Unmarshal(b, &v) == nil && v.Usage != nil {
		m.have, m.prompt, m.completion = true, v.Usage.Prompt, v.Usage.Completion
	}
}

func (m *meter) finish() {
	if m.sse {
		m.line(m.buf)
	} else if !m.overflow {
		m.usage(m.buf)
	}
	m.buf = nil
}

func (m *meter) tokens() string {
	if !m.have {
		return ""
	}
	return fmt.Sprintf(", %d prompt + %d completion tokens", m.prompt, m.completion)
}
