package gateway

import (
	"bytes"
	"encoding/json"
	"log"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/past5/communitytokens.org/internal/store"
)

// perfEnv is a gateway on a fake clock with enrolled boxes, whose ledger rows a test writes.
type perfEnv struct {
	*gwEnv
	keys map[string]string // owner keys by box
}

func newPerfEnv(t *testing.T) *perfEnv {
	t.Helper()
	return &perfEnv{gwEnv: newGatewayEnv(t, newFakeClock(), quietHub), keys: map[string]string{}}
}

// add enrolls boxes whose cards list the endpoints caps.
func (e *perfEnv) add(caps []string, names ...string) {
	e.t.Helper()
	for _, name := range names {
		card := testCard("host-" + name)
		card.Capabilities = caps
		e.keys[name] = e.enroll(name, card, "").ownerKey
	}
}

// rows writes n calls to box like u, made now, their keys taken in turn from k1 to k3.
func (e *perfEnv) rows(box string, n int, u store.Usage) {
	e.t.Helper()
	for i := range n {
		row := u
		row.ID, row.Box, row.TS = newID(), box, e.clock.Now()
		if row.KeyID == "" {
			row.KeyID = "k" + strconv.Itoa(i%3+1)
		}
		if row.Model == "" {
			row.Model = "m1"
		}
		if err := e.st.InsertUsage(e.t.Context(), row); err != nil {
			e.t.Fatal(err)
		}
	}
}

// chat is a served, streamed chat whose first answer word came ms after its slot.
func chat(ms int) store.Usage {
	u, no := word(true, ms), false
	u.BoxFault = &no
	return u
}

// later moves the clock past perfEvery, so the next request reads what is new.
func (e *perfEnv) later() { e.clock.set(e.clock.Now().Add(perfEvery)) }

// ask requests box's figures with key; "" sends none.
func (e *perfEnv) ask(box, key string) apiResp {
	e.t.Helper()
	var hdr []string
	if key != "" {
		hdr = []string{"Authorization", "Bearer " + key}
	}
	return e.do("GET", "/api/boxes/"+box+"/performance", nil, hdr...)
}

func (e *perfEnv) perf(box string) performanceView {
	e.t.Helper()
	var v performanceView
	e.ask(box, e.keys[box]).want(e.t, 200).decode(e.t, &v)
	return v
}

// place is a window's rank, or what the box lacks.
func place(w perfWindowView) string {
	if w.Rank != nil {
		return strconv.Itoa(w.Rank.Position) + " of " + strconv.Itoa(w.Rank.Of)
	}
	return strconv.Itoa(w.CallsNeeded) + " calls, " + strconv.Itoa(w.KeysNeeded) + " keys short"
}

func asJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestPerformanceForTheOwner (#404): an owner sees their own box: its detected hardware, its rank as
// a position and a count, its figures all time and over 7 days, and a line for each model. The
// box's own calls count for nothing, a covered failure counts against the reliability, and a health
// reset changes none of it. Another box's name is nowhere in the answer.
func TestPerformanceForTheOwner(t *testing.T) {
	e := newPerfEnv(t)
	start := e.clock.Now()
	e.add([]string{"chat"}, "sev", "apr", "bob")
	own, err := e.st.GetBox(t.Context(), "sev")
	if err != nil {
		t.Fatal(err)
	}
	e.rows("sev", 89, chat(800))
	e.rows("sev", 11, chat(4000))
	e.rows("sev", 6, fault(502, true))
	e.rows("sev", 3, abandoned())
	e.rows("sev", 5, fault(499, false)) // other cancels
	mine := fault(502, true)
	mine.KeyID = own.OwnerKeyID
	e.rows("sev", 5, mine)
	flux := fault(200, false)
	flux.Model, flux.MediaKind = "flux", store.MediaKindImage
	e.rows("sev", 10, flux)
	if err := e.st.RecordRelayFailure(t.Context(), e.clock.Now(), "sev", "m1"); err != nil {
		t.Fatal(err)
	}
	e.rows("apr", 100, chat(500))
	e.rows("bob", 1, fault(502, true))
	e.rows("bob", 111, chat(500))
	e.mustAdmin("box-health-reset", "sev")
	e.clock.set(start.Add(8 * 24 * time.Hour))
	e.rows("sev", 2, chat(700))

	r := e.ask("sev", e.keys["sev"]).want(t, 200)
	if got := r.hdr.Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control %q, want no-store", got)
	}
	for _, s := range []string{"apr", "bob", "k1", e.keys["sev"], own.OwnerKeyID} {
		if strings.Contains(string(r.body), `"`+s+`"`) {
			t.Errorf("the answer holds %q: %s", s, r.body)
		}
	}
	const untimed = `"timed_chats":null,"quick_chats":null,"quick_pct":null,"p50_ms":null,"p90_ms":null}`
	const timed = `"timed_chats":102,"quick_chats":91,"quick_pct":89.2,"p50_ms":800,"p90_ms":4000}`
	const twoTimed = `"timed_chats":2,"quick_chats":2,"quick_pct":null,"p50_ms":null,"p90_ms":null}`
	from := start.Format(time.RFC3339)
	// 112 served, 7 failed (1 covered), 3 abandoned; 91 of 102 timed chats within 3 s.
	want := `{"box":"sev","hardware":{"chip":"Apple M4 Max","memory_gb":48,"gpu":"Apple M4 Max","gpu_cores":40,"os":"macOS","arch":"arm64"},` +
		`"read_at":"` + e.clock.Now().Format(time.RFC3339) + `","board":"chat","recorded_from":"` + from + `","timed_from":"` + from + `","answered_before":0,` +
		`"lines":{"calls":100,"keys":3,"boxes":3,"share":6,"word_ms":3000},` +
		`"all_time":{"rank":{"position":3,"of":3},"calls_needed":0,"keys_needed":0,"answered":112,"failed":7,"abandoned":3,"reliability_pct":91.8,` + timed +
		`,"last_7_days":{"rank":null,"calls_needed":98,"keys_needed":1,"answered":2,"failed":0,"abandoned":0,"reliability_pct":null,` + twoTimed +
		`,"health_order":true,"models":[` +
		`{"model":"flux","all_time":{"answered":10,"failed":0,"abandoned":0,"reliability_pct":100,` + untimed +
		`,"last_7_days":{"answered":0,"failed":0,"abandoned":0,"reliability_pct":null,` + untimed + `,"goes_last":false,"why":""},` +
		`{"model":"m1","all_time":{"answered":102,"failed":7,"abandoned":3,"reliability_pct":91,` + timed +
		`,"last_7_days":{"answered":2,"failed":0,"abandoned":0,"reliability_pct":null,` + twoTimed + `,"goes_last":false,"why":""}]}`
	if got := strings.TrimSpace(string(r.body)); got != want {
		t.Errorf("performance\n got %s\nwant %s", got, want)
	}
}

