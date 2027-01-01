package gateway

import (
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/past5/communitytokens.org/internal/proto"
)

const (
	videoModel  = "wan2.1-t2v-1.3b"
	videoCreate = `{"model":"` + videoModel + `","prompt":"rain"}`
)

// videoSite is a gateway with one box, box-v, whose engine makes videos as jobs. reads counts the
// job reads that reached the agent.
type videoSite struct {
	*healthPool
	en    enrolled
	card  proto.Card
	a     *fakeAgent
	reads atomic.Int64
}

func newVideoSite(t *testing.T) *videoSite {
	t.Helper()
	e := newGatewayEnv(t, newFakeClock(), quietHub)
	s := &videoSite{healthPool: &healthPool{gwEnv: e, key: issueConsumerKey(t, e)},
		card: unifiedCard("host", []string{videoModel}, []string{proto.CapVideos})}
	s.en = e.enroll("box-v", s.card, "")
	s.connect()
	return s
}

// connect connects box-v's agent, which answers every POST with job_42, and that job's reads.
func (s *videoSite) connect() {
	s.t.Helper()
	s.a = s.connectCard("box-v", s.en.token, true, &s.card)
	serveFakeAgent(s.t, s.a, func(f proto.Frame) (int, map[string]string, [][]byte) {
		if f.Method == http.MethodGet {
			s.reads.Add(1)
		}
		if strings.HasSuffix(f.Path, "/content") {
			return http.StatusOK, map[string]string{"Content-Type": "video/mp4"}, [][]byte{[]byte("mp4")}
		}
		return http.StatusOK, map[string]string{"Content-Type": "application/json"}, [][]byte{[]byte(`{"id":"job_42","status":"completed"}`)}
	})
}

// as is a call with another key.
func (s *videoSite) as(key, method, box, path, body string) apiResp {
	other := &healthPool{gwEnv: s.gwEnv, key: key}
	return other.callBox(method, box, path, body)
}

// TestVideoJobBelongsToItsMaker (ADR 0111): the key that made a job reads it on every address,
// whichever address made it, and so does the box's owner. To any other key the job is unknown: the
// box hears nothing and the ledger gets no row.
func TestVideoJobBelongsToItsMaker(t *testing.T) {
	t.Parallel()
	for _, made := range []string{"box-v", ""} {
		for _, read := range []string{"box-v", ""} {
			t.Run("made on "+hostName(made)+", read on "+hostName(read), func(t *testing.T) {
				t.Parallel()
				s := newVideoSite(t)
				other := issueConsumerKey(t, s.gwEnv)
				s.callBox(http.MethodPost, made, pathVideos, videoCreate).want(t, http.StatusOK)
				for _, path := range []string{pathVideos + "/job_42", pathVideos + "/job_42/content"} {
					s.as(other, http.MethodGet, read, path, "").wantError(t, http.StatusNotFound, "unknown video job")
				}
				if n := s.reads.Load(); n != 0 {
					t.Errorf("the box got %d reads from another key, want 0", n)
				}
				if rows := s.faultRows(); len(rows) != 1 {
					t.Errorf("rows %q, want the job's own row alone", rows)
				}
				for _, key := range []string{s.key, s.en.ownerKey} {
					s.as(key, http.MethodGet, read, pathVideos+"/job_42", "").want(t, http.StatusOK)
					if got := s.as(key, http.MethodGet, read, pathVideos+"/job_42/content", "").want(t, http.StatusOK); string(got.body) != "mp4" {
						t.Errorf("content %q, want the box's file", got.body)
					}
				}
			})
		}
	}
}

func hostName(box string) string {
	if box == "" {
		return "the pool"
	}
	return box
}

// TestVideoJobUnknown (ADR 0111): a job the gateway never gave out is 404 on every address, online
// or offline, with no call to the box and no row.
func TestVideoJobUnknown(t *testing.T) {
	t.Parallel()
	s := newVideoSite(t)
	check := func(when string) {
		t.Helper()
		for _, host := range []string{"box-v", ""} {
			for _, path := range []string{pathVideos + "/job_7", pathVideos + "/job_7/content"} {
				if got := s.callBox(http.MethodGet, host, path, ""); got.status != http.StatusNotFound || errMessage(t, string(got.body)) != "unknown video job" {
					t.Errorf("%s, %s on %s: %d %s, want 404", when, path, hostName(host), got.status, got.body)
				}
			}
		}
	}
	check("online")
	_ = s.a.ws.CloseNow()
	s.waitState("box-v", "offline")
	check("offline")
	if n := s.reads.Load(); n != 0 {
		t.Errorf("the box got %d reads, want 0", n)
	}
	if rows := s.faultRows(); len(rows) != 0 {
		t.Errorf("rows %q, want none", rows)
	}
}

