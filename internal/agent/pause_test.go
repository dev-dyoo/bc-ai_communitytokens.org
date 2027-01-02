package agent

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/past5/communitytokens.org/internal/agent/event"
	"github.com/past5/communitytokens.org/internal/proto"
)

// lookEvery is within what pause promises: a running agent takes a pause up within 2 seconds.
const lookEvery = 2 * time.Second

// pause and resume run the commands beside the open run, as a second ct-agent process does.
func (h *hoursRun) pause() string  { return h.command(Pause) }
func (h *hoursRun) resume() string { return h.command(Resume) }

func (h *hoursRun) command(do func(Env) error) string {
	h.t.Helper()
	env, out := h.env, &syncBuf{}
	env.Out = out
	if err := do(env); err != nil {
		h.t.Fatal(err)
	}
	return out.String()
}

// wantByProducer checks an avail that says the producer paused the box: no time of return, and the
// hours spec ("" for none).
func (h *hoursRun) wantByProducer(what string, a *proto.Avail, spec string) {
	h.t.Helper()
	if a == nil {
		h.t.Fatalf("%s: no avail", what)
	}
	if a.State != proto.StatePaused || a.Reason != proto.ReasonProducer || a.Until != nil ||
		(spec == "") != (a.Schedule == nil) || a.Schedule != nil && a.Schedule.Spec != spec {
		h.t.Errorf("%s: avail %+v, want a pause by the producer with no time and the hours %q", what, a, spec)
	}
}

// wantPausedAnswer checks a refusal during a pause by hand. Its Retry-After keeps the gateway from counting
// the refusal as a failure of the box.
func (h *hoursRun) wantPausedAnswer(what string, a answer) {
	h.t.Helper()
	if a.head.Status != http.StatusServiceUnavailable || !strings.Contains(a.body(), "the producer paused this box") ||
		a.head.Header["Retry-After"] != "30" || a.last.T != "end" {
		h.t.Errorf("%s: %+v %s, want 503 for a pause with Retry-After 30", what, a.head, a.body())
	}
}

// TestPauseByHand (#260): a pause takes a running agent off new calls within 2 seconds, on the same
// connection, and resume puts it back.
func TestPauseByHand(t *testing.T) {
	h := startHours(t, "", noon)
	if said := h.pause(); !strings.Contains(said, "Paused sevslaptop.") || !strings.Contains(said, "ct-agent resume") {
		t.Errorf("pause said %q", said)
	}
	h.pass(lookEvery)
	h.wantByProducer("after pause", h.nextAvail(), "")
	h.wantPausedAnswer("a call while paused", h.chat())
	waitOut(t, h.out, "paused with ct-agent pause, until ct-agent resume\n")

	h.pass(24 * time.Hour)
	h.noAvail("a day later")

	if said := h.resume(); !strings.Contains(said, "Resumed sevslaptop.") {
		t.Errorf("resume said %q", said)
	}
	h.pass(lookEvery)
	h.wantAvail("after resume", h.nextAvail(), proto.StateServing, time.Time{}, "", "")
	h.wantServed("a call after resume", h.chat())
	if n := h.gw.dials.Load(); n != 1 {
		t.Errorf("%d connections, want the one", n)
	}
}

