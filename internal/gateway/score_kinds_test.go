package gateway

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/past5/communitytokens.org/internal/proto"
	"github.com/past5/communitytokens.org/internal/store"
)

// line is the row of admin performance for box under the kind of work named title, its columns one
// space apart; "" when there is none.
func (e *gwEnv) line(title, box string) string {
	e.t.Helper()
	_, section, _ := strings.Cut(e.mustAdmin("performance"), "\n"+title+"\n")
	section, _, _ = strings.Cut(section, "\n\n")
	for _, l := range strings.Split(section, "\n") {
		if f := strings.Fields(l); len(f) > 1 && f[1] == box {
			return strings.Join(f, " ")
		}
	}
	return ""
}

// speak sends a speech call to the pool.
func (e *gwEnv) speak(key string) apiResp {
	e.t.Helper()
	r := httptest.NewRequestWithContext(e.t.Context(), http.MethodPost, pathAudioSpeech, strings.NewReader(`{"model":"auto","input":"Good morning, Vancouver.","voice":"af"}`))
	r.Host = "gateway.communitytokens.org"
	r.Header.Set("Authorization", "Bearer "+key)
	return e.serve(r)
}

// TestKindsOfWorkKeepApart (#408): a box and model has a record for each kind of work it does. A
// speech answer from a chat model, or a failed speech call, leaves its chat score, its counts and its
// place in the draw as they were, and shows under speech.
func TestKindsOfWorkKeepApart(t *testing.T) {
	t.Parallel()
	e := newPerfEnv(t)
	card := unifiedCard("host", []string{"qwen3.5-9b"}, []string{"chat", "speech"})
	en := e.enroll("dread", card, "")
	e.keys["dread"] = en.ownerKey
	status := 200
	serveFakeAgent(t, e.connectCard("dread", en.token, true, &card), func(proto.Frame) (int, map[string]string, [][]byte) {
		return status, map[string]string{"Content-Type": "audio/mpeg"}, [][]byte{[]byte("ID3")}
	})
	talk := chat(20_000)
	talk.Model = "qwen3.5-9b"
	e.rows("dread", 40, talk)
	key := issueConsumerKey(t, e.gwEnv)
	before := e.line("Chat", "dread")
	if !strings.Contains(before, "dread qwen3.5-9b ") {
		t.Fatalf("dread's chat line is %q", before)
	}
	e.readScores()
	weight := func() float64 {
		e.readScores()
		cands := []unifiedCandidate{{box: "dread", model: "qwen3.5-9b", snap: boxSnapshot{slots: 2, models: card.Models}}}
		healthy, _ := e.gw.orderPool(cands, proto.CapChat, unifiedModelAuto, false, false)
		return healthy[0].score
	}
	score := weight()
	e.speak(key).want(t, 200)
	waitRows(t, e.gwEnv, 41)
	if got := e.line("Chat", "dread"); got != before {
		t.Errorf("after a speech answer dread's chat line is\n %s\nwant\n %s", got, before)
	}
	if got := weight(); got != score {
		t.Errorf("after a speech answer dread's chat score in the draw is %.2f, want %.2f", got, score)
	}
	if got := e.line("Speech", "dread"); !strings.HasSuffix(got, "1 of 20 calls") {
		t.Errorf("dread's speech line is %q, want its one call", got)
	}
	status = 502
	e.speak(key).want(t, 502)
	waitRows(t, e.gwEnv, 42)
	if got := e.line("Chat", "dread"); got != before {
		t.Errorf("after a failed speech call dread's chat line is\n %s\nwant\n %s", got, before)
	}
	if got := e.line("Speech", "dread"); !strings.HasSuffix(got, "2 of 20 calls") {
		t.Errorf("dread's speech line is %q, want its two calls", got)
	}
}

// TestCardNamesTheWork (#408): a model whose name shows no kind of work is scored on what its box's
// card lists, also when its first call fails and when one fails after a reset.
func TestCardNamesTheWork(t *testing.T) {
	t.Parallel()
	e := newPerfEnv(t)
	card := unifiedCard("host", []string{"dreamshaper-8"}, []string{"images"})
	en := e.enroll("custom", card, "")
	serveFakeAgent(t, e.connectCard("custom", en.token, true, &card), func(proto.Frame) (int, map[string]string, [][]byte) {
		return 502, map[string]string{"Content-Type": "application/json"}, [][]byte{[]byte(`{}`)}
	})
	p := &healthPool{gwEnv: e.gwEnv, key: issueConsumerKey(t, e.gwEnv)}
	check := func(when, calls string) {
		t.Helper()
		if got := e.line("Images", "custom"); !strings.HasSuffix(got, calls+" of 20 calls") {
			t.Errorf("%s the images line is %q, want %s of 20 calls", when, got, calls)
		}
		if got := e.line("Chat", "custom"); got != "" {
			t.Errorf("%s the box is listed for chat: %s", when, got)
		}
	}
	check("before any call", "0")
	p.post(t.Context(), "", pathImagesGenerations, "auto").want(t, 502)
	waitRows(t, e.gwEnv, 1)
	check("after a failure", "1")
	e.clock.Advance(time.Minute)
	e.mustAdmin("box-health-reset", "custom")
	e.clock.Advance(time.Minute)
	check("after a reset", "0")
	p.post(t.Context(), "", pathImagesGenerations, "auto").want(t, 502)
	waitRows(t, e.gwEnv, 2)
	check("after a failure that follows a reset", "1")
}

