package store

import (
	"database/sql"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func openTest(t *testing.T) (*Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "ct.db")
	s, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s, path
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func kinds(evs []Event) []string {
	var out []string
	for _, e := range evs {
		out = append(out, e.Kind+" "+e.Box)
	}
	return out
}

// journal is every row of the events table, hidden or not, in id order, as "kind box".
func journal(t *testing.T, s *Store) []string {
	t.Helper()
	rows, err := s.db.QueryContext(t.Context(), `SELECT kind, box FROM events ORDER BY id`)
	must(t, err)
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var kind, box string
		must(t, rows.Scan(&kind, &box))
		out = append(out, kind+" "+box)
	}
	must(t, rows.Err())
	return out
}

// TestEventsJournal: the activity journal records a box going online when it had no open
// connection and offline when its last one closes, every usage row as a call at the time it
// finished, and every consumer key; ids rise in the order things happened. Activity hides test
// boxes, disabled boxes and key events, and pages by id.
func TestEventsJournal(t *testing.T) {
	s, _ := openTest(t)
	t0 := time.Date(2026, 12, 17, 3, 0, 0, 0, time.UTC)
	at := func(ms int) time.Time { return t0.Add(time.Duration(ms) * time.Millisecond) }
	for _, b := range []Box{{Name: "sevslaptop", Location: "Vancouver"}, {Name: "studio"}, {Name: "test-e2e"}, {Name: "bad-box"}} {
		b.CreatedAt = t0
		must(t, s.InsertBox(t.Context(), b))
	}

	c1, err := s.OpenConnection(t.Context(), "sevslaptop", at(1250)) // online
	must(t, err)
	c2, err := s.OpenConnection(t.Context(), "sevslaptop", at(2000)) // the agent reconnected before the old one closed: still online
	must(t, err)
	must(t, s.CloseConnection(t.Context(), c1, at(3000))) // the replaced connection closes: still online
	_, err = s.OpenConnection(t.Context(), "test-e2e", at(3500))
	must(t, err)
	bad, err := s.OpenConnection(t.Context(), "bad-box", at(3600))
	must(t, err)
	must(t, s.CloseConnection(t.Context(), bad, at(3700)))

	ok, err := s.InsertKeyLimited(t.Context(), Key{ID: "kc1", Label: "abcdef", Hash: "hc1", CreatedAt: at(4000), IP: "203.0.113.5"}, at(4000).Add(-time.Hour), 1)
	if err != nil || !ok {
		t.Fatalf("consumer key: %v %v", ok, err)
	}
	ok, err = s.InsertKeyLimited(t.Context(), Key{ID: "kc2", Label: "ghijkl", Hash: "hc2", CreatedAt: at(4100), IP: "203.0.113.5"}, at(4100).Add(-time.Hour), 1)
	if err != nil || ok {
		t.Fatalf("a refused key was inserted: %v %v", ok, err)
	}
	must(t, s.InsertKey(t.Context(), Key{ID: "ko", Label: "owner1", Hash: "ho", OwnerBox: "studio", CreatedAt: at(4200)})) // owner keys are not issued keys

	p, c, f := 10, 100, 500
	must(t, s.InsertUsage(t.Context(), Usage{ID: "u1", TS: at(5300), Box: "sevslaptop", KeyID: "kc1", Model: "qwen4:35b-a3b",
		PromptTokens: &p, CompletionTokens: &c, TTFTMS: &f, DurationMS: 2500, Status: 200}))
	must(t, s.InsertUsage(t.Context(), Usage{ID: "u2", TS: at(8000), Box: "test-e2e", KeyID: "kc1", Model: "m", DurationMS: 10, Status: 200, Test: true}))
	must(t, s.InsertUsage(t.Context(), Usage{ID: "u3", TS: at(9000), Box: "sevslaptop", KeyID: "kc1", Model: "qwen4:35b-a3b", DurationMS: 40, Status: 429}))
	must(t, s.InsertUsage(t.Context(), Usage{ID: "u4", TS: at(9100), Box: "bad-box", KeyID: "kc1", Model: "m", DurationMS: 40, Status: 200}))
	must(t, s.CloseConnection(t.Context(), c2, at(20000))) // the last connection closes: offline
	must(t, s.DisableBox(t.Context(), "bad-box"))

	// The journal holds every event, the key's included; Activity shows the visible boxes' only.
	if got, want := journal(t, s), []string{"box_online sevslaptop", "box_online test-e2e", "box_online bad-box", "box_offline bad-box",
		"key_issued ", "call sevslaptop", "call test-e2e", "call sevslaptop", "call bad-box", "box_offline sevslaptop"}; !slices.Equal(got, want) {
		t.Fatalf("journal %q, want %q", got, want)
	}
	evs, max, err := s.Activity(t.Context(), 0, 50, false, time.Time{})
	must(t, err)
	want := []string{"box_online sevslaptop", "call sevslaptop", "call sevslaptop", "box_offline sevslaptop"}
	if got := kinds(evs); !slices.Equal(got, want) {
		t.Fatalf("events %q, want %q", got, want)
	}
	for i := 1; i < len(evs); i++ {
		if evs[i].ID <= evs[i-1].ID || evs[i].TS.Before(evs[i-1].TS) {
			t.Fatalf("not in order: %+v then %+v", evs[i-1], evs[i])
		}
	}
	if last := evs[len(evs)-1].ID; max != last || last != 10 {
		t.Fatalf("max id %d, last shown %d; want both 10 (6 hidden among them)", max, last)
	}
	if e := evs[0]; !e.TS.Equal(at(1250)) || e.Location != "Vancouver" {
		t.Fatalf("online %+v", e)
	}
	call := evs[1]
	if !call.TS.Equal(at(7800)) || call.Model != "qwen4:35b-a3b" || call.Location != "Vancouver" || call.Status != 200 ||
		*call.PromptTokens != 10 || *call.CompletionTokens != 100 || *call.TTFTMS != 500 || call.DurationMS != 2500 {
		t.Fatalf("call (at the time it finished) %+v", call)
	}
	if e := evs[2]; e.Status != 429 || e.PromptTokens != nil || e.CompletionTokens != nil || e.TTFTMS != nil {
		t.Fatalf("refused call %+v", e)
	}
	if e := evs[3]; !e.TS.Equal(at(20000)) {
		t.Fatalf("offline %+v", e)
	}

	page, _, err := s.Activity(t.Context(), evs[0].ID, 2, false, time.Time{}) // the key's id lies between
	must(t, err)
	if len(page) != 2 || page[0].ID != evs[1].ID || page[1].ID != evs[2].ID {
		t.Fatalf("after %d limit 2: %+v", evs[0].ID, page)
	}
	newest, max2, err := s.Activity(t.Context(), 0, 2, true, time.Time{})
	must(t, err)
	if len(newest) != 2 || newest[0].ID != evs[2].ID || newest[1].ID != evs[3].ID || max2 != max {
		t.Fatalf("newest 2: %+v (max %d)", newest, max2)
	}
	if rest, _, err := s.Activity(t.Context(), max, 50, false, time.Time{}); err != nil || len(rest) != 0 {
		t.Fatalf("after the last id: %+v %v", rest, err)
	}
	// Online and offline events before boxSince are left out; calls are not.
	recent, max3, err := s.Activity(t.Context(), 0, 50, false, at(20000))
	must(t, err)
	if got := kinds(recent); !slices.Equal(got, want[1:]) || max3 != max {
		t.Fatalf("box events since the offline: %q (max %d), want %q", got, max3, want[1:])
	}
	recent, _, err = s.Activity(t.Context(), 0, 50, false, at(20001))
	must(t, err)
	if got := kinds(recent); !slices.Equal(got, want[1:3]) {
		t.Fatalf("box events since after the offline: %q, want %q", got, want[1:3])
	}
	if recent, _, err = s.Activity(t.Context(), 0, 1, true, at(20001)); err != nil || len(recent) != 1 || recent[0].ID != evs[2].ID {
		t.Fatalf("the newest since after the offline: %+v %v", recent, err)
	}
	// A hidden event at the tail: nothing to show, and max moves past it so a cursor can too.
	must(t, s.InsertUsage(t.Context(), Usage{ID: "u5", TS: at(21000), Box: "test-e2e", KeyID: "kc1", Model: "m", DurationMS: 10, Status: 200, Test: true}))
	if rest, m, err := s.Activity(t.Context(), max, 50, false, time.Time{}); err != nil || len(rest) != 0 || m != max+1 {
		t.Fatalf("after a hidden tail: %+v max %d %v, want none and %d", rest, m, err, max+1)
	}

	if n, err := s.CountEvents(t.Context(), EventKeyIssued, at(4000)); err != nil || n != 1 {
		t.Fatalf("keys issued since the first: %d %v", n, err)
	}
	if n, err := s.CountEvents(t.Context(), EventKeyIssued, at(4001)); err != nil || n != 0 {
		t.Fatalf("keys issued after it: %d %v", n, err)
	}

	// A gateway start closes the rows a previous run left open: one offline per box.
	_, err = s.OpenConnection(t.Context(), "studio", at(30000))
	must(t, err)
	_, err = s.OpenConnection(t.Context(), "studio", at(31000))
	must(t, err)
	must(t, s.CloseOpenConnections(t.Context(), at(40000)))
	evs, _, err = s.Activity(t.Context(), 0, 50, false, time.Time{})
	must(t, err)
	want = append(want, "box_online studio", "box_offline studio")
	if got := kinds(evs); !slices.Equal(got, want) {
		t.Fatalf("after restart %q, want %q", got, want)
	}

	// release-name deletes the box's connection history, so its online and offline events go;
	// its calls stay in the ledger and in the journal.
	must(t, s.ReleaseBox(t.Context(), "sevslaptop"))
	evs, _, err = s.Activity(t.Context(), 0, 50, false, time.Time{})
	must(t, err)
	want = []string{"call sevslaptop", "call sevslaptop", "box_online studio", "box_offline studio"}
	if got := kinds(evs); !slices.Equal(got, want) {
		t.Fatalf("after release %q, want %q", got, want)
	}
	if evs[0].Location != "" {
		t.Fatalf("a released box keeps no location: %+v", evs[0])
	}
	if n, err := s.CountEvents(t.Context(), EventKeyIssued, at(0)); err != nil || n != 1 {
		t.Fatalf("keys issued after release: %d %v", n, err)
	}
}

