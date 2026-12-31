package gateway

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/past5/communitytokens.org/internal/proto"
)

// plantEach writes the "auto" chats of test v up to until: perBlock for each block, each as end says by
// its arm and its place in the block. A call takes 9 s of its box and arrives one second after the last.
func (p *healthPool) plantEach(v *poolTrial, until int64, perBlock int, end func(arm string, i int) (key string, status int)) {
	p.t.Helper()
	var rows []string
	for at := v.Start; at < until; at += trialBlock {
		arm := v.arm(at)
		for i := range perBlock {
			if key, status := end(arm, i); key != "" {
				rows = append(rows, fmt.Sprintf("('e%d-%d',%d,'box-good','%s','%s',9000,%d,0,9000,50,0,'chat','%s')", at, i, at+int64(i), key, healthModel, status, arm))
			}
		}
	}
	for some := range slices.Chunk(rows, 400) {
		p.exec(`INSERT INTO usage(id,ts,box,key_id,model,duration_ms,status,queue_ms,last_byte_ms,completion_tokens,box_fault,work,arm) VALUES ` + strings.Join(some, ","))
	}
}

// reportOf runs test v's report once its last calls have ended.
func (p *healthPool) reportOf(v *poolTrial, args ...string) string {
	p.t.Helper()
	p.clock.set(time.Unix(v.End, 0).Add(trialSettle))
	return p.mustAdmin(append([]string{"pool-trial", "report"}, args...)...)
}

// TestTrialCountsACallOnce (#282): a failed try that another box covers is no call of its own. The test
// counts the call once, by how it ended for the caller, also when the try's row is the only one.
func TestTrialCountsACallOnce(t *testing.T) {
	t.Parallel()
	p := newHealthPool(t)
	p.gw.random = func() float64 { return 0.5 } // equal boxes by name: box-bad first
	v := p.putTrial(trialAA, 1)
	ok := healthAnswer(func(*fakeAgent, proto.Frame) int { return http.StatusOK })
	gone := healthAnswer(func(a *fakeAgent, f proto.Frame) int {
		a.send(proto.Frame{T: "error", ID: f.ID, Err: "engine unavailable"})
		return 0
	})
	for _, tc := range []struct {
		name      string
		bad, good healthAnswer
		status    int
		rows      []string // with X for the arm
	}{
		{"covered", refusing("box-bad", 429), ok, 200, []string{"box-bad 429 X-try", "box-good 200 X"}},
		{"both answer with an error", refusing("box-bad", 502), refusing("box-good", 503), 503, []string{"box-bad 502 X-try", "box-good 503 X"}},
		{"an error, then a box that drops the call", refusing("box-bad", 502), gone, 502, []string{"box-bad 502 X"}},
		{"refused by a new box, then answered", refusing("box-bad", 400), ok, 200, []string{"box-bad 400 X-try", "box-good 200 X"}},
		{"refused, then a box that drops the call", refusing("box-bad", 400), gone, 400, []string{"box-bad 400 X"}},
		{"refused, then an error", refusing("box-bad", 400), refusing("box-good", 502), 400, []string{"box-bad 400 X", "box-good 502 X-try"}},
		{"refused by both", refusing("box-bad", 400), refusing("box-good", 400), 400, []string{"box-bad 400 X-try", "box-good 400 X"}},
	} {
		for _, arm := range []string{armA, armB} {
			p.fresh(t)
			p.goTo(v, p.clock, arm)
			p.bad.Store(tc.bad)
			p.good.Store(tc.good)
			p.readScores()
			p.callBox("POST", "", pathChatCompletions, auto).want(t, tc.status)
			want := strings.Split(strings.ReplaceAll(strings.Join(tc.rows, "|"), "X", arm), "|")
			if got := p.arms(); !slices.Equal(got, want) {
				t.Errorf("%s in block %s: rows %q, want %q", tc.name, arm, got, want)
			}
			p.clock.Advance(time.Second)
			one := map[string]string{armA: "1 calls in A, 0 in B", armB: "0 calls in A, 1 in B"}[arm]
			if out := p.mustAdmin("pool-trial", "status"); !strings.Contains(out, one) {
				t.Errorf("%s in block %s: status says %q, want %q", tc.name, arm, out, one)
			}
		}
	}
}

