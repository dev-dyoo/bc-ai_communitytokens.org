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

	"github.com/past5/communitytokens.org/internal/proto"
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

// add enrolls boxes whose cards list the endpoints caps and share models, m1 when none is given.
func (e *perfEnv) add(caps, models []string, names ...string) {
	e.t.Helper()
	if models == nil {
		models = []string{"m1"}
	}
	for _, name := range names {
		e.keys[name] = e.enroll(name, unifiedCard("host-"+name, models, caps), "").ownerKey
	}
}

// rows writes n calls to box like u, made now.
func (e *perfEnv) rows(box string, n int, u store.Usage) {
	e.t.Helper()
	for range n {
		row := u
		row.ID, row.Box, row.TS = newID(), box, e.clock.Now()
		if row.KeyID == "" {
			row.KeyID = "k1"
		}
		if row.Model == "" {
			row.Model = "m1"
		}
		if err := e.st.InsertUsage(e.t.Context(), row); err != nil {
			e.t.Fatal(err)
		}
	}
}

// chat is a served, streamed chat of 300 answer tokens whose first word came ms after its slot, and
// its last a second later.
func chat(ms int) store.Usage {
	u, no, last, tokens := word(true, ms), false, ms+1000, 300
	u.BoxFault, u.Hops.LastByteMS, u.CompletionTokens, u.DurationMS = &no, &last, &tokens, last
	return u
}

// drawn is a served image that took secs seconds.
func drawn(secs int) store.Usage {
	u, one := fault(200, false), 1.0
	u.Model, u.MediaKind, u.MediaUnit, u.MediaQty, u.DurationMS = "flux", store.MediaKindImage, store.MediaUnitImage, &one, secs*1000
	return u
}

// ask requests box's figures with key; "" sends none.
func (e *perfEnv) ask(box, key string) apiResp {
	e.t.Helper()
	var hdr []string
	if key != "" {
		hdr = []string{"Authorization", "Bearer " + key}
	}
	return e.do("GET", "/api/boxes/"+box+"/performance", nil, hdr...)
}

// perf reads the ledger as the background read does, then asks as box's owner.
func (e *perfEnv) perf(box string) performanceView {
	e.t.Helper()
	e.readScores()
	var v performanceView
	e.ask(box, e.keys[box]).want(e.t, 200).decode(e.t, &v)
	return v
}

// place is where box's model stands, or what it lacks.
func (e *perfEnv) place(box, model string) string {
	e.t.Helper()
	for _, m := range e.perf(box).Models {
		if m.Model != model {
			continue
		}
		switch s := m.Score; {
		case s == nil:
			return "no score"
		case s.Rank != nil:
			return strconv.Itoa(s.Rank.Position) + " of " + strconv.Itoa(s.Rank.Of)
		case s.Outside != "":
			return s.Outside
		default:
			return strconv.Itoa(s.CallsNeeded) + " short"
		}
	}
	return "no such model"
}

func asJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestPerformanceForTheOwner (#404, #408): an owner sees their own box: its detected hardware, each
// model's score with what it is made of and its place, and the figures all time and over 7 days. The
// box's own calls count for nothing. A health reset starts the score afresh and leaves the figures.
// Another box's name is in the answer's top list alone (TestTopBoxes).
func TestPerformanceForTheOwner(t *testing.T) {
	t.Parallel()
	e := newPerfEnv(t)
	start := e.clock.Now()
	e.add([]string{"chat", "images"}, []string{"m1", "flux"}, "sev")
	e.add([]string{"chat"}, nil, "apr", "bob", "cat", "dan")
	own, err := e.st.GetBox(t.Context(), "sev")
	if err != nil {
		t.Fatal(err)
	}
	e.rows("sev", 90, chat(4000))
	e.rows("sev", 10, fault(502, true))
	e.clock.set(start.Add(time.Hour))
	e.mustAdmin("box-health-reset", "sev")
	e.clock.set(start.Add(8 * 24 * time.Hour))
	mine := fault(502, true)
	mine.KeyID = own.OwnerKeyID
	e.rows("sev", 5, mine)
	e.rows("sev", 5, fault(499, false)) // short cancels
	e.rows("sev", 17, chat(1000))
	e.rows("sev", 2, abandoned())
	if err := e.st.RecordRelayFailure(t.Context(), e.clock.Now(), "sev", "m1", proto.CapChat); err != nil {
		t.Fatal(err)
	}
	for _, box := range []string{"apr", "bob", "cat", "dan"} {
		e.rows(box, 20, chat(500))
	}
	e.readScores()

	r := e.ask("sev", e.keys["sev"]).want(t, 200)
	if got := r.hdr.Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control %q, want no-store", got)
	}
	for _, s := range []string{"k1", e.keys["sev"], own.OwnerKeyID} {
		if strings.Contains(string(r.body), `"`+s+`"`) {
			t.Errorf("the answer holds %q: %s", s, r.body)
		}
	}
	const timed = `"timed_chats":107,"quick_chats":17,"quick_pct":15.8,"p50_ms":4000,"p90_ms":4000}`
	const week = `{"answered":17,"failed":1,"abandoned":2,"reliability_pct":85,"timed_chats":17,"quick_chats":17,"quick_pct":100,"p50_ms":1000,"p90_ms":1000}`
	const none = `{"answered":null,"failed":null,"abandoned":null,"reliability_pct":null,"timed_chats":null,"quick_chats":null,"quick_pct":null,"p50_ms":null,"p90_ms":null}`
	from := start.Format(time.RFC3339)
	// 20 calls since the reset: 17 of 300 tokens in 2 s, two waits of 60 s, one covered failure.
	want := `{"box":"sev","hardware":{"chip":"Apple M4 Max","memory_gb":48,"gpu":"Apple M4 Max","gpu_cores":40,"os":"macOS","arch":"arm64"},` +
		`"read_at":"` + e.clock.Now().Format(time.RFC3339) + `","health_order":true,"recorded_from":"` + from + `","timed_from":"` + from + `","answered_before":0,` +
		`"lines":{"calls":20,"boxes":5,"share":6,"word_ms":3000},` +
		`"all_time":{"answered":107,"failed":11,"abandoned":2,"reliability_pct":89.1,` + timed + `,"last_7_days":` + week + `,"models":[` +
		`{"model":"flux","kind":"images","shared":true,"score":{"score":45,"size_pct":null,"auto_score":null,"rank":null,"counted_calls":0,"calls_needed":20,` +
		`"answered":0,"failed":0,"abandoned":0,"waited_s":0,"standard_s":null,"outside_pool":""},"all_time":` + none + `,"last_7_days":` + none + `},` +
		`{"model":"m1","kind":"chat","shared":true,"score":{"score":45.3,"size_pct":78,"auto_score":35.3,"rank":{"position":5,"of":5},"counted_calls":20,"calls_needed":0,` +
		`"answered":17,"failed":1,"abandoned":2,"waited_s":120,"standard_s":2,"outside_pool":""},` +
		`"all_time":{"answered":107,"failed":11,"abandoned":2,"reliability_pct":89.1,` + timed + `,"last_7_days":` + week + `}],` +
		`"top_boxes":[{"kind":"chat","boxes":[{"position":1,"name":"apr","yours":false},{"position":1,"name":"bob","yours":false},` +
		`{"position":1,"name":"cat","yours":false},{"position":1,"name":"dan","yours":false},{"position":5,"name":"sev","yours":true}]}]}`
	if got := strings.TrimSpace(string(r.body)); got != want {
		t.Errorf("performance\n got %s\nwant %s", got, want)
	}
}