// TestStandardIsMeasured (#408): the seconds for a standard answer are the box's own measured time.
// They show from 6 timed calls, hold no assumed call, and stay as they are while the box is quiet.
func TestStandardIsMeasured(t *testing.T) {
	t.Parallel()
	e := newPerfEnv(t)
	e.add([]string{"images"}, []string{"flux"}, "pic")
	check := func(when, want string) {
		t.Helper()
		if got := e.line("Images", "pic"); !strings.Contains(got, " 0s "+want+" ") { // it follows the time lost to long waits
			t.Errorf("%s the measured time is not %q: %s", when, want, got)
		}
	}
	e.rows("pic", 5, drawn(4))
	check("after 5 images", "-")
	e.rows("pic", 1, drawn(4))
	check("after 6 images of 4 s", "4.0 s")
	e.rows("pic", 1, fault(502, true))
	e.rows("pic", 14, drawn(4))
	e.clock.Advance(14 * 24 * time.Hour)
	check("after two quiet weeks", "4.0 s")
}

// TestRefusalWaitsInNoQueue (#408): once a box that has never served refuses a call with a 400, the
// call goes to boxes with a free slot alone. With the other box full the caller gets their 400 at
// once, and it blames nobody.
func TestRefusalWaitsInNoQueue(t *testing.T) {
	t.Parallel()
	p := newHealthPool(t, func(c *proto.Card) { c.Slots = 1 })
	p.gw.random = func() float64 { return 0.5 }
	entered, gate := make(chan struct{}, 1), make(chan struct{})
	p.good.Store(healthAnswer(func(*fakeAgent, proto.Frame) int { entered <- struct{}{}; <-gate; return 200 }))
	p.bad.Store(refusing("box-bad", 400))
	held := make(chan struct{})
	go func() { defer close(held); p.post(t.Context(), "box-good", pathChatCompletions, healthModel) }()
	<-entered
	got := make(chan apiResp, 1)
	go func() { got <- p.post(t.Context(), "", pathChatCompletions, healthModel) }()
	select {
	case r := <-got:
		if r.status != 400 || !strings.Contains(string(r.body), "box-bad refuses") {
			t.Errorf("the caller got %d %s, want box-bad's 400", r.status, r.body)
		}
	case <-time.After(3 * time.Second):
		t.Errorf("the refused call waits, with %d in box-good's queue", p.hub.Queue("box-good"))
		p.clock.Advance(p.hub.QueueWait)
		<-got
	}
	if rows := p.faultRows(); len(rows) != 1 || rows[0] != "box-bad 400 false" {
		t.Errorf("rows %q, want box-bad's 400 with no fault", rows)
	}
	close(gate)
	<-held
}

// TestPoorBoxComesAfterTheOtherFreeOnes (#408): a free box whose weight is under 1% of the best free
// one's takes no part in the draw. It follows the other free boxes, ahead of the full ones, so it
// gets the calls they have no room for.
func TestPoorBoxComesAfterTheOtherFreeOnes(t *testing.T) {
	t.Parallel()
	p := newHealthPool(t)
	left := abandoned()
	left.DurationMS = 180_000
	p.seed(16, left)
	p.readScores()
	cands := []unifiedCandidate{
		{box: "box-full", model: healthModel, snap: boxSnapshot{slots: 1, running: 1}},
		{box: "box-bad", model: healthModel, snap: boxSnapshot{slots: 1}},
		{box: "box-good", model: healthModel, snap: boxSnapshot{slots: 1}},
	}
	healthy, _ := p.gw.orderPool(cands, proto.CapChat, healthModel, false, false)
	if share := p.firsts(2000, cands[1:], healthModel)["box-bad"]; share != 0 {
		t.Errorf("a box far below the best came first %.1f%% of the time with the better one free, want never", share)
	}
	if got := healthy[0].box + " " + healthy[1].box + " " + healthy[2].box; got != "box-good box-bad box-full" {
		t.Errorf("the order is %q, want the good box, the poor one, then the full one", got)
	}
}

// TestUnknownLengthIsServed (#408, #409): a transcription whose length is unknown counts as served,
// with no work and no time.
func TestUnknownLengthIsServed(t *testing.T) {
	t.Parallel()
	e := newPerfEnv(t)
	e.add([]string{"transcriptions"}, []string{"whisper-1"}, "ear")
	u := fault(200, false)
	u.Model, u.MediaKind, u.DurationMS = "whisper-1", store.MediaKindTranscription, 500_000
	e.rows("ear", 6, u)
	// 10.5 of 11 answered, at the starting 5 s.
	if got := e.line("Transcription", "ear"); !strings.Contains(got, " ear whisper-1 47.") || !strings.HasSuffix(got, "6 of 20 calls") {
		t.Errorf("the line is %q, want a score of 47 on 6 calls", got)
	}
}