// TestTrialCoveredTriesChangeNothing (#282): every caller of both arms got an answer, in B often from the
// second box. The report says 100% for both, and names the covered tries on a line of their own.
func TestTrialCoveredTriesChangeNothing(t *testing.T) {
	t.Parallel()
	p := newHealthPool(t)
	v := p.putTrial(trialAB, 1)
	p.plantEach(v, v.End, 6, func(string, int) (string, int) { return "k1", 200 })
	p.exec(`INSERT INTO usage(id,ts,box,key_id,model,duration_ms,status,box_fault,work,arm)
SELECT id||'-try', ts, 'box-bad', key_id, model, 100, 429, 0, work, 'a-try' FROM usage WHERE arm='a' AND rowid%2=0`)
	out := p.reportOf(v)
	wantLines(t, out, `calls answered +100\.0% +100\.0% +\+0\.0 points +\+0\.0 to \+0\.0`,
		`Failed tries that another box took over: \d\d+ in A and 0 in B\. .*`, `1\. .*: no`, `B does not pass.*`)
}

// TestTrialCountsRefusals (#282): a call refused with a 4xx got no answer, so an arm that sends its
// callers to boxes that refuse them wins nothing by it.
func TestTrialCountsRefusals(t *testing.T) {
	t.Parallel()
	p := newHealthPool(t)
	v := p.putTrial(trialAB, 1)
	p.plantEach(v, v.End, 20, func(arm string, i int) (string, int) {
		status := 200
		if i%5 == 0 {
			status = map[string]int{armA: 499, armB: 400}[arm]
		}
		return []string{"k1", "k2", "k3"}[i%3], status
	})
	wantLines(t, p.reportOf(v), `Counted: 1440 calls in A and 1440 in B.*`, `calls answered +80\.0% +80\.0% .*`,
		`HOW THE CALLS ENDED +A +B`, `answered +1152 \(80\.0%\) +1152 \(80\.0%\)`, `caller gave up \(499\) +288 \(20\.0%\) +0 \(0\.0%\)`,
		`refused \(other 4xx\) +0 \(0\.0%\) +288 \(20\.0%\)`, `B does not pass.*`)
}

// TestTrialNeedsMoreThanOneKey (#282): one key that leaves calls in A's blocks alone makes B look better
// for everyone. B passes only when it gains without any one key as well, and that key need not be the
// busiest.
func TestTrialNeedsMoreThanOneKey(t *testing.T) {
	t.Parallel()
	p := newHealthPool(t)
	run := func(end func(arm string, i int) (string, int)) string {
		t.Helper()
		p.exec(`DELETE FROM usage`)
		v := p.putTrial(trialAB, 2)
		p.plantEach(v, v.End, 21, end)
		return p.reportOf(v)
	}
	usual := func(bad int) func(arm string, i int) int {
		return func(arm string, i int) int {
			if i%10 < map[string]int{armA: 4, armB: 4 - bad}[arm] {
				return 499
			}
			return 200
		}
	}
	out := run(func(arm string, i int) (string, int) { // callers alike, and one more who leaves in A
		if i < 10 {
			return fmt.Sprintf("k%d", i%5), usual(0)(arm, i)
		}
		if arm == armA {
			return "one", 499
		}
		return "", 0
	})
	wantLines(t, out, `1\. .*: yes`, `2\. .*: yes`, `3\. .*: yes`, `4\. Without any one key, .*: no`, `B does not pass.*`)

	out = run(func(arm string, i int) (string, int) { // the same, beside a key that is busier
		switch {
		case i < 10:
			return "app", usual(0)(arm, i)
		case i < 16:
			return fmt.Sprintf("k%d", i%5), usual(0)(arm, i)
		case arm == armA:
			return "one", 499
		}
		return "", 0
	})
	wantLines(t, out, `1\. .*: yes`, `4\. Without any one key, .*: no`, `B does not pass.*`,
		`answered, without the key that helps B most +50\.0% +50\.0% +\+0\.0 points .*`)

	out = run(func(arm string, i int) (string, int) { return []string{"one", "one", "two"}[i%3], usual(3)(arm, i) })
	wantLines(t, out, `1\. .*: yes`, `4\. Without any one key, .*: yes`, `B passes: all four hold.*`)

	out = run(func(arm string, i int) (string, int) { return "one", usual(3)(arm, i) })
	wantLines(t, out, `1\. .*: yes`, `4\. Without any one key, .*: too few calls to tell`, `B does not pass.*`,
		`The busiest key made 100% of the counted calls\.`)
}