// TestEventsBackfill: a database from before the journal gets one, in time order, from its
// connections, usage rows and consumer keys, with the same online and offline rule as live rows.
func TestEventsBackfill(t *testing.T) {
	s, path := openTest(t)
	_ = s.Close()
	db, err := sql.Open("sqlite", path)
	must(t, err)
	t0 := int64(1_800_000_000)
	for _, q := range []string{
		`DROP TABLE events`,
		`INSERT INTO boxes(name,created_at) VALUES('sevslaptop',0),('test-e2e',0)`,
		// sevslaptop: online 10..40, a replacing connection 30..60 (no events at 30 and 40), online again 100..
		`INSERT INTO connections(box,connected_at,disconnected_at) VALUES('sevslaptop',?+10,?+40),('sevslaptop',?+30,?+60),
		 ('sevslaptop',?+100,NULL),('test-e2e',?+5,?+6)`,
		`INSERT INTO usage(id,ts,box,key_id,model,completion_tokens,duration_ms,status,test) VALUES
		 ('u1',?+20,'sevslaptop','k1','m',5,1500,200,0),('u2',?+21,'test-e2e','k1','m',5,100,200,1)`,
		`INSERT INTO keys(id,label,hash,owner_box,created_at) VALUES('k1','abcdef','h1','',?+15),('ko','owner1','h2','sevslaptop',?+1)`,
	} {
		var args []any
		for i := 0; i < 8; i++ {
			args = append(args, t0)
		}
		n := 0
		for _, ch := range q {
			if ch == '?' {
				n++
			}
		}
		_, err := db.ExecContext(t.Context(), q, args[:n]...)
		must(t, err)
	}
	_ = db.Close()

	s, err = Open(t.Context(), path)
	must(t, err)
	defer func() { _ = s.Close() }()
	if got, want := journal(t, s), []string{"box_online test-e2e", "box_offline test-e2e", "box_online sevslaptop", "key_issued ",
		"call test-e2e", "call sevslaptop", "box_offline sevslaptop", "box_online sevslaptop"}; !slices.Equal(got, want) {
		t.Fatalf("backfilled journal %q, want %q", got, want)
	}
	sec := func(n int64) time.Time { return time.Unix(t0+n, 0).UTC() }
	if n, err := s.CountEvents(t.Context(), EventKeyIssued, sec(15)); err != nil || n != 1 { // the consumer key; the owner key is not one
		t.Fatalf("keys issued since 15: %d %v", n, err)
	}
	evs, _, err := s.Activity(t.Context(), 0, 50, false, time.Time{})
	must(t, err)
	want := []string{"box_online sevslaptop", "call sevslaptop", "box_offline sevslaptop", "box_online sevslaptop"}
	if got := kinds(evs); !slices.Equal(got, want) {
		t.Fatalf("backfill %q, want %q", got, want)
	}
	for i, ts := range []time.Time{sec(10), sec(21).Add(500 * time.Millisecond), sec(60), sec(100)} {
		if !evs[i].TS.Equal(ts) {
			t.Errorf("event %d %s at %v, want %v", i, evs[i].Kind, evs[i].TS, ts)
		}
	}
	// Reopening backfills nothing twice.
	_ = s.Close()
	s, err = Open(t.Context(), path)
	must(t, err)
	again, _, err := s.Activity(t.Context(), 0, 50, false, time.Time{})
	must(t, err)
	if len(again) != len(evs) {
		t.Fatalf("reopen: %d events, want %d", len(again), len(evs))
	}
}

