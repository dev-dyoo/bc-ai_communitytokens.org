package agent

import (
	"context"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

var clockRE = regexp.MustCompile(`(?m)^\d\d:\d\d:\d\d `)
var secondsRE = regexp.MustCompile(`, \d+\.\d s\n`)

// normalized is out with each pair's first string put as its second, the clock at the start of
// run's lines as HH:MM:SS and a call's seconds as N.N.
func normalized(out string, pairs ...string) string {
	out = clockRE.ReplaceAllString(out, "HH:MM:SS ")
	out = secondsRE.ReplaceAllString(out, ", N.N s\n")
	return strings.NewReplacer(pairs...).Replace(out)
}

// TestHumanOutputUnchanged: the lines a person reads from run, enroll and configure, word for
// word. The reports of package event write these lines when no program reads JSON lines, so the
// text pinned here is what ct-agent printed before those reports existed.
func TestHumanOutputUnchanged(t *testing.T) {
	t.Run("run", func(t *testing.T) {
		eng, gw := newStubEngine(t), newFakeGateway(t)
		env, out := newTestEnv(t, "")
		saveTestConfig(t, env, gw.srv.URL, eng.srv.URL, "qwen4:35b-a3b")
		env.Sleep = func(ctx context.Context, d time.Duration) error { return sleep(ctx, time.Millisecond) }
		stop := startRun(t, env)
		c := gw.next(t)
		if a := c.do(1, "GET", "/v1/models", ""); a.head.Status != 200 {
			t.Fatalf("model list: %+v", a)
		}
		gw.refuse.Store(1)
		_ = c.ws.Close(4000, "replaced by a test")
		gw.next(t)
		waitFor(t, "the second connected line", func() bool { return strings.Count(out.String(), "connected: ") == 2 })
		if err := stop(); err != nil {
			t.Fatal(err)
		}
		got := normalized(out.String(), gw.srv.URL, "GW", eng.srv.URL, "ENGINE", env.ConfigPath, "CONFIG")
		want := `HH:MM:SS engine: Ollama 0.40.21 at ENGINE
HH:MM:SS ` + serverSideToolWarning + `
HH:MM:SS shared models: qwen4:35b-a3b
HH:MM:SS allowed endpoints: all (chat, images, speech, transcriptions, videos)
HH:MM:SS tool calls: disabled (pass --allow-tools to enable)
HH:MM:SS access: any valid key
HH:MM:SS prompt privacy: the local engine reads every prompt
HH:MM:SS network: outbound connection only; zero listening ports
HH:MM:SS stop: press Ctrl-C or run ct-agent stop
HH:MM:SS qwen4:35b-a3b: thinking off, through Ollama's native chat, context 1048576 (model maximum)
HH:MM:SS qwen4:35b-a3b: Ollama's own setting decides how long it stays loaded after each call
HH:MM:SS sevslaptop: connecting to GW
HH:MM:SS connected: sevslaptop is online at GW/v1 (with the header X-CT-Box: sevslaptop), sharing qwen4:35b-a3b. Press Ctrl-C or run ct-agent stop to stop sharing.
HH:MM:SS request 1: model list
HH:MM:SS request 1 done: 200
HH:MM:SS disconnected (the gateway closed the connection: replaced by a test); reconnecting in 1s
HH:MM:SS could not connect (the gateway answered 503); reconnecting in 2s
HH:MM:SS connected: sevslaptop is online at GW/v1 (with the header X-CT-Box: sevslaptop), sharing qwen4:35b-a3b. Press Ctrl-C or run ct-agent stop to stop sharing.
HH:MM:SS stopped: sevslaptop is offline
`
		if got != want {
			t.Errorf("run printed\n%s\nwant\n%s", got, want)
		}
	})

	t.Run("already serving", func(t *testing.T) {
		eng, gw := newStubEngine(t), newFakeGateway(t)
		env, _ := newTestEnv(t, "")
		saveTestConfig(t, env, gw.srv.URL, eng.srv.URL, "qwen4:35b-a3b")
		startRun(t, env)
		gw.next(t)
		second := env
		out := &syncBuf{}
		second.Out = out
		if err := Run(t.Context(), second); err != nil {
			t.Fatal(err)
		}
		got := normalized(out.String(), env.ConfigPath, "CONFIG")
		want := "another ct-agent run (process " + strconv.Itoa(os.Getpid()) + ") is already serving sevslaptop from CONFIG and takes any new " +
			"enrollment saved there, so this run ends here\n"
		if got != want {
			t.Errorf("second run printed %q, want %q", got, want)
		}
	})

	for _, noSave := range []bool{false, true} {
		name := "enroll"
		if noSave {
			name = "enroll --no-save-token"
		}
		t.Run(name, func(t *testing.T) {
			eng, gw := newStubEngine(t), newTestGateway(t)
			env, out := newTestEnv(t, eng.srv.URL)
			env.NoSaveToken = noSave
			s := gw.start(t, "sevslaptop")
			errc := enrollAsync(env, s.Code, gw.srv.URL, "qwen2.5:0.5b")
			gw.confirmFromOutput(t, out, s)
			if err := wait(t, errc); err != nil {
				t.Fatalf("enroll: %v\n%s", err, out)
			}
			code := confirmLineRE.FindStringSubmatch(out.String())[1]
			token := strings.TrimSpace(strings.TrimPrefix(regexp.MustCompile(`(?m)^ct-box-token: .*$`).FindString(out.String()), TokenLinePrefix))
			pairs := []string{gw.srv.URL, "GW", eng.srv.URL, "ENGINE", env.ConfigPath, "CONFIG", code, "XXX-XXX"}
			if token != "" {
				pairs = append(pairs, token, "TOKEN")
			}
			got := normalized(out.String(), pairs...)
			want := `This computer: sevs-mbp
  Apple M4 Max, 48 GB memory, 40 GPU cores, macOS 26.1, arm64
Engine: Ollama 0.40.21 at ENGINE
` + serverSideToolWarning + `
Models:
  1. qwen2.5:0.5b: 494.03M, Q4_K_M, context 4096 (served)
  2. qwen4:35b-a3b: 56.8B, nvfp4, context 1048576 (model maximum)
Sharing qwen2.5:0.5b: context 4096 (served).
Shared models: qwen2.5:0.5b
Allowed endpoints: all (chat, images, speech, transcriptions, videos)
Tool calls: disabled (pass --allow-tools to enable)
Access: any valid key
Prompt privacy: the local engine reads every prompt
Network: outbound connection only; zero listening ports
Stop: press Ctrl-C or run ct-agent stop

Confirmation code: XXX-XXX
Type it on the page and press Confirm.
Waiting for Confirm on the page (up to 10 minutes).

Enrolled sevslaptop.
API: GW/v1 (with the header X-CT-Box: sevslaptop)
Card: GW/#sevslaptop
`
			if noSave {
				want += "Saved the configuration in CONFIG without the box token\nct-box-token: TOKEN\n" +
					"Serve it with: ct-agent run --token-stdin, with the box token on standard input\n"
			} else {
				want += "Saved the box token in CONFIG\nServe it with: ct-agent run\n"
			}
			if got != want {
				t.Errorf("enroll printed\n%s\nwant\n%s", got, want)
			}
		})
	}

	t.Run("configure", func(t *testing.T) {
		eng := newStubEngine(t)
		env, out := newTestEnv(t, eng.srv.URL)
		saveTestConfig(t, env, "https://communitytokens.org", eng.srv.URL, "qwen4:35b-a3b")
		if err := Configure(t.Context(), env, "qwen2.5:0.5b"); err != nil {
			t.Fatal(err)
		}
		got := normalized(out.String(), eng.srv.URL, "ENGINE", env.ConfigPath, "CONFIG")
		want := `Box: sevslaptop
This computer: sevs-mbp
  Apple M4 Max, 48 GB memory, 40 GPU cores, macOS 26.1, arm64
Engine: Ollama 0.40.21 at ENGINE
` + serverSideToolWarning + `
Models:
  1. qwen2.5:0.5b: 494.03M, Q4_K_M, context 4096 (served)
  2. qwen4:35b-a3b: 56.8B, nvfp4, context 1048576 (model maximum)
Sharing qwen2.5:0.5b: context 4096 (served).
Updated CONFIG.
Start or restart ct-agent run to publish the updated card.
`
		if got != want {
			t.Errorf("configure printed\n%s\nwant\n%s", got, want)
		}
	})
}
