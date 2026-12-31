// Package event holds what ct-agent reports to a program that runs it: the results of enroll and
// configure with --json, and the events of run with --events json. The agent makes each report
// once, as one value, and writes it one of two ways: as one JSON line when a program reads them
// (Writer), and otherwise as its Text, the human lines ct-agent has always printed. Every shape
// and every error code lives here; event_test.go pins them, and
// docs/architecture/3-components-agent.md documents them.
//
// A line is one JSON object that opens with "v" (Version), "type" and "time". A later release may
// add fields, types and codes under version 1; a rename or a removal takes version 2. Prompt and
// answer text appear in no report (definition of done, item 5).
package event

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"
)

// Version is "v" on every line.
const Version = 1

// TimeFormat is "time" on every line, and expires_at: RFC 3339 in UTC with milliseconds.
const TimeFormat = "2006-01-02T15:04:05.000Z07:00"

// TokenLinePrefix starts the one line enroll --no-save-token prints with the new box token, so the
// supervisor that ran enroll can read the token from standard output and keep it (ADR 0021). The
// token follows the prefix to the end of the line.
const TokenLinePrefix = "ct-box-token: " //nolint:gosec // G101: the label of an output line, which holds no credential

// Event is one report. Type is its line's "type". Text is its human lines without the last
// newline, or "" for a report that has no human text.
type Event interface {
	Type() string
	Text() string
}

// List is a list of names, written as [] when empty so a reader never meets null.
type List []string

// MarshalJSON writes an empty list as [].
func (l List) MarshalJSON() ([]byte, error) {
	if l == nil {
		return []byte("[]"), nil
	}
	return json.Marshal([]string(l))
}

// Engine names the engine at an address.
type Engine struct {
	Name    string `json:"name"`
	Version string `json:"version,omitempty"`
	URL     string `json:"url"`
}

// Starting: run took the configuration's lock and reads the engine next.
type Starting struct {
	Box          string `json:"box"`
	Server       string `json:"server"`
	AgentVersion string `json:"agent_version"`
}

// EngineDetected: run read the engine and found shared models on it, at start or after a new
// enrollment, or a call or a rescan reached the engine again after EngineLost.
type EngineDetected struct {
	Engine       Engine `json:"engine"`
	Models       List   `json:"models"`       // the shared models the engine has
	Capabilities List   `json:"capabilities"` // the endpoints the card offers
}

// EngineLost: a call, or a rescan of the engine's models, could not reach the engine. Run writes it
// once, until a call or a rescan reaches the engine again.
type EngineLost struct {
	EngineURL string `json:"engine_url"`
	Reason    string `json:"reason"`
}

// ModelsChanged: a rescan withdrew or shared models while run serves; the next hello carries the
// set. Models is the models shared now. Withdrawn and Returned, what changed, give the human lines
// alone.
type ModelsChanged struct {
	Models    List     `json:"models"`
	Withdrawn []string `json:"-"`
	Returned  []string `json:"-"`
}

// Connected: the gateway welcomed the agent, and the box is online.
type Connected struct {
	Box    string `json:"box"`
	API    string `json:"api"`
	Models List   `json:"models"`
}

// Disconnected: the connection ended, or could not open (WasConnected false). Run connects again
// after RetryInMS; when TokenRefused, it reads Config again first.
type Disconnected struct {
	Reason       string `json:"reason"`
	WasConnected bool   `json:"was_connected"`
	TokenRefused bool   `json:"token_refused"`
	RetryInMS    int64  `json:"retry_in_ms"`
	Box          string `json:"-"`
	Config       string `json:"-"`
}

// The outcomes of a Call.
const (
	OutcomeCompleted = "completed" // the engine's answer went back whole, with Status
	OutcomeRefused   = "refused"   // the agent answered Status itself and the engine never saw the call
	OutcomeFailed    = "failed"    // the call ended with an error frame; Error says why
	OutcomeCancelled = "cancelled" // the gateway or a stop ended the call before its answer did
)

