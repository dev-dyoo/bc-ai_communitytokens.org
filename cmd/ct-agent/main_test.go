package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/past5/communitytokens.org/internal/agent"
)

// TestPromptInput: enroll asks "Share which model?" on the terminal whenever there is one, and
// closes it when enroll is done. install.sh runs enroll with standard input from /dev/null, a
// character device that is no terminal; reading it gave model 1 without a question. With no
// terminal, a character device on standard input other than /dev/null is read.
func TestPromptInput(t *testing.T) {
	open := func(name string) *os.File {
		f, err := os.Open(name) //nolint:gosec // G304: name is os.DevNull or /dev/zero, the devices the test reads
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = f.Close() })
		return f
	}
	null, zero := open(os.DevNull), open("/dev/zero")
	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pr.Close(); _ = pw.Close() })
	noTTY := func() (*os.File, error) { return nil, errors.New("device not configured") }
	for _, tc := range []struct {
		name     string
		stdin    *os.File
		terminal bool // a terminal opens
		want     string
	}{
		{"install.sh in a terminal", null, true, "terminal"},
		{"piped, in a terminal", pr, true, "terminal"},
		{"/dev/zero, in a terminal", zero, true, "terminal"},
		{"/dev/null, no terminal", null, false, "none"},
		{"piped, no terminal", pr, false, "none"},
		{"/dev/zero, no terminal", zero, false, "stdin"},
	} {
		term, tw, err := os.Pipe() // stands in for the terminal
		if err != nil {
			t.Fatal(err)
		}
		openTTY := noTTY
		if tc.terminal {
			openTTY = func() (*os.File, error) { return term, nil }
		}
		got, done := promptInput(tc.stdin, openTTY)
		which := map[io.Reader]string{nil: "none", io.Reader(term): "terminal", io.Reader(tc.stdin): "stdin"}[got]
		if which != tc.want {
			t.Errorf("%s: reads %q, want %q", tc.name, which, tc.want)
		}
		done()
		_ = tw.Close() // a read of the terminal now ends at once: EOF while open, ErrClosed once closed
		if _, err := term.Read(make([]byte, 1)); tc.terminal != errors.Is(err, os.ErrClosed) {
			t.Errorf("%s: after done the terminal read gave %v; closed should be %v", tc.name, err, tc.terminal)
		}
		if _, err := tc.stdin.Stat(); err != nil {
			t.Errorf("%s: done closed standard input: %v", tc.name, err)
		}
		_ = term.Close()
	}
}