// TestVideoJobOutlivesARestart (ADR 0111): a gateway that starts again still knows who made a job.
func TestVideoJobOutlivesARestart(t *testing.T) {
	t.Parallel()
	for _, made := range []string{"box-v", ""} {
		t.Run("made on "+hostName(made), func(t *testing.T) {
			t.Parallel()
			s := newVideoSite(t)
			other := issueConsumerKey(t, s.gwEnv)
			s.callBox(http.MethodPost, made, pathVideos, videoCreate).want(t, http.StatusOK)

			s.hub.Close()
			h := NewHub(t.Context(), s.st, s.clock.Now)
			h.After = s.clock.After
			p := NewProxy(h)
			g := NewGateway(h, p)
			quietHub(g)
			srv := httptest.NewServer(g)
			t.Cleanup(srv.Close)
			t.Cleanup(h.Close)
			s.hub, s.proxy, s.gw, s.srv = h, p, g, srv
			s.connect()

			for _, host := range []string{"box-v", ""} {
				s.as(other, http.MethodGet, host, pathVideos+"/job_42", "").want(t, http.StatusNotFound)
				s.callBox(http.MethodGet, host, pathVideos+"/job_42", "").want(t, http.StatusOK)
				s.callBox(http.MethodGet, host, pathVideos+"/job_42/content", "").want(t, http.StatusOK)
			}
		})
	}
}

// TestVideoJobIDsOfTwoBoxes (ADR 0111): two engines that count their jobs may give the same id. Each
// box's address reads its own job, and the pool reads the caller's.
func TestVideoJobIDsOfTwoBoxes(t *testing.T) {
	t.Parallel()
	s := newVideoSite(t)
	other := issueConsumerKey(t, s.gwEnv)
	en := s.enroll("box-w", s.card, "")
	b := s.connectCard("box-w", en.token, true, &s.card)
	serveFakeAgent(t, b, func(proto.Frame) (int, map[string]string, [][]byte) {
		return http.StatusOK, map[string]string{"Content-Type": "application/json"}, [][]byte{[]byte(`{"id":"job_42","status":"queued"}`)}
	})
	s.callBox(http.MethodPost, "box-v", pathVideos, videoCreate).want(t, http.StatusOK)
	s.as(other, http.MethodPost, "box-w", pathVideos, videoCreate).want(t, http.StatusOK)

	job := pathVideos + "/job_42"
	s.callBox(http.MethodGet, "box-v", job, "").want(t, http.StatusOK)
	s.callBox(http.MethodGet, "box-w", job, "").want(t, http.StatusNotFound)
	s.as(other, http.MethodGet, "box-w", job, "").want(t, http.StatusOK)
	s.as(other, http.MethodGet, "box-v", job, "").want(t, http.StatusNotFound)
	if got := s.callBox(http.MethodGet, "", job, "").want(t, http.StatusOK); got.hdr.Get("X-CT-Box") != "box-v" {
		t.Errorf("the pool read the first key's job from %q, want box-v", got.hdr.Get("X-CT-Box"))
	}
	if got := s.as(other, http.MethodGet, "", job, "").want(t, http.StatusOK); got.hdr.Get("X-CT-Box") != "box-w" {
		t.Errorf("the pool read the second key's job from %q, want box-w", got.hdr.Get("X-CT-Box"))
	}
}

