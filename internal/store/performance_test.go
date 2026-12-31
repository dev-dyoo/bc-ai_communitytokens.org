package store

import (
	"database/sql"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
)

// readPerformance reads from at to the end, and returns the calls, the new cursor and the batches.
func readPerformance(t *testing.T, s *Store, at PerfCursor) ([]PerfCall, PerfCursor, int) {
	t.Helper()
	var out []PerfCall
	for n := 1; ; n++ {
		rows, next, more, err := s.PerformanceBatch(t.Context(), at)
		must(t, err)
		out, at = append(out, rows...), next
		if !more {
			return out, at, n
		}
	}
}

// TestPerformanceBatch (#404): the read gives the calls that tell how a box performed, by box
// health's own rules: served, failed through the box, abandoned, and the failures the pool covered.
// Test rows, the box's own keys, a name's earlier holder and calls that say nothing about the box
// are left out. A health reset hides none, and each call carries its time. Of the rows from before
// faults were recorded it gives, unjudged, the served ones, the 5xx ones and the chats left after a
// minute, and leaves out shorter cancels.
func TestPerformanceBatch(t *testing.T) {
	s, _ := openTest(t)
	now := time.Unix(1_800_000_000, 0).UTC()
	created := now.Add(-time.Hour)
	must(t, s.InsertBox(t.Context(), Box{Name: "sev", TokenHash: "sev", OwnerKeyID: "own2", CreatedAt: created}))
	must(t, s.InsertBox(t.Context(), Box{Name: "test-x", TokenHash: "x", CreatedAt: created}))
	must(t, s.InsertKey(t.Context(), Key{ID: "own1", Hash: "h1", OwnerBox: "sev", Disabled: true, CreatedAt: created})) // replaced since
	yes, no := true, false
	queue, content, last, tokens := 100, 900, 2100, 300
	word := Hops{QueueMS: &queue, FirstContentMS: &content, LastByteMS: &last, Streamed: &yes}
	thought, reason := word, 600
	thought.FirstReasoningMS = &reason
	left := Hops{QueueMS: &queue}
	for i, u := range []Usage{
		{Status: 200, BoxFault: &no, Hops: thought, CompletionTokens: &tokens, DurationMS: 9000}, // a caller slow to read
		{Status: 502, BoxFault: &yes, Work: "speech"},
		{Status: 499, BoxFault: &no, Abandoned: true, Hops: left, DurationMS: 60_100},
		{Status: 499, BoxFault: &no},
		{Status: 429, BoxFault: &no},
		{Status: 200, Hops: word}, // the timings came before box_fault
		{Status: 200},
		{Status: 502}, // before box_fault: perhaps a planned rest
		{Status: 499, DurationMS: 180_000},
		{Status: 499, DurationMS: 59_999},
		{Status: 200, BoxFault: &no, KeyID: "own1"},
		{Status: 200, BoxFault: &no, KeyID: "own2"},
		{Status: 200, BoxFault: &no, Box: "test-x", Test: true},
		{Status: 200, BoxFault: &no, TS: created.Add(-time.Second)},
		{Status: 503, BoxFault: &no, Model: "-"}, // no model: the box was offline
	} {
		u.ID = strconv.Itoa(i)
		if u.TS.IsZero() {
			u.TS = now
		}
		if u.Box == "" {
			u.Box = "sev"
		}
		if u.KeyID == "" {
			u.KeyID = "k1"
		}
		if u.Model == "" {
			u.Model = "m1"
		}
		u.Model = strings.TrimPrefix(u.Model, "-")
		must(t, s.InsertUsage(t.Context(), u))
	}
	must(t, s.RecordRelayFailure(t.Context(), now, "sev", "m2", "images"))
	must(t, s.RecordRelayFailure(t.Context(), created.Add(-time.Second), "sev", "m2", "images"))
	must(t, s.ResetBoxHealth(t.Context(), "sev", now))

	row := func(outcome string, judged bool, wordMS *int, spent, lasted int) PerfCall {
		return PerfCall{TS: now.Unix(), EndMS: now.UnixMilli() + int64(lasted), Box: "sev", BoxCreated: created.Unix(), HealthSince: now.Unix(),
			Model: "m1", Key: "k1", Judged: judged, Outcome: outcome, WordMS: wordMS, SpentMS: spent}
	}
	ms := 800
	covered := PerfCall{TS: now.Unix(), EndMS: now.UnixMilli(), Box: "sev", BoxCreated: created.Unix(), HealthSince: now.Unix(), Model: "m2", Covered: true, Judged: true, Outcome: OutcomeFault}
	first := row(OutcomeServed, true, &ms, 2000, 9000)
	first.Tokens, first.WriteMS, first.Slot = &tokens, 1500, true // it reasoned first
	asked := row(OutcomeFault, true, nil, 0, 0)
	asked.Work = "speech"
	covered.Work = "images"
	older := row(OutcomeServed, false, &ms, 2000, 0)
	older.WriteMS, older.Slot = 1200, true
	gone := row(OutcomeAbandoned, true, nil, 60_000, 60_100)
	gone.Slot = true
	want := []PerfCall{first, asked, gone,
		older, row(OutcomeServed, false, nil, 0, 0), row(OutcomeFault, false, nil, 0, 0),
		row(OutcomeCancel, false, nil, 180_000, 180_000), covered}
	got, at, _ := readPerformance(t, s, PerfCursor{})
	if !reflect.DeepEqual(got, want) {
		t.Errorf("PerformanceBatch\n got %+v\nwant %+v", got, want)
	}

	// The next read starts where this one ended.
	if got, _, _ = readPerformance(t, s, at); len(got) != 0 {
		t.Errorf("a second read gives %+v, want none", got)
	}
	must(t, s.InsertUsage(t.Context(), Usage{ID: "new", TS: now, Box: "sev", KeyID: "k2", Model: "m1", Status: 200, BoxFault: &no}))
	must(t, s.RecordRelayFailure(t.Context(), now, "sev", "m2", "images"))
	if got, _, _ = readPerformance(t, s, at); len(got) != 2 || got[0].Key != "k2" || !got[1].Covered {
		t.Errorf("after one call and one covered failure the read gives %+v", got)
	}
}

