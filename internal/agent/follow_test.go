package agent

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/past5/communitytokens.org/internal/proto"
)

// hoursRun is an agent that follows its sharing hours on a clock the test moves. 5 January 2027 is a
// Tuesday, on which nights, Mo-Fr 18:00-08:00, serves until 08:00 and again from 18:00.
type hoursRun struct {
	t     *testing.T
	env   Env
	out   *syncBuf
	clock *afterClock
	loc   *time.Location
	eng   *stubEngine
	front *frontEngine
	gw    *fakeGateway
	c     *gwConn
	drain func()
	stop  func() error
	id    uint64
}

const (
	morning = "2027-01-05 07:59" // a minute before nights pauses
	noon    = "2027-01-05 12:00"
	small   = "qwen2.5:0.5b"
	big     = "qwen4:35b-a3b"
)

func startHours(t *testing.T, online, at string, change ...func(*Env)) *hoursRun {
	t.Helper()
	h := &hoursRun{t: t, eng: newStubEngine(t), gw: newFakeGateway(t)}
	h.eng.psCtx.Store(32768) // Ollama has both models loaded
	h.front = newFrontEngine(t, h.eng)
	h.env, h.out = newTestEnv(t, "")
	h.loc = atDenver(t, &h.env, at)
	h.clock = &afterClock{testClock: testClock{t: h.env.Now()}}
	h.env.Now, h.env.HoursAfter = h.clock.Now, h.clock.After
	h.env.Silence = 365 * 24 * time.Hour // the clock jumps; the heartbeat must not take that for a silent gateway
	h.env.Sleep = func(ctx context.Context, _ time.Duration) error { return ctx.Err() }
	for _, f := range change {
		f(&h.env)
	}
	saveTestConfig(t, h.env, h.gw.srv.URL, h.front.srv.URL, big, small)
	h.setHours(online)
	h.drain, h.stop = startDrainable(t, h.env)
	h.c = h.gw.next(t)
	return h
}

// setHours saves other hours, as ct-agent configure --online does.
func (h *hoursRun) setHours(online string) {
	h.t.Helper()
	cfg := loadTestConfig(h.t, h.env)
	cfg.Online = online
	if err := SaveConfig(h.env.ConfigPath, cfg); err != nil {
		h.t.Fatal(err)
	}
}

// pass moves the clock on by d, and returns once the agent has looked at its hours and waits again.
func (h *hoursRun) pass(d time.Duration) {
	h.t.Helper()
	h.clock.step(h.t, d, h.c.done)
	h.clock.step(h.t, 0, h.c.done)
}

// at is a time of January 2027 on Denver's clock.
func (h *hoursRun) at(day, hour int) time.Time { return time.Date(2027, 1, day, hour, 0, 0, 0, h.loc) }

// wantAvail checks an avail: its state, the reason of a pause, its time and its hours ("" for none).
func (h *hoursRun) wantAvail(what string, a *proto.Avail, state string, until time.Time, spec, zone string) {
	h.t.Helper()
	if a == nil {
		h.t.Fatalf("%s: no avail", what)
	}
	reason := map[string]string{proto.StatePaused: proto.ReasonSchedule}[state]
	got := fmt.Sprint(a.State, a.Reason, a.Until, a.Schedule)
	switch {
	case a.State != state || a.Reason != reason, until.IsZero() != (a.Until == nil), a.Until != nil && !a.Until.Equal(until),
		(spec == "") != (a.Schedule == nil), a.Schedule != nil && *a.Schedule != proto.ScheduleInfo{Spec: spec, Zone: zone}:
		h.t.Errorf("%s: avail %s, want %s %s until %v with %q in %s", what, got, state, reason, until, spec, zone)
	}
}

func (h *hoursRun) nextAvail() *proto.Avail {
	h.t.Helper()
	select {
	case f := <-h.c.avails:
		return f.Avail
	case <-time.After(5 * time.Second):
		h.t.Fatal("no avail frame from the agent")
	}
	return nil
}

