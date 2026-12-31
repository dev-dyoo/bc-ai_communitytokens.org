package integration

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/past5/communitytokens.org/internal/agent"
	"github.com/past5/communitytokens.org/internal/proto"
)

// hoursCard is what the public API says of a box's sharing hours.
type hoursCard struct {
	Status     string              `json:"status"`
	NextChange *time.Time          `json:"next_change"`
	Schedule   *proto.ScheduleInfo `json:"schedule"`
}

func (s *site) hoursCard(t *testing.T, box string) hoursCard {
	t.Helper()
	var c hoursCard
	s.api(t, http.MethodGet, "/api/boxes/"+box, nil, nil, &c)
	return c
}

// setHours is ct-agent configure --online beside a running agent.
func setHours(t *testing.T, env agent.Env, online string) {
	t.Helper()
	env.Online, env.OnlineSet = online, true
	if err := agent.Configure(t.Context(), env, ""); err != nil {
		t.Fatalf("configure --online %q: %v", online, err)
	}
}

// laterToday is an hour of sharing that begins two hours from now, on any day.
func laterToday() string {
	from := time.Now().Add(2 * time.Hour)
	return from.Format("15:04") + "-" + from.Add(time.Hour).Format("15:04")
}

// sharedBox is a box with no hours, enrolled on a new site and online, whose agent looks at its
// configuration every 50 ms.
type sharedBox struct {
	*site
	name, key string
	body      []byte // a chat with its model
	env       agent.Env
	eng       *StubEngine
	out       *lockedBuffer
	stop      func() error
}

func shareBox(t *testing.T) *sharedBox {
	t.Helper()
	const model, box = "qwen4:35b-a3b", "alpha"
	s := startSite(t, time.Now, time.After)
	key := s.issueKey(t)
	eng := NewStubEngine(engineFixture(t, "ollama-tags.json"), map[string][]byte{
		"qwen4:35b-a3b": engineFixture(t, "ollama-show-qwen4-35b-a3b.json"),
		"qwen2.5:0.5b":  engineFixture(t, "ollama-show-qwen2.5-0.5b.json"),
	})
	t.Cleanup(eng.Close)
	out := &lockedBuffer{}
	env := agent.Env{
		ConfigPath: filepath.Join(t.TempDir(), "config.json"),
		Out:        out,
		EngineURL:  eng.URL,
		Hardware: func(context.Context) (proto.Hardware, error) {
			return proto.Hardware{Chip: "Apple M4 Pro", MemoryGB: 48, GPU: "Apple M4 Pro", GPUCores: 20, OS: "macOS 15.7.4", Arch: "arm64"}, nil
		},
		Hostname:   func() string { return box + "-mbp" },
		PollEvery:  50 * time.Millisecond,
		PingEvery:  time.Hour,
		Silence:    time.Hour,
		HoursAfter: func(d time.Duration) <-chan time.Time { return time.After(min(d, 50*time.Millisecond)) }, // 30 s in use
	}
	enroll(t, s, s.url, box, model, env, out)
	env.EngineURL = "" // the flag; run and configure read the saved engine
	b := &sharedBox{site: s, name: box, key: key, env: env, eng: eng, out: out, stop: runAgent(t, env),
		body: []byte(`{"model":"` + model + `","messages":[{"role":"user","content":"Say hello."}]}`)}
	waitFor(t, "the box online", 10*time.Second, func() bool { return s.hoursCard(t, box).Status == "online" })
	return b
}

// TestScheduleEndToEnd (#229): hours set beside a running agent pause its box. The public card says so,
// with the hours and the time it is back, and a chat gets 503 with Retry-After. --online 24/7 brings the
// box back on the same connection, and a chat is answered. A box that starts outside its hours is
// paused from its first moment.
func TestScheduleEndToEnd(t *testing.T) {
	s := shareBox(t)
	box, key, body, env, eng, out, stop := s.name, s.key, s.body, s.env, s.eng, s.out, s.stop
	if c := s.hoursCard(t, box); c.Schedule != nil || c.NextChange != nil {
		t.Errorf("a box with no hours: %+v", c)
	}

	refused := func(what string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		resp, err := http.DefaultClient.Do(s.boxRequest(ctx, box, http.MethodPost, "/v1/chat/completions", key, body))
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		b, _ := io.ReadAll(resp.Body)
		wait, err := strconv.Atoi(resp.Header.Get("Retry-After"))
		if resp.StatusCode != http.StatusServiceUnavailable || err != nil || wait < 3600 || wait > 7200 {
			t.Errorf("%s: %d, Retry-After %q, %s; want 503 and one to two hours", what, resp.StatusCode, resp.Header.Get("Retry-After"), b)
		}
	}
	paused := func(what, hours string) {
		t.Helper()
		waitFor(t, what, 10*time.Second, func() bool { return s.hoursCard(t, box).Status == "paused" })
		c := s.hoursCard(t, box)
		if c.Schedule == nil || c.Schedule.Spec != hours || c.Schedule.Zone == "" || c.NextChange == nil ||
			time.Until(*c.NextChange) < time.Hour || time.Until(*c.NextChange) > 2*time.Hour {
			js, _ := json.Marshal(c)
			t.Errorf("%s: card %s, want the hours %s and their start", what, js, hours)
		}
		refused(what)
	}

	hours := laterToday()
	setHours(t, env, hours)
	paused("the box paused", hours)
	if n := len(eng.Requests()); n != 0 {
		t.Errorf("the engine had %d calls from a paused box", n)
	}

	setHours(t, env, "24/7")
	waitFor(t, "the box online again", 10*time.Second, func() bool { return s.hoursCard(t, box).Status == "online" })
	if st, b := s.boxCall(t, box, http.MethodPost, "/v1/chat/completions", key, body); st != http.StatusOK || !strings.Contains(string(b), strings.TrimSpace(StubAnswer[0])) {
		t.Errorf("a chat after --online 24/7: %d %s", st, b)
	}
	if c := s.hoursCard(t, box); c.Schedule != nil || c.NextChange != nil {
		t.Errorf("after --online 24/7: %+v", c)
	}
	if n := strings.Count(out.String(), "connected: "); n != 1 {
		t.Errorf("%d connections, want the one:\n%s", n, out)
	}

	if err := stop(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the box offline", 10*time.Second, func() bool { return s.hoursCard(t, box).Status == "offline" })
	hours = laterToday()
	setHours(t, env, hours)
	runAgent(t, env)
	paused("a start outside the hours", hours)
}
