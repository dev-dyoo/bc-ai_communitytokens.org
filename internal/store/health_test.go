package store

import (
	"database/sql"
	"errors"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestBoxHealth: BoxHealth counts each box and model's calls since a time by outcome: served,
// failed through the box, abandoned, cancelled for another reason, and the rest. A row's box_fault decides; a row
// from before that column counts a 5xx as the box's. Relay failures the pool covered add to the
// faults. The first-answer-word times are those of served, streamed chats, from the slot on.
func TestBoxHealth(t *testing.T) {
	s, _ := openTest(t)
	now := time.Unix(1_800_000_000, 0).UTC()
	for _, name := range []string{"sev", "test-x"} {
		must(t, s.InsertBox(t.Context(), Box{Name: name, TokenHash: name, CreatedAt: now.Add(-48 * time.Hour)}))
	}
	must(t, s.InsertBox(t.Context(), Box{Name: "young", TokenHash: "young", CreatedAt: now.Add(-time.Hour)}))
	yes, no := true, false
	word := func(streamed bool, queue, content int) Hops {
		return Hops{QueueMS: &queue, FirstContentMS: &content, Streamed: &streamed}
	}
	ago := func(d time.Duration) time.Time { return now.Add(-d) }
	rows := []Usage{
		{TS: now, Box: "sev", Model: "m1", Status: 200, BoxFault: &no, Hops: word(true, 5000, 5900)}, // waited 5 s for a slot
		{TS: now, Box: "sev", Model: "m1", Status: 200, BoxFault: &no, Hops: word(true, 0, 400)},
		{TS: now, Box: "sev", Model: "m1", Status: 200, BoxFault: &no, Hops: word(false, 0, 60_000)}, // one body
		{TS: now, Box: "sev", Model: "m1", Status: 500, BoxFault: &yes, Hops: word(true, 0, 90_000)}, // broke off after a word
		{TS: now, Box: "sev", Model: "m1", Status: 404, BoxFault: &yes},                              // an endpoint the box advertised
		{TS: now, Box: "sev", Model: "m1", Status: 404, BoxFault: &no},                               // one it did not
		{TS: now, Box: "sev", Model: "m1", Status: 503, BoxFault: &no},                               // a planned rest
		{TS: now, Box: "sev", Model: "m1", Status: 502},                                              // before box_fault
		{TS: now, Box: "sev", Model: "m1", Status: 404},                                              // before box_fault
		{TS: now, Box: "sev", Model: "m1", Status: 429, BoxFault: &no},
		{TS: now, Box: "sev", Model: "m1", Status: 499, BoxFault: &no, Hops: word(true, 0, 80_000)},
		{TS: now, Box: "sev", Model: "m1", Status: 499, BoxFault: &no, Abandoned: true},
		{TS: now, Box: "sev", Model: "flux", Status: 200, BoxFault: &no, MediaKind: MediaKindImage, Hops: word(true, 0, 70_000)},
		{TS: now, Box: "sev", Model: "", Status: 503, BoxFault: &no},                      // the box was offline: no model known
		{TS: ago(25 * time.Hour), Box: "sev", Model: "m1", Status: 500, BoxFault: &yes},   // before the window
		{TS: ago(2 * time.Hour), Box: "young", Model: "m1", Status: 500, BoxFault: &yes},  // an earlier holder of the name
		{TS: now, Box: "test-x", Model: "m1", Status: 500, BoxFault: &yes, Test: true},    // a test row
		{TS: now, Box: "released", Model: "m1", Status: 500, BoxFault: &yes, Test: false}, // no such box now
	}
	for i, u := range rows {
		u.ID, u.KeyID = string(rune('a'+i)), "k1"
		must(t, s.InsertUsage(t.Context(), u))
	}
	must(t, s.RecordRelayFailure(t.Context(), now, "sev", "m1", ""))
	must(t, s.RecordRelayFailure(t.Context(), now, "sev", "m2", ""))
	must(t, s.RecordRelayFailure(t.Context(), ago(25*time.Hour), "sev", "m1", ""))
	must(t, s.RecordRelayFailure(t.Context(), ago(2*time.Hour), "young", "m1", ""))

	got, err := s.BoxHealth(t.Context(), ago(24*time.Hour))
	must(t, err)
	want := []HealthTally{
		{Box: "sev", Model: "flux", Served: 1},
		{Box: "sev", Model: "m1", Served: 3, Faults: 4, Abandoned: 1, Cancels: 1, Other: 4, WordMS: []int{400, 900}},
		{Box: "sev", Model: "m2", Faults: 1},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("BoxHealth\n got %+v\nwant %+v", got, want)
	}
}

// TestResetBoxHealth: a reset keeps a box's earlier calls and covered failures, for every model, out
// of BoxHealth and in the ledger. Later ones count, and other boxes keep their record. The mark goes
// with the box's row when its name is released.
func TestResetBoxHealth(t *testing.T) {
	s, _ := openTest(t)
	t0 := time.Unix(1_800_000_000, 0).UTC()
	yes, id := true, 0
	addBox := func(name string) {
		must(t, s.InsertBox(t.Context(), Box{Name: name, TokenHash: name, CreatedAt: t0.Add(-time.Hour)}))
	}
	fail := func(name, model string, at time.Time) { // one ledger row and one covered failure
		id++
		must(t, s.InsertUsage(t.Context(), Usage{ID: strconv.Itoa(id), KeyID: "k1", TS: at, Box: name, Model: model, Status: 500, BoxFault: &yes}))
		must(t, s.RecordRelayFailure(t.Context(), at, name, model, ""))
	}
	check := func(when string, want ...HealthTally) {
		t.Helper()
		got, err := s.BoxHealth(t.Context(), t0.Add(-time.Hour))
		must(t, err)
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s\n got %+v\nwant %+v", when, got, want)
		}
	}
	addBox("sev")
	addBox("apr")
	fail("sev", "m1", t0)
	fail("sev", "m2", t0)
	fail("apr", "m1", t0)
	apr := HealthTally{Box: "apr", Model: "m1", Faults: 2}
	must(t, s.ResetBoxHealth(t.Context(), "sev", t0)) // a call in the reset's own second is before it
	check("after the reset", apr)
	if rows, err := s.ListUsage(t.Context(), "sev"); err != nil || len(rows) != 2 {
		t.Errorf("sev has %d ledger rows after the reset (%v), want 2", len(rows), err)
	}
	fail("sev", "m1", t0.Add(time.Second))
	check("after a new failure", apr, HealthTally{Box: "sev", Model: "m1", Faults: 2})
	if err := s.ResetBoxHealth(t.Context(), "nobody", t0); !errors.Is(err, ErrNoRows) {
		t.Errorf("resetting an unknown box: %v, want ErrNoRows", err)
	}
	must(t, s.ReleaseBox(t.Context(), "sev"))
	addBox("sev")
	check("on a new box of that name", apr, HealthTally{Box: "sev", Model: "m1", Faults: 4}, HealthTally{Box: "sev", Model: "m2", Faults: 2})
}

// TestBoxHealthUsesTheTimeIndexes: both of BoxHealth's reads search an index by the window's
// start, however long the ledger grows, for the pool runs them while calls arrive.
func TestBoxHealthUsesTheTimeIndexes(t *testing.T) {
	s, _ := openTest(t)
	for _, tc := range []struct{ query, want string }{
		{sqlHealthCalls, "SEARCH u USING INDEX usage_ts (ts>?)"},
		{sqlHealthFailures, "SEARCH f USING INDEX relay_failures_ts (ts>?)"},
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
		}, `EXPLAIN QUERY PLAN `+tc.query, 1))
		if joined := strings.Join(plan, "; "); !strings.Contains(joined, tc.want) || strings.Contains(joined, "SCAN") {
			t.Errorf("plan %q, want %q and no scan", joined, tc.want)
		}
	}
}