// TestVideoReadAllowance (ADR 0111): reads have their own allowance per key, apart from the calls'
// limit: 600 status reads and 60 downloads in any minute, over every address together.
func TestVideoReadAllowance(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		path string
		n    int
	}{{pathVideos + "/job_42", 600}, {pathVideos + "/job_42/content", 60}} {
		t.Run(tc.path, func(t *testing.T) {
			t.Parallel()
			s := newVideoSite(t)
			s.proxy.PerMinute = 2
			s.callBox(http.MethodPost, "box-v", pathVideos, videoCreate).want(t, http.StatusOK)
			hosts := []string{"box-v", ""}
			for i := range tc.n {
				s.callBox(http.MethodGet, hosts[i%2], tc.path, "").want(t, http.StatusOK)
			}
			rows := len(s.faultRows())
			for _, host := range hosts {
				got := s.callBox(http.MethodGet, host, tc.path, "")
				if got.status != http.StatusTooManyRequests || got.hdr.Get("Retry-After") != "60" {
					t.Errorf("read %d on %s: %d %s, Retry-After %q, want 429 and 60", tc.n+1, hostName(host), got.status, got.body, got.hdr.Get("Retry-After"))
				}
			}
			if n := s.reads.Load(); n != int64(tc.n) {
				t.Errorf("the box got %d reads, want %d", n, tc.n)
			}
			if n := len(s.faultRows()); n != rows {
				t.Errorf("the refused reads wrote %d rows, want none", n-rows)
			}
			// The reads spent none of the two calls a minute, and the allowance comes back.
			s.callBox(http.MethodPost, "box-v", pathVideos, videoCreate).want(t, http.StatusOK)
			s.clock.set(s.clock.Now().Add(time.Minute))
			s.callBox(http.MethodGet, "box-v", tc.path, "").want(t, http.StatusOK)
		})
	}
}

// TestVideoDownloadsADay (ADR 0111): a key has 1,000 downloads in any 24 hours, beside the 60 a minute.
// Its status reads go on past them.
func TestVideoDownloadsADay(t *testing.T) {
	t.Parallel()
	s := newVideoSite(t)
	s.callBox(http.MethodPost, "box-v", pathVideos, videoCreate).want(t, http.StatusOK)
	first := s.clock.Now()
	for i := range 1000 { // of a job nobody made, which spends the allowance and writes no row
		if i > 0 && i%60 == 0 {
			s.clock.set(s.clock.Now().Add(time.Minute))
		}
		s.callBox(http.MethodGet, "box-v", pathVideos+"/job_7/content", "").want(t, http.StatusNotFound)
	}
	s.clock.set(first.Add(time.Hour))
	for _, host := range []string{"box-v", ""} {
		got := s.callBox(http.MethodGet, host, pathVideos+"/job_42/content", "")
		if got.status != http.StatusTooManyRequests || got.hdr.Get("Retry-After") != "82800" {
			t.Errorf("download 1001 on %s: %d %s, Retry-After %q, want 429 and 23 hours", hostName(host), got.status, got.body, got.hdr.Get("Retry-After"))
		}
	}
	if rows := s.faultRows(); len(rows) != 1 {
		t.Errorf("rows %q, want the job's own row alone", rows)
	}
	s.callBox(http.MethodGet, "box-v", pathVideos+"/job_42", "").want(t, http.StatusOK)
	s.as(s.en.ownerKey, http.MethodGet, "box-v", pathVideos+"/job_42/content", "").want(t, http.StatusOK)
	s.clock.set(first.Add(24 * time.Hour))
	s.callBox(http.MethodGet, "box-v", pathVideos+"/job_42/content", "").want(t, http.StatusOK)
}