// TestBoxLocation: a box's declared location round-trips, and Confirm writes the enrollment's:
// given sets it, "" clears it, absent (nil) keeps it.
func TestBoxLocation(t *testing.T) {
	s, _ := openTest(t)
	now := time.Date(2026, 12, 17, 3, 0, 0, 0, time.UTC)
	must(t, s.InsertBox(t.Context(), Box{Name: "studio", Location: "North Vancouver", CreatedAt: now}))
	if b, err := s.GetBox(t.Context(), "studio"); err != nil || b.Location != "North Vancouver" {
		t.Fatalf("box %+v %v", b, err)
	}
	str := func(s string) *string { return &s }
	confirm := func(code string, loc *string, proof string) {
		t.Helper()
		must(t, s.InsertInvite(t.Context(), "inv-"+code, ""))
		must(t, s.InsertEnrollment(t.Context(), Enrollment{Code: code, Box: "sevslaptop", State: "waiting", ExpiresAt: now.Add(time.Hour),
			Invite: "inv-" + code, Location: loc, Proof: proof}))
		e, err := s.GetEnrollment(t.Context(), code)
		must(t, err)
		if (e.Location == nil) != (loc == nil) || (loc != nil && *e.Location != *loc) {
			t.Fatalf("enrollment location %v, want %v", e.Location, loc)
		}
		must(t, s.RedeemEnrollment(t.Context(), code, "rs", "ch", `{"Hostname":"h"}`, proof, now))
		_, _, err = s.ConfirmEnrollment(t.Context(), Confirm{Code: code, OwnerKey: Key{ID: "k-" + code, Hash: "h-" + code, CreatedAt: now},
			TokenUntil: now.Add(time.Hour), Now: now})
		must(t, err)
	}
	loc := func() string {
		t.Helper()
		b, err := s.GetBox(t.Context(), "sevslaptop")
		must(t, err)
		return b.Location
	}
	confirm("c1", str("Vancouver"), "")
	if got := loc(); got != "Vancouver" {
		t.Fatalf("new box: %q", got)
	}
	b, _ := s.GetBox(t.Context(), "sevslaptop")
	confirm("c2", nil, b.OwnerKeyID)
	if got := loc(); got != "Vancouver" {
		t.Fatalf("re-enrolled without a location: %q, want it kept", got)
	}
	confirm("c3", str("Burnaby"), b.OwnerKeyID)
	if got := loc(); got != "Burnaby" {
		t.Fatalf("re-enrolled with Burnaby: %q", got)
	}
	confirm("c4", str(""), b.OwnerKeyID)
	if got := loc(); got != "" {
		t.Fatalf("re-enrolled with an empty location: %q, want it cleared", got)
	}
	bs, err := s.ListBoxes(t.Context())
	must(t, err)
	if len(bs) != 2 || bs[0].Name != "sevslaptop" || bs[1].Location != "North Vancouver" {
		t.Fatalf("list %+v", bs)
	}
}

