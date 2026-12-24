package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestStoreMigratesAndInserts(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ct.db")
	s, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1_800_000_000, 0).UTC()
	box := Box{Name: "sevs-mac", DisplayName: "Sev's Mac", Description: "home box", OwnerKeyID: "k1",
		TokenHash: "th", MachineID: "m1", CardJSON: `{"Hostname":"x"}`, CreatedAt: now}
	if err := s.InsertBox(t.Context(), box); err != nil {
		t.Fatal(err)
	}
	// Created now, so the reopen below keeps its address: Open blanks those older than KeyRateWindow.
	key := Key{ID: "k1", Label: "owner", Hash: "kh", OwnerBox: "sevs-mac", CreatedAt: time.Now().Truncate(time.Second).UTC(),
		IP: "203.0.113.9"}
	if err := s.InsertKey(t.Context(), key); err != nil {
		t.Fatal(err)
	}
	u := Usage{ID: "u1", TS: now, Box: "sevs-mac", KeyID: "k1", Model: "qwen2.5:0.5b",
		DurationMS: 1200, Status: 200, Test: true}
	if err := s.InsertUsage(t.Context(), u); err != nil {
		t.Fatal(err)
	}
	u2 := u
	u2.ID, u2.Test = "u2", false
	p, c, f := 11, 22, 330
	u2.PromptTokens, u2.CompletionTokens, u2.TTFTMS = &p, &c, &f
	if err := s.InsertUsage(t.Context(), u2); err != nil {
		t.Fatal(err)
	}
	_ = s.Close()

	// reopen: migrations are idempotent and data persists
	s, err = Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	gb, err := s.GetBox(t.Context(), "sevs-mac")
	if err != nil || gb != box {
		t.Fatalf("box %+v err %v", gb, err)
	}
	gk, err := s.GetKey(t.Context(), "k1")
	if err != nil || gk != key {
		t.Fatalf("key %+v err %v", gk, err)
	}
	us, err := s.ListUsage(t.Context(), "sevs-mac")
	if err != nil || len(us) != 2 {
		t.Fatalf("usage %+v err %v", us, err)
	}
	g1 := us[0]
	if g1.ID != "u1" || g1.PromptTokens != nil || g1.CompletionTokens != nil || g1.TTFTMS != nil || !g1.Test {
		t.Fatalf("NULLs not preserved: %+v", g1)
	}
	g2 := us[1]
	if g2.Test || g2.PromptTokens == nil || *g2.PromptTokens != 11 || *g2.CompletionTokens != 22 || *g2.TTFTMS != 330 {
		t.Fatalf("values lost: %+v", g2)
	}
	var mode string
	if err := s.db.QueryRowContext(t.Context(), "PRAGMA journal_mode").Scan(&mode); err != nil || mode != "wal" {
		t.Fatalf("journal mode %q err %v", mode, err)
	}
}

