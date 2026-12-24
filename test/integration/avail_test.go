package integration

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/past5/communitytokens.org/internal/agent"
	"github.com/past5/communitytokens.org/internal/proto"
)

// TestDrainEndToEnd (#229): two boxes serve one model, and one of them drains with a call in flight.
// Its card says paused at once, every call to the pool goes to the other box, the call in flight
// finishes with its answer, and the box is offline once its agent has ended.
func TestDrainEndToEnd(t *testing.T) {
	const model = "qwen4:35b-a3b"
	s := startSite(t, time.Now, time.After)
	key := s.issueKey(t)
	engines := map[string]*StubEngine{}
	stops := map[string]func() error{}
	drain := make(chan struct{})
	for _, box := range []string{"alpha", "beta"} {
		eng := NewStubEngine(engineFixture(t, "ollama-tags.json"), map[string][]byte{
			"qwen4:35b-a3b": engineFixture(t, "ollama-show-qwen4-35b-a3b.json"),
			"qwen2.5:0.5b":  engineFixture(t, "ollama-show-qwen2.5-0.5b.json"),
		})
		t.Cleanup(eng.Close)
		engines[box] = eng
		out := &lockedBuffer{}
		env := agent.Env{
			ConfigPath: filepath.Join(t.TempDir(), "config.json"),
			Out:        out,
			EngineURL:  eng.URL,
			Hardware: func(context.Context) (proto.Hardware, error) {
				return proto.Hardware{Chip: "Apple M4 Pro", MemoryGB: 48, GPU: "Apple M4 Pro", GPUCores: 20, OS: "macOS 15.7.4", Arch: "arm64"}, nil
			},
			Hostname:  func() string { return box + "-mbp" },
			PollEvery: 50 * time.Millisecond,
			PingEvery: time.Hour,
			Silence:   time.Hour,
			KeepAlive: agent.DefaultKeepAlive,
		}
		enroll(t, s, s.url, box, model, env, out)
		if box == "alpha" {
			eng.Hold = make(chan struct{})
			env.Drain = drain
		}
		stops[box] = runAgent(t, env)
		waitFor(t, box+" online", 10*time.Second, func() bool { return s.hub.Online(box) })
	}

	body := []byte(`{"model":"` + model + `","messages":[{"role":"user","content":"Say hello."}]}`)
	type answer struct {
		status int
		body   []byte
	}
	held := make(chan answer, 1)
	go func() {
		st, b := s.boxCall(t, "alpha", http.MethodPost, "/v1/chat/completions", key, body)
		held <- answer{st, b}
	}()
	waitFor(t, "the call at alpha's engine", 10*time.Second, func() bool { return len(engines["alpha"].Requests()) == 1 })
	close(drain)
	waitFor(t, "alpha's card saying paused", 5*time.Second, func() bool { return s.card(t, "alpha").Status == "paused" })

	const calls = 6
	for i := range calls {
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.url+"/v1/chat/completions", bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Host = "gateway." + domain + ":" + s.port
		req.Header.Set("Authorization", "Bearer "+key)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("pool call %d: %v", i+1, err)
		}
		b, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		cancel()
		if err != nil || resp.StatusCode != http.StatusOK {
			t.Errorf("pool call %d while alpha drains: %d %s %v", i+1, resp.StatusCode, b, err)
		}
	}
	if a, b := len(engines["alpha"].Requests()), len(engines["beta"].Requests()); a != 1 || b != calls {
		t.Errorf("alpha's engine had %d calls and beta's %d, want its first alone and all %d of the pool's", a, b, calls)
	}

	select {
	case a := <-held:
		t.Fatalf("the call in flight ended early: %d %s", a.status, a.body)
	case engines["alpha"].Hold <- struct{}{}:
	case <-time.After(5 * time.Second):
		t.Fatal("alpha's engine no longer holds the call in flight")
	}
	select {
	case a := <-held:
		if a.status != http.StatusOK || !strings.Contains(string(a.body), strings.TrimSpace(StubAnswer[0])) {
			t.Errorf("the call in flight: %d %s", a.status, a.body)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the call in flight did not finish")
	}
	waitFor(t, "alpha offline after its drain", 5*time.Second, func() bool { return s.card(t, "alpha").Status == "offline" })
	if err := stops["alpha"](); err != nil {
		t.Errorf("alpha's run: %v", err)
	}
	if c := s.card(t, "beta"); c.Status != "online" {
		t.Errorf("beta is %s", c.Status)
	}
}