// Call: one relayed call ended. It carries counts and timings, and never a word of a prompt or
// an answer.
type Call struct {
	Endpoint   string `json:"endpoint"` // the path, such as /v1/chat/completions
	Model      string `json:"model,omitempty"`
	Status     int    `json:"status,omitempty"` // the HTTP status sent back; absent when none was
	Outcome    string `json:"outcome"`
	Error      string `json:"error,omitempty"`      // the agent's own reason for a failed call
	TokensIn   *int   `json:"tokens_in,omitempty"`  // the engine's prompt token count; absent when it reported none
	TokensOut  *int   `json:"tokens_out,omitempty"` // the engine's completion token count; absent when it reported none
	DurationMS int64  `json:"duration_ms"`          // from the req frame's arrival to the call's end
}

// The modes of ShuttingDown.
const (
	ModeDrain = "drain" // the calls in flight finish first, and new calls get 503
	ModeAbort = "abort" // the calls in flight stop at once
)

// ShuttingDown: run began to stop. InFlight is the calls running then.
type ShuttingDown struct {
	Mode     string `json:"mode"`
	InFlight int    `json:"in_flight"`
}

// The reasons of Stopped.
const (
	ReasonStopped        = "stopped"         // a stop at once ended run
	ReasonDrained        = "drained"         // a drain ended run once no call was in flight
	ReasonAlreadyServing = "already_serving" // another run serves this box from this configuration
)

// Stopped: run returns without an error. It is run's last line then.
type Stopped struct {
	Box    string `json:"box"`
	Reason string `json:"reason"`
	Holder string `json:"-"` // for ReasonAlreadyServing: who holds the run lock
	Config string `json:"-"`
}

// Confirm: enroll redeemed the code. The producer types ConfirmCode on the page and presses
// Confirm before ExpiresAt; enroll writes this before it waits, then Enrolled or Failure.
type Confirm struct {
	ConfirmCode string `json:"confirm_code"` // XXX-XXX, as the page asks for it
	ExpiresAt   string `json:"expires_at"`   // TimeFormat
}

// Enrolled is enroll's result. BoxToken is set only with --no-save-token, which leaves the token
// to the supervisor (ADR 0021).
type Enrolled struct {
	Box      string `json:"box"`
	Server   string `json:"server"`
	API      string `json:"api"`
	Config   string `json:"config"`
	BoxToken string `json:"box_token,omitempty"`
}

// Configured is configure's result.
type Configured struct {
	Box        string `json:"box"`
	Config     string `json:"config"`
	HoursAlone bool   `json:"-"` // only the sharing hours changed, which an open run takes up itself
}

// Gateways is the result of ct-agent gateways: the community gateways the hub lists. Names and
// places hold no control or direction characters. LeftOut names the entries that broke the rules.
type Gateways struct {
	Hub      string      `json:"hub"`
	Gateways GatewayList `json:"gateways"`
	LeftOut  LeftOutList `json:"left_out"`
}

// Gateway is one gateway of the list. OnlineBoxes and TotalBoxes are nil when the hub gave none.
// RoundTripMS is the time one HTTPS request to it took from this computer, nil when none was sent
// or answered; Quickest marks the shortest.
type Gateway struct {
	ID            string `json:"id"` // what enroll --gateway takes; the hub's own is self
	Name          string `json:"name"`
	Location      string `json:"location,omitempty"`
	URL           string `json:"url"`
	Status        string `json:"status"` // online or offline
	OnlineBoxes   *int   `json:"online_boxes,omitempty"`
	TotalBoxes    *int   `json:"total_boxes,omitempty"`
	OpenToMembers bool   `json:"open_to_members"`
	RoundTripMS   *int64 `json:"round_trip_ms,omitempty"`
	Quickest      bool   `json:"quickest"`
}

// LeftOut is an entry of the hub's list the agent does not offer, and why.
type LeftOut struct {
	ID     string `json:"id,omitempty"`
	Reason string `json:"reason"`
}

// GatewayList is written as [] when empty, as List is.
type GatewayList []Gateway

// MarshalJSON writes an empty list as [].
func (l GatewayList) MarshalJSON() ([]byte, error) { return jsonList(l) }

// LeftOutList is written as [] when empty, as List is.
type LeftOutList []LeftOut

