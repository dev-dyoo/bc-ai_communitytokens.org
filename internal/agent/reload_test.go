package agent

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/past5/communitytokens.org/internal/proto"
)

// newPictureEngine is an OpenAI-compatible engine that lists models and serves chat and images.
func newPictureEngine(t *testing.T, models ...string) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/models", func(w http.ResponseWriter, r *http.Request) {
		data := []map[string]string{}
		for _, m := range models {
			data = append(data, map[string]string{"id": m, "object": "model"})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"object": "list", "data": data})
	})
	mux.HandleFunc("POST /v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"c1","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`)
	})
	mux.HandleFunc("POST /v1/images/generations", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"created":1,"data":[{"b64_json":"AA=="}]}`)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

// served is what a prepared runner puts in its hello and holds its calls to, in a form two runners
// can be compared by.
func served(r *runner) map[string]any {
	return map[string]any{"card": r.currentCard(), "engine": r.relay.base, "models": r.relay.shared, "native": r.relay.native,
		"ollama": r.relay.ollama, "v1Off": r.relay.v1Off, "warm": r.relay.warm, "tools": r.relay.allowTools, "endpoints": r.relay.endpoints}
}

// TestReloadEqualsRestart: a new enrollment read while run is open leaves the run with the card and
// the relay a restart on the same configuration builds, for each setting, changed and changed back.
// Every field of Config has a row here, so a new field fails the test until it has one.
func TestReloadEqualsRestart(t *testing.T) {
	first, second := newPictureEngine(t, "a", "b"), newPictureEngine(t, "a", "b")
	type row struct {
		change func(*Config)
		same   bool // the field leaves the card and the relay as they were
		ends   bool // run ends: the file names another box
	}
	rows := map[string]row{
		"Server":              {change: func(c *Config) { c.Server += "/" }, same: true}, // another gateway ends run: TestReloadTakesTheSameGateway
		"Box":                 {change: func(c *Config) { c.Box = "studio" }, ends: true},
		"Token":               {change: func(*Config) {}, same: true}, // each reload below brings a new one
		"TokenFromSupervisor": {change: func(c *Config) { c.TokenFromSupervisor = true }, same: true},
		"Models":              {change: func(c *Config) { c.Models = []string{"b"} }},
		"ShareAll":            {change: func(c *Config) { c.ShareAll = true }},
		"EngineBaseURL":       {change: func(c *Config) { c.EngineBaseURL = second.URL }},
		"AllowTools":          {change: func(c *Config) { c.AllowTools = true }},
		"AllowEndpoints":      {change: func(c *Config) { c.AllowEndpoints = []string{proto.CapImages} }},
		"VouchedOnly":         {change: func(c *Config) { c.VouchedOnly = true }},
		"Online":              {change: func(c *Config) { c.Online = "22:00-07:00" }, same: true}, // the open connection follows it
		"Paused":              {change: func(c *Config) { c.Paused = true }, same: true},          // and this
	}
	for i := range reflect.TypeFor[Config]().NumField() {
		name := reflect.TypeFor[Config]().Field(i).Name
		tc, ok := rows[name]
		if !ok {
			t.Errorf("Config.%s has no row here: say what a new enrollment that changes it does to an open run", name)
			continue
		}
		t.Run(name, func(t *testing.T) {
			env, _ := newTestEnv(t, "")
			env, err := env.withDefaults()
			if err != nil {
				t.Fatal(err)
			}
			saveTestConfig(t, env, "http://127.0.0.1:1", first.URL, "a")
			base := loadTestConfig(t, env)
			r := &runner{env: env, cfg: base, server: base.Server}
			if err := r.prepare(t.Context()); err != nil {
				t.Fatal(err)
			}
			before := served(r)
			changed := base
			tc.change(&changed)
			for i, cfg := range []Config{changed, base} {
				cfg.Token = []string{"ctt_second", "ctt_third"}[i]
				if err := SaveConfig(env.ConfigPath, cfg); err != nil {
					t.Fatal(err)
				}
				err := r.reload(t.Context())
				if tc.ends {
					if err == nil || r.cfg.Box != base.Box {
						t.Fatalf("reload: %v, box %s", err, r.cfg.Box)
					}
					return
				}
				if err != nil {
					t.Fatal(err)
				}
				saved := loadTestConfig(t, env)
				if !reflect.DeepEqual(r.cfg, saved) {
					t.Errorf("run holds %+v, the file %+v", r.cfg, saved)
				}
				restarted := &runner{env: env, cfg: saved, server: base.Server}
				if err := restarted.prepare(t.Context()); err != nil {
					t.Fatal(err)
				}
				got, want := served(r), served(restarted)
				if !reflect.DeepEqual(got, want) {
					t.Errorf("after reload %d:\n%+v\na restart builds:\n%+v", i+1, got, want)
				}
				if wantSame := tc.same || i == 1; reflect.DeepEqual(want, before) != wantSame {
					t.Errorf("reload %d: a restart serves the same as at first: %v, want %v", i+1, !wantSame, wantSame)
				}
			}
		})
	}
}