// TestPerformanceRefusals (#404): only the box's own owner key opens its figures. Every other
// enabled key gets one answer, whether the box in the address has figures, has none or does not
// exist, and a key that is missing, unknown, disabled or expired gets the key routes' 401.
func TestPerformanceRefusals(t *testing.T) {
	e := newPerfEnv(t)
	e.add([]string{"chat"}, "sev", "apr", "quiet")
	e.rows("sev", 120, chat(500))
	consumer := issueConsumerKey(t, e.gwEnv)
	past := e.clock.Now().Add(-time.Second)
	for _, k := range []store.Key{
		{ID: "k-off", Hash: hashSecret("ctk_off"), OwnerBox: "sev", Disabled: true},
		{ID: "k-late", Hash: hashSecret("ctk_late"), ExpiresAt: &past},
	} {
		k.CreatedAt = past
		if err := e.st.InsertKey(t.Context(), k); err != nil {
			t.Fatal(err)
		}
	}
	for name, key := range map[string]string{"another box's owner key": e.keys["apr"], "a consumer key": consumer} {
		refusal := e.ask("sev", key).want(t, 403)
		for _, box := range []string{"quiet", "nobody", "test-x"} {
			if r := e.ask(box, key).want(t, 403); !bytes.Equal(r.body, refusal.body) {
				t.Errorf("%s: %s answers %s and sev answers %s", name, box, r.body, refusal.body)
			}
		}
		if cc := refusal.hdr.Get("Cache-Control"); cc != "no-store" {
			t.Errorf("%s: Cache-Control %q on the refusal", name, cc)
		}
	}
	for _, key := range []string{"", "ctk_unknown", "ctk_off"} {
		e.ask("sev", key).wantError(t, 401, "invalid key")
	}
	e.ask("sev", "ctk_late").wantError(t, 401, errMsgSessionEnded)
	if n := e.gw.performance.reads; n != 0 {
		t.Errorf("the refusals read the ledger %d times", n)
	}
	e.mustAdmin("disable-box", "sev")
	e.ask("sev", e.keys["sev"]).wantError(t, 403, "box is disabled")
}

// TestPerformanceRank (#404): reliability ranks first, then the share of first words within 3 s,
// both to the tenth of a percent the page shows. Equal boxes share a rank and the next one skips. A
// box short of the 100 calls or the 3 keys, and a disabled box, do not rank. Boxes that serve no
// chat rank among themselves on reliability, and a box that serves both ranks with the chat boxes on
// all its calls. Under 3 ranked boxes an owner sees no position.
func TestPerformanceRank(t *testing.T) {
	e := newPerfEnv(t)
	e.add([]string{"chat"}, "best", "slow", "twin", "tail", "plain", "few", "onekey", "off")
	e.add([]string{"chat", "images"}, "mixed")
	e.add([]string{"images"}, "pic-a", "pic-b")
	image := fault(200, false)
	image.MediaKind, image.Model = store.MediaKindImage, "flux"

	e.rows("best", 100, chat(500))
	e.rows("slow", 90, chat(500))
	e.rows("slow", 10, chat(5000))
	e.rows("twin", 180, chat(900)) // as slow, on other counts
	e.rows("twin", 20, chat(9000))
	e.rows("plain", 100, fault(200, false)) // answers in one body: no share of quick words
	e.rows("tail", 99, chat(500))
	e.rows("tail", 1, fault(502, true))
	e.rows("mixed", 50, chat(500))
	e.rows("mixed", 40, image)
	e.rows("mixed", 10, fault(500, true))
	e.rows("few", 99, chat(500))
	one := chat(500)
	one.KeyID = "k1"
	e.rows("onekey", 200, one)
	e.rows("off", 100, chat(500))
	e.mustAdmin("disable-box", "off")
	e.rows("pic-a", 100, image)
	e.rows("pic-b", 99, image)
	e.rows("pic-b", 1, fault(500, true))
	for range 5 { // a covered failure brings no box closer to the line: its record has no key
		if err := e.st.RecordRelayFailure(t.Context(), e.clock.Now(), "few", "m1"); err != nil {
			t.Fatal(err)
		}
	}
	for box, want := range map[string]string{"best": "1 of 6", "slow": "2 of 6", "twin": "2 of 6", "plain": "4 of 6", "tail": "5 of 6",
		"mixed": "6 of 6", "few": "1 calls, 0 keys short", "onekey": "0 calls, 2 keys short", "pic-a": "0 calls, 0 keys short"} {
		v := e.perf(box)
		if got := place(v.AllTime); got != want {
			t.Errorf("%s all time: %s, want %s", box, got, want)
		}
		if got := place(v.LastSevenDays); got != want {
			t.Errorf("%s over 7 days: %s, want %s", box, got, want)
		}
	}
	if v := e.perf("few"); *v.AllTime.Answered != 99 || *v.AllTime.Failed != 5 {
		t.Errorf("few shows %s", asJSON(t, v.AllTime))
	}
	if pic, mixed := e.perf("pic-a").Board, e.perf("mixed").Board; pic != "media" || mixed != "chat" {
		t.Errorf("pic-a is on the board %q and mixed on %q", pic, mixed)
	}

	e.add([]string{"speech"}, "voice")
	e.rows("voice", 100, image)
	e.later()
	for box, want := range map[string]string{"pic-a": "1 of 3", "voice": "1 of 3", "pic-b": "3 of 3", "best": "1 of 6"} {
		if got := place(e.perf(box).AllTime); got != want {
			t.Errorf("with a third media box %s is %s, want %s", box, got, want)
		}
	}
}

