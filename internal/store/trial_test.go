package store

import (
	"database/sql"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
)

// trialRows puts one box and a row for each way an "auto" chat can end in s, two seconds apart.
func trialRows(t *testing.T, s *Store, now time.Time) {
	t.Helper()
	yes, no := true, false
	queue, first, word, last, tokens := 2000, 3000, 3500, 9000, 120
	slot := Hops{QueueMS: &queue}
	whole := Hops{QueueMS: &queue, FirstByteMS: &first, LastByteMS: &last, Streamed: &no}
	spoke := Hops{QueueMS: &queue, FirstByteMS: &first, FirstContentMS: &word, LastByteMS: &last, Streamed: &yes}
	thought := Hops{QueueMS: &queue, FirstByteMS: &first, FirstReasoningMS: &first, LastByteMS: &last, Streamed: &yes}
	for i, u := range []Usage{
		{Model: "served", Status: 200, Hops: whole, CompletionTokens: &tokens, DurationMS: 9500, Arm: "a"},
		{Model: "left", Status: 499, Hops: slot, DurationMS: 12_000, Arm: "b"},
		{Model: "left-thinking", Status: 499, Hops: thought, DurationMS: 12_000, Arm: "b"},
		{Model: "left-in-queue", Status: 499, DurationMS: 12_000, Arm: "b"},
		{Model: "left-after-a-word", Status: 499, Hops: spoke, DurationMS: 12_000, Arm: "a", AnswerBegun: true},
		{Model: "left-in-the-body", Status: 499, Hops: whole, DurationMS: 12_000, Arm: "a", AnswerBegun: true},
		{Model: "named-left", Status: 499, Hops: slot, DurationMS: 12_000},
		{Model: "full", Status: 429, DurationMS: 90_000, Arm: "a"},
		{Model: "left-late", Status: 499, Hops: slot, DurationMS: 70_000, Abandoned: true, Arm: "a"},
		{Model: "hung", Status: 504, DurationMS: 600_000, Arm: "b"},
		{Model: "covered", Status: 502, DurationMS: 200, Arm: "b" + TrialTry},
		{Model: "left-a-tool-call", Status: 499, Hops: slot, DurationMS: 12_000, Arm: "a", AnswerBegun: true},
	} {
		u.ID, u.TS, u.Box, u.KeyID, u.Work, u.BoxFault = strconv.Itoa(i), now.Add(time.Duration(2*i)*time.Second), "sev", "k1", "chat", &no
		must(t, s.InsertUsage(t.Context(), u))
	}
}

// TestPerformanceBatchGivesTheShortLeaves (#282): the read gives a caller who left soon when the call
// was an "auto" chat under a test, had a slot and no answer had begun. Every other short leave
// stays out, as before the test.
func TestPerformanceBatchGivesTheShortLeaves(t *testing.T) {
	s, _ := openTest(t)
	now := time.Unix(1_800_000_000, 0).UTC()
	must(t, s.InsertBox(t.Context(), Box{Name: "sev", TokenHash: "sev", CreatedAt: now.Add(-time.Hour)}))
	trialRows(t, s, now)
	calls, _, _ := readPerformance(t, s, PerfCursor{})
	var got []string
	for _, c := range calls {
		got = append(got, strings.Join([]string{c.Model, c.Outcome, c.Arm, strconv.FormatBool(c.Slot), strconv.Itoa(c.SpentMS)}, " "))
	}
	want := []string{"served served a true 7000", "left cancel b true 10000", "left-thinking cancel b true 10000", "left-late abandoned a true 68000"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("the read gives\n %q, want\n %q", got, want)
	}
}

// TestTrialCalls (#282): the read of a test's rows gives every chat that arrived in its time, with its
// mark, how it ended and the box's own seconds: none for a call that had no slot.
func TestTrialCalls(t *testing.T) {
	s, _ := openTest(t)
	now := time.Unix(1_800_000_000, 0).UTC()
	trialRows(t, s, now)
	no := false
	must(t, s.InsertUsage(t.Context(), Usage{ID: "picture", TS: now, Box: "sev", KeyID: "k1", Model: "flux", Work: "images", Status: 200, BoxFault: &no}))
	must(t, s.InsertUsage(t.Context(), Usage{ID: "test", TS: now, Box: "test-x", KeyID: "k1", Model: "m", Work: "chat", Status: 200, Test: true, BoxFault: &no}))
	got, err := s.TrialCalls(t.Context(), now.Unix(), now.Unix()+22)
	must(t, err)
	tokens, at := 120, now.Unix()
	call := func(i int64, model, arm string, status, boxMS int) TrialCall {
		return TrialCall{TS: at + 2*i, Arm: arm, Box: "sev", Model: model, KeyID: "k1", Status: status, BoxMS: boxMS}
	}
	want := []TrialCall{call(0, "served", "a", 200, 7000), call(1, "left", "b", 499, 10_000), call(2, "left-thinking", "b", 499, 10_000),
		call(3, "left-in-queue", "b", 499, 0), call(4, "left-after-a-word", "a", 499, 10_000), call(5, "left-in-the-body", "a", 499, 10_000),
		call(6, "named-left", "", 499, 10_000), call(7, "full", "a", 429, 0), call(8, "left-late", "a", 499, 68_000),
		call(9, "hung", "b", 504, 600_000), call(10, "covered", "b", 502, 0)}
	want[10].Try = true
	want[0].Tokens = &tokens
	if !reflect.DeepEqual(got, want) {
		t.Errorf("TrialCalls\n got %+v\nwant %+v", got, want)
	}

	var plan []string
	must(t, scanRows(t.Context(), s.db, func(rows *sql.Rows) error {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			return err
		}
		plan = append(plan, detail)
		return nil
	}, `EXPLAIN QUERY PLAN `+sqlTrialCalls, 1, 2))
	if joined := strings.Join(plan, "; "); !strings.Contains(joined, "usage_ts") || strings.Contains(joined, "SCAN") {
		t.Errorf("plan %q, want a search by usage_ts", joined)
	}
}

