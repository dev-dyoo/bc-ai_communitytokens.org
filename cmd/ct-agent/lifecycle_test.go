package main

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/past5/communitytokens.org/internal/agent"
	"github.com/past5/communitytokens.org/internal/proto"
)

const stopCmdHelperEnv = "CT_AGENT_STOP_CMD_HELPER"

// TestStopCommandEndsRunningAgent starts a real ct-agent run subprocess holding its lock file,
// runs ct-agent stop against the same config, and verifies clean shutdown and idempotent re-run.
func TestStopCommandEndsRunningAgent(t *testing.T) {
	if os.Getenv(stopCmdHelperEnv) == "1" {
		os.Args = []string{"ct-agent", "run", "--config", os.Getenv(stopCmdHelperEnv + "_CONFIG")}
		main()
		return
	}
	if runtime.GOOS == "windows" {
		t.Skip("SIGTERM graceful stop test runs on macOS and Linux")
	}

	engMux := http.NewServeMux()
	engMux.HandleFunc("GET /api/version", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"version":"0.40.21"}`)
	})
	engMux.HandleFunc("GET /api/tags", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"models":[{"name":"qwen2.5:0.5b","details":{"parameter_size":"494M","quantization_level":"Q4_K_M"}}]}`)
	})
	engMux.HandleFunc("GET /api/ps", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"models":[]}`)
	})
	engMux.HandleFunc("POST /api/show", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"model_info":{"qwen2.context_length":32768},"capabilities":["completion"]}`)
	})
	engMux.HandleFunc("GET /v1/models", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"object":"list","data":[{"id":"qwen2.5:0.5b","object":"model"}]}`)
	})
	eng := httptest.NewServer(engMux)
	t.Cleanup(eng.Close)

	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/agent/connect" {
			http.NotFound(w, r)
			return
		}
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = ws.CloseNow() }()
		codec := proto.NewCodec(ws)
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		_, err = codec.Recv(ctx)
		if err == nil {
			err = codec.Send(ctx, proto.Frame{T: "welcome", Header: map[string]string{"box": "sevslaptop"}})
		}
		cancel()
		if err != nil {
			return
		}
		for {
			if _, err := codec.Recv(r.Context()); err != nil {
				return
			}
		}
	}))
	t.Cleanup(gw.Close)

	cfgPath := filepath.Join(t.TempDir(), ".communitytokens", "config.json")
	if err := agent.SaveConfig(cfgPath, agent.Config{
		Server:        gw.URL,
		Box:           "sevslaptop",
		Token:         "ctt_test",
		Models:        []string{"qwen2.5:0.5b"},
		EngineBaseURL: eng.URL,
	}); err != nil {
		t.Fatal(err)
	}

	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestStopCommandEndsRunningAgent$") //nolint:gosec // G204: the test binary runs itself
	cmd.Env = append(os.Environ(), stopCmdHelperEnv+"=1", stopCmdHelperEnv+"_CONFIG="+cfgPath)
	outPipe, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var childStderr bytes.Buffer
	cmd.Stderr = &childStderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
	})

	connected := make(chan struct{})
	linesDone := make(chan string, 1)
	go func() {
		var buf strings.Builder
		sc := bufio.NewScanner(outPipe)
		sent := false
		for sc.Scan() {
			line := sc.Text()
			buf.WriteString(line)
			buf.WriteByte('\n')
			if !sent && strings.Contains(line, "connected: sevslaptop is online") {
				sent = true
				close(connected)
			}
		}
		linesDone <- buf.String()
	}()

	select {
	case <-connected:
	case <-time.After(10 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatalf("child agent did not connect; stderr=%q", childStderr.String())
	}

	var stopOut, stopErr bytes.Buffer
	if code := run(t.Context(), []string{"stop", "--config", cfgPath}, &stopOut, &stopErr); code != 0 {
		t.Fatalf("ct-agent stop: exit %d\nstdout: %s\nstderr: %s", code, stopOut.String(), stopErr.String())
	}
	if !strings.Contains(stopOut.String(), "Stopped ct-agent") || !strings.Contains(stopOut.String(), "sevslaptop") {
		t.Errorf("stop output = %q, want stopped message for sevslaptop", stopOut.String())
	}

	if err := cmd.Wait(); err != nil {
		t.Fatalf("child agent exited with error after stop: %v\nstderr: %s", err, childStderr.String())
	}
	childOut := <-linesDone
	if !strings.Contains(childOut, "stopped: sevslaptop is offline") {
		t.Errorf("child agent output lacks clean offline line:\n%s", childOut)
	}

	// Stopping again when no agent is running exits 0 with a clear message.
	var againOut, againErr bytes.Buffer
	if code := run(t.Context(), []string{"stop", "--config", cfgPath}, &againOut, &againErr); code != 0 {
		t.Fatalf("second ct-agent stop: exit %d\nstdout: %s\nstderr: %s", code, againOut.String(), againErr.String())
	}
	if !strings.Contains(againOut.String(), "not running") {
		t.Errorf("second stop output = %q, want not running message", againOut.String())
	}
}

// TestLifecycleCLIHelpAndSubcommands verifies help lists stop, service, and uninstall with the
// public-ledger notice, and CLI flag/subcommand validation works.
func TestLifecycleCLIHelpAndSubcommands(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := run(t.Context(), []string{"help"}, &out, &errOut); code != 0 {
		t.Fatalf("help exit %d: %s", code, errOut.String())
	}
	helpText := strings.Join(strings.Fields(out.String()), " ")
	for _, want := range []string{
		"ct-agent stop",
		"ct-agent pause",
		"ct-agent resume",
		"ct-agent service",
		"ct-agent uninstall",
		"Public ledger rows stay public",
	} {
		if !strings.Contains(helpText, want) {
			t.Errorf("help output lacks %q:\n%s", want, out.String())
		}
	}

	// Bad service subcommand exits 2.
	out.Reset()
	errOut.Reset()
	if code := run(t.Context(), []string{"service", "bogus"}, &out, &errOut); code != 2 {
		t.Fatalf("service bogus exit %d, want 2 (stderr: %s)", code, errOut.String())
	}

	// Service install/remove and uninstall --yes work through run() under a temp HOME.
	if runtime.GOOS == "darwin" || runtime.GOOS == "linux" {
		home := t.TempDir()
		t.Setenv("HOME", home)
		out.Reset()
		errOut.Reset()
		if code := run(t.Context(), []string{"service", "install"}, &out, &errOut); code != 0 {
			t.Fatalf("service install exit %d: %s", code, errOut.String())
		}
		out.Reset()
		errOut.Reset()
		if code := run(t.Context(), []string{"service", "remove"}, &out, &errOut); code != 0 {
			t.Fatalf("service remove exit %d: %s", code, errOut.String())
		}
		out.Reset()
		errOut.Reset()
		if code := run(t.Context(), []string{"uninstall", "--yes"}, &out, &errOut); code != 0 {
			t.Fatalf("uninstall --yes exit %d: %s", code, errOut.String())
		}
		if !strings.Contains(out.String(), "Public ledger rows stay public") {
			t.Errorf("uninstall CLI output lacks public ledger notice:\n%s", out.String())
		}
	}
}

// TestPauseAndResumeCommands (#260): each command reaches the configuration it is given, takes no
// argument, and exits 1 on a computer that is not enrolled.
func TestPauseAndResumeCommands(t *testing.T) {
	config := filepath.Join(t.TempDir(), "config.json")
	if err := agent.SaveConfig(config, agent.Config{Server: "https://communitytokens.org", Box: "sevslaptop", Token: "ctt_test"}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		args   []string
		code   int
		says   string
		paused bool
	}{
		{[]string{"pause", "--config", config}, 0, "Paused sevslaptop.", true},
		{[]string{"pause", "now", "--config", config}, 2, "Usage: ct-agent pause [--config PATH]", true},
		{[]string{"resume", "now", "--config", config}, 2, "Usage: ct-agent resume [--config PATH]", true},
		{[]string{"resume", "--config", config}, 0, "Resumed sevslaptop.", false},
		{[]string{"pause", "--config", config + ".none"}, 1, "not enrolled", false},
		{[]string{"resume", "--config", config + ".none"}, 1, "not enrolled", false},
	} {
		var out bytes.Buffer
		if code := run(t.Context(), tc.args, &out, &out); code != tc.code || !strings.Contains(out.String(), tc.says) {
			t.Errorf("%q: exit %d, output %q; want %d and %q", tc.args, code, out.String(), tc.code, tc.says)
		}
		if cfg, err := agent.LoadConfig(config); err != nil || cfg.Paused != tc.paused {
			t.Errorf("%q: saved paused %v (%v), want %v", tc.args, cfg.Paused, err, tc.paused)
		}
	}
}