// TestQueriesUseIndexes: the dashboard's queries that select by time or id search an index; none
// reads the whole usage or events table, however long the ledger grows. TestRuleReadsUseIndexes
// holds the badge rules' reads to the same, and TestLifetimeTotalsReadNoLedger the lifetime totals.
func TestQueriesUseIndexes(t *testing.T) {
	s, _ := openTest(t)
	for _, tc := range []struct {
		name, query string
		args        []any
		want        string // the index the plan must search with
	}{
		{"today's totals", sqlTotalsSince, []any{1, 0}, "usage_ts"},
		{"keys issued today", sqlCountEvents, []any{EventKeyIssued, 1}, "events_kind_ts"},
		{"throughput", sqlServedSince, []any{EventCall, 1}, "events_kind_ts"},
		{"activity after", sqlActivity + `ASC LIMIT ?`, []any{1, 9, 1, 50}, "PRIMARY KEY"},
		{"activity newest", sqlActivity + `DESC LIMIT ?`, []any{0, 9, 1, 50}, "PRIMARY KEY"},
		{"a new call's place in the totals", addToTotals + `u.rowid=?` + mergeTotals, []any{1}, "SEARCH u USING INTEGER PRIMARY KEY"},
		{"a new box's totals", addToTotals + `u.box=? AND u.ts>=?` + mergeTotals, []any{"sevslaptop", 1}, "usage_box_ts"},
		{"one box's connections", sqlBoxConnStats, []any{1, "sevslaptop"}, "connections_box"},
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
		}, `EXPLAIN QUERY PLAN `+tc.query, tc.args...))
		joined := strings.Join(plan, "; ")
		if strings.Contains(joined, "SCAN usage") || strings.Contains(joined, "SCAN events") || strings.Contains(joined, "SCAN e ") ||
			!strings.Contains(joined, tc.want) {
			t.Errorf("%s: plan %q, want a search by %s", tc.name, joined, tc.want)
		}
	}
}
