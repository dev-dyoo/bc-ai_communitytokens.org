package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// The recount adds up the whole ledger, the answer that the running totals must give.
const (
	recountCols = `COUNT(*), CAST(TOTAL(u.prompt_tokens) AS INTEGER), CAST(TOTAL(u.completion_tokens) AS INTEGER),
CAST(TOTAL(CASE WHEN u.media_kind='image' THEN u.media_qty ELSE 0 END) AS INTEGER),
CAST(TOTAL(CASE WHEN u.media_kind='video' THEN u.media_qty ELSE 0 END) AS INTEGER),
TOTAL(CASE WHEN u.media_unit='second' THEN u.media_qty ELSE 0 END),
TOTAL(CASE WHEN u.media_kind='transcription' AND u.media_unit='second' THEN u.media_qty ELSE 0 END),
CAST(TOTAL(CASE WHEN u.media_unit='character' THEN u.media_qty ELSE 0 END) AS INTEGER),
CAST(TOTAL(u.equivalent_tokens) AS INTEGER)`
	recountLedger = `SELECT u.box, ` + recountCols + ` FROM usage u LEFT JOIN boxes b ON b.name=u.box WHERE COALESCE(b.disabled,0)=0
AND u.status BETWEEN 200 AND 299 AND (u.test=0 OR ?) GROUP BY u.box ORDER BY COUNT(*) DESC, u.box`
	recountBoxes = `SELECT u.box, ` + recountCols + ` FROM usage u JOIN boxes b ON b.name=u.box
WHERE u.status BETWEEN 200 AND 299 AND u.ts>=b.created_at GROUP BY u.box`
	recountBox = `SELECT ?1, ` + recountCols + ` FROM usage u JOIN boxes b ON b.name=u.box
WHERE u.box=?1 AND u.status BETWEEN 200 AND 299 AND u.ts>=b.created_at`
	recountCounted = `SELECT e.box, COUNT(*), CAST(TOTAL(u.prompt_tokens)+TOTAL(u.completion_tokens) AS INTEGER)
FROM events e JOIN usage u ON u.id=e.ref JOIN boxes b ON b.name=e.box
WHERE e.kind='call' AND u.status BETWEEN 200 AND 299 AND u.test=0 AND u.key_id<>b.owner_key_id
AND NOT EXISTS (SELECT 1 FROM keys ok WHERE ok.id=u.key_id AND ok.owner_box=b.name) AND u.ts>=b.created_at GROUP BY e.box`
)

// sameAsRecount compares every lifetime answer with the recount, field for field.
func sameAsRecount(t *testing.T, s *Store, names []string, step string) {
	t.Helper()
	ctx := t.Context()
	recount := func(query string, args ...any) []Totals {
		t.Helper()
		out, err := s.totals(ctx, query, args...)
		must(t, err)
		return out
	}
	for _, includeTest := range []bool{false, true} {
		got, err := s.LedgerTotals(ctx, includeTest)
		must(t, err)
		if want := recount(recountLedger, includeTest); !reflect.DeepEqual(got, want) {
			t.Fatalf("%s: LedgerTotals(%v)\n got %+v\nwant %+v", step, includeTest, got, want)
		}
	}
	boxes, err := s.BoxTotals(ctx)
	must(t, err)
	want := map[string]Totals{}
	for _, b := range recount(recountBoxes) {
		want[b.Box] = b
	}
	if !maps.Equal(boxes, want) {
		t.Fatalf("%s: BoxTotals\n got %+v\nwant %+v", step, boxes, want)
	}
	for _, name := range names {
		got, err := s.BoxTotal(ctx, name)
		must(t, err)
		if want := recount(recountBox, name)[0]; got != want {
			t.Fatalf("%s: BoxTotal(%s)\n got %+v\nwant %+v", step, name, got, want)
		}
	}
	counted, err := s.CountedTotals(ctx)
	must(t, err)
	wantCounted := map[string]CountedTotal{}
	must(t, scanRows(ctx, s.db, func(rows *sql.Rows) error {
		var box string
		var c CountedTotal
		err := rows.Scan(&box, &c.Calls, &c.Tokens)
		wantCounted[box] = c
		return err
	}, recountCounted))
	if !maps.Equal(counted, wantCounted) {
		t.Fatalf("%s: CountedTotals\n got %+v\nwant %+v", step, counted, wantCounted)
	}
}

// ledgerWriter writes a varied ledger, one random step at a time.
type ledgerWriter struct {
	t     *testing.T
	r     *rand.Rand
	s     *Store
	now   time.Time
	names []string
	n     int
}

func pick[T any](r *rand.Rand, of ...T) T { return of[r.IntN(len(of))] }