// TestTopBoxes (#408, ADR 0056): an owner sees who holds the first five places for the work their box
// does: a position and a display name each, their own row marked, and nothing more. Nobody below the
// fifth place is named. A list of fewer than 5 ranked boxes names nobody, nor does one for work the
// owner's box does not do. A box in two places is named once, at its better one.
func TestTopBoxes(t *testing.T) {
	t.Parallel()
	e := newPerfEnv(t)
	e.add([]string{"chat"}, []string{"m:7b", "m:9b"}, "both")
	e.add([]string{"chat"}, []string{"m:7b"}, "ann", "ben", "cid", "deb", "eve", "new")
	e.add([]string{"images"}, []string{"flux"}, "pic-a", "pic-b", "pic-c", "pic-d")
	if _, err := e.st.UpdateBoxProfile(t.Context(), "ann", strp("Ann's Studio"), nil, nil); err != nil {
		t.Fatal(err)
	}
	with := func(model string, ms int) store.Usage { u := chat(ms); u.Model = model; return u }
	e.rows("both", 20, with("m:9b", 100))
	e.rows("both", 20, with("m:7b", 500))
	for i, box := range []string{"ann", "ben", "cid", "deb", "eve"} {
		e.rows(box, 20, with("m:7b", 2000*(i+1)))
	}
	for _, box := range []string{"pic-a", "pic-b", "pic-c", "pic-d"} {
		e.rows(box, 20, drawn(30))
	}
	top := func(box string) string {
		t.Helper()
		e.readScores()
		var v struct {
			Top json.RawMessage `json:"top_boxes"`
		}
		e.ask(box, e.keys[box]).want(t, 200).decode(t, &v)
		return string(v.Top)
	}
	list := func(yours string) string {
		out := `[{"kind":"chat","boxes":[{"position":1,"name":"both","yours":false},{"position":3,"name":"Ann's Studio","yours":false},` +
			`{"position":4,"name":"ben","yours":false},{"position":5,"name":"cid","yours":false}]}]`
		return strings.Replace(out, `"name":"`+yours+`","yours":false`, `"name":"`+yours+`","yours":true`, 1)
	}
	for box, name := range map[string]string{"ann": "Ann's Studio", "both": "both", "eve": "nobody", "new": "nobody"} {
		if got, want := top(box), list(name); got != want {
			t.Errorf("%s's owner sees %s, want %s", box, got, want)
		}
	}
	if got := top("pic-a"); got != "[]" {
		t.Errorf("with 4 ranked image boxes an owner sees %s, want no list", got)
	}
}

// refusesAllButTheOwner checks the answers of an owner's route, the path after a box's address:
// every other enabled key gets one 403, whether the box in the address has figures, has none or does
// not exist, and a key that is missing, unknown, disabled or expired gets the key routes' 401.
func refusesAllButTheOwner(t *testing.T, e *perfEnv, route string) {
	t.Helper()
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
	ask := func(box, key string) apiResp {
		t.Helper()
		if key == "" {
			return e.do("GET", "/api/boxes/"+box+route, nil)
		}
		return e.do("GET", "/api/boxes/"+box+route, nil, "Authorization", "Bearer "+key)
	}
	for name, key := range map[string]string{"another box's owner key": e.keys["apr"], "a consumer key": consumer} {
		refusal := ask("sev", key).want(t, 403)
		for _, box := range []string{"quiet", "nobody", "test-x"} {
			if r := ask(box, key).want(t, 403); !bytes.Equal(r.body, refusal.body) {
				t.Errorf("%s: %s answers %s and sev answers %s", name, box, r.body, refusal.body)
			}
		}
		if cc := refusal.hdr.Get("Cache-Control"); cc != "no-store" {
			t.Errorf("%s: Cache-Control %q on the refusal", name, cc)
		}
	}
	for _, key := range []string{"", "ctk_unknown", "ctk_off"} {
		ask("sev", key).wantError(t, 401, "invalid key")
	}
	ask("sev", "ctk_late").wantError(t, 401, errMsgSessionEnded)
	ask("sev", e.keys["sev"]).want(t, 200)
	e.mustAdmin("disable-box", "sev")
	ask("sev", e.keys["sev"]).wantError(t, 403, "box is disabled")
}

// TestPerformanceRefusals (#404): a box's figures open to its own owner key alone.
func TestPerformanceRefusals(t *testing.T) {
	t.Parallel()
	e := newPerfEnv(t)
	e.add([]string{"chat"}, nil, "sev", "apr", "quiet")
	e.rows("sev", 30, chat(500))
	refusesAllButTheOwner(t, e, "/performance")
}