// TestTrialForgivesAStrayLabel (#282): one row in a thousand with a wrong label is left out and told, and
// the verdict stands. More of them void it.
func TestTrialForgivesAStrayLabel(t *testing.T) {
	t.Parallel()
	p := newHealthPool(t)
	v := p.putTrial(trialAB, 1)
	p.plantEach(v, v.End, 21, func(arm string, i int) (string, int) {
		key, status := []string{"k1", "k2"}[i%2], 200
		if arm == armA && i%3 == 0 {
			status = 499
		}
		return key, status
	})
	flip := func(n int) {
		p.exec(`UPDATE usage SET arm='a' WHERE id IN (SELECT id FROM usage WHERE arm='b' ORDER BY id LIMIT ?)`, n)
	}
	flip(3) // of 3,024
	wantLines(t, p.reportOf(v), `rows whose label differs from the plan: 3`, `B passes.*`)
	flip(1)
	wantLines(t, p.reportOf(v), `rows whose label differs from the plan: 4`, `More than 1 row in 1000 .*no verdict.*`)
}

// TestTrialABNeedsASoundAA (#282): start ab takes an A/A that ran to its end, has its last calls in, holds
// enough calls, has its labels right and found no difference. Each other one is refused with its reason.
func TestTrialABNeedsASoundAA(t *testing.T) {
	t.Parallel()
	p := newHealthPool(t)
	alike := func(_ string, i int) (string, int) { return "k1", []int{200, 200, 499}[i%3] }
	aa := func(end func(arm string, i int) (string, int)) *poolTrial {
		p.exec(`DELETE FROM usage`)
		v := p.putTrial(trialAA, 1)
		p.plantEach(v, v.End, 9, end)
		p.clock.set(time.Unix(v.End, 0).Add(trialSettle))
		return v
	}
	aa(func(string, int) (string, int) { return "", 0 })
	p.wantAdminError("Too little data", "pool-trial", "start", "ab", "14")
	aa(func(arm string, i int) (string, int) {
		if arm == armA {
			return alike(arm, i)
		}
		return "k1", 200
	})
	p.wantAdminError("Outside its range: calls answered", "pool-trial", "start", "ab", "14")
	aa(alike)
	p.exec(`UPDATE usage SET arm=CASE arm WHEN 'a' THEN 'b' ELSE 'a' END`)
	p.wantAdminError("label", "pool-trial", "start", "ab", "14")
	v := aa(alike)
	p.clock.set(time.Unix(v.End, 0))
	p.wantAdminError("last calls", "pool-trial", "start", "ab", "14")
	p.clock.set(time.Unix(v.End, 0).Add(trialSettle))
	p.mustAdmin("pool-trial", "start", "ab", "14")
	if got := p.trial(); got.Kind != trialAB || got.Proved != v.End {
		t.Errorf("after a sound A/A the setting holds %+v", got)
	}
}

// TestTrialStartKeepsTheLastTest (#282): start waits until the last test's calls are in, and the test it
// replaces can still be read with report last.
func TestTrialStartKeepsTheLastTest(t *testing.T) {
	t.Parallel()
	p := newHealthPool(t)
	p.wantAdminError("no test", "pool-trial", "report", "last")
	v := p.putTrial(trialAB, 1)
	p.plantEach(v, v.End, 6, func(_ string, i int) (string, int) { return "k1", []int{200, 499}[i%2] })
	p.clock.set(time.Unix(v.End, 0).Add(time.Minute))
	p.wantAdminError("last calls", "pool-trial", "start", "aa", "3")
	if got := p.trial(); got.Seed != v.Seed {
		t.Fatalf("a refused start changed the setting to %+v", got)
	}
	p.wantAdminError("before this one", "pool-trial", "report", "last")
	want := p.reportOf(v)
	p.mustAdmin("pool-trial", "start", "aa", "3")
	if got := p.mustAdmin("pool-trial", "report", "last"); got != want {
		t.Errorf("report last says\n%s, want\n%s", got, want)
	}
	// A test stopped before it began leaves the one before it in place.
	p.mustAdmin("pool-trial", "stop")
	p.mustAdmin("pool-trial", "start", "aa", "3")
	if got := p.mustAdmin("pool-trial", "report", "last"); got != want {
		t.Errorf("after a test that never began, report last says\n%s, want\n%s", got, want)
	}
	if strings.Count(p.textOf(`SELECT value FROM settings WHERE name='pool_trial'`), `"kind"`) != 2 {
		t.Error("the setting holds more than the test and the one before it")
	}
}