// TestVideoReadLimitLog (ADR 0111): a key that meets a limit on its reads has one log line in a minute,
// with its public label alone.
//
// Serial: it replaces the process's log output.
func TestVideoReadLimitLog(t *testing.T) {
	s := newVideoSite(t)
	s.callBox(http.MethodPost, "box-v", pathVideos, videoCreate).want(t, http.StatusOK)
	other := issueConsumerKey(t, s.gwEnv)
	label := func(key string) string {
		k, err := s.st.GetKey(t.Context(), s.keyID(key))
		if err != nil || k.Label == "" {
			t.Fatalf("the key's label: %q %v", k.Label, err)
		}
		return k.Label
	}
	var logged lockedLog
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	lines := func(key string) int { return strings.Count(string(logged.bytes()), "key "+label(key)+" met the limit") }

	read := func(key string) int {
		return s.as(key, http.MethodGet, "box-v", pathVideos+"/job_42/content", "").status
	}
	for range 60 {
		read(s.key)
		read(other)
	}
	if n := lines(s.key); n != 0 {
		t.Errorf("%d lines inside the allowance, want none", n)
	}
	for range 5 {
		if got := read(s.key); got != http.StatusTooManyRequests {
			t.Fatalf("a download past the allowance: %d, want 429", got)
		}
	}
	if a, b := lines(s.key), lines(other); a != 1 || b != 0 {
		t.Errorf("%d and %d lines, want 1 for the key that met the limit and 0 for the other", a, b)
	}
	read(other)
	s.clock.set(s.clock.Now().Add(time.Minute))
	for range 62 {
		read(s.key)
	}
	if a, b := lines(s.key), lines(other); a != 2 || b != 1 {
		t.Errorf("%d and %d lines a minute later, want 2 and 1", a, b)
	}
	if out := string(logged.bytes()); strings.Contains(out, "job_42") || strings.Contains(out, "rain") || strings.Contains(out, s.key) {
		t.Errorf("the log holds more than the key's label: %s", out)
	}
}

// TestVideoReadsLeaveTheSlots (ADR 0111): reads of a job have places of their own on a box. Held
// reads leave its slots and its queue to the calls, and full slots leave the reads theirs.
func TestVideoReadsLeaveTheSlots(t *testing.T) {
	t.Parallel()
	s := newVideoSite(t)
	s.callBox(http.MethodPost, "box-v", pathVideos, videoCreate).want(t, http.StatusOK)
	_ = s.a.ws.CloseNow()
	s.waitState("box-v", "offline")
	a := s.connectCard("box-v", s.en.token, true, &s.card)

	reads := make([]<-chan apiResp, 6)
	for i := range reads {
		reads[i] = s.callAsync(http.MethodGet, "box-v", pathVideos+"/job_42", "")
	}
	held := make([]proto.Frame, 0, len(reads))
	for range videoReadsAtOnce { // one key has this many reads open; the rest wait at the gateway
		held = append(held, a.nextReq())
	}
	if n, q := s.hub.running("box-v"), s.hub.Queue("box-v"); n != 0 || q != 0 {
		t.Errorf("the reads take %d slots and %d queue places, want none", n, q)
	}
	calls := make([]<-chan apiResp, 2)
	for i := range calls {
		calls[i] = s.callAsync(http.MethodPost, "box-v", pathVideos, videoCreate)
		f := a.nextReq()
		if f.Method != http.MethodPost {
			t.Fatalf("the agent got %s %s, want the call: a read went past its key's places", f.Method, f.Path)
		}
		defer func() {
			a.answer(f.ID, "done")
			recvAPI(t, calls[i])
		}()
	}
	// Both slots are taken now, and a read that ends lets the next one in.
	for ended := 0; len(held) > 0; {
		f := held[0]
		held = held[1:]
		a.send(proto.Frame{T: "head", ID: f.ID, Status: http.StatusOK, Header: map[string]string{"Content-Type": "application/json"}},
			proto.Frame{T: "body", ID: f.ID, Body: []byte(`{}`)}, proto.Frame{T: "end", ID: f.ID})
		if ended++; ended <= len(reads)-videoReadsAtOnce {
			held = append(held, a.nextReq())
		}
	}
	for _, ch := range reads {
		recvAPI(t, ch).want(t, http.StatusOK)
	}
}