// TestPerformanceRank (#408): each kind of work has its own list, by the score the pool weighs, with
// the size part in it for chat. A model ranks from 20 counted calls. A test box, a disabled box, a
// model off its card and one the pool does not send that work do not rank, and equal scores share a
// rank. Under 5 ranked boxes an owner sees no position. The list's order is the pool's.
func TestPerformanceRank(t *testing.T) {
	t.Parallel()
	e := newPerfEnv(t)
	e.add([]string{"chat"}, []string{"m:7b"}, "fast", "slow", "twin", "few", "off")
	e.add([]string{"chat"}, []string{"m:1b"}, "small")
	e.add([]string{"chat"}, []string{"m:7b", "m:1b"}, "both")
	e.add([]string{"images"}, []string{"flux"}, "pic-a", "pic-b", "pic-c", "pic-d")
	e.add(nil, []string{"flux"}, "blank")
	with := func(model string, u store.Usage) store.Usage { u.Model = model; return u }
	e.rows("fast", 20, with("m:7b", chat(500)))
	e.rows("small", 20, with("m:1b", chat(100)))
	e.rows("slow", 20, with("m:7b", chat(9000)))
	e.rows("twin", 20, with("m:7b", chat(9000)))
	e.rows("both", 20, with("m:7b", chat(3000)))
	e.rows("both", 20, with("m:1b", chat(9000)))
	e.rows("both", 20, with("gone:7b", chat(1)))
	e.rows("few", 19, with("m:7b", chat(1)))
	e.rows("off", 20, with("m:7b", chat(1)))
	e.mustAdmin("disable-box", "off")
	for i, box := range []string{"pic-a", "pic-b", "pic-c", "pic-d", "blank"} {
		e.rows(box, 20, drawn(10*(i+1)))
	}
	for _, tc := range []struct{ box, model, want string }{
		{"fast", "m:7b", "1 of 6"}, {"both", "m:7b", "2 of 6"}, {"slow", "m:7b", "3 of 6"}, {"twin", "m:7b", "3 of 6"}, {"small", "m:1b", "5 of 6"},
		{"both", "m:1b", "6 of 6"}, {"both", "gone:7b", "no score"}, {"few", "m:7b", "1 short"}, {"pic-a", "flux", "0 short"}, {"blank", "flux", outsideBlank},
	} {
		if got := e.place(tc.box, tc.model); got != tc.want {
			t.Errorf("%s's %s is %q, want %q", tc.box, tc.model, got, tc.want)
		}
	}
	e.add([]string{"images"}, []string{"flux"}, "pic-e")
	e.rows("pic-e", 20, drawn(1))
	if a, first := e.place("pic-a", "flux"), e.place("pic-e", "flux"); a != "2 of 5" || first != "1 of 5" {
		t.Errorf("with a fifth image box pic-a is %q and pic-e %q, want 2 of 5 and 1 of 5", a, first)
	}

	var cands []unifiedCandidate
	for _, m := range []boxModel{{"slow", "m:7b"}, {"small", "m:1b"}, {"fast", "m:7b"}, {"both", "m:7b"}} {
		cands = append(cands, unifiedCandidate{box: m.box, model: m.model, snap: boxSnapshot{slots: 2, models: []proto.Model{{Name: m.model}}}})
	}
	healthy, _ := e.gw.orderPool(cands, proto.CapChat, unifiedModelAuto, false, false)
	for i, want := range []string{"fast", "both", "slow", "small"} {
		if healthy[i].box != want {
			t.Errorf("the pool's box %d is %s, want %s as in the ranking", i+1, healthy[i].box, want)
		}
	}
}