// call writes one row: any status, key, media kind and time, with counts from none to very large.
func (w *ledgerWriter) call() string {
	w.n++
	r := w.r
	count := func() *int {
		if r.IntN(4) == 0 {
			return nil
		}
		n := pick(r, 0, r.IntN(1000), r.IntN(10_000_000))
		switch r.IntN(200) { // rare, so that some sums stay small
		case 0:
			n = 1<<61 + r.IntN(1000)
		case 1, 2, 3:
			n = 1<<53 + r.IntN(9)
		}
		return &n
	}
	box := pick(r, w.names...)
	var owner string // the key of the box that holds the name now
	err := w.s.db.QueryRowContext(w.t.Context(), `SELECT owner_key_id FROM boxes WHERE name=?`, box).Scan(&owner)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		w.t.Fatal(err)
	}
	u := Usage{ID: fmt.Sprintf("u%d", w.n), TS: w.now.Add(time.Duration(r.IntN(5)-3) * 20 * time.Minute), Box: box,
		KeyID:  pick(r, "k1", "k2", owner, fmt.Sprintf("owner-%s-%d", box, r.IntN(w.n))),
		Status: pick(r, 200, 200, 200, 200, 201, 299, 199, 300, 404, 499, 503), Test: r.IntN(5) == 0, DurationMS: r.IntN(5000),
		PromptTokens: count(), CompletionTokens: count()}
	if r.IntN(2) == 0 {
		u.EquivalentTokens = count()
		u.MediaKind = pick(r, MediaKindImage, MediaKindVideo, MediaKindSpeech, MediaKindTranscription)
		u.MediaUnit = map[string]string{MediaKindImage: MediaUnitImage, MediaKindVideo: MediaUnitVideo,
			MediaKindSpeech: pick(r, MediaUnitSecond, MediaUnitCharacter), MediaKindTranscription: MediaUnitSecond}[u.MediaKind]
		qty := float64(1 + r.IntN(400))
		if u.MediaUnit == MediaUnitSecond {
			qty = RoundTenth(r.Float64()*7200) + 0.1
		}
		if r.IntN(10) > 0 {
			u.MediaQty = &qty
		}
	}
	must(w.t, w.s.InsertUsage(w.t.Context(), u))
	return fmt.Sprintf("call %d on %s", w.n, box)
}

// enroll gives a name to a new box through an enrollment, or gives its box a new owner key when the
// row of the old one is gone.
func (w *ledgerWriter) enroll(name string) error {
	w.n++
	ctx, code, invite := w.t.Context(), fmt.Sprintf("code-%d", w.n), fmt.Sprintf("invite-%d", w.n)
	_, err := w.s.db.ExecContext(ctx, `INSERT INTO invites(code) VALUES(?)`, invite)
	must(w.t, err)
	_, err = w.s.db.ExecContext(ctx, `INSERT INTO enrollments(code,box,invite,state,expires_at,proof)
VALUES(?,?,?,'redeemed',?,COALESCE((SELECT owner_key_id FROM boxes WHERE name=?),''))`, code, name, invite, w.now.Add(time.Hour).Unix(), name)
	must(w.t, err)
	id := fmt.Sprintf("owner-%s-%d", name, w.n)
	_, _, err = w.s.ConfirmEnrollment(ctx, Confirm{Code: code, OwnerKey: Key{ID: id, Hash: id, CreatedAt: w.now},
		TokenUntil: w.now.Add(time.Hour), Now: w.now})
	return err
}

// step does one random thing and says what.
func (w *ledgerWriter) step() string {
	ctx, r := w.t.Context(), w.r
	w.now = w.now.Add(time.Duration(r.IntN(120)) * time.Second)
	name := pick(r, w.names...)
	b, err := w.s.GetBox(ctx, name)
	gone := errors.Is(err, sql.ErrNoRows)
	switch r.IntN(12) {
	case 0:
		if gone {
			must(w.t, w.enroll(name))
			return "enroll " + name
		}
		must(w.t, w.s.ReleaseBox(ctx, name))
		return "release " + name
	case 1:
		if gone {
			return w.call()
		}
		_, err := w.s.db.ExecContext(ctx, `UPDATE boxes SET disabled=1-disabled WHERE name=?`, name)
		must(w.t, err)
		return "disable or enable " + name
	case 2:
		if gone || b.Disabled {
			return w.call()
		}
		w.n++
		id := fmt.Sprintf("owner-%s-%d", name, w.n)
		_, err := w.s.RotateOwnerKey(ctx, name, Key{ID: id, Hash: id, CreatedAt: w.now})
		must(w.t, err)
		return "a new owner key for " + name
	case 3:
		if gone || r.IntN(2) == 0 {
			return w.call()
		}
		_, err := w.s.db.ExecContext(ctx, `DELETE FROM keys WHERE id=?`, b.OwnerKeyID)
		must(w.t, err)
		must(w.t, w.enroll(name))
		return "an owner key in place of a lost one for " + name
	}
	return w.call()
}