// TestParseArgs: flags may come before or after the enrollment code.
func TestParseArgs(t *testing.T) {
	for _, args := range [][]string{
		{"CODE", "--model", "qwen4:35b-a3b", "--server", "http://127.0.0.1:8080"},
		{"--model", "qwen4:35b-a3b", "CODE", "--server=http://127.0.0.1:8080"},
		{"--server", "http://127.0.0.1:8080", "--model=qwen4:35b-a3b", "CODE"},
	} {
		fs := flag.NewFlagSet("t", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		server, model := fs.String("server", "", ""), fs.String("model", "", "")
		pos, err := parseArgs(fs, args)
		if err != nil || !reflect.DeepEqual(pos, []string{"CODE"}) || *server != "http://127.0.0.1:8080" || *model != "qwen4:35b-a3b" {
			t.Errorf("%q: pos %q server %q model %q err %v", args, pos, *server, *model, err)
		}
	}
}

// TestPreloadFlag: run preloads the first shared model unless --no-preload says otherwise, and the
// help says what the flag turns off and why a producer would. Other commands take no such flag.
func TestPreloadFlag(t *testing.T) {
	var got []bool
	runAgent = func(_ context.Context, env agent.Env) error {
		got = append(got, env.Preload)
		return nil
	}
	t.Cleanup(func() { runAgent = agent.Run })
	config := filepath.Join(t.TempDir(), "config.json")
	for _, tc := range []struct {
		args   []string
		code   int
		want   []bool
		errOut string
	}{
		{[]string{"run", "--config", config}, 0, []bool{true}, ""},
		{[]string{"run", "--no-preload", "--config", config}, 0, []bool{false}, ""},
		{[]string{"run", "--no-preload=false", "--config", config}, 0, []bool{true}, ""},
		{[]string{"status", "--no-preload"}, 2, nil, "flag provided but not defined: -no-preload"},
	} {
		got = nil
		var errOut bytes.Buffer
		if code := run(context.Background(), tc.args, io.Discard, &errOut); code != tc.code || !reflect.DeepEqual(got, tc.want) ||
			!strings.Contains(errOut.String(), tc.errOut) {
			t.Errorf("%q: exit %d, agent got %v\nstderr %q", tc.args, code, got, errOut.String())
		}
	}
	var out bytes.Buffer
	help := func() string { return strings.Join(strings.Fields(out.String()), " ") }
	if code := run(context.Background(), []string{"run", "--help"}, &out, io.Discard); code != 0 ||
		!strings.Contains(out.String(), "Usage: ct-agent run [--keep-alive DURATION] [--no-preload] [--rescan-every DURATION] [--token-stdin | --token-fd N] [--online SCHEDULE] [--engine-key-fd N] [--events json] [--config PATH]") ||
		!strings.Contains(help(), "-no-preload leave the first shared model unloaded until a call needs it") ||
		!strings.Contains(help(), "a large model holds the computer's memory while it stays loaded") {
		t.Errorf("run --help: exit %d\n%s", code, out.String())
	}
	out.Reset()
	if code := run(context.Background(), []string{"help"}, &out, io.Discard); code != 0 ||
		!strings.Contains(help(), "ct-agent run [--keep-alive DURATION] [--no-preload]") ||
		!strings.Contains(help(), "loads the first shared model once connected and keeps it loaded") {
		t.Errorf("help: exit %d\n%s", code, out.String())
	}
}

// TestKeepAliveFlag: run takes --keep-alive as a Go duration, 30m when it is left out; 0 reaches
// the agent as 0, which leaves Ollama's own setting. A value that is no duration, or below 0, stops
// run before it starts, with the flag's usage.
func TestKeepAliveFlag(t *testing.T) {
	var got []time.Duration
	runAgent = func(_ context.Context, env agent.Env) error {
		got = append(got, env.KeepAlive)
		return nil
	}
	t.Cleanup(func() { runAgent = agent.Run })
	config := filepath.Join(t.TempDir(), "config.json")
	for _, tc := range []struct {
		args   []string
		code   int
		want   time.Duration // what the agent got, when it ran
		errOut string
	}{
		{[]string{"run", "--config", config}, 0, 30 * time.Minute, ""},
		{[]string{"run", "--keep-alive", "2h", "--config", config}, 0, 2 * time.Hour, ""},
		{[]string{"run", "--keep-alive=90s", "--config", config}, 0, 90 * time.Second, ""},
		{[]string{"run", "--keep-alive", "0", "--config", config}, 0, 0, ""},
		{[]string{"run", "--keep-alive", "30", "--config", config}, 2, 0, `invalid value "30" for flag -keep-alive`},
		{[]string{"run", "--keep-alive", "half an hour", "--config", config}, 2, 0, `invalid value "half an hour" for flag -keep-alive`},
		{[]string{"run", "--keep-alive", "-5m", "--config", config}, 2, 0, "--keep-alive must be 0 or more, such as 30m or 2h"},
		{[]string{"run", "--keep-alive"}, 2, 0, "flag needs an argument: -keep-alive"},
		{[]string{"status", "--keep-alive", "2h"}, 2, 0, "flag provided but not defined: -keep-alive"},
	} {
		got = nil
		var out, errOut bytes.Buffer
		code := run(context.Background(), tc.args, &out, &errOut)
		ran := code == 0
		if code != tc.code || !strings.Contains(errOut.String(), tc.errOut) || (ran && !reflect.DeepEqual(got, []time.Duration{tc.want})) ||
			(!ran && got != nil) {
			t.Errorf("%q: exit %d, agent got %v\nstderr %q", tc.args, code, got, errOut.String())
		}
		if tc.code == 2 && tc.args[0] == "run" && !strings.Contains(errOut.String(), "Usage: ct-agent run") {
			t.Errorf("%q: no usage line in %q", tc.args, errOut.String())
		}
	}
	// The help says which calls the keep-alive reaches: every shared model's on Ollama. A native
	// chat carries it, and after a call through Ollama's OpenAI-compatible API ct-agent sends it
	// on its own. Other engines keep their own setting.
	var out bytes.Buffer
	help := func() string { return strings.Join(strings.Fields(out.String()), " ") }
	if code := run(context.Background(), []string{"run", "--help"}, &out, io.Discard); code != 0 ||
		!strings.Contains(out.String(), "Usage: ct-agent run [--keep-alive DURATION] [--no-preload] [--rescan-every DURATION] [--token-stdin | --token-fd N] [--online SCHEDULE] [--engine-key-fd N] [--events json] [--config PATH]") ||
		!strings.Contains(out.String(), "-keep-alive duration") || !strings.Contains(out.String(), "(default 30m0s)") ||
		!strings.Contains(help(), "how long Ollama keeps a shared model loaded after each call") ||
		!strings.Contains(help(), "after a call through Ollama's OpenAI-compatible API, ct-agent sends it in a short call of its own") ||
		!strings.Contains(help(), "other engines keep their own setting") {
		t.Errorf("run --help: exit %d\n%s", code, out.String())
	}
	out.Reset()
	if code := run(context.Background(), []string{"help"}, &out, io.Discard); code != 0 ||
		!strings.Contains(help(), "Ollama keeps each shared model loaded DURATION after each call") {
		t.Errorf("help: exit %d\n%s", code, out.String())
	}
}

// TestRescanEveryFlag: run takes --rescan-every as a Go duration, polls every 30 s without it, and
// polls nothing with 0. A value that is no duration, or less than 0, stops run before it starts,
// with the reason and usage.
func TestRescanEveryFlag(t *testing.T) {
	var got []time.Duration
	runAgent = func(_ context.Context, env agent.Env) error {
		got = append(got, env.RescanEvery)
		return nil
	}
	t.Cleanup(func() { runAgent = agent.Run })
	config := filepath.Join(t.TempDir(), "config.json")
	for _, tc := range []struct {
		args   []string
		code   int
		want   time.Duration
		errOut string
	}{
		{[]string{"run", "--config", config}, 0, 30 * time.Second, ""},
		{[]string{"run", "--rescan-every", "5m", "--config", config}, 0, 5 * time.Minute, ""},
		{[]string{"run", "--rescan-every=1ms", "--config", config}, 0, time.Millisecond, ""},
		{[]string{"run", "--rescan-every", "0", "--config", config}, 0, 0, ""},
		{[]string{"run", "--rescan-every", "-1m", "--config", config}, 2, 0, "--rescan-every must be 0 or more, such as 30s or 5m; 0 turns it off"},
		{[]string{"run", "--rescan-every", "often", "--config", config}, 2, 0, `invalid value "often" for flag -rescan-every`},
		{[]string{"configure", "--rescan-every", "30s"}, 2, 0, "flag provided but not defined: -rescan-every"},
	} {
		got = nil
		var out, errOut bytes.Buffer
		code := run(context.Background(), tc.args, &out, &errOut)
		ran := code == 0
		if code != tc.code || !strings.Contains(errOut.String(), tc.errOut) || (ran && !reflect.DeepEqual(got, []time.Duration{tc.want})) ||
			(!ran && got != nil) {
			t.Errorf("%q: exit %d, agent got %v\nstderr %q", tc.args, code, got, errOut.String())
		}
		if tc.code == 2 && tc.args[0] == "run" && !strings.Contains(errOut.String(), "Usage: ct-agent run") {
			t.Errorf("%q: no usage line in %q", tc.args, errOut.String())
		}
	}
}

func TestRunCommands(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "config.json")
	for _, tc := range []struct {
		args        []string
		code        int
		out, errOut string
	}{
		{[]string{"enroll", "--help"}, 0, "Usage: ct-agent enroll CODE [--server URL | --gateway ID] [--engine URL] [--model NAME] [--no-save-token] [--token-stdin | --token-fd N] [--online SCHEDULE] [--engine-key-fd N] [--json] [--config PATH]", ""},
		{[]string{"configure", "--help"}, 0, "Usage: ct-agent configure [--engine URL] [--model NAME] [--online SCHEDULE] [--engine-key-fd N] [--json] [--config PATH]", ""},
		{[]string{"update", "--help"}, 0, "Usage: ct-agent update [--server URL] [--check] [--no-restart] [--json] [--config PATH]", ""},
		{[]string{"recommend", "--help"}, 0, "Usage: ct-agent recommend [--modality NAME] [--json] [--config PATH]", ""},
		{[]string{"gateways", "--help"}, 0, "Usage: ct-agent gateways [--json] [--config PATH]", ""},
		{[]string{"help"}, 0, "127.0.0.1", ""},
		{[]string{"help"}, 0, "ct-agent gateways [--json]", ""},
		{[]string{"version"}, 0, "ct-agent 0.1.40 (dev)\n", ""},
		{[]string{}, 2, "", "Usage:"},
		{[]string{"serve"}, 2, "", `unknown command "serve"`},
		{[]string{"enroll"}, 2, "", "Usage: ct-agent enroll CODE"},
		{[]string{"enroll", "a", "b"}, 2, "", "Usage: ct-agent enroll CODE"},
		{[]string{"configure", "extra"}, 2, "", "Usage: ct-agent configure"},
		{[]string{"update", "extra"}, 2, "", "Usage: ct-agent update"},
		{[]string{"recommend", "extra"}, 2, "", "Usage: ct-agent recommend"},
		{[]string{"gateways", "extra"}, 2, "", "Usage: ct-agent gateways"},
		{[]string{"run", "extra"}, 2, "", "Usage: ct-agent run"},
		{[]string{"status", "--config", missing}, 1, "Not enrolled: no configuration at " + missing, ""},
		{[]string{"configure", "--config", missing}, 1, "", "ct-agent: not enrolled: no configuration at " + missing},
		{[]string{"run", "--config", missing}, 1, "", "ct-agent: not enrolled: no configuration at " + missing},
		{[]string{"enroll", "CODE", "--server", "http://example.com", "--config", missing}, 1, "", "must use https"},
		{[]string{"enroll", "CODE", "--engine", "http://192.168.1.5:8080", "--config", missing}, 1, "", "127.0.0.1"},
	} {
		var out, errOut bytes.Buffer
		code := run(context.Background(), tc.args, &out, &errOut)
		if code != tc.code || !strings.Contains(out.String(), tc.out) || !strings.Contains(errOut.String(), tc.errOut) {
			t.Errorf("%q: exit %d\nstdout %q\nstderr %q", tc.args, code, out.String(), errOut.String())
		}
	}
}