// TestReloadTakesControlsWithEngineStopped: a new enrollment that changes the producer's controls
// alone needs no read of the engine, so the run takes them while the engine is stopped and goes on.
func TestReloadTakesControlsWithEngineStopped(t *testing.T) {
	eng, gw := newPictureEngine(t, "a"), newFakeGateway(t)
	env, out := newTestEnv(t, "")
	env.Sleep = func(ctx context.Context, d time.Duration) error { return ctx.Err() }
	saveTestConfig(t, env, gw.srv.URL, eng.URL, "a")
	startRun(t, env)
	c := gw.next(t)
	if h := c.hello.Card; h.VouchedOnly || h.AllowTools || !slices.Equal(h.Capabilities, []string{proto.CapChat, proto.CapImages}) {
		t.Fatalf("first card %+v", h)
	}
	eng.Close()
	cfg := loadTestConfig(t, env)
	cfg.Token, cfg.VouchedOnly, cfg.AllowEndpoints = "ctt_new", true, []string{proto.CapChat}
	if err := SaveConfig(env.ConfigPath, cfg); err != nil {
		t.Fatal(err)
	}
	gw.revoked.Store("Bearer ctt_test", true)
	_ = c.ws.CloseNow()
	c = gw.next(t)
	if h := c.hello.Card; !h.VouchedOnly || !slices.Equal(h.Capabilities, []string{proto.CapChat}) {
		t.Fatalf("card after the new enrollment %+v", h)
	}
	if a := c.do(1, http.MethodPost, "/v1/images/generations", `{"model":"a","prompt":"sunset"}`); a.head.Status != http.StatusNotFound {
		t.Errorf("images after the new enrollment: %d %s", a.head.Status, a.body())
	}
	waitOut(t, out, "access: vouched keys and box owners only (--vouched-only)")
	waitOut(t, out, "allowed endpoints: chat\n")
}