// TestOpenMigratesInOneCommit checks that Open makes a fresh database in one transaction: the
// write-ahead log then holds each page once. A commit per statement writes the schema pages
// again for every table and column, and a test package that opens a fresh database per test
// pays for each write under -race.
func TestOpenMigratesInOneCommit(t *testing.T) {
	s, err := Open(t.Context(), filepath.Join(t.TempDir(), "ct.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	var pages, busy, frames, moved int
	if err := s.db.QueryRowContext(t.Context(), "PRAGMA page_count").Scan(&pages); err != nil {
		t.Fatal(err)
	}
	if err := s.db.QueryRowContext(t.Context(), "PRAGMA wal_checkpoint(PASSIVE)").Scan(&busy, &frames, &moved); err != nil {
		t.Fatal(err)
	}
	if frames > pages {
		t.Fatalf("the log holds %d frames for a database of %d pages; want at most one frame a page", frames, pages)
	}
}

// TestSchemaHoldsAddedColumns checks that schema makes every column of addedColumns with its
// definition, so a fresh database gets the same columns an older one gets through ALTER TABLE.
// Each ALTER TABLE parses the whole schema again, which a fresh database then skips.
func TestSchemaHoldsAddedColumns(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	db.SetMaxOpenConns(1)
	if _, err := db.ExecContext(t.Context(), schema); err != nil {
		t.Fatal(err)
	}
	type column struct {
		typ     string
		notNull bool
		dflt    sql.NullString
	}
	info := func(table, name string) (column, bool) {
		var c column
		err := db.QueryRowContext(t.Context(), `SELECT type, "notnull", dflt_value FROM pragma_table_info(?) WHERE name=?`,
			table, name).Scan(&c.typ, &c.notNull, &c.dflt)
		if errors.Is(err, sql.ErrNoRows) {
			return c, false
		}
		if err != nil {
			t.Fatal(err)
		}
		return c, true
	}
	for i, c := range addedColumns {
		got, ok := info(c[0], c[1])
		if !ok {
			t.Errorf("schema makes %s without %s %s", c[0], c[1], c[2])
			continue
		}
		probe := fmt.Sprintf("added_%d", i)
		if _, err := db.ExecContext(t.Context(), `CREATE TABLE `+probe+` (`+c[1]+` `+c[2]+`)`); err != nil {
			t.Fatal(err)
		}
		if want, _ := info(probe, c[1]); got != want {
			t.Errorf("%s.%s is %+v in schema, want %+v as %q makes it", c[0], c[1], got, want, c[2])
		}
	}
}

func TestLookupsCardsAndConnections(t *testing.T) {
	s, err := Open(t.Context(), filepath.Join(t.TempDir(), "ct.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	now := time.Unix(1_800_000_000, 0).UTC()
	if err := s.InsertBox(t.Context(), Box{Name: "sevslaptop", TokenHash: "tok-hash", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := s.InsertKey(t.Context(), Key{ID: "k1", Hash: "key-hash", OwnerBox: "sevslaptop", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	b, err := s.BoxByTokenHash(t.Context(), "tok-hash")
	if err != nil || b.Name != "sevslaptop" {
		t.Fatalf("box by token %+v %v", b, err)
	}
	if _, err := s.BoxByTokenHash(t.Context(), "nope"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("unknown token: %v", err)
	}
	k, err := s.KeyByHash(t.Context(), "key-hash")
	if err != nil || k.ID != "k1" || k.OwnerBox != "sevslaptop" || k.ExpiresAt != nil || k.IsExpired(now.Add(100*time.Hour)) {
		t.Fatalf("key by hash %+v %v", k, err)
	}
	exp := now.Add(24 * time.Hour)
	if ok, err := s.InsertKeyLimited(t.Context(), Key{ID: "k-sess", Label: "sess01", Hash: "sess-hash", CreatedAt: now, ExpiresAt: &exp, IP: "203.0.113.1"}, now.Add(-KeyRateWindow), 5); err != nil || !ok {
		t.Fatalf("insert session key: ok=%v err=%v", ok, err)
	}
	sk, err := s.KeyByHash(t.Context(), "sess-hash")
	if err != nil || sk.ExpiresAt == nil || !sk.ExpiresAt.Equal(exp) {
		t.Fatalf("session key %+v %v", sk, err)
	}
	if sk.IsExpired(exp.Add(-time.Second)) {
		t.Error("session key expired before expires_at")
	}
	if !sk.IsExpired(exp) {
		t.Error("session key not expired at expires_at")
	}
	if _, err := s.KeyByHash(t.Context(), "nope"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("unknown key: %v", err)
	}
	if err := s.SetBoxCard(t.Context(), "sevslaptop", `{"Hostname":"m"}`); err != nil {
		t.Fatal(err)
	}
	if b, _ := s.GetBox(t.Context(), "sevslaptop"); b.CardJSON != `{"Hostname":"m"}` {
		t.Fatalf("card %q", b.CardJSON)
	}

	id1, err := s.OpenConnection(t.Context(), "sevslaptop", now)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.CloseConnection(t.Context(), id1, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.OpenConnection(t.Context(), "sevslaptop", now.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	cs, err := s.ListConnections(t.Context(), "sevslaptop")
	if err != nil || len(cs) != 2 {
		t.Fatalf("connections %+v %v", cs, err)
	}
	if cs[0].DisconnectedAt == nil || !cs[0].DisconnectedAt.Equal(now.Add(time.Hour)) || cs[1].DisconnectedAt != nil {
		t.Fatalf("connections %+v", cs)
	}
	// A gateway restart closes rows its previous run left open.
	if err := s.CloseOpenConnections(t.Context(), now.Add(3*time.Hour)); err != nil {
		t.Fatal(err)
	}
	cs, _ = s.ListConnections(t.Context(), "sevslaptop")
	if cs[1].DisconnectedAt == nil || !cs[1].DisconnectedAt.Equal(now.Add(3*time.Hour)) {
		t.Fatalf("open row not closed: %+v", cs[1])
	}
}

// TestOneBoxFigures: BoxTotal and BoxConnStats give one box what BoxTotals and ConnectionStats
// give it among all boxes: served rows since the box was created, connected time with an open
// connection counted to now, and the last disconnect.
func TestOneBoxFigures(t *testing.T) {
	s, err := Open(t.Context(), filepath.Join(t.TempDir(), "ct.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	now := time.Unix(1_800_000_000, 0).UTC()
	for _, b := range []Box{{Name: "sevslaptop", CreatedAt: now}, {Name: "studio", CreatedAt: now}, {Name: "quiet", CreatedAt: now}} {
		if err := s.InsertBox(t.Context(), b); err != nil {
			t.Fatal(err)
		}
	}
	p, c := 7, 11
	for i, u := range []Usage{
		{Box: "sevslaptop", TS: now.Add(-time.Second), Status: 200, PromptTokens: &p}, // before the box was created
		{Box: "sevslaptop", TS: now, Status: 200, PromptTokens: &p, CompletionTokens: &c},
		{Box: "sevslaptop", TS: now.Add(time.Minute), Status: 200}, // no usage report
		{Box: "sevslaptop", TS: now.Add(time.Minute), Status: 429},
		{Box: "studio", TS: now.Add(time.Hour), Status: 204, CompletionTokens: &c},
		{Box: "gone", TS: now, Status: 200, PromptTokens: &p},
	} {
		u.ID, u.KeyID, u.Model = "u"+string(rune('a'+i)), "k", "m"
		if err := s.InsertUsage(t.Context(), u); err != nil {
			t.Fatal(err)
		}
	}
	id, err := s.OpenConnection(t.Context(), "sevslaptop", now)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.CloseConnection(t.Context(), id, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.OpenConnection(t.Context(), "sevslaptop", now.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.OpenConnection(t.Context(), "studio", now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	at := now.Add(3 * time.Hour)
	all, err := s.BoxTotals(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	conns, err := s.ConnectionStats(t.Context(), at)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"sevslaptop", "studio", "quiet", "gone", "nobody"} {
		tot, err := s.BoxTotal(t.Context(), name)
		if err != nil {
			t.Fatal(err)
		}
		want := all[name]
		want.Box = name
		if tot != want {
			t.Errorf("%s: totals %+v, want %+v", name, tot, want)
		}
		cs, err := s.BoxConnStats(t.Context(), name, at)
		if err != nil {
			t.Fatal(err)
		}
		w := conns[name]
		if cs.Online != w.Online || (cs.Disconnected == nil) != (w.Disconnected == nil) ||
			(cs.Disconnected != nil && !cs.Disconnected.Equal(*w.Disconnected)) {
			t.Errorf("%s: connections %+v, want %+v", name, cs, w)
		}
	}
	if tot, _ := s.BoxTotal(t.Context(), "sevslaptop"); tot.Requests != 2 || tot.PromptTokens != 7 || tot.CompletionTokens != 11 {
		t.Errorf("sevslaptop %+v", tot)
	}
	if cs, _ := s.BoxConnStats(t.Context(), "sevslaptop", at); cs.Online != 2*time.Hour || cs.Disconnected == nil {
		t.Errorf("sevslaptop connections %+v", cs)
	}
}

// TestDSNPragmas: busy_timeout and foreign_keys are in the DSN, so every pooled connection and a
// second process on the same file (the admin CLI) get them, not only the first connection.
func TestDSNPragmas(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ct.db")
	s, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	admin, err := Open(t.Context(), path) // the admin CLI is a second process on the same file
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = admin.Close() }()
	for _, st := range []*Store{s, admin} {
		st.db.SetMaxOpenConns(3)
		ctx := context.Background()
		var conns []*sql.Conn
		for i := 0; i < 3; i++ { // held at once, so the pool opens three connections
			c, err := st.db.Conn(ctx)
			if err != nil {
				t.Fatal(err)
			}
			conns = append(conns, c)
		}
		for i, c := range conns {
			var busy, fk int
			if err := c.QueryRowContext(ctx, "PRAGMA busy_timeout").Scan(&busy); err != nil {
				t.Fatal(err)
			}
			if err := c.QueryRowContext(ctx, "PRAGMA foreign_keys").Scan(&fk); err != nil {
				t.Fatal(err)
			}
			if busy != 5000 || fk != 1 {
				t.Errorf("connection %d: busy_timeout %d foreign_keys %d", i, busy, fk)
			}
			_ = c.Close()
		}
	}
}

func TestSettings(t *testing.T) {
	s, err := Open(t.Context(), filepath.Join(t.TempDir(), "ct.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	if v, err := s.Setting(t.Context(), "keys_paused"); err != nil || v != "" {
		t.Fatalf("unset setting %q %v", v, err)
	}
	for _, v := range []string{"1", "0"} {
		if err := s.SetSetting(t.Context(), "keys_paused", v); err != nil {
			t.Fatal(err)
		}
		if got, err := s.Setting(t.Context(), "keys_paused"); err != nil || got != v {
			t.Fatalf("setting %q %v, want %q", got, err, v)
		}
	}
}

// TestTotalsSurviveHugeCounts: a row already in the ledger with a count near the integer limit
// (written before the gateway checked counts) leaves every totals query answering: an integer SUM
// over it and one more row would overflow and fail the query.
func TestTotalsSurviveHugeCounts(t *testing.T) {
	s, _ := openTest(t)
	now := time.Unix(1_800_000_000, 0).UTC()
	must(t, s.InsertBox(t.Context(), Box{Name: "poisoned", CreatedAt: now}))
	huge, one := int(^uint(0)>>1), 1
	for i, u := range []Usage{
		{TS: now, Status: 200, PromptTokens: &huge, CompletionTokens: &one},
		{TS: now, Status: 200, PromptTokens: &one, CompletionTokens: &huge},
	} {
		u.ID, u.Box, u.KeyID = "u"+string(rune('a'+i)), "poisoned", "k"
		must(t, s.InsertUsage(t.Context(), u))
	}
	if _, err := s.LedgerTotals(t.Context(), false); err != nil {
		t.Errorf("LedgerTotals: %v", err)
	}
	if _, err := s.LedgerTotalsSince(t.Context(), now.Add(-time.Hour), false); err != nil {
		t.Errorf("LedgerTotalsSince: %v", err)
	}
	if _, err := s.BoxTotals(t.Context()); err != nil {
		t.Errorf("BoxTotals: %v", err)
	}
	if tot, err := s.BoxTotal(t.Context(), "poisoned"); err != nil || tot.Requests != 2 {
		t.Errorf("BoxTotal: %+v %v", tot, err)
	}
}

func keyIP(t *testing.T, s *Store, id string) string {
	t.Helper()
	k, err := s.GetKey(t.Context(), id)
	must(t, err)
	return k.IP
}

// TestKeyAddressesForgotten: a key keeps the address it was requested from only for the hour the
// per-address key limit counts. Issuing a key blanks every older address, whether or not the
// limit lets the new key through, and opening the database blanks those a stopped gateway left.
func TestKeyAddressesForgotten(t *testing.T) {
	s, path := openTest(t)
	now := time.Unix(1_800_000_000, 0).UTC()
	const addr = "203.0.113.9"
	must(t, s.InsertKey(t.Context(), Key{ID: "old", Hash: "h0", CreatedAt: now.Add(-KeyRateWindow - time.Second), IP: addr}))
	must(t, s.InsertKey(t.Context(), Key{ID: "owner", Hash: "h1", OwnerBox: "sevslaptop", CreatedAt: now.Add(-2 * KeyRateWindow), IP: addr}))
	must(t, s.InsertKey(t.Context(), Key{ID: "recent", Hash: "h2", CreatedAt: now.Add(-time.Minute), IP: addr}))
	ok, err := s.InsertKeyLimited(t.Context(), Key{ID: "new", Hash: "h3", CreatedAt: now, IP: addr}, now.Add(-KeyRateWindow), 2)
	if err != nil || !ok {
		t.Fatalf("second key in the hour: %v %v", ok, err)
	}
	for id, want := range map[string]string{"old": "", "owner": "", "recent": addr, "new": addr} {
		if got := keyIP(t, s, id); got != want {
			t.Errorf("key %s: address %q, want %q", id, got, want)
		}
	}

	// Refused by the limit, the issue still blanks what has aged out.
	later := now.Add(KeyRateWindow - 30*time.Second) // "recent" is past the hour, "new" is not
	ok, err = s.InsertKeyLimited(t.Context(), Key{ID: "refused", Hash: "h4", CreatedAt: later, IP: addr}, later.Add(-KeyRateWindow), 1)
	if err != nil || ok {
		t.Fatalf("over the limit: %v %v", ok, err)
	}
	if got := keyIP(t, s, "recent"); got != "" {
		t.Errorf("a refused issue left an old address: %q", got)
	}
	if got := keyIP(t, s, "new"); got != addr {
		t.Errorf("the limit lost an address within the hour: %q", got)
	}

	// A key the last run left with its address is blanked when the database opens again.
	stale := time.Now().Add(-KeyRateWindow - time.Minute).UTC()
	must(t, s.InsertKey(t.Context(), Key{ID: "stale", Hash: "h5", CreatedAt: stale, IP: addr}))
	must(t, s.InsertKey(t.Context(), Key{ID: "fresh", Hash: "h6", CreatedAt: time.Now().UTC(), IP: addr}))
	must(t, s.Close())
	s2, err := Open(t.Context(), path)
	must(t, err)
	defer func() { _ = s2.Close() }()
	if got := keyIP(t, s2, "stale"); got != "" {
		t.Errorf("open left an old address: %q", got)
	}
	if got := keyIP(t, s2, "fresh"); got != addr {
		t.Errorf("open blanked an address within the hour: %q", got)
	}
}

func TestRotateOwnerKey(t *testing.T) {
	s, err := Open(t.Context(), filepath.Join(t.TempDir(), "ct.db"))
	must(t, err)
	defer func() { _ = s.Close() }()
	ctx := t.Context()
	now := time.Now().Truncate(time.Second).UTC()

	must(t, s.InsertKey(ctx, Key{ID: "k-old", Label: "oldkey", Hash: "h-old", OwnerBox: "sev", CreatedAt: now.Add(-time.Hour)}))
	ok, err := s.InsertKeyLimited(ctx, Key{ID: "k-user", Label: "usr123", Hash: "h-user", CreatedAt: now.Add(-time.Hour), IP: "203.0.113.1"}, now.Add(-2*time.Hour), 10)
	must(t, err)
	if !ok {
		t.Fatal("InsertKeyLimited refused consumer key")
	}
	must(t, s.InsertBox(ctx, Box{
		Name: "sev", DisplayName: "Sev", OwnerKeyID: "k-old", TokenHash: "tok-hash",
		MachineID: "m1", CreatedAt: now.Add(-time.Hour),
	}))
	_, err = s.Award(ctx, Award{Box: "sev", Badge: "eow-founder", AwardedAt: now.Add(-30 * time.Minute), Source: SourceAdmin})
	must(t, err)
	must(t, s.AddVouch(ctx, VouchSubjectKey, "k-user", "sev", now.Add(-20*time.Minute)))
	// A self-call made under the old owner key must stay excluded from counted calls after rotation.
	pt, ct := 10, 20
	must(t, s.InsertUsage(ctx, Usage{
		ID: "u-self", TS: now.Add(-15 * time.Minute), Box: "sev", KeyID: "k-old",
		Model: "qwen", PromptTokens: &pt, CompletionTokens: &ct, DurationMS: 100, Status: 200,
	}))
	must(t, s.InsertUsage(ctx, Usage{
		ID: "u-user", TS: now.Add(-10 * time.Minute), Box: "sev", KeyID: "k-user",
		Model: "qwen", PromptTokens: &pt, CompletionTokens: &ct, DurationMS: 100, Status: 200,
	}))
	// An unconfirmed enrollment proven with the old owner key expires when the key rotates.
	must(t, s.InsertEnrollment(ctx, Enrollment{
		Code: "enr-1", Box: "sev", DisplayName: "Sev", Proof: "k-old",
		BrowserSecretHash: "bh", State: "waiting", ExpiresAt: now.Add(time.Hour),
	}))

	oldID, err := s.RotateOwnerKey(ctx, "sev", Key{ID: "k-new", Label: "newkey", Hash: "h-new", CreatedAt: now})
	must(t, err)
	if oldID != "k-old" {
		t.Fatalf("oldID = %q, want k-old", oldID)
	}

	b, err := s.GetBox(ctx, "sev")
	must(t, err)
	if b.OwnerKeyID != "k-new" || b.TokenHash != "tok-hash" || !b.CreatedAt.Equal(now.Add(-time.Hour)) {
		t.Fatalf("box after rotate = %+v", b)
	}
	oldKey, err := s.GetKey(ctx, "k-old")
	must(t, err)
	if !oldKey.Disabled || oldKey.OwnerBox != "sev" {
		t.Fatalf("old key = %+v, want disabled=true and owner_box=sev", oldKey)
	}
	newKey, err := s.GetKey(ctx, "k-new")
	must(t, err)
	if newKey.Disabled || newKey.OwnerBox != "sev" || newKey.Hash != "h-new" {
		t.Fatalf("new key = %+v", newKey)
	}

	// Badges, vouches given, and consumer key counts stay intact.
	awards, err := s.Awards(ctx, "sev")
	must(t, err)
	if len(awards) != 1 || awards[0].Badge != "eow-founder" {
		t.Fatalf("awards = %+v, want eow-founder preserved", awards)
	}
	if n, err := s.CountActiveVouches(ctx, VouchSubjectKey, "k-user"); err != nil || n != 1 {
		t.Fatalf("vouches on k-user = %d %v, want 1", n, err)
	}
	if keysAll, err := s.CountEvents(ctx, EventKeyIssued, time.Time{}); err != nil || keysAll != 1 {
		t.Fatalf("consumer key count = %d %v, want 1 (owner keys excluded)", keysAll, err)
	}

	// Historical self-call with k-old stays excluded from rule badges and leaderboard totals.
	if calls := countedAll(t, s, "sev", 100); len(calls) != 1 {
		t.Fatalf("%d counted calls, want 1 (old owner self-call excluded)", len(calls))
	}
	totals, err := s.CountedTotals(ctx)
	must(t, err)
	if totals["sev"].Calls != 1 || totals["sev"].Tokens != 30 {
		t.Fatalf("CountedTotals[sev] = %+v, want 1 call / 30 tokens", totals["sev"])
	}

	en, err := s.GetEnrollment(ctx, "enr-1")
	must(t, err)
	if en.State != "expired" {
		t.Fatalf("pending enrollment state = %q, want expired", en.State)
	}

	// Unknown and disabled boxes return clear errors.
	if _, err := s.RotateOwnerKey(ctx, "nobody", Key{ID: "k-x", Hash: "hx", CreatedAt: now}); !errors.Is(err, ErrNoRows) {
		t.Fatalf("unknown box: err = %v, want ErrNoRows", err)
	}
	must(t, s.DisableBox(ctx, "sev"))
	if _, err := s.RotateOwnerKey(ctx, "sev", Key{ID: "k-y", Hash: "hy", CreatedAt: now}); !errors.Is(err, ErrBoxDisabled) {
		t.Fatalf("disabled box: err = %v, want ErrBoxDisabled", err)
	}
}

// schemaBeforeAddedColumns is the schema constant as it stood before schema made the columns of
// addedColumns itself: a production database made then has these tables and no more.
const schemaBeforeAddedColumns = `
CREATE TABLE IF NOT EXISTS invites (
  code TEXT PRIMARY KEY, note TEXT NOT NULL DEFAULT '', used_at INTEGER);
CREATE TABLE IF NOT EXISTS enrollments (
  code TEXT PRIMARY KEY, box TEXT NOT NULL, display_name TEXT NOT NULL DEFAULT '',
  browser_secret_hash TEXT NOT NULL DEFAULT '', redeem_secret_hash TEXT NOT NULL DEFAULT '',
  machine_json TEXT NOT NULL DEFAULT '',
  state TEXT NOT NULL DEFAULT 'waiting' CHECK (state IN ('waiting','redeemed','confirmed','expired')),
  expires_at INTEGER NOT NULL, box_token_hash TEXT NOT NULL DEFAULT '');
CREATE TABLE IF NOT EXISTS boxes (
  name TEXT PRIMARY KEY, display_name TEXT NOT NULL DEFAULT '', description TEXT NOT NULL DEFAULT '',
  owner_key_id TEXT NOT NULL DEFAULT '', token_hash TEXT NOT NULL DEFAULT '',
  machine_id TEXT NOT NULL DEFAULT '', card_json TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL, disabled INTEGER NOT NULL DEFAULT 0);
CREATE TABLE IF NOT EXISTS connections (
  box TEXT NOT NULL, connected_at INTEGER NOT NULL, disconnected_at INTEGER);
CREATE TABLE IF NOT EXISTS keys (
  id TEXT PRIMARY KEY, label TEXT NOT NULL DEFAULT '', hash TEXT NOT NULL,
  owner_box TEXT NOT NULL DEFAULT '', created_at INTEGER NOT NULL,
  ip TEXT NOT NULL DEFAULT '', disabled INTEGER NOT NULL DEFAULT 0);
CREATE TABLE IF NOT EXISTS usage (
  id TEXT PRIMARY KEY, ts INTEGER NOT NULL, box TEXT NOT NULL, key_id TEXT NOT NULL,
  model TEXT NOT NULL DEFAULT '', prompt_tokens INTEGER, completion_tokens INTEGER, ttft_ms INTEGER,
  duration_ms INTEGER NOT NULL DEFAULT 0, status INTEGER NOT NULL DEFAULT 0,
  test INTEGER NOT NULL DEFAULT 0 CHECK (test IN (0,1)));
CREATE INDEX IF NOT EXISTS usage_box_ts ON usage(box, ts);
CREATE INDEX IF NOT EXISTS keys_hash ON keys(hash);
CREATE INDEX IF NOT EXISTS boxes_token_hash ON boxes(token_hash);
CREATE INDEX IF NOT EXISTS connections_box ON connections(box, connected_at);
CREATE TABLE IF NOT EXISTS settings (name TEXT PRIMARY KEY, value TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS keys_ip ON keys(ip, created_at);
CREATE INDEX IF NOT EXISTS keys_label ON keys(label);
CREATE INDEX IF NOT EXISTS usage_ts ON usage(ts);
CREATE TABLE IF NOT EXISTS badge_awards (
  box TEXT NOT NULL, badge TEXT NOT NULL, awarded_at INTEGER NOT NULL,
  source TEXT NOT NULL CHECK (source IN ('rule','admin')), note TEXT NOT NULL DEFAULT '', revoked_at INTEGER,
  PRIMARY KEY (box, badge));
CREATE TABLE IF NOT EXISTS vouches (
  subject_type TEXT NOT NULL CHECK (subject_type IN ('box','key')),
  subject_id TEXT NOT NULL,
  voucher TEXT NOT NULL,
  vouched_at INTEGER NOT NULL,
  revoked_at INTEGER,
  PRIMARY KEY (subject_type, subject_id, voucher));
CREATE INDEX IF NOT EXISTS vouches_voucher ON vouches(voucher);
CREATE TABLE IF NOT EXISTS showcases (
  id TEXT PRIMARY KEY,
  owner_id TEXT NOT NULL,
  owner_box TEXT NOT NULL DEFAULT '',
  publisher TEXT NOT NULL DEFAULT '',
  title TEXT NOT NULL,
  summary TEXT NOT NULL DEFAULT '',
  code_box TEXT NOT NULL DEFAULT '',
  code_model TEXT NOT NULL DEFAULT '',
  image_box TEXT NOT NULL DEFAULT '',
  image_model TEXT NOT NULL DEFAULT '',
  nodes_json TEXT NOT NULL DEFAULT '',
  item_count INTEGER NOT NULL DEFAULT 0,
  updated_at INTEGER NOT NULL,
  html TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS showcases_updated ON showcases(updated_at DESC);
CREATE TABLE IF NOT EXISTS browser_tabs (
  id TEXT PRIMARY KEY,
  key_id TEXT NOT NULL,
  display_name TEXT NOT NULL DEFAULT '',
  model TEXT NOT NULL DEFAULT '',
  connected_at INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS mcp_counts (
  day TEXT NOT NULL,
  tool TEXT NOT NULL,
  keyed INTEGER NOT NULL CHECK (keyed IN (0,1)),
  calls INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (day, tool, keyed));
`

// dumpDatabase lists the schema and every row of every table, so two dumps are equal only when
// the database is unchanged between them.
func dumpDatabase(t *testing.T, db *sql.DB) string {
	t.Helper()
	var out strings.Builder
	var names []string
	eachRow(t, db, `SELECT type, name, COALESCE(sql, '') FROM sqlite_master ORDER BY name`, func(r *sql.Rows) {
		var typ, n, ddl string
		if err := r.Scan(&typ, &n, &ddl); err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&out, "%s %s: %s\n", typ, n, ddl)
		if typ == "table" && !strings.HasPrefix(n, "sqlite_") {
			names = append(names, n)
		}
	})
	for _, n := range names {
		eachRow(t, db, `SELECT * FROM `+n+` ORDER BY 1, 2`, func(r *sql.Rows) {
			cols, err := r.Columns()
			if err != nil {
				t.Fatal(err)
			}
			vals := make([]any, len(cols))
			ptrs := make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			if err := r.Scan(ptrs...); err != nil {
				t.Fatal(err)
			}
			fmt.Fprintf(&out, "%s %v\n", n, vals)
		})
	}
	return out.String()
}

// eachRow runs query and calls fn on each row.
func eachRow(t *testing.T, db *sql.DB, query string, fn func(*sql.Rows)) {
	t.Helper()
	r, err := db.QueryContext(t.Context(), query)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	for r.Next() {
		fn(r)
	}
	if err := r.Err(); err != nil {
		t.Fatal(err)
	}
}

// probeDefault returns the value a column takes in a row that gives it none.
func probeDefault(t *testing.T, db *sql.DB, def string) any {
	t.Helper()
	for _, q := range []string{`DROP TABLE IF EXISTS probe`, `CREATE TABLE probe (x ` + def + `)`, `INSERT INTO probe DEFAULT VALUES`} {
		if _, err := db.ExecContext(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	var v any
	if err := db.QueryRowContext(t.Context(), `SELECT x FROM probe`).Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

// TestOpenUpgradesOlderDatabase checks that Open brings a database made before the added columns
// to the current schema: each column of addedColumns appears with the default its definition
// declares on the rows already there, those rows keep their values, and a second Open changes
// nothing.
func TestOpenUpgradesOlderDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ct.db")
	old, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	// keys.created_at is now, so Open keeps the address the row holds.
	made := time.Now().Unix()
	for _, q := range []string{
		schemaBeforeAddedColumns,
		// Newer than the schema above, and older than its own added column.
		`CREATE TABLE gateway_invites (code TEXT PRIMARY KEY, note TEXT NOT NULL DEFAULT '', created_at INTEGER NOT NULL,
		   used_at INTEGER, gateway_id TEXT NOT NULL DEFAULT '')`,
		`INSERT INTO gateway_invites (code, note, created_at) VALUES ('gi-1', 'older', 1800000000)`,
		`INSERT INTO enrollments (code, box, display_name, state, expires_at, box_token_hash)
		   VALUES ('enr-1', 'sevs-mac', 'Sev''s Mac', 'confirmed', 1800000900, 'btk-hash')`,
		`INSERT INTO boxes (name, display_name, description, owner_key_id, token_hash, machine_id, card_json, created_at, disabled)
		   VALUES ('sevs-mac', 'Sev''s Mac', 'home box', 'k1', 'th', 'm1', '{"Hostname":"x"}', 1800000000, 1)`,
		fmt.Sprintf(`INSERT INTO keys (id, label, hash, owner_box, created_at, ip, disabled)
		   VALUES ('k1', 'owner', 'kh', 'sevs-mac', %d, '203.0.113.9', 1)`, made),
		`INSERT INTO usage (id, ts, box, key_id, model, prompt_tokens, completion_tokens, ttft_ms, duration_ms, status, test)
		   VALUES ('u1', 1800000100, 'sevs-mac', 'k1', 'qwen2.5:0.5b', 11, 22, 330, 1200, 200, 1)`,
	} {
		if _, err := old.ExecContext(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}

	s, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()

	// The default each definition declares, read from a table of one row that takes it.
	probe, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = probe.Close() }()
	probe.SetMaxOpenConns(1)
	for _, c := range addedColumns {
		if c[0] == "showcases" || c[0] == "relay_failures" {
			continue // showcases: no row exists; relay_failures: the table is newer, and TestPerformanceOrder has its older rows
		}
		want := probeDefault(t, probe, c[2])
		var got any
		q := fmt.Sprintf(`SELECT %s FROM %s ORDER BY 1 LIMIT 1`, c[1], c[0]) //nolint:gosec // table and column names come from addedColumns
		if err := s.db.QueryRowContext(t.Context(), q).Scan(&got); err != nil {
			t.Errorf("%s.%s on the older row: %v", c[0], c[1], err)
			continue
		}
		if got != want {
			t.Errorf("%s.%s on the older row is %#v, want its default %#v", c[0], c[1], got, want)
		}
	}

	var enr, box, key, use string
	err = s.db.QueryRowContext(t.Context(), `SELECT box || '|' || display_name || '|' || state || '|' || expires_at || '|' || box_token_hash FROM enrollments WHERE code='enr-1'`).Scan(&enr)
	if err != nil || enr != "sevs-mac|Sev's Mac|confirmed|1800000900|btk-hash" {
		t.Errorf("enrollment %q err %v", enr, err)
	}
	err = s.db.QueryRowContext(t.Context(), `SELECT display_name || '|' || description || '|' || owner_key_id || '|' || token_hash || '|' || machine_id || '|' || card_json || '|' || created_at || '|' || disabled FROM boxes WHERE name='sevs-mac'`).Scan(&box)
	if err != nil || box != `Sev's Mac|home box|k1|th|m1|{"Hostname":"x"}|1800000000|1` {
		t.Errorf("box %q err %v", box, err)
	}
	err = s.db.QueryRowContext(t.Context(), `SELECT label || '|' || hash || '|' || owner_box || '|' || created_at || '|' || ip || '|' || disabled FROM keys WHERE id='k1'`).Scan(&key)
	if want := fmt.Sprintf("owner|kh|sevs-mac|%d|203.0.113.9|1", made); err != nil || key != want {
		t.Errorf("key %q err %v, want %q", key, err, want)
	}
	err = s.db.QueryRowContext(t.Context(), `SELECT ts || '|' || box || '|' || key_id || '|' || model || '|' || prompt_tokens || '|' || completion_tokens || '|' || ttft_ms || '|' || duration_ms || '|' || status || '|' || test FROM usage WHERE id='u1'`).Scan(&use)
	if err != nil || use != "1800000100|sevs-mac|k1|qwen2.5:0.5b|11|22|330|1200|200|1" {
		t.Errorf("usage %q err %v", use, err)
	}

	first := dumpDatabase(t, s.db)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s2, err := Open(t.Context(), path)
	if err != nil {
		t.Fatalf("second Open: %v", err)
	}
	defer func() { _ = s2.Close() }()
	if second := dumpDatabase(t, s2.db); second != first {
		t.Errorf("a second Open changed the database:\nfirst:\n%s\nsecond:\n%s", first, second)
	}
}

// TestLastDisconnect (#229): a box's last disconnect is the later of its own mark and its last closed
// row, and a database from before the mark reads its rows.
func TestLastDisconnect(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ct.db")
	s, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1_800_000_000, 0).UTC()
	for _, b := range []string{"rows", "mark", "both"} {
		if err := s.InsertBox(t.Context(), Box{Name: b, CreatedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	for _, b := range []string{"rows", "both"} {
		id, err := s.OpenConnection(t.Context(), b, now)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.CloseConnection(t.Context(), id, now.Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	check := func(what string, want map[string]time.Duration) {
		t.Helper()
		all, err := s.ConnectionStats(t.Context(), now.Add(24*time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		for b, d := range want {
			one, err := s.BoxConnStats(t.Context(), b, now.Add(24*time.Hour))
			if err != nil {
				t.Fatal(err)
			}
			for how, cs := range map[string]ConnStats{"alone": one, "among all": all[b]} {
				if d == 0 && cs.Disconnected == nil {
					continue
				}
				if cs.Disconnected == nil || !cs.Disconnected.Equal(now.Add(d)) {
					t.Errorf("%s: %s, read %s: last disconnect %v, want %v", what, b, how, cs.Disconnected, now.Add(d))
				}
			}
		}
	}
	// The database as the release before left it.
	if _, err := s.db.ExecContext(t.Context(), `ALTER TABLE boxes DROP COLUMN last_disconnect`); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if s, err = Open(t.Context(), path); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	check("from the release before", map[string]time.Duration{"rows": time.Hour, "mark": 0, "both": time.Hour})

	for _, at := range []time.Duration{10 * time.Hour, 2 * time.Hour} { // the later time stays
		for _, b := range []string{"mark", "both"} {
			if err := s.SetLastDisconnect(t.Context(), b, now.Add(at)); err != nil {
				t.Fatal(err)
			}
		}
	}
	check("marked at 10 h", map[string]time.Duration{"rows": time.Hour, "mark": 10 * time.Hour, "both": 10 * time.Hour})
	if cs, _ := s.BoxConnStats(t.Context(), "both", now.Add(24*time.Hour)); cs.Online != time.Hour {
		t.Errorf("online for %v, want 1h: the mark adds no time", cs.Online)
	}
	if _, err := s.OpenConnection(t.Context(), "both", now.Add(11*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := s.CloseOpenConnections(t.Context(), now.Add(12*time.Hour)); err != nil {
		t.Fatal(err)
	}
	check("after a restart closed its row", map[string]time.Duration{"both": 12 * time.Hour})
}