// TestPerformanceOlderRows (#404): a call from before the gateway recorded faults has no place in
// the reliability, answered or not. Its time to the first word counts when the ledger has one. The
// answer says how many such calls were answered, and from when each record runs. A box with no calls,
// and a model with no record, show null and never 0.
func TestPerformanceOlderRows(t *testing.T) {
	t.Parallel()
	e := newPerfEnv(t)
	e.add([]string{"chat"}, nil, "sev", "quiet")
	first := e.clock.Now()
	e.rows("sev", 150, store.Usage{Status: 200})
	e.rows("sev", 30, store.Usage{Status: 503})
	e.rows("sev", 4, store.Usage{Status: 200, Model: "old"})
	timed := first.Add(24 * time.Hour)
	e.clock.set(timed)
	e.rows("sev", 8, word(true, 700))
	v := e.perf("sev")
	if v.RecordedFrom != nil || v.AllTime.Answered != nil || v.AllTime.Failed != nil || v.AllTime.Reliability != nil || v.AnsweredBefore != 162 ||
		v.TimedFrom == nil || !v.TimedFrom.Equal(timed) || *v.AllTime.Timed != 8 {
		t.Errorf("before the record: %s", asJSON(t, v))
	}
	judged := first.Add(48 * time.Hour)
	e.clock.set(judged)
	e.rows("sev", 99, chat(700))
	e.rows("sev", 1, fault(502, true))
	v = e.perf("sev")
	if v.RecordedFrom == nil || !v.RecordedFrom.Equal(judged) || !v.TimedFrom.Equal(timed) || v.AnsweredBefore != 162 ||
		*v.AllTime.Answered != 99 || *v.AllTime.Failed != 1 || *v.AllTime.Reliability != 99 || *v.AllTime.Timed != 107 {
		t.Errorf("with a record: %s", asJSON(t, v))
	}
	none := asJSON(t, perfFigures{})
	if len(v.Models) != 2 || v.Models[1].Model != "old" || asJSON(t, v.Models[1].AllTime) != none || asJSON(t, v.Models[1].LastWeek) != none {
		t.Errorf("the model with no record: %s", asJSON(t, v.Models))
	}
	q := e.perf("quiet")
	if q.RecordedFrom != nil || q.TimedFrom != nil || asJSON(t, q.AllTime) != none || asJSON(t, q.LastSevenDays) != none || len(q.Models) != 1 ||
		q.Models[0].Score.StandardS != nil || q.Models[0].Score.Counted != 0 {
		t.Errorf("a box with no calls: %s", asJSON(t, q))
	}
}

// TestPerformanceReads (#404, #408): owners' answers come from the last read of the ledger. While
// reads go on, answers made at the same moment each hold one read's figures (run with -race). A read
// after the clock was set back finds the calls an earlier one dropped. The next holder of a released
// name starts afresh.
func TestPerformanceReads(t *testing.T) {
	t.Parallel()
	e := newPerfEnv(t)
	e.add([]string{"chat"}, nil, "sev", "apr")
	e.rows("sev", 7, store.Usage{Status: 200}) // before the record: the next rows set its dates
	e.readScores()
	stop := make(chan struct{})
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
				}
				var v performanceView
				if err := json.Unmarshal(e.ask("sev", e.keys["sev"]).body, &v); err != nil || (v.TimedFrom == nil) != (v.AllTime.Timed == nil) {
					t.Errorf("an answer mixes two reads (%v): %s", err, asJSON(t, v))
				}
			}
		})
	}
	for range 20 {
		e.rows("sev", 1, chat(500))
		e.rows("sev", 1, store.Usage{Status: 200})
		e.readScores()
	}
	close(stop)
	wg.Wait()

	week := func(when string, want int) {
		t.Helper()
		if n := e.perf("sev").LastSevenDays.Answered; n == nil || *n != want {
			t.Errorf("%s: %v calls in the last 7 days, want %d", when, asJSON(t, n), want)
		}
	}
	start := e.clock.Now()
	week("before the clock moves", 20)
	e.clock.set(start.Add(8 * 24 * time.Hour))
	week("with the clock 8 days ahead", 0)
	e.clock.set(start.Add(time.Minute))
	week("with the clock set right", 20)

	e.mustAdmin("release-name", "sev")
	e.clock.set(e.clock.Now().Add(time.Second))
	e.add([]string{"chat"}, nil, "sev")
	var v performanceView // asked before the next read
	e.ask("sev", e.keys["sev"]).want(t, 200).decode(t, &v)
	if v.AllTime.Answered != nil {
		t.Errorf("the name's next holder sees the box before it: %s", asJSON(t, v))
	}
	e.rows("sev", 2, chat(500))
	week("the next holder's own calls", 2)
}