// TestReloadKeepsRunFlags: a control passed to run holds for that run, over a new enrollment too.
func TestReloadKeepsRunFlags(t *testing.T) {
	eng := newPictureEngine(t, "a")
	env, _ := newTestEnv(t, "")
	env.VouchedOnly, env.VouchedOnlySet = true, true
	env.AllowToolsSet = true
	env.AllowEndpoints, env.AllowEndpointsSet = []string{proto.CapChat}, true
	env, err := env.withDefaults()
	if err != nil {
		t.Fatal(err)
	}
	saveTestConfig(t, env, "http://127.0.0.1:1", eng.URL, "a")
	cfg := loadTestConfig(t, env)
	r := &runner{env: env, cfg: cfg, server: cfg.Server}
	if err := r.prepare(t.Context()); err != nil {
		t.Fatal(err)
	}
	before := served(r)
	cfg.Token, cfg.AllowTools, cfg.AllowEndpoints = "ctt_new", true, []string{proto.CapImages}
	if err := SaveConfig(env.ConfigPath, cfg); err != nil {
		t.Fatal(err)
	}
	if err := r.reload(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := served(r); !reflect.DeepEqual(got, before) {
		t.Errorf("after reload:\n%+v\nrun's flags ask for:\n%+v", got, before)
	}
}

// TestReenrollChangesControlsWhileRunning: against the gateway's own handlers, enrolling again with
// --vouched-only and --allow-tools while run is open takes effect on the open run: the box's card
// shows both and the gateway refuses a key without a vouch. Enrolling again with both off opens it.
func TestReenrollChangesControlsWhileRunning(t *testing.T) {
	eng, gw := newStubEngine(t), newTestGateway(t)
	env, out := newTestEnv(t, eng.srv.URL)
	const model = "qwen2.5:0.5b"
	enroll := func(on bool) {
		t.Helper()
		out = &syncBuf{}
		eenv := env
		eenv.Out = out
		eenv.VouchedOnly, eenv.VouchedOnlySet, eenv.AllowTools, eenv.AllowToolsSet = on, true, on, true
		s := gw.start(t, "sevslaptop")
		errc := enrollAsync(eenv, s.Code, gw.srv.URL, model)
		gw.confirmFromOutput(t, out, s)
		if err := wait(t, errc); err != nil {
			t.Fatalf("enroll: %v\n%s", err, out)
		}
	}
	enroll(false)
	runOut := &syncBuf{}
	renv := env
	renv.Out = runOut
	renv.Sleep = func(ctx context.Context, d time.Duration) error { // the delays keep their shape, a tenth as long
		pause(ctx, d/10)
		return ctx.Err()
	}
	startRun(t, renv)
	_, kb := gw.call(t, "POST", "/api/keys", map[string]any{"accept": true})
	var key struct{ Key string }
	_ = json.Unmarshal(kb, &key)

	for i, on := range []bool{false, true, false} {
		if i > 0 {
			enroll(on)
		}
		waitFor(t, "the run connected on this enrollment", func() bool { return strings.Count(runOut.String(), "connected: sevslaptop") > i })
		// The gateway welcomes the agent, which prints that line, and then marks the box online.
		waitFor(t, "the box online at the gateway", func() bool { return boxStatus(t, gw, "sevslaptop") == "online" })
		var card struct {
			VouchedOnly bool  `json:"vouched_only"`
			AllowTools  *bool `json:"allow_tools"`
		}
		_, b := gw.call(t, "GET", "/api/boxes/sevslaptop", nil)
		if err := json.Unmarshal(b, &card); err != nil {
			t.Fatal(err)
		}
		if card.VouchedOnly != on || card.AllowTools == nil || *card.AllowTools != on {
			t.Errorf("enrollment %d: the box's card has vouched_only %v, allow_tools %v; want both %v: %s", i+1, card.VouchedOnly, card.AllowTools, on, b)
		}
		want := http.StatusOK
		if on {
			want = http.StatusForbidden
		}
		status, b := gw.call(t, "POST", "/v1/chat/completions", json.RawMessage(chatJSON(model, "hi", false)),
			"Authorization", "Bearer "+key.Key, "X-CT-Box", "sevslaptop", "Content-Type", "application/json")
		if status != want {
			t.Errorf("enrollment %d: a key without a vouch got %d %s, want %d", i+1, status, b, want)
		}
	}
}

// TestReloadTakesTokenWithNoModels: a configuration that shares no model may say so with [] or with
// null, as enroll writes it. The two are the same setting, so the run takes the new token without
// reading the engine, stopped here, and goes on.
func TestReloadTakesTokenWithNoModels(t *testing.T) {
	eng := newPictureEngine(t)
	env, out := newTestEnv(t, "")
	env, err := env.withDefaults()
	if err != nil {
		t.Fatal(err)
	}
	cfg := Config{Server: "http://127.0.0.1:1", Box: "sevslaptop", Token: "ctt_test", Models: []string{}, EngineBaseURL: eng.URL}
	if err := SaveConfig(env.ConfigPath, cfg); err != nil {
		t.Fatal(err)
	}
	r := &runner{env: env, cfg: loadTestConfig(t, env), server: cfg.Server}
	if err := r.prepare(t.Context()); err != nil {
		t.Fatal(err)
	}
	eng.Close()
	cfg.Token, cfg.Models = "ctt_new", nil
	if err := SaveConfig(env.ConfigPath, cfg); err != nil {
		t.Fatal(err)
	}
	if err := r.reload(t.Context()); err != nil || r.cfg.Token != "ctt_new" {
		t.Fatalf("reload: %v, token taken: %v\n%s", err, r.cfg.Token == "ctt_new", out)
	}
}