// TestPerformanceOrder (#408): read as it grows or all at once, the ledger gives its calls and its
// covered failures in one order, so a score that depends on the order comes out the same. A failure
// from before after_event takes its place by its time.
func TestPerformanceOrder(t *testing.T) {
	s, path := openTest(t)
	now := time.Unix(1_800_000_000, 0).UTC()
	must(t, s.InsertBox(t.Context(), Box{Name: "sev", TokenHash: "sev", CreatedAt: now.Add(-time.Hour)}))
	no, n := false, 0
	call := func() {
		n++
		must(t, s.InsertUsage(t.Context(), Usage{ID: strconv.Itoa(n), TS: now.Add(time.Duration(n) * time.Second), Box: "sev", KeyID: "k1", Model: "m" + strconv.Itoa(n), Status: 200, BoxFault: &no}))
	}
	fail := func() {
		n++
		must(t, s.RecordRelayFailure(t.Context(), now.Add(time.Duration(n)*time.Second), "sev", "m"+strconv.Itoa(n), "chat"))
	}
	var grown []PerfCall
	var at PerfCursor
	for _, step := range [][]func(){{call, fail}, {fail, call, call}, {fail}, {call, fail, fail, call}, {call}} {
		for _, f := range step {
			f()
		}
		rows, next, _ := readPerformance(t, s, at)
		grown, at = append(grown, rows...), next
	}
	models := func(calls []PerfCall) string {
		var out []string
		for _, c := range calls {
			out = append(out, c.Model)
		}
		return strings.Join(out, " ")
	}
	const want = "m1 m2 m3 m4 m5 m6 m7 m8 m9 m10 m11"
	if got := models(grown); got != want {
		t.Errorf("read as it grew: %s, want %s", got, want)
	}
	whole, _, _ := readPerformance(t, s, PerfCursor{})
	if got := models(whole); got != want {
		t.Errorf("read at once: %s, want %s", got, want)
	}
	_, err := s.db.ExecContext(t.Context(), `UPDATE relay_failures SET after_event=NULL`)
	must(t, err)
	must(t, s.Close())
	s, err = Open(t.Context(), path)
	must(t, err)
	t.Cleanup(func() { _ = s.Close() })
	whole, _, _ = readPerformance(t, s, PerfCursor{})
	if got := models(whole); got != want {
		t.Errorf("after the older failures got their places: %s, want %s", got, want)
	}
}

// TestPerformanceBatchIsBounded: a batch looks at perfBatch ledger rows at most, counted or not, so
// the store's one connection is free again soon, however long the ledger is. Each query searches by
// row id.
func TestPerformanceBatchIsBounded(t *testing.T) {
	s, _ := openTest(t)
	must(t, s.InsertBox(t.Context(), Box{Name: "sev", TokenHash: "sev", CreatedAt: time.Unix(1, 0)}))
	n := perfBatch + 1
	const upTo = `WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i<?) `
	seed := func(query string) {
		_, err := s.db.ExecContext(t.Context(), query, n)
		must(t, err)
	}
	seed(upTo + `INSERT INTO usage(id,ts,box,key_id,model,status,box_fault) SELECT 'u'||i, 100, 'sev', 'k', 'm', 200, 0 FROM n`)
	seed(upTo + `INSERT INTO events(ts,kind,box,ref) SELECT 100000, 'call', 'sev', 'u'||i FROM n`)
	first, _, more, err := s.PerformanceBatch(t.Context(), PerfCursor{})
	must(t, err)
	if len(first) != perfBatch || !more {
		t.Errorf("the first batch has %d calls (more %v), want %d and more to come", len(first), more, perfBatch)
	}
	if all, _, batches := readPerformance(t, s, PerfCursor{}); len(all) != n || batches != 2 {
		t.Errorf("%d calls in %d batches, want %d in 2", len(all), batches, n)
	}
	for _, tc := range []struct{ query, want string }{
		{sqlPerfCalls, "SEARCH e USING INTEGER PRIMARY KEY (rowid>? AND rowid<?)"},
		{sqlPerfFailures, "SEARCH f USING INTEGER PRIMARY KEY (rowid>? AND rowid<?)"},
	} {
		var plan []string
		must(t, scanRows(t.Context(), s.db, func(rows *sql.Rows) error {
			var id, parent, unused int
			var detail string
			if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
				return err
			}
			plan = append(plan, detail)
			return nil
		}, `EXPLAIN QUERY PLAN `+tc.query, 1, 2))
		if joined := strings.Join(plan, "; "); !strings.Contains(joined, tc.want) || strings.Contains(joined, "SCAN") {
			t.Errorf("plan %q, want %q and no scan", joined, tc.want)
		}
	}
}