func (h *hoursRun) noAvail(what string) {
	h.t.Helper()
	if n := len(h.c.avails); n != 0 {
		h.t.Errorf("%s: %d avail frames, the first %+v", what, n, (<-h.c.avails).Avail)
	}
}

func (h *hoursRun) chat() answer {
	h.t.Helper()
	h.id++
	return h.c.do(h.id, "POST", "/v1/chat/completions", chatJSON(small, "hi", false))
}

// holdChat sends a chat that the engine holds, and returns its id.
func (h *hoursRun) holdChat() uint64 {
	h.t.Helper()
	h.front.hold.Store(true)
	h.id++
	h.c.send(proto.Frame{T: "req", ID: h.id, Method: "POST", Path: "/v1/chat/completions",
		Body: []byte(chatJSON(small, "hi", false)), Header: map[string]string{"Content-Type": "application/json"}})
	h.front.waitHeld(h.t)
	return h.id
}

func (h *hoursRun) wantServed(what string, a answer) {
	h.t.Helper()
	if a.head.Status != http.StatusOK || a.last.T != "end" {
		h.t.Errorf("%s: %+v %s, want a whole answer", what, a.head, a.last.T)
	}
}

func (h *hoursRun) wantRefused(what string, a answer, retryAfter string) {
	h.t.Helper()
	if a.head.Status != http.StatusServiceUnavailable || !strings.Contains(a.body(), "box is outside its sharing hours") ||
		a.head.Header["Retry-After"] != retryAfter || a.last.T != "end" {
		h.t.Errorf("%s: %+v %s, want 503 with Retry-After %q", what, a.head, a.body(), retryAfter)
	}
}

// TestHelloCarriesState (#229): the first hello says whether the box serves, until when, and its hours,
// and one after a change made while the agent was away says the new state.
func TestHelloCarriesState(t *testing.T) {
	const zone = "America/Denver"
	h := startHours(t, nights, noon)
	h.wantAvail("at noon", h.c.hello.Avail, proto.StatePaused, h.at(5, 18), nights, zone)
	h.wantRefused("a call at noon", h.chat(), "21600")
	waitOut(t, h.out, "paused by schedule; serving again Tue 18:00\n")

	h = startHours(t, nights, morning)
	h.wantAvail("in the morning", h.c.hello.Avail, proto.StateServing, h.at(5, 8), nights, zone)
	h.wantServed("a call in the morning", h.chat())
	waitOut(t, h.out, "serving by schedule; pausing Tue 08:00\n")
	h.clock.Advance(2 * time.Minute)
	_ = h.c.ws.CloseNow()
	h.c = h.gw.next(t)
	h.wantAvail("connected again after 08:00", h.c.hello.Avail, proto.StatePaused, h.at(5, 18), nights, zone)
	h.wantRefused("a call then", h.chat(), "35940")

	h = startHours(t, "", noon)
	if h.c.hello.Avail != nil {
		t.Errorf("a box with no hours says %+v, want nothing", h.c.hello.Avail)
	}
	h.wantServed("a call to a box with no hours", h.chat())
}