func TestSlotsFlag(t *testing.T) {
	var got []int
	runAgent = func(_ context.Context, env agent.Env) error {
		got = append(got, env.Slots)
		return nil
	}
	t.Cleanup(func() { runAgent = agent.Run })
	config := filepath.Join(t.TempDir(), "config.json")
	for _, tc := range []struct {
		args   []string
		code   int
		want   int
		errOut string
	}{
		{[]string{"run", "--config", config}, 0, 0, ""},
		{[]string{"run", "--slots", "1", "--config", config}, 0, 1, ""},
		{[]string{"run", "--slots=2", "--config", config}, 0, 2, ""},
		{[]string{"run", "--slots", "-1", "--config", config}, 2, 0, "--slots must be between 0 and 2"},
		{[]string{"run", "--slots", "3", "--config", config}, 2, 0, "--slots must be between 0 and 2"},
		{[]string{"run", "--slots", "lots", "--config", config}, 2, 0, `invalid value "lots" for flag -slots`},
	} {
		got = nil
		var out, errOut bytes.Buffer
		code := run(context.Background(), tc.args, &out, &errOut)
		ran := code == 0
		if code != tc.code || !strings.Contains(errOut.String(), tc.errOut) || (ran && !reflect.DeepEqual(got, []int{tc.want})) || (!ran && got != nil) {
			t.Errorf("%q: exit %d, got %v\nstderr %q", tc.args, code, got, errOut.String())
		}
	}
}