// TestPauseLetsCallsFinish: a pause by hand sets the calls in flight no limit, and Ollama unloads what
// the agent had it keep once the last has ended.
func TestPauseLetsCallsFinish(t *testing.T) {
	h := startHours(t, "", noon, func(e *Env) { e.KeepAlive = DefaultKeepAlive })
	h.wantServed("a call", h.chat())
	keep := map[string]any{"model": small, "keep_alive": "30m0s"}
	if got := h.eng.waitGens(t, 1); !reflect.DeepEqual(got, []map[string]any{keep}) {
		t.Fatalf("after a call: %v", got)
	}
	id := h.holdChat()
	h.pause()
	h.pass(lookEvery)
	h.nextAvail()
	h.pass(5 * time.Minute) // past PauseGrace
	h.wantPausedAnswer("a new call", h.chat())
	if n := len(h.eng.genList(t)); n != 1 {
		t.Errorf("%d keep-alive calls with a call in flight, want the first alone", n)
	}
	h.front.unhold()
	h.wantServed("the call in flight", h.c.collect(id))
	want := []map[string]any{keep, {"model": small, "keep_alive": "0s"}}
	if got := h.eng.waitGens(t, 2); !reflect.DeepEqual(got, want) {
		t.Errorf("after the last call: %v, want %v", got, want)
	}
	waitOut(t, h.out, small+": asked Ollama to unload it until the box shares again\n")
}

// TestPauseOverHours: a pause by hand outranks the hours. Hours that begin leave the box paused, and
// resume hands the box back to them.
func TestPauseOverHours(t *testing.T) {
	const zone = "America/Denver"
	h := startHours(t, nights, noon)
	h.pause()
	h.pass(lookEvery)
	h.wantByProducer("paused outside the hours", h.nextAvail(), nights)
	h.wantPausedAnswer("a call then", h.chat())
	h.pass(7 * time.Hour) // 19:00
	h.noAvail("the hours began")
	h.wantPausedAnswer("a call inside the hours", h.chat())
	h.resume()
	h.pass(lookEvery)
	h.wantAvail("resumed inside the hours", h.nextAvail(), proto.StateServing, h.at(6, 8), nights, zone)
	h.wantServed("a call then", h.chat())

	h.pause()
	h.pass(lookEvery)
	h.wantByProducer("paused inside the hours", h.nextAvail(), nights)
	h.pass(14 * time.Hour) // Wednesday 09:00
	h.noAvail("the hours ended")
	if said := h.resume(); !strings.Contains(said, "Hours: paused by schedule; serving again Wed 18:00\n") {
		t.Errorf("resume outside the hours said %q", said)
	}
	h.pass(lookEvery)
	h.wantAvail("resumed outside the hours", h.nextAvail(), proto.StatePaused, h.at(6, 18), nights, zone)
}

// TestHoursEndDuringPause: the end of the hours gives a call in flight its 2 minutes, paused by hand or
// not, and a pause during those minutes does not lift the limit.
func TestHoursEndDuringPause(t *testing.T) {
	for _, tc := range []struct {
		name          string
		before, after time.Duration // the pause comes between them; 08:00 is a minute away
	}{
		{"paused first", 0, time.Minute},
		{"hours end first", time.Minute, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := startHours(t, nights, morning)
			id := h.holdChat()
			h.pass(tc.before)
			if tc.before > 0 {
				h.wantAvail("the hours ended", h.nextAvail(), proto.StatePaused, h.at(5, 18), nights, "America/Denver")
			}
			h.pause()
			h.pass(lookEvery)
			h.wantByProducer("after pause", h.nextAvail(), nights)
			h.pass(tc.after)
			h.pass(3 * time.Minute)
			if a := h.c.collect(id); a.last.T != "error" || a.last.Reason != proto.ReasonSchedule {
				t.Errorf("the call in flight: %+v, want it ended for the schedule", a.last)
			}
		})
	}
}

// TestPauseSurvivesRestart: a run that starts paused says so in its first hello and stays paused.
func TestPauseSurvivesRestart(t *testing.T) {
	h := startHours(t, "", noon)
	h.pause()
	h.pass(lookEvery)
	h.nextAvail()
	if err := h.stop(); err != nil {
		t.Fatal(err)
	}
	h.drain, h.stop = startDrainable(t, h.env)
	h.c = h.gw.next(t)
	h.wantByProducer("the first hello", h.c.hello.Avail, "")
	h.wantPausedAnswer("a call", h.chat())
}