// TestPauseAndResume: when the hours end the agent says so, refuses calls and stays connected; when
// they begin again it says so and answers.
func TestPauseAndResume(t *testing.T) {
	h := startHours(t, nights, morning, func(e *Env) { e.PingEvery = 10 * time.Millisecond })
	h.pass(30 * time.Second)
	h.noAvail("before the change")
	h.pass(30 * time.Second)
	h.wantAvail("at 08:00", h.nextAvail(), proto.StatePaused, h.at(5, 18), nights, "America/Denver")
	h.wantRefused("a call at 08:00", h.chat(), "36000")
	h.id++
	if a := h.c.do(h.id, "GET", "/v1/models", ""); a.head.Status != http.StatusServiceUnavailable {
		t.Errorf("the model list while paused: %+v", a.head)
	}
	pings := h.c.pings.Load()
	waitFor(t, "pings while paused", func() bool { return h.c.pings.Load() > pings+1 })
	h.pass(9*time.Hour + 59*time.Minute + 59*time.Second + 500*time.Millisecond)
	h.noAvail("half a second early")
	h.wantRefused("a call half a second early", h.chat(), "1")
	h.pass(500 * time.Millisecond)
	h.wantAvail("at 18:00", h.nextAvail(), proto.StateServing, h.at(6, 8), nights, "America/Denver")
	h.wantServed("a call at 18:00", h.chat())
	h.noAvail("after both changes")
	waitOut(t, h.out, "paused by schedule; serving again Tue 18:00\n")
	waitOut(t, h.out, "serving by schedule; pausing Wed 08:00\n")
	if n := h.gw.dials.Load(); n != 1 {
		t.Errorf("%d connections, want the one", n)
	}
}

// TestPauseGrace: a call in flight at the pause has two minutes to end. The agent then ends it at the
// engine and tells the gateway that the hours ended it, so the box is blamed for nothing.
func TestPauseGrace(t *testing.T) {
	t.Run("ends in time", func(t *testing.T) {
		h := startHours(t, nights, morning)
		id := h.holdChat()
		h.pass(time.Minute)
		h.pass(119 * time.Second)
		h.front.unhold()
		h.wantServed("the call", h.c.collect(id))
	})
	t.Run("runs on", func(t *testing.T) {
		h := startHours(t, nights, morning)
		id := h.holdChat()
		h.id++
		h.c.send(proto.Frame{T: "req", ID: h.id, Method: "POST", Path: "/v1/chat/completions",
			Body: []byte(chatJSON(small, "hi", false)), Header: map[string]string{"Content-Type": "application/json"}})
		h.front.waitHeld(t)
		h.pass(time.Minute)
		left, last := h.id, map[uint64]proto.Frame{} // each call's last frame
		read := func(what string, done func() bool) {
			t.Helper()
			for !done() {
				select {
				case f := <-h.c.frames:
					last[f.ID] = f
				case <-time.After(5 * time.Second):
					t.Fatalf("no %s; last frames %+v", what, last)
				}
			}
		}
		h.c.send(proto.Frame{T: "cancel", ID: left}) // the caller left: that call ends with no frame, as always
		for range 2 {                                // the first refusal shows that the agent has read the cancel, the second follows the cut
			h.id++
			h.c.send(proto.Frame{T: "req", ID: h.id, Method: "GET", Path: "/v1/models"})
			read("refusal", func() bool { return last[h.id].T == "end" })
			if h.id == left+1 {
				h.pass(2 * time.Minute)
				read("end of the call in flight", func() bool { return last[id].T != "" })
			}
		}
		if f := last[id]; f.T != "error" || f.Reason != proto.ReasonSchedule || f.Err == "" {
			t.Errorf("last frame %+v, want an error with reason schedule", f)
		}
		if f, ok := last[left]; ok {
			t.Errorf("a frame for the call its caller left: %+v", f)
		}
		h.wantRefused("a call after the grace", h.chat(), "35880")
	})
	t.Run("the hours begin again", func(t *testing.T) {
		h := startHours(t, "00:00-08:00,08:01-24:00", morning)
		id := h.holdChat()
		h.pass(time.Minute)
		h.wantAvail("the pause", h.nextAvail(), proto.StatePaused, h.at(5, 8).Add(time.Minute), "00:00-08:00,08:01-24:00", "America/Denver")
		h.pass(time.Minute)
		h.pass(10 * time.Minute)
		h.front.unhold()
		h.wantServed("the call", h.c.collect(id))
	})
	t.Run("the computer slept past the pause", func(t *testing.T) {
		h := startHours(t, nights, morning)
		id := h.holdChat()
		h.pass(time.Minute)
		h.pass(11 * time.Hour) // serving again
		h.front.unhold()
		h.wantServed("the call", h.c.collect(id))
	})
}

