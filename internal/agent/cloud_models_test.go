package agent

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/past5/communitytokens.org/internal/agent/event"
	"github.com/past5/communitytokens.org/internal/engine"
	"github.com/past5/communitytokens.org/internal/proto"
)

// cloudOllama is an Ollama whose list holds local models and cloud models, which a test changes.
// It marks the cloud ones in /api/tags as Ollama does, and its /v1/models names them with no mark.
type cloudOllama struct {
	srv *httptest.Server

	mu            sync.Mutex
	local, remote []string
	called        []string // the model of every chat and every /api/generate, in order
	show          func()   // runs before each /api/show answer; nil: at once
}

func newCloudOllama(t *testing.T, local, remote []string) *cloudOllama {
	t.Helper()
	e := &cloudOllama{local: local, remote: remote}
	e.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/show" {
			e.mu.Lock()
			show := e.show
			e.mu.Unlock()
			if show != nil {
				show()
			}
		}
		e.mu.Lock()
		defer e.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/version":
			_, _ = io.WriteString(w, `{"version":"0.40.26"}`)
		case "/api/tags":
			list := []map[string]any{}
			for _, m := range e.remote {
				list = append(list, map[string]any{"name": m, "model": m, "remote_model": "gpt-oss:120b", "remote_host": "https://ollama.com:443"})
			}
			for _, m := range e.local {
				list = append(list, map[string]any{"name": m, "model": m})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"models": list})
		case "/v1/models":
			list := []map[string]string{}
			for _, m := range slices.Concat(e.remote, e.local) {
				list = append(list, map[string]string{"id": m, "object": "model"})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"object": "list", "data": list})
		case "/api/show":
			_, _ = io.WriteString(w, `{"capabilities":["completion"]}`)
		case "/api/ps":
			_, _ = io.WriteString(w, `{"models":[]}`)
		case "/v1/chat/completions", "/api/generate":
			var req struct{ Model string }
			_ = json.NewDecoder(r.Body).Decode(&req)
			e.called = append(e.called, req.Model)
			_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"ok"}}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(e.srv.Close)
	return e
}

func (e *cloudOllama) set(local, remote []string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.local, e.remote = local, remote
}

func (e *cloudOllama) calledFor(model string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return slices.Contains(e.called, model)
}

// asList is the engine as rescanEnv takes it.
func (e *cloudOllama) asList() *listEngine { return &listEngine{srv: e.srv} }

const (
	cloudName = "gpt-oss:120b-cloud"
	cloudWhy  = "Ollama's cloud models run on another computer, and your box shares models that run on this one."
)

// TestRunLeavesCloudModelsOut (#526): a box that shares every model shares the local one alone.
// A call for the cloud model gets 400 and never reaches Ollama. The log says once which model was
// left out and why, however often run reads the list.
func TestRunLeavesCloudModelsOut(t *testing.T) {
	eng, gw := newCloudOllama(t, []string{"alpha"}, []string{cloudName}), newFakeGateway(t)
	env, out, rescan := shareAllEnv(t, gw, eng.asList())
	startRun(t, env)
	c := gw.next(t)
	if got := modelNames(c.hello.Card.Models); !slices.Equal(got, []string{"alpha"}) {
		t.Fatalf("opening card %v, want [alpha]", got)
	}
	eng.set([]string{"alpha", "beta"}, []string{cloudName})
	rescan <- time.Now()
	if got := nextHello(t, c); !slices.Equal(got, []string{"alpha", "beta"}) {
		t.Fatalf("card after a rescan %v, want [alpha beta]", got)
	}
	if s, b := chatStatus(t, c, 1, cloudName); s != 400 || !strings.Contains(b, "model not shared: "+cloudName) {
		t.Errorf("call for the cloud model: %d %q, want 400", s, b)
	}
	if s, _ := chatStatus(t, c, 2, "beta"); s != 200 {
		t.Errorf("call for a local model: %d", s)
	}
	if eng.calledFor(cloudName) {
		t.Error("a call for the cloud model reached Ollama")
	}
	if n := strings.Count(out.String(), "left out "+cloudName+": "+cloudWhy); n != 1 {
		t.Errorf("the log says %d times what was left out, want once:\n%s", n, out)
	}
}