// MarshalJSON writes an empty list as [].
func (l LeftOutList) MarshalJSON() ([]byte, error) { return jsonList(l) }

func jsonList[T any](l []T) ([]byte, error) {
	if l == nil {
		return []byte("[]"), nil
	}
	return json.Marshal(l)
}

// Updated is update's result.
type Updated struct {
	CurrentVersion string `json:"current_version,omitempty"`
	NewVersion     string `json:"new_version,omitempty"`
	BinaryPath     string `json:"binary_path,omitempty"`
	SHA256         string `json:"sha256,omitempty"`
	Updated        bool   `json:"updated"`
	UpToDate       bool   `json:"up_to_date"`
	CheckOnly      bool   `json:"check_only,omitempty"`
	Restarted      bool   `json:"restarted,omitempty"`
	Service        string `json:"service,omitempty"`
}

// UpdateNotice: the gateway sent an advisory or required update message, or an operator notice.
// When Level is "required", run stops with CodeUnsupportedVersion instead of reconnecting in a loop.
type UpdateNotice struct {
	Level          string `json:"level"`
	Code           string `json:"code,omitempty"`
	CurrentVersion string `json:"current_version,omitempty"`
	MinVersion     string `json:"min_version,omitempty"`
	LatestVersion  string `json:"latest_version,omitempty"`
	Message        string `json:"message"`
	UpdateCommand  string `json:"update_command,omitempty"`
	DocsURL        string `json:"docs_url,omitempty"`
}

// Failure is the last line of a command that failed: Code is a stable code (Code*), Message the
// text a person reads.
type Failure struct {
	Code    string `json:"error"`
	Message string `json:"message"`
}

func (*Starting) Type() string       { return "starting" }
func (*EngineDetected) Type() string { return "engine_detected" }
func (*EngineLost) Type() string     { return "engine_lost" }
func (*ModelsChanged) Type() string  { return "models_changed" }
func (*Connected) Type() string      { return "connected" }
func (*Disconnected) Type() string   { return "disconnected" }
func (*Call) Type() string           { return "call" }
func (*ShuttingDown) Type() string   { return "shutting_down" }
func (*Stopped) Type() string        { return "stopped" }
func (*Confirm) Type() string        { return "confirm" }
func (*Enrolled) Type() string       { return "enrolled" }
func (*Configured) Type() string     { return "configured" }
func (*Gateways) Type() string       { return "gateways" }
func (*Updated) Type() string        { return "updated" }
func (*UpdateNotice) Type() string   { return "update_notice" }
func (*Failure) Type() string        { return "error" }

func (*Starting) Text() string       { return "" }
func (*EngineDetected) Text() string { return "" }
func (*EngineLost) Text() string     { return "" }
func (*Call) Text() string           { return "" }

func (e *ModelsChanged) Text() string {
	var lines []string
	for _, m := range e.Withdrawn {
		lines = append(lines, "rescan: "+m+" is no longer served; withdrawn")
	}
	for _, m := range e.Returned {
		lines = append(lines, "rescan: "+m+" is served again; shared")
	}
	return strings.Join(lines, "\n")
}

func (e *Connected) Text() string {
	return fmt.Sprintf("connected: %s is online at %s, sharing %s. Press Ctrl-C or run ct-agent stop to stop sharing.",
		e.Box, e.API, strings.Join(e.Models, ", "))
}

func (e *Disconnected) Text() string {
	retry := time.Duration(e.RetryInMS) * time.Millisecond
	switch {
	case e.TokenRefused:
		return fmt.Sprintf("the gateway refused the box token for %s; reading %s again in %s", e.Box, e.Config, retry)
	case e.WasConnected:
		return fmt.Sprintf("disconnected (%s); reconnecting in %s", e.Reason, retry)
	}
	return fmt.Sprintf("could not connect (%s); reconnecting in %s", e.Reason, retry)
}

func (e *ShuttingDown) Text() string {
	switch {
	case e.Mode != ModeDrain || e.InFlight == 0:
		return ""
	case e.InFlight == 1:
		return "draining: 1 call in flight finishes first; new calls get 503 meanwhile"
	}
	return fmt.Sprintf("draining: %d calls in flight finish first; new calls get 503 meanwhile", e.InFlight)
}