// TestVideoReadsWait (ADR 0111): a key's reads past its places wait for one, a bounded number of
// them for a bounded time, and a read that found no place gets 429 with a Retry-After.
func TestVideoReadsWait(t *testing.T) {
	t.Parallel()
	s := newVideoSite(t)
	s.callBox(http.MethodPost, "box-v", pathVideos, videoCreate).want(t, http.StatusOK)
	_ = s.a.ws.CloseNow()
	s.waitState("box-v", "offline")
	a := s.connectCard("box-v", s.en.token, true, &s.card)
	s.hub.MaxWaiting = 2

	read := func() <-chan apiResp { return s.callAsync(http.MethodGet, "box-v", pathVideos+"/job_42", "") }
	var open []<-chan apiResp
	var held []proto.Frame
	for range videoReadsAtOnce {
		open = append(open, read())
		held = append(held, a.nextReq())
	}
	waiting := []<-chan apiResp{read(), read()}
	waitFor(t, "two reads waiting", func() bool { return s.proxy.videoReads.open(s.keyID(s.key)) == videoReadsAtOnce+2 })
	busy := func(what string, got apiResp) {
		t.Helper()
		if got.status != http.StatusTooManyRequests || got.hdr.Get("Retry-After") == "" {
			t.Errorf("%s: %d %s, Retry-After %q, want 429 and a time", what, got.status, got.body, got.hdr.Get("Retry-After"))
		}
	}
	busy("a read with the wait full", recvAPI(t, read()))
	s.clock.Advance(s.hub.QueueWait)
	for _, ch := range waiting {
		busy("a read past the wait", recvAPI(t, ch))
	}
	for i, f := range held {
		a.answer(f.ID, "done")
		recvAPI(t, open[i]).want(t, http.StatusOK)
	}
	waitFor(t, "no read open", func() bool { return s.proxy.videoReads.open(s.keyID(s.key)) == 0 })
	if rows := s.faultRows(); len(rows) != 1 {
		t.Errorf("rows %q, want the job's own row alone", rows)
	}
}

func (s *videoSite) keyID(key string) string {
	s.t.Helper()
	k, err := s.st.KeyByHash(s.t.Context(), hashSecret(key))
	if err != nil {
		s.t.Fatal(err)
	}
	return k.ID
}

// TestVideoReadRows (ADR 0111): a download the box answered has its ledger row on every address, and
// one that found the box offline, switched off or full has none.
func TestVideoReadRows(t *testing.T) {
	t.Parallel()
	for _, host := range []string{"box-v", ""} {
		t.Run(hostName(host), func(t *testing.T) {
			t.Parallel()
			s := newVideoSite(t)
			s.callBox(http.MethodPost, host, pathVideos, videoCreate).want(t, http.StatusOK)
			s.callBox(http.MethodGet, host, pathVideos+"/job_42/content", "").want(t, http.StatusOK)
			want := []string{"box-v 200 false", "box-v 200 false"}
			if rows := s.faultRows(); !slices.Equal(rows, want) {
				t.Fatalf("rows %q, want %q", rows, want)
			}
			total, err := s.st.BoxTotal(t.Context(), "box-v")
			if err != nil || total.Videos != 1 {
				t.Errorf("%d videos counted (%v), want 1", total.Videos, err)
			}

			s.mustAdmin("box-off", "box-v")
			s.callBox(http.MethodGet, host, pathVideos+"/job_42/content", "").wantError(t, http.StatusServiceUnavailable, "box offline")
			s.mustAdmin("box-on", "box-v")
			_ = s.a.ws.CloseNow()
			s.waitState("box-v", "offline")
			s.callBox(http.MethodGet, host, pathVideos+"/job_42/content", "").wantError(t, http.StatusServiceUnavailable, "box offline")
			if rows := s.faultRows(); !slices.Equal(rows, want) {
				t.Errorf("rows %q after two reads with no box, want %q", rows, want)
			}

			a := s.connectCard("box-v", s.en.token, true, &s.card)
			s.hub.mu.Lock()
			s.hub.JobReads, s.hub.MaxWaiting = 0, 0
			s.hub.mu.Unlock()
			s.callBox(http.MethodGet, host, pathVideos+"/job_42/content", "").wantError(t, http.StatusTooManyRequests, "box busy")
			if rows := s.faultRows(); !slices.Equal(rows, want) {
				t.Errorf("rows %q after a read of a busy box, want %q", rows, want)
			}
			s.hub.mu.Lock()
			s.hub.JobReads = 1
			s.hub.mu.Unlock()
			drained := s.callAsync(http.MethodGet, host, pathVideos+"/job_42/content", "")
			f := a.nextReq()
			a.send(proto.Frame{T: "head", ID: f.ID, Status: http.StatusServiceUnavailable, Header: map[string]string{"Content-Type": "application/json", "Retry-After": "30"}},
				proto.Frame{T: "body", ID: f.ID, Body: []byte(`{}`)}, proto.Frame{T: "end", ID: f.ID})
			recvAPI(t, drained).want(t, http.StatusServiceUnavailable)
			if rows := s.faultRows(); !slices.Equal(rows, want) {
				t.Errorf("rows %q after a read the box put off, want %q", rows, want)
			}
			failed := s.callAsync(http.MethodGet, host, pathVideos+"/job_42/content", "")
			a.send(proto.Frame{T: "error", ID: a.nextReq().ID, Err: "engine gone"})
			recvAPI(t, failed).want(t, http.StatusBadGateway)
			if rows := s.faultRows(); !slices.Equal(rows, append(want, "box-v 502 true")) {
				t.Errorf("rows %q after a read the box failed, want one more, with its fault", rows)
			}
		})
	}
}

