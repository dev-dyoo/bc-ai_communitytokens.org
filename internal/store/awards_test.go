package store

import (
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// badgeJournal is every badge_awarded row of the journal in id order, as "box badge ts".
func badgeJournal(t *testing.T, s *Store) []string {
	t.Helper()
	var out []string
	must(t, scanRows(t.Context(), s.db, func(rows *sql.Rows) error {
		var box, ref string
		var ms int64
		if err := rows.Scan(&box, &ref, &ms); err != nil {
			return err
		}
		out = append(out, box+" "+ref+" "+time.UnixMilli(ms).UTC().Format(time.RFC3339Nano))
		return nil
	}, `SELECT box, ref, ts FROM events WHERE kind=? ORDER BY id`, EventBadgeAwarded))
	return out
}

func awardIDs(as []Award) []string {
	var out []string
	for _, a := range as {
		out = append(out, a.Badge)
	}
	return out
}

// TestAwardIdempotent: an award inserts once. A second award of the same badge to the same box,
// from the rules or from an admin, changes nothing and reports false; so do two at once. A rule
// award leaves a revoked row revoked; an admin award restores a revoked admin badge.
func TestAwardIdempotent(t *testing.T) {
	s, _ := openTest(t)
	t0 := time.Date(2026, 12, 16, 20, 0, 0, 250_000_000, time.UTC)
	must(t, s.InsertBox(t.Context(), Box{Name: "sevslaptop", CreatedAt: t0}))
	first := Award{Box: "sevslaptop", Badge: "compute-provider", AwardedAt: t0, Source: SourceRule}
	if ok, err := s.Award(t.Context(), first); err != nil || !ok {
		t.Fatalf("first award: %v %v", ok, err)
	}
	later := first
	later.AwardedAt = t0.Add(time.Hour)
	if ok, err := s.Award(t.Context(), later); err != nil || ok {
		t.Fatalf("second award: %v %v, want false", ok, err)
	}
	as, err := s.Awards(t.Context(), "sevslaptop")
	must(t, err)
	if len(as) != 1 || !as[0].AwardedAt.Equal(t0) || as[0].Source != SourceRule || as[0].RevokedAt != nil {
		t.Fatalf("awards %+v, want the first only, at %v", as, t0)
	}

	// Two awards at once: one inserts.
	var wg sync.WaitGroup
	results := make([]bool, 8)
	for i := range results {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ok, err := s.Award(t.Context(), Award{Box: "sevslaptop", Badge: "gpu-contributor", AwardedAt: t0, Source: SourceRule})
			if err != nil {
				t.Error(err)
			}
			results[i] = ok
		}()
	}
	wg.Wait()
	if n := len(slices.DeleteFunc(slices.Clone(results), func(ok bool) bool { return !ok })); n != 1 {
		t.Fatalf("%d of %d concurrent awards inserted, want 1", n, len(results))
	}

	// A revoked rule badge stays revoked whatever awards it again.
	must(t, s.Revoke(t.Context(), "sevslaptop", "compute-provider", t0.Add(2*time.Hour)))
	for _, src := range []string{SourceRule, SourceAdmin} {
		if ok, err := s.Award(t.Context(), Award{Box: "sevslaptop", Badge: "compute-provider", AwardedAt: t0.Add(3 * time.Hour), Source: src}); err != nil || ok {
			t.Fatalf("%s award of a revoked rule badge: %v %v, want false", src, ok, err)
		}
	}
	// An admin badge: granted, granted again (no change), revoked, then restored by an admin award.
	admin := Award{Box: "sevslaptop", Badge: "eow-founder", AwardedAt: t0.Add(4 * time.Hour), Source: SourceAdmin, Note: "first producer"}
	if ok, err := s.Award(t.Context(), admin); err != nil || !ok {
		t.Fatalf("admin award: %v %v", ok, err)
	}
	if ok, err := s.Award(t.Context(), admin); err != nil || ok {
		t.Fatalf("admin award again: %v %v, want false", ok, err)
	}
	must(t, s.Revoke(t.Context(), "sevslaptop", "eow-founder", t0.Add(5*time.Hour)))
	if ok, err := s.Award(t.Context(), Award{Box: "sevslaptop", Badge: "eow-founder", AwardedAt: t0.Add(6 * time.Hour), Source: SourceRule}); err != nil || ok {
		t.Fatalf("a rule award restored an admin badge: %v %v", ok, err)
	}
	restored := Award{Box: "sevslaptop", Badge: "eow-founder", AwardedAt: t0.Add(7 * time.Hour), Source: SourceAdmin, Note: "restored"}
	if ok, err := s.Award(t.Context(), restored); err != nil || !ok {
		t.Fatalf("admin award of a revoked admin badge: %v %v, want true", ok, err)
	}
	as, err = s.Awards(t.Context(), "sevslaptop")
	must(t, err)
	if got := awardIDs(as); !slices.Equal(got, []string{"gpu-contributor", "eow-founder"}) {
		t.Fatalf("live awards %q", got)
	}
	if a := as[1]; !a.AwardedAt.Equal(restored.AwardedAt) || a.Note != "restored" || a.RevokedAt != nil {
		t.Fatalf("restored %+v", a)
	}
	rows, err := s.AwardRows(t.Context(), "sevslaptop")
	must(t, err)
	if got := awardIDs(rows); !slices.Equal(got, []string{"compute-provider", "gpu-contributor", "eow-founder"}) {
		t.Fatalf("every row %q", got)
	}
	if r := rows[0]; r.RevokedAt == nil || !r.RevokedAt.Equal(t0.Add(2*time.Hour)) {
		t.Fatalf("revoked row %+v", r)
	}
	if err := s.Revoke(t.Context(), "sevslaptop", "compute-provider", t0.Add(8*time.Hour)); !errors.Is(err, ErrNoRows) {
		t.Fatalf("revoking a revoked badge: %v, want ErrNoRows", err)
	}
	if err := s.Revoke(t.Context(), "sevslaptop", "network-node", t0.Add(8*time.Hour)); !errors.Is(err, ErrNoRows) {
		t.Fatalf("revoking a badge never awarded: %v, want ErrNoRows", err)
	}
	if _, err := s.Award(t.Context(), Award{Box: "sevslaptop", Badge: "x", AwardedAt: t0, Source: "manual"}); err == nil {
		t.Fatal("a source other than rule or admin was stored")
	}
}