// TestLocalModelTurnsCloud (#526): when a shared model's name comes to stand for a cloud model
// while run serves, the next rescan withdraws it, and the other models stay. When the name stands
// for a local model again, it is shared again.
func TestLocalModelTurnsCloud(t *testing.T) {
	eng, gw := newCloudOllama(t, []string{"alpha", "beta"}, nil), newFakeGateway(t)
	env, out, rescan, _ := rescanEnv(t, gw, eng.asList(), "alpha", "beta")
	startRun(t, env)
	c := gw.next(t)
	if got := modelNames(c.hello.Card.Models); !slices.Equal(got, []string{"alpha", "beta"}) {
		t.Fatalf("opening card %v", got)
	}
	eng.set([]string{"beta"}, []string{"alpha"})
	rescan <- time.Now()
	if got := nextHello(t, c); !slices.Equal(got, []string{"beta"}) {
		t.Fatalf("card once alpha is a cloud model %v, want [beta]", got)
	}
	waitOut(t, out, "left out alpha: "+cloudWhy)
	if s, b := chatStatus(t, c, 1, "alpha"); s != 400 || !strings.Contains(b, "model not shared: alpha") {
		t.Errorf("call for alpha: %d %q, want 400", s, b)
	}
	if eng.calledFor("alpha") {
		t.Error("a call for alpha reached Ollama")
	}
	eng.set([]string{"alpha", "beta"}, nil)
	rescan <- time.Now()
	if got := nextHello(t, c); !slices.Equal(got, []string{"alpha", "beta"}) {
		t.Fatalf("card once alpha is local again %v", got)
	}
}

// TestSavedCloudModel (#526): a configuration from an older agent may name a cloud model. Run
// shares the local model beside it, and status keeps the cloud model out of the shared ones and
// says why, without calling it missing.
func TestSavedCloudModel(t *testing.T) {
	eng, gw := newCloudOllama(t, []string{"alpha"}, []string{cloudName}), newFakeGateway(t)
	env, out, _, _ := rescanEnv(t, gw, eng.asList(), cloudName, "alpha")
	stop := startRun(t, env)
	if got := modelNames(gw.next(t).hello.Card.Models); !slices.Equal(got, []string{"alpha"}) {
		t.Fatalf("opening card %v, want [alpha]", got)
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	waitOut(t, out, "left out "+cloudName+": "+cloudWhy)
	if strings.Contains(out.String(), "until it is back") {
		t.Errorf("run says the cloud model may come back:\n%s", out)
	}

	senv, sout := newTestEnv(t, "")
	senv.ConfigPath = env.ConfigPath
	if err := Status(context.Background(), senv); err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{"Shared models: alpha\n", "Left out " + cloudName + ": " + cloudWhy + "\n"} {
		if !strings.Contains(sout.String(), line) {
			t.Errorf("status lacks %q:\n%s", line, sout)
		}
	}
	if strings.Contains(sout.String(), "missing") {
		t.Errorf("status calls the cloud model missing:\n%s", sout)
	}
}

// TestEnrollLeavesCloudModelsOut (#526): enroll shares and saves the local models alone, with
// --model all and at the prompt's default, and says what it left out. An owner whose only models
// are cloud models gets a box with none.
func TestEnrollLeavesCloudModelsOut(t *testing.T) {
	for _, tc := range []struct {
		name, flag string
		local      []string
	}{
		{"all", "all", []string{"alpha"}},
		{"model 1", "", []string{"alpha"}},
		{"cloud models alone", "", nil},
		{"all, cloud models alone", "all", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			eng := newCloudOllama(t, tc.local, []string{cloudName})
			gw, card := enrollGateway(t)
			env, out := newTestEnv(t, eng.srv.URL)
			if err := Enroll(context.Background(), env, "CODE123", gw.URL, tc.flag); err != nil {
				t.Fatalf("Enroll: %v\n%s", err, out)
			}
			cfg, err := LoadConfig(env.ConfigPath)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(*card, tc.local) || !slices.Equal(cfg.Models, tc.local) {
				t.Errorf("card %q, saved %q, want %q", *card, cfg.Models, tc.local)
			}
			if n := strings.Count(out.String(), "Left out "+cloudName+": "+cloudWhy+"\n"); n != 1 {
				t.Errorf("enroll says %d times what it left out, want once:\n%s", n, out)
			}
		})
	}
}