// TestPauseCommands: each command changes its own setting alone, says what it did, and says when there
// was nothing to do or no agent runs.
func TestPauseCommands(t *testing.T) {
	env, _ := newTestEnv(t, "")
	atDenver(t, &env, noon)
	want := Config{Server: "https://communitytokens.org", Box: "sevslaptop", Token: "ctt_test", Models: []string{big}, ShareAll: true,
		EngineBaseURL: deadEngine, AllowTools: true, AllowEndpoints: []string{"chat"}, VouchedOnly: true, Online: nights}
	if err := SaveConfig(env.ConfigPath, want); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		do     func(Env) error
		paused bool
		says   []string
	}{
		{"resume a box that shares", Resume, false, []string{"sevslaptop is not paused.\n"}},
		{"pause", Pause, true, []string{"Paused sevslaptop.", "ct-agent is not running"}},
		{"pause again", Pause, true, []string{"sevslaptop is paused already"}},
		{"resume", Resume, false, []string{"Resumed sevslaptop.", "ct-agent is not running", "Hours: paused by schedule; serving again Tue 18:00\n"}},
	} {
		out := &syncBuf{}
		env.Out = out
		if err := tc.do(env); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		want.Paused = tc.paused
		if got := loadTestConfig(t, env); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: saved %+v\nwant %+v", tc.name, got, want)
		}
		for _, line := range tc.says {
			if !strings.Contains(out.String(), line) {
				t.Errorf("%s: output lacks %q:\n%s", tc.name, line, out)
			}
		}
	}
	if raw := readRaw(t, env.ConfigPath); bytes.Contains(raw, []byte(`"paused"`)) {
		t.Errorf("resume left the field in the file:\n%s", raw)
	}

	fresh, _ := newTestEnv(t, "")
	for name, do := range map[string]func(Env) error{"pause": Pause, "resume": Resume} {
		if err := do(fresh); !errors.Is(err, ErrNotEnrolled) || event.Code(err) != event.CodeNotEnrolled {
			t.Errorf("%s with no configuration: %v", name, err)
		}
	}
}

// TestPauseWaitsForUpdate (#552): pause and resume save under the lock that the other commands take, so a
// change saved while they wait for it stays, and so does theirs.
func TestPauseWaitsForUpdate(t *testing.T) {
	for _, tc := range []struct {
		name   string
		do     func(Env) error
		paused bool // after the command
	}{{"pause", Pause, true}, {"resume", Resume, false}} {
		t.Run(tc.name, func(t *testing.T) {
			env, _ := newTestEnv(t, "")
			saveTestConfig(t, env, "https://communitytokens.org", deadEngine, big)
			before := loadTestConfig(t, env)
			before.Paused = !tc.paused
			if err := SaveConfig(env.ConfigPath, before); err != nil {
				t.Fatal(err)
			}
			release, err := lockUpdate(env.ConfigPath + ".update.lock")
			if err != nil {
				t.Fatal(err)
			}
			free := sync.OnceFunc(release)
			defer free()
			done := make(chan error, 1)
			go func() { done <- tc.do(env) }()
			select {
			case err := <-done:
				t.Fatalf("%s ended while another command held the lock: %v", tc.name, err)
			case <-time.After(100 * time.Millisecond): // time for a command that takes no lock to end
			}
			other := before
			other.Online, other.VouchedOnly = nights, true
			if err := SaveConfig(env.ConfigPath, other); err != nil {
				t.Fatal(err)
			}
			free()
			if err := wait(t, done); err != nil {
				t.Fatal(err)
			}
			want := other
			want.Paused = tc.paused
			if got := loadTestConfig(t, env); !reflect.DeepEqual(got, want) {
				t.Errorf("saved %+v\nwant %+v", got, want)
			}
		})
	}
}