// TestBadgeEvent: each award writes one badge_awarded event, at its awarded_at to the millisecond,
// in the same transaction; an award that changes nothing writes none. A revoke takes the event out
// of the journal and a restore writes a new one. AwardsAll gives every box's live awards in award
// order. Activity serves badge events with the badge id, in id order, under the window that box
// events keep, and hides a test box's and a disabled box's.
func TestBadgeEvent(t *testing.T) {
	s, _ := openTest(t)
	t0 := time.Date(2026, 12, 17, 3, 0, 0, 0, time.UTC)
	at := func(ms int) time.Time { return t0.Add(time.Duration(ms) * time.Millisecond) }
	for _, b := range []string{"sevslaptop", "studio"} {
		must(t, s.InsertBox(t.Context(), Box{Name: b, CreatedAt: t0}))
	}
	for _, a := range []Award{
		{Box: "sevslaptop", Badge: "compute-provider", AwardedAt: at(1500), Source: SourceRule},
		{Box: "sevslaptop", Badge: "genesis-member", AwardedAt: at(0), Source: SourceRule}, // found later, met earlier
		{Box: "studio", Badge: "gpu-contributor", AwardedAt: at(2250), Source: SourceRule},
		{Box: "sevslaptop", Badge: "eow-founder", AwardedAt: at(9000), Source: SourceAdmin},
	} {
		if ok, err := s.Award(t.Context(), a); err != nil || !ok {
			t.Fatalf("award %+v: %v %v", a, ok, err)
		}
	}
	if ok, _ := s.Award(t.Context(), Award{Box: "studio", Badge: "gpu-contributor", AwardedAt: at(5000), Source: SourceRule}); ok {
		t.Fatal("a repeated award inserted")
	}
	want := []string{
		"sevslaptop compute-provider 2026-12-17T03:00:01.5Z",
		"sevslaptop genesis-member 2026-12-17T03:00:00Z",
		"studio gpu-contributor 2026-12-17T03:00:02.25Z",
		"sevslaptop eow-founder 2026-12-17T03:00:09Z",
	}
	if got := badgeJournal(t, s); !slices.Equal(got, want) {
		t.Fatalf("journal %q, want %q", got, want)
	}
	all, err := s.AwardsAll(t.Context())
	must(t, err)
	if len(all) != 2 || !slices.Equal(awardIDs(all["sevslaptop"]), []string{"genesis-member", "compute-provider", "eow-founder"}) ||
		!slices.Equal(awardIDs(all["studio"]), []string{"gpu-contributor"}) {
		t.Fatalf("all awards %+v", all)
	}

	must(t, s.Revoke(t.Context(), "sevslaptop", "eow-founder", at(10000)))
	if got := badgeJournal(t, s); !slices.Equal(got, want[:3]) {
		t.Fatalf("after the revoke %q, want %q", got, want[:3])
	}
	all, err = s.AwardsAll(t.Context())
	must(t, err)
	if !slices.Equal(awardIDs(all["sevslaptop"]), []string{"genesis-member", "compute-provider"}) {
		t.Fatalf("revoked award listed: %+v", all["sevslaptop"])
	}
	if ok, err := s.Award(t.Context(), Award{Box: "sevslaptop", Badge: "eow-founder", AwardedAt: at(11000), Source: SourceAdmin}); err != nil || !ok {
		t.Fatalf("restore: %v %v", ok, err)
	}
	if got := badgeJournal(t, s); !slices.Equal(got, append(want[:3:3], "sevslaptop eow-founder 2026-12-17T03:00:11Z")) {
		t.Fatalf("after the restore %q", got)
	}

	// Four awards and the restore; the revoked award's event is gone.
	shown := func(evs []Event) []string {
		var out []string
		for _, e := range evs {
			out = append(out, fmt.Sprintf("%d %s %s %s %s", e.ID, e.Kind, e.Box, e.Badge, e.TS.Format(time.RFC3339Nano)))
		}
		return out
	}
	evs, max, err := s.Activity(t.Context(), 0, 50, false, time.Time{})
	must(t, err)
	wantShown := []string{
		"1 badge_awarded sevslaptop compute-provider 2026-12-17T03:00:01.5Z",
		"2 badge_awarded sevslaptop genesis-member 2026-12-17T03:00:00Z",
		"3 badge_awarded studio gpu-contributor 2026-12-17T03:00:02.25Z",
		"5 badge_awarded sevslaptop eow-founder 2026-12-17T03:00:11Z",
	}
	if got := shown(evs); !slices.Equal(got, wantShown) || max != 5 {
		t.Fatalf("activity %q (max %d), want %q and the cursor at 5", got, max, wantShown)
	}
	// Under the window box events keep: an award from before boxSince is left out, one at it stays.
	evs, max, err = s.Activity(t.Context(), 0, 50, false, at(1500))
	must(t, err)
	if got := shown(evs); !slices.Equal(got, []string{wantShown[0], wantShown[2], wantShown[3]}) || max != 5 {
		t.Fatalf("activity since 1.5 s %q (max %d)", got, max)
	}
	evs, _, err = s.Activity(t.Context(), 0, 50, false, at(1501))
	must(t, err)
	if got := shown(evs); !slices.Equal(got, wantShown[2:]) {
		t.Fatalf("activity since 1.501 s %q", got)
	}
	// A test box's awards and a disabled box's are hidden; the cursor moves past them.
	must(t, s.InsertBox(t.Context(), Box{Name: "test-e2e", CreatedAt: t0}))
	if _, err := s.Award(t.Context(), Award{Box: "test-e2e", Badge: "gpu-contributor", AwardedAt: at(12000), Source: SourceRule}); err != nil {
		t.Fatal(err)
	}
	must(t, s.DisableBox(t.Context(), "studio"))
	evs, max, err = s.Activity(t.Context(), 0, 50, false, time.Time{})
	must(t, err)
	if got := shown(evs); !slices.Equal(got, []string{wantShown[0], wantShown[1], wantShown[3]}) || max != 6 {
		t.Fatalf("activity with a test box and a disabled box %q (max %d)", got, max)
	}
}