// TestArmIsNullable (#282): a row outside a test holds NULL, the ledger's reads leave the mark out,
// and the insert of the release before the column works on the new database.
func TestArmIsNullable(t *testing.T) {
	s, _ := openTest(t)
	now := time.Unix(1_800_000_000, 0).UTC()
	must(t, s.InsertUsage(t.Context(), Usage{ID: "off", TS: now, Box: "sev", KeyID: "k1", Status: 200}))
	must(t, s.InsertUsage(t.Context(), Usage{ID: "on", TS: now, Box: "sev", KeyID: "k1", Status: 200, Arm: "b"}))
	_, err := s.db.ExecContext(t.Context(), `INSERT INTO usage(id,ts,box,key_id,model,prompt_tokens,completion_tokens,ttft_ms,duration_ms,status,test,media_kind,media_unit,media_qty,equivalent_tokens,
queue_ms,sent_ms,first_byte_ms,first_reasoning_ms,first_content_ms,last_byte_ms,streamed,agent_engine_sent_ms,agent_engine_first_byte_ms,box_fault,abandoned,work)
VALUES('older',?,'sev','k1','m',1,2,3,4,200,0,'','',NULL,NULL,0,0,1,1,1,2,0,NULL,NULL,0,0,'chat')`, now.Unix())
	must(t, err)
	var marks []string
	must(t, scanRows(t.Context(), s.db, scanString(&marks), `SELECT id||' '||COALESCE(arm,'NULL') FROM usage ORDER BY id`))
	if want := []string{"off NULL", "older NULL", "on b"}; !reflect.DeepEqual(marks, want) {
		t.Errorf("the marks are %q, want %q", marks, want)
	}
	rows, err := s.ListUsage(t.Context(), "sev")
	must(t, err)
	for _, u := range rows {
		if u.Arm != "" {
			t.Errorf("ListUsage reads the mark of row %s", u.ID)
		}
	}
}

// TestSwapSetting (#282): a setting changes only while it holds what the writer read, so the gateway
// and an admin command never write over each other.
func TestSwapSetting(t *testing.T) {
	s, _ := openTest(t)
	for _, tc := range []struct {
		was, value string
		done       bool
		holds      string
	}{{"", "one", true, "one"}, {"", "two", false, "one"}, {"one", "three", true, "three"}, {"one", "four", false, "three"}} {
		done, err := s.SwapSetting(t.Context(), "pool_trial", tc.was, tc.value)
		must(t, err)
		if got, err := s.Setting(t.Context(), "pool_trial"); err != nil || done != tc.done || got != tc.holds {
			t.Errorf("from %q to %q: done %v, holds %q (%v), want %v and %q", tc.was, tc.value, done, got, err, tc.done, tc.holds)
		}
	}
}

// TestEndTrialCall (#282): a failed try becomes the end of its call, and every other row stays.
func TestEndTrialCall(t *testing.T) {
	s, _ := openTest(t)
	now := time.Unix(1_800_000_000, 0).UTC()
	for id, arm := range map[string]string{"one": "a" + TrialTry, "two": "b" + TrialTry, "off": ""} {
		must(t, s.InsertUsage(t.Context(), Usage{ID: id, TS: now, Box: "sev", KeyID: "k1", Status: 502, Arm: arm}))
	}
	for _, id := range []string{"two", "off", "missing"} {
		must(t, s.EndTrialCall(t.Context(), id))
	}
	var marks []string
	must(t, scanRows(t.Context(), s.db, scanString(&marks), `SELECT id||' '||COALESCE(arm,'NULL') FROM usage ORDER BY id`))
	if want := []string{"off NULL", "one a-try", "two b"}; !reflect.DeepEqual(marks, want) {
		t.Errorf("the marks are %q, want %q", marks, want)
	}
}