func newLedgerWriter(t *testing.T, seed uint64) (*ledgerWriter, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "ct.db")
	s, err := Open(t.Context(), path)
	must(t, err)
	w := &ledgerWriter{t: t, s: s,
		r:     rand.New(rand.NewPCG(seed, 1)), //nolint:gosec // G404: a ledger that a seed gives again
		now:   time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC),
		names: []string{"alpha", "bravo", "test-charlie", "delta"}}
	t.Cleanup(func() { _ = w.s.Close() })
	return w, path
}

// TestTotalsMatchARecount: after every step of a varied random ledger, each lifetime answer is what
// adding up the whole ledger gives.
func TestTotalsMatchARecount(t *testing.T) {
	for _, seed := range []uint64{1, 2} {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			w, _ := newLedgerWriter(t, seed)
			for _, name := range w.names[:3] {
				must(t, w.enroll(name))
			}
			for range 150 { // enough seconds of audio that a plain sum of them shows its rounding
				w.call()
			}
			for i := range 40 {
				sameAsRecount(t, w.s, w.names, fmt.Sprintf("step %d, %s", i, w.step()))
			}
		})
	}
}

// TestTotalsWithANewOwnerKey: a call with a box's own key stays out of the counted total after the key is
// rotated, whose row stays, and comes in when another key takes the place of one whose row is gone.
func TestTotalsWithANewOwnerKey(t *testing.T) {
	w, _ := newLedgerWriter(t, 3)
	ctx := t.Context()
	must(t, w.enroll("alpha"))
	owner := func() string {
		b, err := w.s.GetBox(ctx, "alpha")
		must(t, err)
		return b.OwnerKeyID
	}
	call := func(key string) {
		w.n++
		must(t, w.s.InsertUsage(ctx, Usage{ID: fmt.Sprintf("own%d", w.n), TS: w.now, Box: "alpha", KeyID: key, Status: 200}))
	}
	want := func(step string, calls int) {
		t.Helper()
		sameAsRecount(t, w.s, w.names, step)
		got, err := w.s.CountedTotals(t.Context())
		must(t, err)
		if got["alpha"].Calls != calls {
			t.Errorf("%s: %d counted calls, want %d", step, got["alpha"].Calls, calls)
		}
	}
	call(owner())
	call("k1")
	want("a call with the box's own key and one with another", 1)
	_, err := w.s.RotateOwnerKey(ctx, "alpha", Key{ID: "rotated", Hash: "rotated", CreatedAt: w.now})
	must(t, err)
	call("rotated")
	want("the key rotated", 1)
	_, err = w.s.db.ExecContext(ctx, `DELETE FROM keys WHERE id='rotated'`)
	must(t, err)
	must(t, w.enroll("alpha"))
	want("another key in place of a lost one", 2)
}

// withoutTotals makes the database the one a gateway from before the running totals leaves.
func withoutTotals(ctx context.Context, t *testing.T, s *Store) {
	t.Helper()
	var drops []string
	must(t, scanRows(ctx, s.db, scanString(&drops),
		`SELECT 'DROP '||type||' '||name FROM sqlite_master WHERE type IN ('trigger','table') AND name LIKE 'usage_totals%' ORDER BY type DESC`))
	if len(drops) == 0 {
		t.Fatal("no running totals to drop")
	}
	for _, q := range drops {
		_, err := s.db.ExecContext(ctx, q)
		must(t, err)
	}
}

// TestTotalsOfAnExistingLedger: the first start on a ledger from before the totals adds it up, once.
func TestTotalsOfAnExistingLedger(t *testing.T) {
	w, path := newLedgerWriter(t, 7)
	for range 2 {
		withoutTotals(t.Context(), t, w.s)
		for range 60 {
			w.step()
		}
		must(t, w.s.Close())
		s, err := Open(t.Context(), path)
		must(t, err)
		w.s = s
		sameAsRecount(t, s, w.names, "after the first start")
		for i := range 10 {
			sameAsRecount(t, s, w.names, fmt.Sprintf("step %d after it, %s", i, w.step()))
		}
	}
	// A later start leaves the totals as they stand: a mark put there stays.
	_, err := w.s.db.ExecContext(t.Context(), `INSERT INTO usage_totals(scope,box,requests) VALUES('all','mark',1)`)
	must(t, err)
	must(t, w.s.Close())
	w.s, err = Open(t.Context(), path)
	must(t, err)
	all, err := w.s.LedgerTotals(t.Context(), true)
	must(t, err)
	if last := all[len(all)-1]; last.Box != "mark" {
		t.Errorf("the second start added the ledger up again: %+v", all)
	}
}