func TestProducerControlFlags(t *testing.T) {
	var seen []agent.Env
	runAgent = func(_ context.Context, env agent.Env) error {
		seen = append(seen, env)
		return nil
	}
	t.Cleanup(func() { runAgent = agent.Run })
	config := filepath.Join(t.TempDir(), "config.json")

	var out, errOut bytes.Buffer
	if code := run(context.Background(), []string{"run", "--allow-tools", "--allow-endpoints", "images,chat", "--config", config}, &out, &errOut); code != 0 {
		t.Fatalf("valid flags failed: %d %s", code, errOut.String())
	}
	if len(seen) != 1 || !seen[0].AllowTools || !seen[0].AllowToolsSet || !seen[0].AllowEndpointsSet ||
		strings.Join(seen[0].AllowEndpoints, ",") != "chat,images" {
		t.Fatalf("unexpected env: %+v", seen)
	}

	out.Reset()
	errOut.Reset()
	if code := run(context.Background(), []string{"run", "--allow-endpoints", "all", "--config", config}, &out, &errOut); code != 0 {
		t.Fatalf("--allow-endpoints all failed: %d %s", code, errOut.String())
	}
	if len(seen) != 2 || !seen[1].AllowEndpointsSet || len(seen[1].AllowEndpoints) != 0 {
		t.Fatalf("all should clear endpoints: %+v", seen[1])
	}

	out.Reset()
	errOut.Reset()
	if code := run(context.Background(), []string{"run", "--allow-endpoints", "chat,bogus", "--config", config}, &out, &errOut); code != 2 {
		t.Fatalf("invalid endpoint should exit 2, got %d (%s)", code, errOut.String())
	}

	out.Reset()
	errOut.Reset()
	if code := run(context.Background(), []string{"run", "--allow-endpoints", ",", "--config", config}, &out, &errOut); code != 2 {
		t.Fatalf("comma-only --allow-endpoints should exit 2, got %d (%s)", code, errOut.String())
	}
}

