package store

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

// TestFirstMediaCall: FirstMediaCall gives when a box's first counted call of a media kind
// finished, to the millisecond, and nil when it has none. The owner's calls, test rows, refused
// calls, chats, calls of another kind and an earlier holder's calls count for nothing. A call that
// started first and finished last is second.
func TestFirstMediaCall(t *testing.T) {
	s, _ := openTest(t)
	ctx := t.Context()
	t0 := time.Date(2026, 12, 16, 20, 0, 0, 0, time.UTC)
	must(t, s.InsertBox(ctx, Box{Name: "studio", OwnerKeyID: "k-owner", CreatedAt: t0}))
	must(t, s.InsertKey(ctx, Key{ID: "k-old-owner", Hash: "h", OwnerBox: "studio", CreatedAt: t0}))
	add := func(id, box, key, kind string, at time.Time, durMS, status int, test bool) {
		t.Helper()
		must(t, s.InsertUsage(ctx, Usage{ID: id, TS: at, Box: box, KeyID: key, DurationMS: durMS, Status: status, Test: test, MediaKind: kind}))
	}
	add("owner", "studio", "k-owner", MediaKindImage, t0.Add(time.Second), 10, 200, false)
	add("old-owner", "studio", "k-old-owner", MediaKindImage, t0.Add(time.Second), 10, 200, false)
	add("test", "studio", "k1", MediaKindImage, t0.Add(2*time.Second), 10, 200, true)
	add("refused", "studio", "k1", MediaKindImage, t0.Add(3*time.Second), 10, 503, false)
	add("chat", "studio", "k1", "", t0.Add(4*time.Second), 10, 200, false)
	add("earlier", "studio", "k1", MediaKindImage, t0.Add(-time.Hour), 10, 200, false)
	add("elsewhere", "other", "k1", MediaKindImage, t0.Add(5*time.Second), 10, 200, false)
	add("speech", "studio", "k1", MediaKindSpeech, t0.Add(6*time.Second), 10, 200, false)
	at, err := s.FirstMediaCall(ctx, "studio", MediaKindImage)
	must(t, err)
	if at != nil {
		t.Fatalf("before a counted image: %v, want none", at)
	}
	add("long", "studio", "k1", MediaKindImage, t0.Add(10*time.Second), 60_000, 200, false)
	add("short", "studio", "k1", MediaKindImage, t0.Add(20*time.Second+900*time.Millisecond), 250, 200, false)
	for kind, want := range map[string]time.Time{
		MediaKindImage:  t0.Add(21*time.Second + 150*time.Millisecond),
		MediaKindSpeech: t0.Add(6*time.Second + 10*time.Millisecond),
	} {
		at, err := s.FirstMediaCall(ctx, "studio", kind)
		must(t, err)
		if at == nil || !at.Equal(want) {
			t.Errorf("first %s call %v, want %v", kind, at, want)
		}
	}
	if at, err := s.FirstMediaCall(ctx, "studio", MediaKindVideo); err != nil || at != nil {
		t.Errorf("first video %v %v, want none", at, err)
	}
}

// TestRuleReadsUseIndexes: the badge rules read after every served call, on the store's one
// connection. A box's media calls come from an index that holds media rows alone, and a referred
// box's first counted call from the journal in the order calls finished, so neither walks a
// ledger. A database from before the media index gets it when it opens.
func TestRuleReadsUseIndexes(t *testing.T) {
	s, path := openTest(t)
	plan := func(query string, args ...any) string {
		t.Helper()
		var out []string
		must(t, scanRows(t.Context(), s.db, func(rows *sql.Rows) error {
			var id, parent, unused int
			var detail string
			if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
				return err
			}
			out = append(out, detail)
			return nil
		}, `EXPLAIN QUERY PLAN `+query, args...))
		return strings.Join(out, "\n")
	}
	check := func() {
		t.Helper()
		media := plan(sqlFirstMediaCall, "studio", MediaKindImage)
		if !strings.Contains(media, "usage_box_media (box=? AND media_kind=?)") || !strings.Contains(media, "events_box_kind_ts (box=? AND kind=? AND ts>? AND ts<?)") {
			t.Errorf("the media read's plan:\n%s", media)
		}
		refs := plan(sqlActivatedReferrals, "studio")
		if !strings.Contains(refs, "events_box_kind_ts (box=? AND kind=?)") || strings.Contains(refs, "SCAN e") || strings.Contains(refs, "SCAN u") {
			t.Errorf("the referral read's plan:\n%s", refs)
		}
	}
	check()
	if _, err := s.db.ExecContext(t.Context(), `DROP INDEX usage_box_media`); err != nil {
		t.Fatal(err)
	}
	must(t, s.Close())
	var err error
	s, err = Open(t.Context(), path)
	must(t, err)
	defer func() { _ = s.Close() }()
	check()
}

// TestRuleReadTimes prints how long each rule's read holds the store on a large ledger. It runs
// when CT_LEDGER_ROWS gives the number of rows.
func TestRuleReadTimes(t *testing.T) {
	var n int
	if _, err := fmt.Sscan(os.Getenv("CT_LEDGER_ROWS"), &n); err != nil {
		t.Skip("set CT_LEDGER_ROWS to a number of ledger rows to time the rules' reads")
	}
	s, path := openTest(t)
	ctx := t.Context()
	t0 := time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := s.db.ExecContext(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	must(t, s.InsertBox(ctx, Box{Name: "referrer", OwnerKeyID: "k-r", CreatedAt: t0}))
	must(t, s.InsertBox(ctx, Box{Name: "busy", OwnerKeyID: "k-busy", CreatedAt: t0, ReferredBy: "referrer"}))
	must(t, s.InsertBox(ctx, Box{Name: "own", OwnerKeyID: "k-own", CreatedAt: t0}))
	// Half the rows are chats other people sent to busy; half are chats own's owner sent to it.
	exec(`WITH RECURSIVE c(i) AS (SELECT 0 UNION ALL SELECT i+1 FROM c WHERE i<?-1)
INSERT INTO usage(id,ts,box,key_id,model,duration_ms,status) SELECT 'u'||i, ?+i, CASE i%2 WHEN 0 THEN 'busy' ELSE 'own' END,
CASE i%2 WHEN 0 THEN 'k-c' ELSE 'k-own' END, 'm', 1500, 200 FROM c`, n, t0.Unix())
	exec(`INSERT INTO events(ts,kind,box,ref) SELECT ts*1000+duration_ms,'call',box,id FROM usage`)
	timed := func(what string, f func(context.Context) error) {
		t.Helper()
		start := time.Now()
		for range 5 {
			must(t, f(ctx))
		}
		t.Logf("%d rows: %-52s %v", n, what, time.Since(start)/5)
	}
	timed("first video, on a box with none", func(ctx context.Context) error { _, err := s.FirstMediaCall(ctx, "busy", MediaKindVideo); return err })
	timed("activated referrals, one busy friend", func(ctx context.Context) error { _, _, err := s.ActivatedReferrals(ctx, "referrer", 3); return err })
	timed("1,000th call, met", func(ctx context.Context) error { _, _, _, err := s.CountedCalls(ctx, "busy", 1000); return err })
	timed("1,000th call, on a box its owner alone calls", func(ctx context.Context) error { _, _, _, err := s.CountedCalls(ctx, "own", 1000); return err })
	exec(`DROP INDEX IF EXISTS usage_box_media`)
	must(t, s.Close())
	start := time.Now()
	again, err := Open(ctx, path)
	must(t, err)
	t.Logf("%d rows: %-52s %v", n, "the first open, which makes the media index", time.Since(start))
	must(t, again.Close())
}