// TestTotalsMadeAgain: a start that finds a part of the totals missing or of another version makes
// them again from the ledger.
func TestTotalsMadeAgain(t *testing.T) {
	w, path := newLedgerWriter(t, 8)
	for _, q := range []string{
		`DROP TRIGGER usage_totals_add`,
		`DROP TRIGGER usage_totals_add; CREATE TRIGGER usage_totals_add AFTER INSERT ON usage BEGIN DELETE FROM usage_totals; END`,
		`DROP TABLE usage_totals; DROP TRIGGER usage_totals_add; DROP TRIGGER usage_totals_box`,
	} {
		_, err := w.s.db.ExecContext(t.Context(), q)
		must(t, err)
		for range 5 {
			w.call()
		}
		must(t, w.s.Close())
		w.s, err = Open(t.Context(), path)
		must(t, err)
		sameAsRecount(t, w.s, w.names, "after "+q)
		w.call()
		sameAsRecount(t, w.s, w.names, "a call after "+q)
	}
}

// TestTotalsWithAnOlderGateway: a gateway that knows nothing of the totals writes its rows with the
// statements below, and the totals hold them at once and after the next start.
func TestTotalsWithAnOlderGateway(t *testing.T) {
	w, path := newLedgerWriter(t, 9)
	must(t, w.enroll("alpha"))
	for range 50 {
		w.call()
	}
	must(t, w.s.Close())
	old, err := sql.Open("sqlite", path)
	must(t, err)
	at := w.now.Unix()
	for i, q := range []string{
		`INSERT INTO usage(id,ts,box,key_id,status,prompt_tokens) VALUES('old1',?1+60,'alpha','k1',200,7)`,
		`INSERT INTO events(ts,kind,box,ref) VALUES(?1*1000+60000,'call','alpha','old1')`,
		`DELETE FROM boxes WHERE name='alpha' AND created_at<=?1`,
		`INSERT INTO boxes(name,created_at,owner_key_id) VALUES('alpha',?1+60,'owner-new')`,
		`INSERT INTO usage(id,ts,box,key_id,status,media_kind,media_unit,media_qty) VALUES('old2',?1+90,'alpha','k1',200,'speech','second',2.3)`,
		`INSERT INTO events(ts,kind,box,ref) VALUES(?1*1000+90000,'call','alpha','old2')`,
	} {
		_, err := old.ExecContext(t.Context(), q, at)
		if err != nil {
			t.Fatalf("statement %d: %v", i, err)
		}
	}
	must(t, old.Close())
	w.s, err = Open(t.Context(), path)
	must(t, err)
	sameAsRecount(t, w.s, w.names, "after the older gateway")
	if got, err := w.s.BoxTotal(t.Context(), "alpha"); err != nil || got.Requests < 2 {
		t.Errorf("the new box's total %+v %v, want both of the older gateway's calls", got, err)
	}
}

// TestLifetimeTotalsReadNoLedger: a lifetime total opens neither the usage table nor the journal, nor an
// index of theirs, so its cost stays as the ledger grows.
func TestLifetimeTotalsReadNoLedger(t *testing.T) {
	s, _ := openTest(t)
	for name, query := range map[string]string{
		"the ledger's totals": sqlTotals, "every box's totals": sqlBoxTotals, "one box's totals": sqlBoxTotal,
		"the counted totals": sqlCountedTotals, "whether a box has a counted call": `SELECT ` + sqlHasCounted + ` FROM boxes b`,
		"the hero's pick": sqlPickDayHero,
	} {
		tables := tablesOf(t, s, query)
		if !tables["usage_totals"] || tables["usage"] || tables["events"] {
			t.Errorf("%s: opens %v, want usage_totals with neither usage nor events", name, tables)
		}
	}
}

// tablesOf names the tables that query reads, by the pages its program opens: their rows or an index.
func tablesOf(t *testing.T, s *Store, query string) map[string]bool {
	t.Helper()
	pages, out := map[int]bool{}, map[string]bool{}
	must(t, scanRows(t.Context(), s.db, func(rows *sql.Rows) error {
		var op string
		var addr, p1, p2, p3 int
		var p4, p5, comment any
		err := rows.Scan(&addr, &op, &p1, &p2, &p3, &p4, &p5, &comment)
		pages[p2] = pages[p2] || op == "OpenRead"
		return err
	}, `EXPLAIN `+query, slices.Repeat([]any{1}, strings.Count(query, "?"))...))
	must(t, scanRows(t.Context(), s.db, func(rows *sql.Rows) error {
		var table string
		var page int
		err := rows.Scan(&table, &page)
		if pages[page] {
			out[table] = true
		}
		return err
	}, `SELECT tbl_name, rootpage FROM sqlite_master WHERE rootpage>0`))
	return out
}