func (e *Stopped) Text() string {
	if e.Reason == ReasonAlreadyServing {
		return fmt.Sprintf("%s is already serving %s from %s and takes any new enrollment saved there, so this run ends here",
			e.Holder, e.Box, e.Config)
	}
	return fmt.Sprintf("stopped: %s is offline", e.Box)
}

func (e *Confirm) Text() string {
	return "\nConfirmation code: " + e.ConfirmCode + "\nType it on the page and press Confirm.\n" +
		"Waiting for Confirm on the page (up to 10 minutes)."
}

func (e *Enrolled) Text() string {
	s := fmt.Sprintf("\nEnrolled %s.\nAPI: %s\nCard: %s/#%s\n", e.Box, e.API, e.Server, e.Box)
	if e.BoxToken != "" {
		return s + "Saved the configuration in " + e.Config + " without the box token\n" + TokenLinePrefix + e.BoxToken +
			"\nServe it with: ct-agent run --token-stdin, with the box token on standard input"
	}
	return s + "Saved the box token in " + e.Config + "\nServe it with: ct-agent run"
}

func (e *Configured) Text() string {
	if e.HoursAlone {
		return "Updated " + e.Config + ".\nA running ct-agent follows the new hours within 30 seconds. Restart one that started before version 0.1.39."
	}
	return "Updated " + e.Config + ".\nStart or restart ct-agent run to publish the updated card."
}

func (e *Gateways) Text() string {
	var b strings.Builder
	if len(e.Gateways) == 0 {
		fmt.Fprintf(&b, "%s lists no gateway.", e.Hub)
	} else {
		fmt.Fprintf(&b, "Community gateways listed by %s\n\n", e.Hub)
	}
	for _, g := range e.Gateways {
		b.WriteString(g.ID)
		if g.ID == "self" {
			b.WriteString(" (the hub)")
		}
		b.WriteString("\n  " + g.Name)
		if g.Location != "" {
			b.WriteString(", " + g.Location)
		}
		facts := []string{g.Status}
		if g.OnlineBoxes != nil && g.TotalBoxes != nil {
			facts = append(facts, fmt.Sprintf("%d of %d boxes online", *g.OnlineBoxes, *g.TotalBoxes))
		}
		if g.RoundTripMS != nil {
			facts = append(facts, fmt.Sprintf("%d ms", *g.RoundTripMS))
		}
		if g.Quickest {
			facts = append(facts, "quickest from here")
		}
		if !g.OpenToMembers {
			facts = append(facts, "members chosen by its steward")
		}
		b.WriteString("\n  " + g.URL + "\n  " + strings.Join(facts, ", ") + "\n\n")
	}
	if len(e.Gateways) == 0 && len(e.LeftOut) > 0 {
		b.WriteString("\n\n")
	}
	for i, l := range e.LeftOut {
		who := l.ID
		if who == "" {
			who = "an entry"
		}
		fmt.Fprintf(&b, "Left out %s: %s", who, l.Reason)
		if i < len(e.LeftOut)-1 {
			b.WriteString("\n")
		} else if len(e.Gateways) > 0 {
			b.WriteString("\n\n")
		}
	}
	if len(e.Gateways) > 0 {
		b.WriteString("You choose the gateway. Get a code from its own page, then run: ct-agent enroll CODE --gateway ID")
	}
	return b.String()
}

func (e *Updated) Text() string {
	switch {
	case e.UpToDate:
		if e.CurrentVersion != "" {
			return e.CurrentVersion + " is already up to date."
		}
		return "ct-agent is already up to date."
	case e.CheckOnly:
		if e.NewVersion != "" {
			return fmt.Sprintf("Update available: %s -> %s (SHA-256 %s). Run ct-agent update to install.", e.CurrentVersion, e.NewVersion, e.SHA256)
		}
		return fmt.Sprintf("Update available for %s (SHA-256 %s). Run ct-agent update to install.", e.CurrentVersion, e.SHA256)
	case e.Updated:
		var s string
		if e.NewVersion != "" {
			s = fmt.Sprintf("Updated %s -> %s at %s.", e.CurrentVersion, e.NewVersion, e.BinaryPath)
		} else {
			s = fmt.Sprintf("Updated ct-agent at %s (previous version: %s, SHA-256 %s).", e.BinaryPath, e.CurrentVersion, e.SHA256)
		}
		if e.Restarted && e.Service != "" {
			s += fmt.Sprintf("\nRestarted %s service.", e.Service)
		}
		return s
	default:
		return "ct-agent update finished."
	}
}