// TestPausedVideoReads: a paused box still answers the reads of a video job it took, and the end of
// the grace leaves one that is under way alone. A new job is refused.
func TestPausedVideoReads(t *testing.T) {
	held, release := make(chan struct{}, 1), make(chan struct{})
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/models", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"wan2.1-t2v-1.3b","object":"model"}]}`))
	})
	mux.HandleFunc("GET /v1/videos/vid_1", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"id":"vid_1"}`)) })
	mux.HandleFunc("GET /v1/videos/vid_1/content", func(w http.ResponseWriter, r *http.Request) {
		held <- struct{}{}
		select {
		case <-release:
			_, _ = w.Write([]byte("film"))
		case <-r.Context().Done():
		}
	})
	eng := httptest.NewServer(mux)
	t.Cleanup(eng.Close)

	h := &hoursRun{t: t, gw: newFakeGateway(t)}
	h.env, _ = newTestEnv(t, "")
	atDenver(t, &h.env, morning)
	h.clock = &afterClock{testClock: testClock{t: h.env.Now()}}
	h.env.Now, h.env.HoursAfter, h.env.Silence = h.clock.Now, h.clock.After, 24*time.Hour
	saveTestConfig(t, h.env, h.gw.srv.URL, eng.URL, "wan2.1-t2v-1.3b")
	h.setHours(nights)
	startRun(t, h.env)
	h.c = h.gw.next(t)

	h.c.send(proto.Frame{T: "req", ID: 3, Method: "GET", Path: "/v1/videos/vid_1/content"})
	select {
	case <-held:
	case <-time.After(5 * time.Second):
		t.Fatal("the film's read did not reach the engine")
	}
	h.pass(time.Minute)
	h.nextAvail()
	h.wantServed("the job's status", h.c.do(1, "GET", "/v1/videos/vid_1", ""))
	h.wantRefused("a new job", h.c.do(2, "POST", "/v1/videos", `{"model":"wan2.1-t2v-1.3b","prompt":"p"}`), "36000")
	h.pass(3 * time.Minute)
	close(release)
	a := h.c.collect(3)
	h.wantServed("the film", a)
	if a.body() != "film" {
		t.Errorf("film %q", a.body())
	}
}

// TestScheduleEdited: a running agent takes up other hours at its next look at the file, and tells the
// gateway also when the state stays. A file it cannot read changes nothing and is named once.
func TestScheduleEdited(t *testing.T) {
	const zone = "America/Denver"
	h := startHours(t, nights, noon)
	h.setHours("Mo-Fr 20:00-08:00")
	h.pass(time.Second)
	h.noAvail("before the next look")
	h.pass(time.Second)
	h.wantAvail("later hours", h.nextAvail(), proto.StatePaused, h.at(5, 20), "Mo-Fr 20:00-08:00", zone)
	h.wantRefused("a call", h.chat(), "28798")

	h.setHours("Mo-Fr 20:00-07:00")
	h.pass(30 * time.Second)
	h.wantAvail("hours that end earlier", h.nextAvail(), proto.StatePaused, h.at(5, 20), "Mo-Fr 20:00-07:00", zone)

	good := readRaw(t, h.env.ConfigPath)
	for _, broken := range []string{`{"online":`, `{"online":"evenings"}`} {
		if err := os.WriteFile(h.env.ConfigPath, []byte(broken), 0o600); err != nil {
			t.Fatal(err)
		}
		from := len(h.out.String())
		for range 3 {
			h.pass(30 * time.Second)
		}
		h.noAvail("a file that does not read")
		if said := h.out.String()[from:]; strings.Count(said, "\n") != 1 || !strings.Contains(said, "keeping the hours Mo-Fr 20:00-07:00") {
			t.Errorf("%s: three looks said %q, want one line", broken, said)
		}
	}
	h.wantRefused("a call with a broken file", h.chat(), "28588")
	if err := os.WriteFile(h.env.ConfigPath, good, 0o600); err != nil {
		t.Fatal(err)
	}
	h.setHours("")
	h.pass(30 * time.Second)
	h.wantAvail("no hours", h.nextAvail(), proto.StateServing, time.Time{}, "", "")
	h.wantServed("a call with no hours", h.chat())
}

// TestWakeAppliesChange: a computer that slept through a change applies it at the first look after.
func TestWakeAppliesChange(t *testing.T) {
	h := startHours(t, nights, "2027-01-05 01:00")
	h.pass(8 * time.Hour)
	h.wantAvail("woken at 09:00", h.nextAvail(), proto.StatePaused, h.at(5, 18), nights, "America/Denver")
	h.wantRefused("a call", h.chat(), "32400")
	h.pass(24 * time.Hour)
	h.wantAvail("woken a day later", h.nextAvail(), proto.StatePaused, h.at(6, 18), nights, "America/Denver")
	h.pass(34 * time.Hour)
	h.wantAvail("woken on Thursday at 19:00", h.nextAvail(), proto.StateServing, h.at(8, 8), nights, "America/Denver")
}

// TestZoneChange: the hours follow the computer to another time zone.
func TestZoneChange(t *testing.T) {
	east, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	var moved atomic.Bool
	h := startHours(t, nights, "2027-01-05 07:00", func(e *Env) {
		home := e.Zone
		e.Zone = func() (*time.Location, string) {
			if moved.Load() {
				return east, "America/New_York"
			}
			return home()
		}
	})
	moved.Store(true) // 09:00 there
	h.pass(30 * time.Second)
	h.wantAvail("in New York", h.nextAvail(), proto.StatePaused, time.Date(2027, 1, 5, 18, 0, 0, 0, east), nights, "America/New_York")
}

// TestLocalZone: the zone is read anew each time, from TZ or the link to the zone file.
func TestLocalZone(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows names no zone")
	}
	for _, tc := range []struct{ tz, want string }{
		{"America/Denver", "America/Denver"},
		{":America/Denver", "America/Denver"},
		{"/usr/share/zoneinfo/America/New_York", "America/New_York"},
		{"", "UTC"},
		{"Mars/Olympus", ""},
	} {
		t.Setenv("TZ", tc.tz)
		loc, name := localZone()
		if name != tc.want || name != "" && loc.String() != name || name == "" && loc != time.Local {
			t.Errorf("TZ=%q: %v %q, want %q", tc.tz, loc, name, tc.want)
		}
	}
	if loc, name := namedZone("/var/db/timezone/zoneinfo/America/Vancouver"); name != "America/Vancouver" || loc.String() != name {
		t.Errorf("the link on a Mac: %v %q", loc, name)
	}
	h := Env{Now: func() time.Time { return time.Date(2027, 1, 5, 0, 0, 0, 0, time.UTC) },
		Zone: func() (*time.Location, string) { return time.FixedZone("", -7*3600), "" }}
	if _, zone := h.localNow(); zone != "-07:00" {
		t.Errorf("a zone with no name reads %q, want its offset", zone)
	}
}

// TestDrainWhilePaused: a drain ends a paused run too. From then on the state is the drain's: hours that
// begin send nothing. The gateway keeps the box's hours, and the grace still ends a call that runs on.
func TestDrainWhilePaused(t *testing.T) {
	h := startHours(t, nights, morning)
	id := h.holdChat()
	h.pass(time.Minute)
	h.nextAvail()
	h.drain()
	a := h.nextAvail()
	if a.State != proto.StatePaused || a.Reason != proto.ReasonDrain || a.Until != nil ||
		a.Schedule == nil || *a.Schedule != (proto.ScheduleInfo{Spec: nights, Zone: "America/Denver"}) {
		t.Errorf("avail %+v, want a drain with the hours", a)
	}
	h.setHours("")
	waitFor(t, "the drain's wait for the grace", func() bool { // beside the last look's, which nobody reads
		h.clock.tmu.Lock()
		defer h.clock.tmu.Unlock()
		return len(h.clock.timers) == 2
	})
	h.clock.step(t, 2*time.Minute, h.c.done)
	if a := h.c.collect(id); a.last.T != "error" || a.last.Reason != proto.ReasonSchedule {
		t.Errorf("the call in flight: %+v, want it ended for the schedule", a.last)
	}
	select {
	case <-h.c.done:
	case <-time.After(5 * time.Second):
		t.Fatal("the connection stayed open after the drain")
	}
	h.noAvail("after the drain")
	if err := h.stop(); err != nil {
		t.Fatal(err)
	}
}

// TestPauseUnloads: a pause gives the memory back. Once the last call has ended, Ollama is asked to
// unload each model the agent had it keep, and no other, and the agent keeps none loaded until the
// hours begin again and it preloads.
func TestPauseUnloads(t *testing.T) {
	read := make(chan time.Time) // each send has the agent read the loaded models again
	h := startHours(t, nights, "2027-01-05 07:40", func(e *Env) {
		e.KeepAlive, e.Preload = DefaultKeepAlive, true
		e.WarmAfter = func(time.Duration) <-chan time.Time { return read }
	})
	keep := func(model, d string) map[string]any { return map[string]any{"model": model, "keep_alive": d} }
	want := []map[string]any{keep(big, "30m0s")}
	if got := h.eng.waitGens(t, 1); !reflect.DeepEqual(got, want) {
		t.Fatalf("the preload: %v", got)
	}
	h.wantServed("a call", h.chat())
	want = append(want, keep(small, "30m0s")) // the refresh after a call through /v1
	if got := h.eng.waitGens(t, 2); !reflect.DeepEqual(got, want) {
		t.Fatalf("after a call: %v", got)
	}
	h.pass(19 * time.Minute) // a refresh is due again
	select {
	case read <- time.Time{}:
	case <-time.After(5 * time.Second):
		t.Fatal("the agent does not wait to read the loaded models")
	}
	// One refresh of the preloaded model, from this read or from the call's own if that comes late.
	want = append(want, keep(big, "30m0s"))
	if got := h.eng.waitGens(t, 3); !reflect.DeepEqual(got, want) {
		t.Fatalf("19 minutes later: %v, want %v", got, want)
	}
	id := h.holdChat()
	h.pass(time.Minute)
	h.nextAvail()
	h.wantRefused("a call", h.chat(), "36000")
	if got := h.eng.genList(t); !reflect.DeepEqual(got, want) {
		t.Errorf("with a call in flight: %v, want %v", got, want)
	}
	h.front.unhold()
	h.front.hold.Store(false)
	h.wantServed("the call in flight", h.c.collect(id))
	want = append(want, keep(small, "0s"), keep(big, "0s"))
	if got := h.eng.waitGens(t, 5); !reflect.DeepEqual(got, want) {
		t.Fatalf("after the last call: %v, want %v", got, want)
	}
	waitOut(t, h.out, big+": asked Ollama to unload it until the box shares again\n")
	h.eng.psCtx.Store(0)
	h.eng.psSmall.Store(true)
	h.pass(5 * time.Hour)
	if got := h.eng.genList(t); !reflect.DeepEqual(got, want) {
		t.Errorf("while paused: %v, want %v", got, want)
	}
	h.pass(5 * time.Hour)
	want = append(want, keep(big, "30m0s"))
	if got := h.eng.waitGens(t, 6); !reflect.DeepEqual(got, want) {
		t.Errorf("serving again: %v, want %v", got, want)
	}
}

// TestHoursBeginWhileAway: hours that begin while the agent is not connected count from the next
// connection on: a call then has Ollama keep its model loaded again.
func TestHoursBeginWhileAway(t *testing.T) {
	h := startHours(t, nights, morning, func(e *Env) { e.KeepAlive = DefaultKeepAlive })
	h.pass(time.Minute)
	h.nextAvail()
	h.clock.Advance(10 * time.Hour)
	_ = h.c.ws.CloseNow()
	h.c = h.gw.next(t)
	h.wantServed("a call at 18:00", h.chat())
	want := []map[string]any{{"model": small, "keep_alive": "30m0s"}}
	if got := h.eng.waitGens(t, 1); !reflect.DeepEqual(got, want) {
		t.Errorf("after the call: %v, want %v", got, want)
	}
}

// TestHoursEndWhileAway: hours that end while the agent is not connected give the memory back once it
// is connected again.
func TestHoursEndWhileAway(t *testing.T) {
	h := startHours(t, nights, morning, func(e *Env) {
		e.KeepAlive, e.Preload = DefaultKeepAlive, true
		e.WarmAfter = func(time.Duration) <-chan time.Time { return nil }
	})
	waitOut(t, h.out, big+": asked Ollama to load it ahead of calls")
	h.clock.Advance(2 * time.Minute)
	_ = h.c.ws.CloseNow()
	h.c = h.gw.next(t)
	want := []map[string]any{{"model": big, "keep_alive": "30m0s"}, {"model": big, "keep_alive": "0s"}}
	if got := h.eng.waitGens(t, 2); !reflect.DeepEqual(got, want) {
		t.Errorf("connected again after 08:00: %v, want %v", got, want)
	}
}

// TestUnloadsOnlyItsOwn: a keep-alive that has run out leaves the model to whoever loaded it since,
// such as the producer's own app.
func TestUnloadsOnlyItsOwn(t *testing.T) {
	eng := newStubEngine(t)
	now := time.Date(2027, 1, 5, 8, 0, 0, 0, time.UTC)
	rl := &relay{base: eng.srv.URL, client: eng.srv.Client(), ollama: true, keepAlive: DefaultKeepAlive, now: func() time.Time { return now },
		say: func(string, ...any) {}, keptAt: map[string]time.Time{"fresh": now.Add(-44 * time.Minute), "old": now.Add(-46 * time.Minute)}}
	rl.setShared([]proto.Model{{Name: "fresh"}, {Name: "old"}})
	rl.dropExpired()
	rl.unloadKept(t.Context())
	if got := eng.genList(t); len(got) != 1 || got[0]["model"] != "fresh" {
		t.Errorf("unloads %v, want fresh alone", got)
	}
	if len(rl.keptAt) != 0 {
		t.Errorf("still kept: %v", rl.keptAt)
	}
}

// TestNoUnloadForWithdrawnModel: a model that a rescan withdrew since the agent last had it kept gets
// no unload call when the hours end, since Ollama would pass that call on to another computer (ADR 0103).
func TestNoUnloadForWithdrawnModel(t *testing.T) {
	eng := newStubEngine(t)
	now := time.Date(2027, 1, 5, 8, 0, 0, 0, time.UTC)
	rl := &relay{base: eng.srv.URL, client: eng.srv.Client(), ollama: true, keepAlive: DefaultKeepAlive, now: func() time.Time { return now },
		say: t.Logf, keptAt: map[string]time.Time{"cloud": now.Add(-time.Minute), "local": now.Add(-time.Minute)}}
	rl.setShared([]proto.Model{{Name: "cloud"}, {Name: "local"}})
	rl.withdraw([]string{"cloud"})
	rl.unloadKept(t.Context())
	if got := eng.genList(t); len(got) != 1 || got[0]["model"] != "local" {
		t.Errorf("unloads %v, want local alone", got)
	}
}
