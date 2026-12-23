package agent

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/past5/communitytokens.org/internal/agent/event"
	"github.com/past5/communitytokens.org/internal/proto"
)

func TestRunStopsWithClearMessageOnRequiredUpdateNotice(t *testing.T) {
	eng := newStubEngine(t)
	var dials atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/agent/connect" {
			http.NotFound(w, r)
			return
		}
		dials.Add(1)
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = ws.CloseNow() }()
		c := proto.NewCodec(ws)
		if _, err := c.Recv(r.Context()); err != nil {
			return
		}
		_ = c.Send(r.Context(), proto.Frame{
			T: "notice",
			Notice: &proto.Notice{
				Level:          "required",
				Code:           "unsupported_version",
				CurrentVersion: Version,
				MinVersion:     "0.2.0",
				LatestVersion:  "0.2.1",
				Message:        "ct-agent " + Version + " is no longer supported (minimum 0.2.0): relay protocol updated",
				UpdateCommand:  "ct-agent update",
			},
		})
		_ = ws.Close(websocket.StatusPolicyViolation, "unsupported version; run ct-agent update")
	}))
	t.Cleanup(srv.Close)

	cfgPath := filepath.Join(t.TempDir(), "config.json")
	if err := SaveConfig(cfgPath, Config{
		Server:        srv.URL,
		Box:           "oldbox",
		Token:         "tok-1",
		Models:        []string{"llama3.2:latest"},
		EngineBaseURL: eng.srv.URL,
	}); err != nil {
		t.Fatal(err)
	}

	var out syncBuf
	env := Env{
		ConfigPath: cfgPath,
		Out:        &out,
		Hardware:   func(context.Context) (proto.Hardware, error) { return proto.Hardware{OS: "macOS", Arch: "arm64"}, nil },
		Hostname:   func() string { return "mac" },
		Sleep:      func(context.Context, time.Duration) error { return nil },
	}
	evs := withEvents(&env)

	err := Run(t.Context(), env)
	if err == nil {
		t.Fatal("expected fatal unsupported_version error, got nil")
	}
	if event.Code(err) != event.CodeUnsupportedVersion {
		t.Fatalf("event.Code(err) = %q, want %q (err=%v)", event.Code(err), event.CodeUnsupportedVersion, err)
	}
	if !strings.Contains(err.Error(), "0.2.0") || !strings.Contains(err.Error(), "ct-agent update") {
		t.Fatalf("error message lacks reason or update command: %q", err.Error())
	}
	if dials.Load() != 1 {
		t.Fatalf("agent dialled %d times, want 1 (must stop instead of looping)", dials.Load())
	}
	notices := ofType(t, evs, "update_notice")
	if len(notices) != 1 || notices[0]["level"] != "required" || notices[0]["min_version"] != "0.2.0" {
		t.Fatalf("update_notice events = %+v", notices)
	}
}

func TestRunEmitsAdvisoryWelcomeNoticeAndStaysOnline(t *testing.T) {
	eng := newStubEngine(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = ws.CloseNow() }()
		c := proto.NewCodec(ws)
		if _, err := c.Recv(r.Context()); err != nil {
			return
		}
		_ = c.Send(r.Context(), proto.Frame{
			T:      "welcome",
			Header: map[string]string{"box": "macbox"},
			Notice: &proto.Notice{
				Level:          "advisory",
				Code:           "update_available",
				CurrentVersion: Version,
				LatestVersion:  "0.1.99",
				Message:        "ct-agent 0.1.99 is available (running " + Version + ")",
				UpdateCommand:  "ct-agent update",
			},
		})
		// Stay open until client disconnects.
		for {
			if _, err := c.Recv(r.Context()); err != nil {
				return
			}
		}
	}))
	t.Cleanup(srv.Close)

	cfgPath := filepath.Join(t.TempDir(), "config.json")
	if err := SaveConfig(cfgPath, Config{
		Server:        srv.URL,
		Box:           "macbox",
		Token:         "tok-1",
		Models:        []string{"llama3.2:latest"},
		EngineBaseURL: eng.srv.URL,
	}); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var out syncBuf
	env := Env{
		ConfigPath: cfgPath,
		Out:        &out,
		Hardware:   func(context.Context) (proto.Hardware, error) { return proto.Hardware{OS: "macOS", Arch: "arm64"}, nil },
		Hostname:   func() string { return "mac" },
		Sleep:      func(context.Context, time.Duration) error { return nil },
	}
	evs := withEvents(&env)

	done := make(chan error, 1)
	go func() { done <- Run(ctx, env) }()

	waitType(t, evs, "connected", 1)
	notice := waitType(t, evs, "update_notice", 1)
	if notice["level"] != "advisory" || notice["latest_version"] != "0.1.99" {
		t.Fatalf("advisory notice = %+v", notice)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("clean stop err = %v", err)
	}
}