// TestStatusShowsPause: status names a pause by hand, with hours and without.
func TestStatusShowsPause(t *testing.T) {
	const line = "Hours: paused with ct-agent pause, until ct-agent resume\n"
	for online, want := range map[string]string{"": line, nights: "Schedule: " + nights + " (America/Denver)\n" + line, "evenings": line} {
		env, out := newTestEnv(t, "")
		atDenver(t, &env, noon)
		if err := SaveConfig(env.ConfigPath, Config{Server: deadEngine, Box: "sevslaptop", Token: "ctt_test",
			EngineBaseURL: deadEngine, Online: online, Paused: true}); err != nil {
			t.Fatal(err)
		}
		if err := Status(t.Context(), env); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out.String(), want) || strings.Count(out.String(), "Hours:") != 1 {
			t.Errorf("hours %q: want %q once in:\n%s", online, want, out)
		}
	}
}

// TestEnrollKeepsPause: enrolling again leaves a paused box paused, as it keeps the hours.
func TestEnrollKeepsPause(t *testing.T) {
	eng, gw := newStubEngine(t), newTestGateway(t)
	env, _ := newTestEnv(t, eng.srv.URL)
	for again := range 2 {
		out := &syncBuf{}
		env.Out = out
		s := gw.start(t, "sevslaptop")
		errc := enrollAsync(env, s.Code, gw.srv.URL, big)
		gw.confirmFromOutput(t, out, s)
		if err := wait(t, errc); err != nil {
			t.Fatalf("enroll: %v\n%s", err, out)
		}
		if err := Pause(env); err != nil {
			t.Fatal(err)
		}
		if kept := strings.Contains(out.String(), "paused already"); kept != (again == 1) {
			t.Errorf("enrollment %d: paused before the command: %v\n%s", again+1, kept, out)
		}
	}
}

// TestPauseWithBadHours: hours that do not read keep no pause, and no resume, from a running agent.
func TestPauseWithBadHours(t *testing.T) {
	h := startHours(t, "", noon)
	h.setHours("evenings")
	h.pause()
	h.pass(lookEvery)
	h.wantByProducer("after pause", h.nextAvail(), "")
	h.wantPausedAnswer("a call while paused", h.chat())
	h.resume()
	h.pass(lookEvery)
	h.wantAvail("after resume", h.nextAvail(), proto.StateServing, time.Time{}, "", "")
}

// TestPauseInBursts: the gateway ends a connection that sends more than 10 avail frames in a minute, so
// the agent holds a change back once it has sent 8, and then sends the latest state alone.
func TestPauseInBursts(t *testing.T) {
	h := startHours(t, "", noon)
	sent := 0
	for i := range 11 {
		if i%2 == 0 {
			h.pause()
		} else {
			h.resume()
		}
		h.pass(lookEvery)
		for len(h.c.avails) > 0 {
			<-h.c.avails
			sent++
		}
	}
	if sent != 8 {
		t.Errorf("%d avail frames for 11 changes in 22 seconds, want 8", sent)
	}
	h.pass(time.Minute)
	h.wantByProducer("a minute later", h.nextAvail(), "")
	h.wantPausedAnswer("a call then", h.chat())
	h.pass(time.Minute)
	h.noAvail("another minute later")
}

// TestPauseUnloadsAfterLongCall: a keep-alive that runs out while the last call is in flight still ends
// in an unload, since that call has Ollama keep the model.
func TestPauseUnloadsAfterLongCall(t *testing.T) {
	h := startHours(t, "", noon, func(e *Env) { e.KeepAlive = 5 * time.Minute })
	h.wantServed("a call", h.chat())
	h.eng.waitGens(t, 1)
	id := h.holdChat()
	h.pause()
	h.pass(lookEvery)
	h.pass(9 * time.Minute)
	h.front.unhold()
	h.wantServed("the long call", h.c.collect(id))
	want := []map[string]any{{"model": small, "keep_alive": "5m0s"}, {"model": small, "keep_alive": "0s"}}
	if got := h.eng.waitGens(t, 2); !reflect.DeepEqual(got, want) {
		t.Errorf("after the long call: %v, want %v", got, want)
	}
}