// TestPerformanceOlderRows (#404): a call from before the gateway recorded faults has no place in
// the reliability or the count to 100, answered or not. Its time to the first word counts when the
// ledger has one. The answer says how many such calls were answered, and from when each record runs.
// A box with no calls, and a model with no record, show null and never 0.
func TestPerformanceOlderRows(t *testing.T) {
	e := newPerfEnv(t)
	e.add([]string{"chat"}, "sev", "quiet")
	first := e.clock.Now()
	e.rows("sev", 150, store.Usage{Status: 200})
	e.rows("sev", 30, store.Usage{Status: 503})
	e.rows("sev", 4, store.Usage{Status: 200, Model: "old"})
	timed := first.Add(24 * time.Hour)
	e.clock.set(timed)
	e.rows("sev", 8, word(true, 700))
	v := e.perf("sev")
	if v.RecordedFrom != nil || v.AllTime.Answered != nil || v.AllTime.Failed != nil || v.AllTime.Reliability != nil || v.AnsweredBefore != 162 ||
		v.TimedFrom == nil || !v.TimedFrom.Equal(timed) || *v.AllTime.Timed != 8 || place(v.AllTime) != "100 calls, 3 keys short" {
		t.Errorf("before the record: %s", asJSON(t, v))
	}
	judged := first.Add(48 * time.Hour)
	e.clock.set(judged)
	e.rows("sev", 99, chat(700))
	e.rows("sev", 1, fault(502, true))
	v = e.perf("sev")
	if v.RecordedFrom == nil || !v.RecordedFrom.Equal(judged) || !v.TimedFrom.Equal(timed) || v.AnsweredBefore != 162 ||
		*v.AllTime.Answered != 99 || *v.AllTime.Failed != 1 || *v.AllTime.Reliability != 99 || *v.AllTime.Timed != 107 || v.AllTime.CallsNeeded != 0 {
		t.Errorf("with a record: %s", asJSON(t, v))
	}
	none := asJSON(t, perfFigures{})
	if len(v.Models) != 2 || v.Models[1].Model != "old" || asJSON(t, v.Models[1].AllTime) != none || asJSON(t, v.Models[1].LastSevenDays) != none {
		t.Errorf("the model with no record: %s", asJSON(t, v.Models))
	}
	q := e.perf("quiet")
	if q.RecordedFrom != nil || q.TimedFrom != nil || asJSON(t, q.AllTime.perfFigures) != none || asJSON(t, q.LastSevenDays.perfFigures) != none || len(q.Models) != 0 {
		t.Errorf("a box with no calls: %s", asJSON(t, q))
	}
}