// TestTrialStopTakesNoFlag (#282): a word that begins with a dash is a slip, and the test goes on.
func TestTrialStopTakesNoFlag(t *testing.T) {
	t.Parallel()
	p := newHealthPool(t)
	p.putTrial(trialAB, 14)
	for _, word := range []string{"--help", "-h"} {
		p.wantAdminError("pool-trial takes", "pool-trial", "stop", word)
	}
	if p.trial().Stopped != 0 {
		t.Error("stop --help stopped the test")
	}
}

// TestTrialRailNamesOneKey (#282): when the safety stop ends a test, its reason says how the difference
// stands without the one key that matters most, so a single caller's doing shows.
func TestTrialRailNamesOneKey(t *testing.T) {
	t.Parallel()
	p := newHealthPool(t)
	for _, tc := range []struct {
		crowd int // calls of the others in each block
		want  string
	}{{12, `^arm b answered \d+\.\d points fewer of its calls; without the one key that matters most, which made \d+% of the calls, the difference is \+0\.0 points$`},
		{0, `^arm b answered \d+\.\d points fewer of its calls; one key made 100% of the calls, and the others made too few to tell$`}} {
		p.exec(`DELETE FROM usage`)
		v := p.putTrial(trialAB, 14)
		until := v.Start + 86400
		p.plantEach(v, until, 24, func(arm string, i int) (string, int) {
			switch {
			case i < tc.crowd:
				return fmt.Sprintf("k%d", i%4), []int{200, 200, 499}[i%3]
			case arm == armB && i%2 == 0:
				return "one", 499
			}
			return "one", 200
		})
		p.clock.set(time.Unix(until, 0))
		p.readScores()
		if now := p.trial(); !now.Rail || !regexp.MustCompile(tc.want).MatchString(now.Why) {
			t.Errorf("with %d other calls a block the setting holds %+v, want the reason %q", tc.crowd, now, tc.want)
		}
	}
}

// TestTrialRailFails (#282): when the safety stop cannot look, the scores are fresh all the same, the log
// says so once in words of its own, and it looks again at the next read.
func TestTrialRailFails(t *testing.T) {
	t.Parallel()
	p := newHealthPool(t)
	v := p.putTrial(trialAB, 14)
	until := v.Start + 86400
	p.plantEach(v, until, 9, func(arm string, i int) (string, int) {
		if arm == armB && i%2 == 0 {
			return "k1", 499
		}
		return "k1", 200
	})
	p.clock.set(time.Unix(until, 0))
	p.exec(`CREATE TRIGGER deny BEFORE UPDATE ON settings BEGIN SELECT RAISE(ABORT, 'denied'); END`)
	lines := func(part string) (n int) {
		p.log.mu.Lock()
		defer p.log.mu.Unlock()
		for _, l := range p.log.lines {
			if strings.Contains(l, part) {
				n++
			}
		}
		return n
	}
	p.readScores()
	p.readScores()
	if n := lines("the safety stop could not look"); n != 1 || lines("box scores") != 0 {
		t.Errorf("two failed looks logged %q, want one line on the safety stop", p.log.lines)
	}
	p.exec(`DROP TRIGGER deny`)
	p.readScores()
	if !p.trial().Rail {
		t.Error("the safety stop did not look again after a failure")
	}
}

// TestTrialTimedOutCallIsWasted (#282): a call that hung on its box until the gateway gave up has no slot
// time on its row. Its whole time counts as wasted.
func TestTrialTimedOutCallIsWasted(t *testing.T) {
	t.Parallel()
	p := newHealthPool(t)
	v := p.putTrial(trialAB, 1)
	p.plantEach(v, v.End, 10, func(string, int) (string, int) { return "k1", 200 })
	p.exec(`UPDATE usage SET status=504, queue_ms=NULL, last_byte_ms=NULL, duration_ms=600000 WHERE arm='b' AND id LIKE '%-0'`)
	wantLines(t, p.reportOf(v), `wasted s per call +0\.00 +60\.00 +\+60\.00 .*`, `3\. .*: no`)
}