// TestAdminPerformance (#404, #408): the operator's command lists every shared model by kind of work
// and in rank order, with the places and figures the owners see. It prints no key.
func TestAdminPerformance(t *testing.T) {
	t.Parallel()
	e := newPerfEnv(t)
	e.add([]string{"chat"}, []string{"m:7b"}, "sev", "apr", "bob", "cat", "dan", "new")
	e.add([]string{"images"}, []string{"flux"}, "pic")
	e.add(nil, []string{"z-image"}, "blank")
	for i, box := range []string{"apr", "sev", "bob", "cat", "dan"} {
		u := chat(1000 + 3000*i)
		u.Model = "m:7b"
		e.rows(box, 20, u)
	}
	left := abandoned()
	left.Model = "m:7b"
	e.rows("dan", 1, left)
	e.rows("pic", 3, drawn(60))
	out := e.mustAdmin("performance")
	rest := out
	const f = `\d+\.\d`
	for _, line := range []string{
		`Chat`,
		`RANK +BOX +MODEL +SCORE +SIZE +RANKED +SERVED +FAILED +LEFT +WAITED +STANDARD +RELIABLE +7 DAYS +IN 3 S +P50 MS +P90 MS +NOTE`,
		`1 +apr +m:7b +` + f + ` +76% +` + f + ` +20 +0 +0 +0s +` + f + ` s +100\.0% +100\.0% +100\.0% +1000 +1000 +-`,
		`2 +sev .*`, `3 +bob .*`, `4 +cat .*`,
		`5 +dan +m:7b +` + f + ` +76% +` + f + ` +20 +0 +1 +1m0s +` + f + ` s +95\.2% +95\.2% +0\.0% +13000 +13000 +-`,
		`- +new +m:7b +45\.0 +76% +34\.1 +0 +0 +0 +0s +- +- +- +- +- +- +0 of 20 calls`,
		`Images`,
		`- +pic +flux +` + f + ` +- .* 3 of 20 calls`,
		`- +blank +z-image .* outside the pool: the card lists no endpoint and no model on it chats; its owner updates ct-agent`,
	} {
		at := regexp.MustCompile(`(?m)^` + line + `$`).FindStringIndex(rest)
		if at == nil {
			t.Fatalf("performance lacks, in its place, a line matching %q:\n%s", line, out)
		}
		rest = rest[at[1]:]
	}
	if regexp.MustCompile(`\bk1\b|ctk_`).MatchString(out) {
		t.Errorf("performance shows a key:\n%s", out)
	}
	for box, want := range map[string]string{"apr": "1 of 5", "dan": "5 of 5"} {
		if got := e.place(box, "m:7b"); got != want {
			t.Errorf("%s's owner sees %q, want %q as the operator does", box, got, want)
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
// box's score, rank, reliability, faults or times, after its owner has read them.
//
// Serial: it reads the log, which the whole process shares.
func TestPerformanceStaysPrivate(t *testing.T) {
	var logged lockedLog
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	e := newPerfEnv(t)
	names := []string{"sev", "apr", "bob", "cat", "dan"}
	e.add([]string{"chat"}, nil, names...)
	for _, box := range names {
		e.rows(box, 20, chat(1234))
		e.rows(box, 3, fault(502, true))
	}
	if v := e.perf("sev"); v.Models[0].Score.Rank == nil || *v.AllTime.P50MS != 1234 {
		t.Fatalf("sev's figures: %s", asJSON(t, v))
	}
	check := func(what string, body []byte) {
		t.Helper()
		for _, s := range []string{"score", "reliab", "fault", "abandon", "p50", "p90", "quick_", "health_order", "performance", "calls_needed",
			"position", "standard_s", "top_boxes", "yours", ":1234,"} {
			if bytes.Contains(body, []byte(s)) {
				t.Errorf("%s carries %q: %s", what, s, body)
			}
		}
	}
	for _, path := range []string{"/api/boxes", "/api/boxes/sev", "/api/leaderboard", "/api/stats", "/api/ledger", "/api/activity",
		"/api/badges", "/api/site", "/api/showcase", "/api/constellation", "/api/browser-nodes", "/api/vouches?subject_type=box&subject_id=sev"} {
		check(path, e.do("GET", path, nil).want(t, http.StatusOK).body)
	}
	for tool, args := range map[string]string{"ct_network_stats": `{}`, "ct_list_boxes": `{}`, "ct_get_box": `{"name":"sev"}`,
		"ct_recent_ledger": `{}`, "ct_leaderboard": `{}`, "ct_check_vouches": `{"subject_type":"box","subject_id":"sev"}`,
		"ct_list_browser_nodes": `{}`, "ct_list_gateways": `{}`} {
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