func TestVouchedOnlyFlag(t *testing.T) {
	var seen []agent.Env
	runAgent = func(_ context.Context, env agent.Env) error {
		seen = append(seen, env)
		return nil
	}
	t.Cleanup(func() { runAgent = agent.Run })
	config := filepath.Join(t.TempDir(), "config.json")
	var out, errOut bytes.Buffer
	if code := run(context.Background(), []string{"run", "--vouched-only", "--config", config}, &out, &errOut); code != 0 {
		t.Fatalf("--vouched-only failed: %d %s", code, errOut.String())
	}
	if len(seen) != 1 || !seen[0].VouchedOnly || !seen[0].VouchedOnlySet {
		t.Fatalf("unexpected env: %+v", seen)
	}
}

func TestRotateOwnerKeyCommandRemoved(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := run(context.Background(), []string{"rotate-owner-key"}, &out, &errOut); code != 2 || !strings.Contains(errOut.String(), `unknown command "rotate-owner-key"`) {
		t.Fatalf("rotate-owner-key should be rejected until hardware-backed proof (#117): code=%d out=%q err=%q", code, out.String(), errOut.String())
	}
}

// TestTerminalFor: enroll and configure ask on the terminal: /dev/tty on macOS and Linux, and the
// console's input buffer, CONIN$, on Windows, opened for reading and writing as Windows asks.
func TestTerminalFor(t *testing.T) {
	for _, tc := range []struct {
		goos, name string
		flag       int
	}{
		{"darwin", "/dev/tty", os.O_RDONLY},
		{"linux", "/dev/tty", os.O_RDONLY},
		{"windows", "CONIN$", os.O_RDWR},
	} {
		if name, flag := terminalFor(tc.goos); name != tc.name || flag != tc.flag {
			t.Errorf("%s: %q flag %d, want %q flag %d", tc.goos, name, flag, tc.name, tc.flag)
		}
	}
}