// TestReleaseDropsAwardRows: ReleaseBox deletes the box's awards, revoked rows included, and their
// events; another box's stay.
func TestReleaseDropsAwardRows(t *testing.T) {
	s, _ := openTest(t)
	t0 := time.Date(2026, 12, 17, 3, 0, 0, 0, time.UTC)
	for _, b := range []string{"sevslaptop", "studio"} {
		must(t, s.InsertBox(t.Context(), Box{Name: b, CreatedAt: t0}))
		for _, id := range []string{"compute-provider", "gpu-contributor"} {
			if _, err := s.Award(t.Context(), Award{Box: b, Badge: id, AwardedAt: t0, Source: SourceRule}); err != nil {
				t.Fatal(err)
			}
		}
	}
	must(t, s.Revoke(t.Context(), "sevslaptop", "gpu-contributor", t0.Add(time.Minute)))
	must(t, s.ReleaseBox(t.Context(), "sevslaptop"))
	if rows, err := s.AwardRows(t.Context(), "sevslaptop"); err != nil || len(rows) != 0 {
		t.Fatalf("released box's award rows %+v %v", rows, err)
	}
	if got := badgeJournal(t, s); !slices.Equal(got, []string{"studio compute-provider 2026-12-17T03:00:00Z", "studio gpu-contributor 2026-12-17T03:00:00Z"}) {
		t.Fatalf("journal after release %q", got)
	}
	// A new box under the name starts with none, and earns afresh.
	must(t, s.InsertBox(t.Context(), Box{Name: "sevslaptop", CreatedAt: t0.Add(time.Hour)}))
	if ok, err := s.Award(t.Context(), Award{Box: "sevslaptop", Badge: "gpu-contributor", AwardedAt: t0.Add(time.Hour), Source: SourceRule}); err != nil || !ok {
		t.Fatalf("the new box's award: %v %v", ok, err)
	}
}