// TestPerformanceReads (#404): however many owners ask at once, the ledger is read once in
// perfEvery, and each later read adds what is new. The next holder of a released name starts afresh,
// within that minute too.
func TestPerformanceReads(t *testing.T) {
	e := newPerfEnv(t)
	e.add([]string{"chat"}, "sev", "apr")
	e.rows("sev", 7, chat(500))
	var wg sync.WaitGroup
	for range 6 {
		wg.Go(func() { e.ask("sev", e.keys["sev"]) })
	}
	wg.Wait()
	check := func(when string, calls, reads int) {
		t.Helper()
		got := -1
		if n := e.perf("sev").AllTime.Answered; n != nil {
			got = *n
		}
		if got != calls || e.gw.performance.reads != reads {
			t.Errorf("%s: %d calls after %d reads, want %d after %d", when, got, e.gw.performance.reads, calls, reads)
		}
	}
	e.rows("sev", 1, chat(500))
	check("within the minute", 7, 1)
	e.later()
	check("after the minute", 8, 2)
	e.mustAdmin("release-name", "sev")
	e.clock.set(e.clock.Now().Add(time.Second))
	e.add([]string{"chat"}, "sev")
	check("the name's next holder", -1, 2)
	e.later()
	e.rows("sev", 2, chat(500))
	check("the next holder's own calls", 2, 3)
}

// TestPerformanceStanding (#404): each model's line says whether the pool tries it last, in the
// words of admin box-health, from the pool's own reading. That reading counts every call, so a model
// only the owner calls can show.
func TestPerformanceStanding(t *testing.T) {
	e := newPerfEnv(t)
	e.add([]string{"chat"}, "sev")
	own, err := e.st.GetBox(t.Context(), "sev")
	if err != nil {
		t.Fatal(err)
	}
	e.rows("sev", 6, chat(500))
	bad := fault(502, true)
	bad.Model, bad.KeyID = "m2", own.OwnerKeyID
	e.rows("sev", 6, bad)
	check := func(when, want string) {
		t.Helper()
		v := e.perf("sev")
		out := []string{asJSON(t, v.HealthOrder)}
		for _, m := range v.Models {
			out = append(out, m.Model+" "+asJSON(t, m.GoesLast)+" "+m.Why)
		}
		if got := strings.Join(out, "; "); got != want {
			t.Errorf("%s: %q, want %q", when, got, want)
		}
	}
	check("past a line", "true; m1 false ; m2 true 6 of 6 calls failed through the box")
	e.mustAdmin("health-order", "off")
	e.later()
	check("health-order off", "false; m1 false ")
	e.gw.health.mu.Lock()
	e.gw.health.order = orderUnknown // as after a read that failed
	e.gw.health.mu.Unlock()
	check("after a failed read", "null; m1 null ")
}