// TestFailedDownloadCountsOnce (ADR 0111): however often the box fails a job's download, on whichever
// address, the ledger and the box's record hold it once. A later delivery and a later job count.
func TestFailedDownloadCountsOnce(t *testing.T) {
	t.Parallel()
	s := newVideoSite(t)
	s.callBox(http.MethodPost, "box-v", pathVideos, videoCreate).want(t, http.StatusOK)
	_ = s.a.ws.CloseNow()
	s.waitState("box-v", "offline")
	a := s.connectCard("box-v", s.en.token, true, &s.card)
	fail := func(host string) {
		t.Helper()
		failed := s.callAsync(http.MethodGet, host, pathVideos+"/job_42/content", "")
		a.send(proto.Frame{T: "error", ID: a.nextReq().ID, Err: "engine gone"})
		recvAPI(t, failed).want(t, http.StatusBadGateway)
	}
	check := func(when string, faults int, want ...string) {
		t.Helper()
		if rows := s.faultRows(); !slices.Equal(rows, want) {
			t.Errorf("%s: rows %q, want %q", when, rows, want)
		}
		tallies, err := s.st.BoxHealth(t.Context(), s.clock.Now().Add(-time.Hour))
		if err != nil || len(tallies) != 1 || tallies[0].Faults != faults || tallies[0].Served != len(want)-faults {
			t.Errorf("%s: record %+v %v, want %d faults and %d served", when, tallies, err, faults, len(want)-faults)
		}
	}
	made, failed := "box-v 200 false", "box-v 502 true"
	for range 3 {
		fail("box-v")
		fail("")
	}
	refused := s.callAsync(http.MethodGet, "box-v", pathVideos+"/job_42/content", "")
	f := a.nextReq()
	a.send(proto.Frame{T: "head", ID: f.ID, Status: http.StatusInternalServerError, Header: map[string]string{"Content-Type": "application/json"}},
		proto.Frame{T: "body", ID: f.ID, Body: []byte(`{}`)}, proto.Frame{T: "end", ID: f.ID})
	recvAPI(t, refused).want(t, http.StatusInternalServerError)
	check("after seven failures", 1, made, failed)

	_ = a.ws.CloseNow()
	s.waitState("box-v", "offline")
	s.connect()
	s.callBox(http.MethodGet, "box-v", pathVideos+"/job_42/content", "").want(t, http.StatusOK)
	check("after a delivery", 1, made, failed, made)

	s.callBox(http.MethodPost, "box-v", pathVideos, videoCreate).want(t, http.StatusOK)
	_ = s.a.ws.CloseNow()
	s.waitState("box-v", "offline")
	a = s.connectCard("box-v", s.en.token, true, &s.card)
	fail("")
	fail("box-v")
	check("after a later job's failures", 2, made, failed, made, made, failed)
}

// TestJobIDOf: the job's id in a video call's answer, as text or a number, when it fits a job's path.
func TestJobIDOf(t *testing.T) {
	t.Parallel()
	for body, want := range map[string]string{
		`{"id":"job_42","status":"queued"}`: "job_42",
		`{"id":42}`:                         "42",
		`{"id":""}`:                         "",
		`{"id":null}`:                       "",
		`{"id":{"a":1}}`:                    "",
		`{"id":"a/b"}`:                      "",
		`{"b64_json":"AAAA"}`:               "",
		`not json`:                          "",
		``:                                  "",
	} {
		if got := jobIDOf([]byte(body)); got != want {
			t.Errorf("jobIDOf(%s) = %q, want %q", body, got, want)
		}
	}
}
