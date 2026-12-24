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
// are left out. A health reset hides none. Of the rows from before faults were recorded it gives the
// served ones alone, unjudged, since a 5xx there may be no fault of the box.
func TestPerformanceBatch(t *testing.T) {
	s, _ := openTest(t)
	now := time.Unix(1_800_000_000, 0).UTC()
	created := now.Add(-time.Hour)
	must(t, s.InsertBox(t.Context(), Box{Name: "sev", TokenHash: "sev", OwnerKeyID: "own2", CreatedAt: created}))
	must(t, s.InsertBox(t.Context(), Box{Name: "test-x", TokenHash: "x", CreatedAt: created}))
	must(t, s.InsertKey(t.Context(), Key{ID: "own1", Hash: "h1", OwnerBox: "sev", Disabled: true, CreatedAt: created})) // replaced since
	yes, no := true, false
	queue, content := 100, 900
	word := Hops{QueueMS: &queue, FirstContentMS: &content, Streamed: &yes}
	for i, u := range []Usage{
		{Status: 200, BoxFault: &no, Hops: word},
		{Status: 502, BoxFault: &yes},
		{Status: 499, BoxFault: &no, Abandoned: true},
		{Status: 499, BoxFault: &no},
		{Status: 429, BoxFault: &no},
		{Status: 200, Hops: word}, // the timings came before box_fault
		{Status: 200},
		{Status: 502}, // before box_fault: perhaps a planned rest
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
	must(t, s.RecordRelayFailure(t.Context(), now, "sev", "m2"))
	must(t, s.RecordRelayFailure(t.Context(), created.Add(-time.Second), "sev", "m2"))
	must(t, s.ResetBoxHealth(t.Context(), "sev", now))

	row := func(outcome string, judged bool, wordMS *int) PerfCall {
		return PerfCall{TS: now.Unix(), Box: "sev", BoxCreated: created.Unix(), Model: "m1", Key: "k1", Judged: judged, Outcome: outcome, WordMS: wordMS}
	}
	ms := 800
	covered := PerfCall{TS: now.Unix(), Box: "sev", BoxCreated: created.Unix(), Model: "m2", Covered: true, Judged: true, Outcome: OutcomeFault}
	want := []PerfCall{row(OutcomeServed, true, &ms), row(OutcomeFault, true, nil), row(OutcomeAbandoned, true, nil),
		row(OutcomeServed, false, &ms), row(OutcomeServed, false, nil), covered}
	got, at, _ := readPerformance(t, s, PerfCursor{})
	if !reflect.DeepEqual(got, want) {
		t.Errorf("PerformanceBatch\n got %+v\nwant %+v", got, want)
	}

	// The next read starts where this one ended.
	if got, _, _ = readPerformance(t, s, at); len(got) != 0 {
		t.Errorf("a second read gives %+v, want none", got)
	}
	must(t, s.InsertUsage(t.Context(), Usage{ID: "new", TS: now, Box: "sev", KeyID: "k2", Model: "m1", Status: 200, BoxFault: &no}))
	must(t, s.RecordRelayFailure(t.Context(), now, "sev", "m2"))
	if got, _, _ = readPerformance(t, s, at); len(got) != 2 || got[0].Key != "k2" || !got[1].Covered {
		t.Errorf("after one call and one covered failure the read gives %+v", got)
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