// TestCloudModelByNameRefused (#526): enroll and configure refuse a cloud model that --model
// names, alone or beside a local one, with the reason and the local models to choose from. Ollama
// answers for gemma4:cloud before its list has it, so that name is refused too. The saved
// configuration stays as it was.
func TestCloudModelByNameRefused(t *testing.T) {
	for _, tc := range []struct {
		name, flag, refused string
		local               []string
		next                string
	}{
		{"alone", cloudName, cloudName, []string{"alpha"}, "Choose from: alpha"},
		{"beside a local one", "alpha, " + cloudName, cloudName, []string{"alpha"}, "Choose from: alpha"},
		{"by its short name", "helper", "helper:latest", []string{"alpha"}, "Choose from: alpha"},
		{"not in the list", "gemma4:cloud", "gemma4:cloud", nil, "Get a model that runs on this computer"},
	} {
		check := func(t *testing.T, err error) {
			t.Helper()
			if err == nil {
				t.Fatal("a cloud model was accepted")
			}
			for _, s := range []string{tc.refused + " stays off your box: " + cloudWhy, tc.next} {
				if !strings.Contains(err.Error(), s) {
					t.Errorf("error %q lacks %q", err, s)
				}
			}
			if event.Code(err) != event.CodeModelUnavailable {
				t.Errorf("code %q", event.Code(err))
			}
		}
		eng := newCloudOllama(t, tc.local, []string{cloudName, "helper:latest"})
		t.Run("enroll "+tc.name, func(t *testing.T) {
			gw, card := enrollGateway(t)
			env, _ := newTestEnv(t, eng.srv.URL)
			check(t, Enroll(context.Background(), env, "CODE123", gw.URL, tc.flag))
			if len(*card) != 0 {
				t.Errorf("the gateway got a card with %q", *card)
			}
		})
		t.Run("configure "+tc.name, func(t *testing.T) {
			env, _ := newTestEnv(t, eng.srv.URL)
			saveTestConfig(t, env, "https://communitytokens.org", eng.srv.URL, "alpha")
			check(t, Configure(context.Background(), env, tc.flag))
			if cfg, err := LoadConfig(env.ConfigPath); err != nil || !slices.Equal(cfg.Models, []string{"alpha"}) {
				t.Errorf("saved models %q %v, want alpha as before", cfg.Models, err)
			}
		})
	}
}

// TestConfigureWithCloudModelsAlone (#526): configure without --model keeps the saved names, and
// makes no promise to share the cloud model among them.
func TestConfigureWithCloudModelsAlone(t *testing.T) {
	eng := newCloudOllama(t, nil, []string{cloudName})
	env, out := newTestEnv(t, eng.srv.URL)
	saveTestConfig(t, env, "https://communitytokens.org", eng.srv.URL, cloudName)
	if err := Configure(context.Background(), env, ""); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "Left out "+cloudName+": "+cloudWhy+"\n") {
		t.Errorf("configure does not say what it left out:\n%s", out)
	}
	if strings.Contains(out.String(), "ct-agent run shares "+cloudName) {
		t.Errorf("configure promises to share a cloud model:\n%s", out)
	}
}

// TestChooseEngineKnowsCloudModels (#526): with two engines, a model that one of them runs here is
// shared from there, and a name that only Ollama's cloud answers for is refused with the reason.
func TestChooseEngineKnowsCloudModels(t *testing.T) {
	found := []engine.Detected{
		{Info: proto.EngineInfo{Name: proto.EngineOllama, Version: "0.40.26"}, Remote: []string{cloudName, "gemma"}},
		{Info: proto.EngineInfo{Name: proto.EngineLMStudio}, Models: []proto.Model{{Name: "gemma"}}, HasLoaded: true},
	}
	env, _ := newTestEnv(t, "")
	if got, err := chooseEngine(env, found, "gemma"); err != nil || got.Info.Name != proto.EngineLMStudio {
		t.Errorf("gemma: %+v %v, want LM Studio", got.Info, err)
	}
	if _, err := chooseEngine(env, found, cloudName); err == nil || !strings.Contains(err.Error(), cloudWhy) {
		t.Errorf("%s: %v, want the reason", cloudName, err)
	}
}