// TestToolCallIsAnAnswerBegun (#282): a caller who leaves after a tool call began leaves an answer, as
// today's order has it, so B's clock does not hold it against the box. Reasoning alone is no answer.
func TestToolCallIsAnAnswerBegun(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		delta string
		heard bool
	}{{`{"tool_calls":[{"index":0,"id":"c1"}]}`, false}, {`{"content":"Hi"}`, false}, {`{"reasoning":"Hmm"}`, true}, {`{"role":"assistant","content":""}`, true}} {
		p, a := oneBox(t)
		v := p.putTrial(trialAB, 3)
		p.goTo(v, p.clock, armA)
		p.readScores()
		ctx, leave := context.WithCancel(t.Context())
		body := make(chan io.ReadCloser, 1)
		go func() {
			req, _ := http.NewRequestWithContext(ctx, http.MethodPost, p.srv.URL+pathChatCompletions, strings.NewReader(strings.Replace(auto, `{`, `{"stream":true,`, 1)))
			req.Host = "gateway.communitytokens.org"
			req.Header.Set("Authorization", "Bearer "+p.key)
			req.Header.Set("Content-Type", "application/json")
			resp, err := http.DefaultClient.Do(req) //nolint:bodyclose // the test closes it through the channel
			if err != nil {
				t.Error(err)
				close(body)
				return
			}
			body <- resp.Body
		}()
		f := a.nextReq()
		a.send(proto.Frame{T: "head", ID: f.ID, Status: 200, Header: map[string]string{"Content-Type": "text/event-stream"}},
			proto.Frame{T: "body", ID: f.ID, Body: sseData(tc.delta)})
		answer := <-body
		_, _ = answer.Read(make([]byte, 512))
		p.clock.set(p.clock.Now().Add(9 * time.Second))
		leave()
		_ = answer.Close()
		waitRows(t, p.gwEnv, 1)
		p.readScores()
		if got := p.arms(); !slices.Equal(got, []string{"box-one 499 a"}) {
			t.Fatalf("%s: the rows are %q", tc.delta, got)
		}
		if heard := p.gw.performance.book.Load().wait("box-one", healthModel) != 10; heard != tc.heard {
			t.Errorf("%s: B's clock heard the leave: %v, want %v", tc.delta, heard, tc.heard)
		}
	}
}

// TestBoxHealthDuringATest (#282): while an A/B runs, box-health says so and shows each box's share under
// arm B beside today's. With no test, during an A/A and after the end it is as before.
func TestBoxHealthDuringATest(t *testing.T) {
	t.Parallel()
	p := newHealthPool(t)
	queue := 0
	slow := fault(499, false) // callers of box-bad left after 50 s
	slow.DurationMS, slow.Hops.QueueMS, slow.Arm, slow.Work = 50_000, &queue, armB, proto.CapChat
	p.seed(10, slow)
	before := p.mustAdmin("box-health")
	p.putTrial(trialAA, 1)
	if got := p.mustAdmin("box-health"); got != before {
		t.Errorf("during an A/A box-health says\n%s, want\n%s", got, before)
	}
	v := p.putTrial(trialAB, 1)
	out := p.mustAdmin("box-health")
	wantLines(t, out, `A test of the pool's order runs until .*AUTO B.*`, `BOX .* AUTO +AUTO B +NOTE`,
		`box-bad +`+healthModel+` .* chat .* 50\.0% +0\.0% .*`, `box-good +`+healthModel+` .* chat .* 50\.0% +100\.0% .*`, `box-good +flux .* images .* 50\.0% +50\.0%.*`)
	p.clock.set(time.Unix(v.End, 0))
	if out := p.mustAdmin("box-health"); strings.Contains(out, "AUTO B") {
		t.Errorf("after the test box-health says\n%s", out)
	}
}

// TestTrialStatusWords (#282): status says how the pool goes now, also with health-order off, and start
// says when the test begins.
func TestTrialStatusWords(t *testing.T) {
	t.Parallel()
	p := newHealthPool(t)
	out := p.mustAdmin("pool-trial", "start", "aa", "3")
	if !regexp.MustCompile(`^A against A begins \S+ \S+ UTC, in \d+ minutes?, and ends \S+ \S+ UTC\.`).MatchString(out) {
		t.Errorf("start says %q", out)
	}
	p.mustAdmin("pool-trial", "stop")
	const today, load = "The pool goes by today's order.", "health-order is off, so the pool goes by load alone."
	check := func(when, want, not string) {
		t.Helper()
		if out := p.mustAdmin("pool-trial", "status"); !strings.Contains(out, want) || strings.Contains(out, not) {
			t.Errorf("%s status says %q, want %q", when, out, want)
		}
	}
	check("after a test that never began", today, load)
	p.mustAdmin("health-order", "off")
	check("with health-order off", load, today)
	p.exec(`DELETE FROM settings WHERE name='pool_trial'`)
	check("with no test", load, today)
	v := p.putTrial(trialAB, 1)
	p.clock.set(time.Unix(v.End, 0))
	check("after a test", load, today)
	p.mustAdmin("health-order", "on")
	check("with it on again", today, load)
}