func TestRunStopsOnLiveRequiredNoticeAndHTTP426(t *testing.T) {
	eng := newStubEngine(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "ct-agent 0.1.16 is unsupported (minimum 0.2.0); run ct-agent update", http.StatusUpgradeRequired)
	}))
	t.Cleanup(srv.Close)

	cfgPath := filepath.Join(t.TempDir(), "config.json")
	if err := SaveConfig(cfgPath, Config{
		Server:        srv.URL,
		Box:           "macbox",
		Token:         "tok-1",
		Models:        []string{"llama3.2:latest"},
		EngineBaseURL: eng.srv.URL,
	}); err != nil {
		t.Fatal(err)
	}

	var out syncBuf
	env := Env{
		ConfigPath: cfgPath,
		Out:        &out,
		Hardware:   func(context.Context) (proto.Hardware, error) { return proto.Hardware{OS: "macOS", Arch: "arm64"}, nil },
		Hostname:   func() string { return "mac" },
		Sleep:      func(context.Context, time.Duration) error { return nil },
	}
	err := Run(t.Context(), env)
	if err == nil || event.Code(err) != event.CodeUnsupportedVersion {
		t.Fatalf("HTTP 426 err = %v (code %q), want unsupported_version", err, event.Code(err))
	}
	if !strings.Contains(err.Error(), "minimum 0.2.0") {
		t.Fatalf("HTTP 426 body not surfaced in error: %q", err.Error())
	}
}

func TestRunStopsOnMidSessionRequiredNotice(t *testing.T) {
	eng := newStubEngine(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = ws.CloseNow() }()
		c := proto.NewCodec(ws)
		if _, err := c.Recv(r.Context()); err != nil {
			return
		}
		if err := c.Send(r.Context(), proto.Frame{T: "welcome", Header: map[string]string{"box": "livebox"}}); err != nil {
			return
		}
		_ = c.Send(r.Context(), proto.Frame{
			T: "notice",
			Notice: &proto.Notice{
				Level:         "required",
				Code:          "unsupported_version",
				MinVersion:    "0.2.0",
				Message:       "gateway upgraded; ct-agent 0.2.0 required",
				UpdateCommand: "ct-agent update",
			},
		})
		_ = ws.Close(websocket.StatusPolicyViolation, "update required")
	}))
	t.Cleanup(srv.Close)

	cfgPath := filepath.Join(t.TempDir(), "config.json")
	if err := SaveConfig(cfgPath, Config{
		Server:        srv.URL,
		Box:           "livebox",
		Token:         "tok-1",
		Models:        []string{"llama3.2:latest"},
		EngineBaseURL: eng.srv.URL,
	}); err != nil {
		t.Fatal(err)
	}

	var out syncBuf
	env := Env{
		ConfigPath: cfgPath,
		Out:        &out,
		Hardware:   func(context.Context) (proto.Hardware, error) { return proto.Hardware{OS: "macOS", Arch: "arm64"}, nil },
		Hostname:   func() string { return "mac" },
		Sleep:      func(context.Context, time.Duration) error { return nil },
	}
	evs := withEvents(&env)

	err := Run(t.Context(), env)
	if err == nil || event.Code(err) != event.CodeUnsupportedVersion {
		t.Fatalf("mid-session required notice err = %v (code %q), want unsupported_version", err, event.Code(err))
	}
	notices := ofType(t, evs, "update_notice")
	if len(notices) != 1 || notices[0]["level"] != "required" {
		t.Fatalf("notices = %+v", notices)
	}
}