// TestResumeWithCallInFlight: a resume before the last call has ended leaves the models loaded.
func TestResumeWithCallInFlight(t *testing.T) {
	h := startHours(t, "", noon, func(e *Env) { e.KeepAlive = DefaultKeepAlive })
	h.wantServed("a call", h.chat())
	h.eng.waitGens(t, 1)
	id := h.holdChat()
	h.pause()
	h.pass(lookEvery)
	h.wantByProducer("after pause", h.nextAvail(), "")
	h.resume()
	h.pass(lookEvery)
	h.wantAvail("after resume", h.nextAvail(), proto.StateServing, time.Time{}, "", "")
	h.front.unhold()
	h.wantServed("the call in flight", h.c.collect(id))
	h.wantServed("a new call", h.chat())
	if got := h.eng.genList(t); len(got) != 1 {
		t.Errorf("keep-alive calls %v, want the first alone", got)
	}
}

// TestPauseWhileAway: a pause and a resume made while the agent is not connected count from its next hello.
func TestPauseWhileAway(t *testing.T) {
	h := startHours(t, "", noon)
	h.pause()
	_ = h.c.ws.CloseNow()
	h.c = h.gw.next(t)
	h.wantByProducer("connected again after a pause", h.c.hello.Avail, "")
	h.wantPausedAnswer("a call then", h.chat())
	h.resume()
	_ = h.c.ws.CloseNow()
	h.c = h.gw.next(t)
	if a := h.c.hello.Avail; a != nil {
		t.Errorf("connected again after a resume: avail %+v, want none", a)
	}
	h.wantServed("a call then", h.chat())
}

// TestPauseDuringSetup: a pause made while enroll or configure is at work outlasts what they save.
func TestPauseDuringSetup(t *testing.T) {
	eng, gw := newStubEngine(t), newTestGateway(t)
	env, _ := newTestEnv(t, eng.srv.URL)
	hardware := env.Hardware
	enroll := func() {
		t.Helper()
		out := &syncBuf{}
		e := env
		e.Out = out
		s := gw.start(t, "sevslaptop")
		errc := enrollAsync(e, s.Code, gw.srv.URL, big)
		gw.confirmFromOutput(t, out, s)
		if err := wait(t, errc); err != nil {
			t.Fatalf("enroll: %v\n%s", err, out)
		}
	}
	enroll()
	for _, tc := range []struct {
		name  string
		setup func()
	}{
		{"enroll", enroll},
		{"configure", func() {
			if err := Configure(t.Context(), env, big); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		for _, step := range []struct {
			do   func(Env) error
			want bool
		}{{Pause, true}, {Resume, false}} {
			env.Hardware = func(ctx context.Context) (proto.Hardware, error) {
				if err := step.do(env); err != nil {
					t.Error(err)
				}
				return hardware(ctx)
			}
			tc.setup()
			if got := loadTestConfig(t, env).Paused; got != step.want {
				t.Errorf("%s: paused %v after it, want %v", tc.name, got, step.want)
			}
		}
	}
}

// TestDrainDuringPause: a stop during a pause by hand says that the box drains, and the call in flight
// finishes.
func TestDrainDuringPause(t *testing.T) {
	h := startHours(t, "", noon)
	id := h.holdChat()
	h.pause()
	h.pass(lookEvery)
	h.wantByProducer("after pause", h.nextAvail(), "")
	h.drain()
	if a := h.nextAvail(); a.State != proto.StatePaused || a.Reason != proto.ReasonDrain || a.Until != nil {
		t.Errorf("avail %+v, want a drain", a)
	}
	h.front.unhold()
	h.wantServed("the call in flight", h.c.collect(id))
	if err := h.stop(); err != nil {
		t.Fatal(err)
	}
}