// TestBadgeEventsMigration: a journal from before badge events gets a table whose kinds include
// badge_awarded, with every row, its id and its indexes kept, events_box_kind_ts added, and ids
// that go on rising from the highest ever given, a deleted tail's included. Opening again changes
// nothing. A journal whose kinds include badge_awarded but which lacks events_box_kind_ts gets it.
func TestBadgeEventsMigration(t *testing.T) {
	s, path := openTest(t)
	_ = s.Close()
	db, err := sql.Open("sqlite", path)
	must(t, err)
	for _, q := range []string{
		`DROP TABLE events`,
		`DROP TABLE badge_awards`,
		`CREATE TABLE events (
  id INTEGER PRIMARY KEY AUTOINCREMENT, ts INTEGER NOT NULL,
  kind TEXT NOT NULL CHECK (kind IN ('box_online','box_offline','call','key_issued')),
  box TEXT NOT NULL DEFAULT '', ref TEXT NOT NULL DEFAULT '')`,
		`CREATE INDEX events_kind_ts ON events(kind, ts)`,
		`INSERT INTO events(id,ts,kind,box,ref) VALUES (1,1000,'box_online','sevslaptop',''),(2,2000,'call','sevslaptop','u1'),
		 (5,5000,'box_offline','sevslaptop','')`,
		`UPDATE sqlite_sequence SET seq=9 WHERE name='events'`, // ids 6 to 9 were given and deleted (release-name)
		`INSERT INTO boxes(name,created_at) VALUES('sevslaptop',0)`,
	} {
		if _, err := db.ExecContext(t.Context(), q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	_ = db.Close()

	wantIndexes := func(s *Store) {
		t.Helper()
		var idx []string
		must(t, scanRows(t.Context(), s.db, scanString(&idx), `SELECT name FROM sqlite_master WHERE type='index' AND tbl_name='events' ORDER BY name`))
		if !slices.Equal(idx, []string{"events_box_kind_ts", "events_kind_ts"}) {
			t.Fatalf("indexes %q", idx)
		}
	}
	for range 2 {
		s, err = Open(t.Context(), path)
		must(t, err)
		var ddl string
		must(t, s.db.QueryRowContext(t.Context(), `SELECT sql FROM sqlite_master WHERE type='table' AND name='events'`).Scan(&ddl))
		if !strings.Contains(ddl, "'badge_awarded'") {
			t.Fatalf("events table %s", ddl)
		}
		wantIndexes(s)
		var ids []string
		must(t, scanRows(t.Context(), s.db, scanString(&ids), `SELECT id||' '||kind FROM events WHERE kind<>'badge_awarded' ORDER BY id`))
		if !slices.Equal(ids, []string{"1 box_online", "2 call", "5 box_offline"}) {
			t.Fatalf("rows %q", ids)
		}
		_ = s.Close()
	}
	db, err = sql.Open("sqlite", path)
	must(t, err)
	if _, err := db.ExecContext(t.Context(), `DROP INDEX events_box_kind_ts`); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()
	s, err = Open(t.Context(), path)
	must(t, err)
	defer func() { _ = s.Close() }()
	wantIndexes(s)
	if ok, err := s.Award(t.Context(), Award{Box: "sevslaptop", Badge: "network-node", AwardedAt: time.UnixMilli(6000), Source: SourceRule}); err != nil || !ok {
		t.Fatalf("award after the migration: %v %v", ok, err)
	}
	var id int64
	must(t, s.db.QueryRowContext(t.Context(), `SELECT id FROM events WHERE kind='badge_awarded'`).Scan(&id))
	if id != 10 {
		t.Fatalf("the first badge event has id %d, want 10, above every id given before", id)
	}
}

// TestNetworkOnlineSeconds: OnlineSeconds sums a box's connection durations, an open one counted to
// now, and gives the moment the sum reached the threshold: while two connections overlap, the sum
// grows twice as fast.
func TestNetworkOnlineSeconds(t *testing.T) {
	s, _ := openTest(t)
	t0 := time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)
	h := func(n float64) time.Time { return t0.Add(time.Duration(n * float64(time.Hour))) }
	must(t, s.InsertBox(t.Context(), Box{Name: "sevslaptop", CreatedAt: t0}))
	conn := func(on, off time.Time) {
		id, err := s.OpenConnection(t.Context(), "sevslaptop", on)
		must(t, err)
		if !off.IsZero() {
			must(t, s.CloseConnection(t.Context(), id, off))
		}
	}
	if secs, at, err := s.OnlineSeconds(t.Context(), "sevslaptop", time.Hour, h(1)); err != nil || secs != 0 || at != nil {
		t.Fatalf("no connections: %v %v %v", secs, at, err)
	}
	conn(h(0), h(10))        // 10 h
	conn(h(9), h(12))        // 3 h, 1 h of it beside the first
	conn(h(20), h(30))       // 10 h
	conn(h(40), time.Time{}) // open
	for _, tc := range []struct {
		threshold time.Duration
		now       time.Time
		secs      float64
		at        time.Time // zero: not reached
	}{
		{5 * time.Hour, h(41), 24 * 3600, h(5)},
		{11 * time.Hour, h(41), 24 * 3600, h(10)}, // 9 h alone, then 1 h at double speed
		{13 * time.Hour, h(41), 24 * 3600, h(12)}, // 13 h exactly at the end of the second connection
		{23 * time.Hour, h(41), 24 * 3600, h(30)},
		{24 * time.Hour, h(41), 24 * 3600, h(41)},
		{25 * time.Hour, h(41), 24 * 3600, time.Time{}},
		{25 * time.Hour, h(42.5), 25.5 * 3600, h(42)},
	} {
		secs, at, err := s.OnlineSeconds(t.Context(), "sevslaptop", tc.threshold, tc.now)
		must(t, err)
		if secs != tc.secs || (at == nil) != tc.at.IsZero() || (at != nil && !at.Equal(tc.at)) {
			t.Errorf("threshold %v at %v: %v s, reached %v; want %v s, reached %v", tc.threshold, tc.now, secs, at, tc.secs, tc.at)
		}
	}
}

// TestOnlineSpans: a box's connections come back as the periods it was connected, oldest first, with
// the ones that overlap or touch joined, and an open one ending now. A row that ends before it starts
// and one that starts after now are left out, and another box's rows never show.
func TestOnlineSpans(t *testing.T) {
	s, _ := openTest(t)
	t0 := time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)
	h := func(n int) time.Time { return t0.Add(time.Duration(n) * time.Hour) }
	conn := func(box string, on, off time.Time) {
		id, err := s.OpenConnection(t.Context(), box, on)
		must(t, err)
		if !off.IsZero() {
			must(t, s.CloseConnection(t.Context(), id, off))
		}
	}
	for _, box := range []string{"sevslaptop", "studio"} {
		must(t, s.InsertBox(t.Context(), Box{Name: box, TokenHash: box, CreatedAt: t0}))
	}
	if got, err := s.OnlineSpans(t.Context(), "sevslaptop", h(1)); err != nil || len(got) != 0 {
		t.Fatalf("no connections: %v %v", got, err)
	}
	conn("studio", h(0), h(90))
	conn("sevslaptop", h(0), h(10))
	conn("sevslaptop", h(2), h(4))   // inside the first
	conn("sevslaptop", h(9), h(12))  // runs past it
	conn("sevslaptop", h(12), h(13)) // starts as that one ends
	conn("sevslaptop", h(20), h(19)) // the clock went back
	conn("sevslaptop", h(30), h(31)) // on its own
	conn("sevslaptop", h(40), time.Time{})
	conn("sevslaptop", h(60), time.Time{})
	want := []Span{{h(0), h(13)}, {h(30), h(31)}, {h(40), h(50)}}
	if got, err := s.OnlineSpans(t.Context(), "sevslaptop", h(50)); err != nil || !slices.Equal(got, want) {
		t.Errorf("OnlineSpans: %v %v, want %v", got, err, want)
	}
}