// TestNoKeepAliveForWithdrawnModel (#526): once a rescan has withdrawn a model, the agent asks
// Ollama neither to load it nor to keep it loaded, since Ollama would pass that call on as well.
func TestNoKeepAliveForWithdrawnModel(t *testing.T) {
	eng := newCloudOllama(t, []string{"beta"}, []string{"alpha"})
	rl := &relay{base: eng.srv.URL, client: engineClient(""), keepAlive: time.Minute, now: time.Now, say: t.Logf}
	rl.setShared([]proto.Model{{Name: "beta"}})
	rl.refresh(t.Context(), "alpha")
	rl.refresh(t.Context(), "beta")
	if eng.calledFor("alpha") || !eng.calledFor("beta") {
		t.Errorf("Ollama was asked to keep %q, want beta alone", eng.called)
	}
}

// TestRescanReadsOneListOfLlamaServer (#526): llama-server's /v1/models names its model twice, in
// OpenAI's "data" and in a "models" shaped as Ollama's. A rescan takes the first, so a box that
// shares every model names it once and sends no second card.
func TestRescanReadsOneListOfLlamaServer(t *testing.T) {
	const list = `{"models":[{"name":"alpha","model":"alpha","size":"","tags":[""],"details":{"parameter_size":"","quantization_level":""}}],
		"object":"list","data":[{"id":"alpha","object":"model"}]}`
	var reads atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			http.NotFound(w, r)
			return
		}
		_, _ = io.WriteString(w, list)
		reads.Add(1)
	}))
	t.Cleanup(srv.Close)
	gw := newFakeGateway(t)
	env, out, rescan := shareAllEnv(t, gw, &listEngine{srv: srv})
	startRun(t, env)
	c := gw.next(t)
	if got := modelNames(c.hello.Card.Models); !slices.Equal(got, []string{"alpha"}) {
		t.Fatalf("opening card %v, want [alpha]", got)
	}
	want := reads.Load() + 2
	rescan <- time.Now()
	rescan <- time.Now()
	waitFor(t, "two rescans", func() bool { return reads.Load() >= want })
	noHello(t, c)
	if strings.Contains(out.String(), "alpha, alpha") {
		t.Errorf("the box names its model twice:\n%s", out)
	}
}

// TestCloudModelWithdrawnAtOnce (#526): a rescan that finds a cloud model under a shared name
// refuses its calls as soon as the list says so, while it still reads the details of a model that
// came back.
func TestCloudModelWithdrawnAtOnce(t *testing.T) {
	eng, gw := newCloudOllama(t, []string{"alpha"}, nil), newFakeGateway(t)
	env, out, rescan, _ := rescanEnv(t, gw, eng.asList(), "alpha", "beta")
	startRun(t, env)
	c := gw.next(t)
	reading, release := make(chan struct{}), make(chan struct{})
	eng.mu.Lock()
	eng.local, eng.remote = []string{"beta"}, []string{"alpha"}
	eng.show = func() {
		select {
		case reading <- struct{}{}:
		case <-release:
		}
		<-release
	}
	eng.mu.Unlock()
	rescan <- time.Now()
	select {
	case <-reading:
	case <-time.After(10 * time.Second):
		close(release)
		t.Fatal("the rescan read no details of beta")
	}
	s, b := chatStatus(t, c, 1, "alpha")
	eng.mu.Lock()
	eng.show = nil
	eng.mu.Unlock()
	close(release)
	if s != 400 || !strings.Contains(b, "model not shared: alpha") {
		t.Errorf("call for alpha while the rescan reads beta: %d %q, want 400\n%s", s, b, out)
	}
	if got := nextHello(t, c); !slices.Equal(got, []string{"beta"}) {
		t.Errorf("card after the rescan %v, want [beta]", got)
	}
}