func (e *UpdateNotice) Text() string {
	prefix := "gateway notice"
	switch e.Level {
	case "required":
		prefix = "update required"
	case "advisory":
		prefix = "update available"
	}
	s := prefix + ": " + e.Message
	if e.UpdateCommand != "" && !strings.Contains(e.Message, e.UpdateCommand) {
		s += "\nupdate with: " + e.UpdateCommand
	}
	return s
}

func (e *Failure) Text() string { return "ct-agent: " + e.Message }

// The error codes of Failure. A code keeps its meaning; a later release may add codes.
const (
	CodeUsage              = "usage"               // a command, flag or argument is wrong
	CodeNotEnrolled        = "not_enrolled"        // there is no config.json
	CodeConfigInvalid      = "config_invalid"      // config.json cannot be read or lacks what the command needs
	CodeEngineAddress      = "engine_address"      // the engine address is not a loopback address
	CodeEngineUnavailable  = "engine_unavailable"  // no engine answers
	CodeModelUnavailable   = "model_unavailable"   // the engine lacks the model, or has none
	CodeGatewayUnreachable = "gateway_unreachable" // the gateway cannot be reached
	CodeGatewayRefused     = "gateway_refused"     // the gateway answered with an error
	CodeTokenRefused       = "token_refused"       // the gateway no longer accepts the box token
	CodeBoxDisabled        = "box_disabled"        // the operator disabled the box
	CodeUnsupportedVersion = "unsupported_version" // the gateway requires a newer ct-agent version
	CodeConfirmTimeout     = "confirm_timeout"     // nobody pressed Confirm within 10 minutes
	CodeLocked             = "locked"              // another run holds this configuration, and serves another box or gateway or does not say which
	CodeStopped            = "stopped"             // a signal stopped the command before it finished
	CodeInternal           = "internal"            // anything else
)

type codedError struct {
	code string
	err  error
}

func (e *codedError) Error() string { return e.err.Error() }
func (e *codedError) Unwrap() error { return e.err }

// WithCode gives err the code its error line carries. An error that carries a code already keeps
// it, so the code set nearest the cause wins, and an error a cancelled context caused takes
// CodeStopped whatever code the call site gives. The text stays err's, so the human line is as before.
func WithCode(code string, err error) error {
	var c *codedError
	if err == nil || errors.As(err, &c) {
		return err
	}
	if errors.Is(err, context.Canceled) { // a stop cut the work short: it is no engine or gateway failure
		code = CodeStopped
	}
	return &codedError{code: code, err: err}
}

// Code is err's code: the one WithCode gave it, CodeStopped for a cancelled context, CodeInternal
// for any other error, and "" for nil.
func Code(err error) string {
	var c *codedError
	switch {
	case err == nil:
		return ""
	case errors.As(err, &c):
		return c.code
	case errors.Is(err, context.Canceled):
		return CodeStopped
	}
	return CodeInternal
}

// Writer writes reports as JSON lines, one Write each, so lines from many goroutines stay whole.
type Writer struct {
	mu  sync.Mutex
	w   io.Writer
	now func() time.Time
}

// NewWriter writes to w.
func NewWriter(w io.Writer) *Writer { return &Writer{w: w, now: time.Now} }

// Write writes ev as one line: v, type and time, then ev's fields.
func (w *Writer) Write(ev Event) error {
	b, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	line := fmt.Appendf(nil, `{"v":%d,"type":%q,"time":%q`, Version, ev.Type(), w.now().UTC().Format(TimeFormat))
	if len(b) > 2 { // b is "{...}": its fields follow the head's
		line = append(append(line, ','), b[1:]...)
	} else {
		line = append(line, '}')
	}
	_, err = w.w.Write(append(line, '\n'))
	return err
}