// TestAdminPerformance (#404): the operator's command lists every box in rank order, all time and
// over 7 days, media boxes apart, with the figures and ranks the owners see. It prints no key.
func TestAdminPerformance(t *testing.T) {
	e := newPerfEnv(t)
	e.add([]string{"chat"}, "sev", "apr", "bob", "new")
	e.add([]string{"images"}, "pic")
	e.rows("apr", 100, chat(500))
	e.rows("sev", 99, chat(500))
	e.rows("sev", 1, abandoned())
	e.rows("bob", 98, chat(3500))
	e.rows("bob", 2, fault(502, true))
	e.rows("bob", 4, store.Usage{Status: 200})
	day := e.clock.Now().Format("2006-01-02")
	e.clock.set(e.clock.Now().Add(perfRecent + time.Hour))
	e.rows("bob", 20, chat(1000))
	out := e.mustAdmin("performance")
	rest := out
	for _, line := range []string{
		`All time, boxes that serve chat`,
		`RANK +BOX +RELIABLE +ANSWERED +FAILED +ABANDONED +CHATS +WITHIN 3 S +P50 MS +P90 MS +BEFORE +RECORD FROM +NEEDS`,
		`1 +apr +100\.0% +100 +0 +0 +100 +100\.0% +500 +500 +0 +` + day + ` +-`,
		`2 +sev +99\.0% +99 +0 +1 +99 +100\.0% +500 +500 +0 +` + day + ` +-`,
		`3 +bob +98\.3% +118 +2 +0 +118 +16\.9% +3500 +3500 +4 +` + day + ` +-`,
		`- +new +- +- +- +- +- +- +- +- +0 +- +100 calls, 3 keys`,
		`All time, boxes that serve images, audio or video alone`,
		`- +pic +- .*`,
		`Last 7 days, boxes that serve chat`,
		`- +bob +100\.0% +20 +0 +0 +20 +100\.0% +1000 +1000 +- +` + day + ` +80 calls`,
	} {
		at := regexp.MustCompile(`(?m)^` + line + `$`).FindStringIndex(rest)
		if at == nil {
			t.Fatalf("performance lacks, in its place, a line matching %q:\n%s", line, out)
		}
		rest = rest[at[1]:]
	}
	if regexp.MustCompile(`\bk[123]\b|ctk_`).MatchString(out) {
		t.Errorf("performance shows a key:\n%s", out)
	}
	for box, want := range map[string]string{"apr": "1 of 3", "sev": "2 of 3", "bob": "3 of 3"} {
		if got := place(e.perf(box).AllTime); got != want {
			t.Errorf("%s's owner sees %s, want %s as the operator does", box, got, want)
		}
	}
	if _, err := e.admin("performance", "7"); err == nil || !strings.Contains(err.Error(), "performance takes") {
		t.Errorf("admin performance 7: %v, want a usage error", err)
	}
	if !strings.Contains(AdminUsage, "\n  performance ") {
		t.Error("the usage lacks performance")
	}
}

// TestPerformanceStaysPrivate (#404, ADR 0056): no public route, MCP tool or log line carries a
// box's rank, reliability, faults or times, after its owner has read them.
func TestPerformanceStaysPrivate(t *testing.T) {
	var logged lockedLog
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	e := newPerfEnv(t)
	e.add([]string{"chat"}, "sev", "apr", "bob")
	for _, box := range []string{"sev", "apr", "bob"} {
		e.rows(box, 100, chat(1234))
		e.rows(box, 11, fault(502, true))
	}
	if v := e.perf("sev"); place(v.AllTime) != "1 of 3" || *v.AllTime.P50MS != 1234 {
		t.Fatalf("sev's figures: %s", asJSON(t, v))
	}
	check := func(what string, body []byte) {
		t.Helper()
		for _, s := range []string{"reliab", "fault", "abandon", "p50", "p90", "quick_", "goes_last", "health_order", "performance", "keys_needed",
			"timed_", ":1234,"} {
			if bytes.Contains(body, []byte(s)) {
				t.Errorf("%s carries %q: %s", what, s, body)
			}
		}
	}
	for _, path := range []string{"/api/boxes", "/api/boxes/sev", "/api/leaderboard", "/api/stats", "/api/ledger", "/api/activity",
		"/api/badges", "/api/site", "/api/showcase", "/api/constellation", "/api/vouches?subject_type=box&subject_id=sev"} {
		check(path, e.do("GET", path, nil).want(t, http.StatusOK).body)
	}
	for tool, args := range map[string]string{"ct_network_stats": `{}`, "ct_list_boxes": `{}`, "ct_get_box": `{"name":"sev"}`,
		"ct_recent_ledger": `{}`, "ct_leaderboard": `{}`, "ct_check_vouches": `{"subject_type":"box","subject_id":"sev"}`} {
		r := mcpRaw(t, e.gwEnv, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"`+tool+`","arguments":`+args+`}}`).want(t, 200)
		if !bytes.Contains(r.body, []byte(`"result"`)) {
			t.Errorf("%s: %s", tool, r.body)
		}
		check(tool, r.body)
	}
	check("the log", logged.bytes())
}

type lockedLog struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedLog) bytes() []byte {
	l.mu.Lock()
	defer l.mu.Unlock()
	return bytes.Clone(l.b.Bytes())
}