// TestAwardEoWMember: EoW Member is awarded, revoked and restored like any badge the manifest lists.
func TestAwardEoWMember(t *testing.T) {
	s, _ := openTest(t)
	t0 := time.Date(2026, 12, 17, 3, 0, 0, 0, time.UTC)
	must(t, s.InsertBox(t.Context(), Box{Name: "sevslaptop", CreatedAt: t0}))
	a := Award{Box: "sevslaptop", Badge: "eow-member", AwardedAt: t0.Add(time.Hour), Source: SourceAdmin, Note: "joined"}
	if ok, err := s.Award(t.Context(), a); err != nil || !ok {
		t.Fatalf("award: %v, %v", ok, err)
	}
	must(t, s.Revoke(t.Context(), "sevslaptop", "eow-member", t0.Add(2*time.Hour)))
	if as, err := s.Awards(t.Context(), "sevslaptop"); err != nil || len(as) != 0 {
		t.Errorf("after the revoke: %v, %v", as, err)
	}
	a.AwardedAt, a.Note = t0.Add(3*time.Hour), "restored"
	if ok, err := s.Award(t.Context(), a); err != nil || !ok {
		t.Fatalf("restore: %v, %v", ok, err)
	}
	if as, err := s.Awards(t.Context(), "sevslaptop"); err != nil || awardIDs(as)[0] != "eow-member" {
		t.Errorf("after the restore: %v, %v", as, err)
	}
}
