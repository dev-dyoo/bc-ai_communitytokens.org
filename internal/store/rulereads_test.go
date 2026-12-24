package store

import (
	"database/sql"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// countedAll is every counted call of box, read in pages of limit calls.
func countedAll(t *testing.T, s *Store, box string, limit int) []CountedCall {
	t.Helper()
	last, err := s.LastEventID(t.Context())
	must(t, err)
	var out []CountedCall
	var pos JournalPos
	for {
		calls, end, more, err := s.CountedPage(t.Context(), box, pos, last, limit)
		must(t, err)
		out = append(out, calls...)
		if !more {
			return out
		}
		pos = end
	}
}

func callRefs(cs []CountedCall) string {
	var out []string
	for _, c := range cs {
		out = append(out, c.MediaKind+"@"+c.Finished.UTC().Format("05.000"))
	}
	return strings.Join(out, " ")
}

// TestCountedPages: a box's counted calls come in the order they finished, to the millisecond, with
// their media kind, whatever the size of the page, calls that finished at one instant included. The
// owner's calls, a former owner key's, test rows, refused calls, an earlier holder's and another
// box's are left out, and so is a call written after the id the read stops at. CountedSince gives
// the calls written after an id, one that finished earlier than the rest among them.
func TestCountedPages(t *testing.T) {
	s, _ := openTest(t)
	ctx := t.Context()
	t0 := time.Date(2026, 12, 16, 20, 0, 0, 0, time.UTC)
	must(t, s.InsertBox(ctx, Box{Name: "studio", OwnerKeyID: "k-owner", CreatedAt: t0}))
	must(t, s.InsertKey(ctx, Key{ID: "k-old-owner", Hash: "h", OwnerBox: "studio", CreatedAt: t0}))
	n := 0
	add := func(box, key, kind string, at time.Duration, durMS, status int, test bool) {
		t.Helper()
		n++
		must(t, s.InsertUsage(ctx, Usage{ID: "u" + strconv.Itoa(n), TS: t0.Add(at), Box: box, KeyID: key, DurationMS: durMS,
			Status: status, Test: test, MediaKind: kind}))
	}
	add("studio", "k-owner", MediaKindImage, time.Second, 10, 200, false)
	add("studio", "k-old-owner", "", time.Second, 10, 200, false)
	add("studio", "k1", "", 2*time.Second, 10, 200, true)
	add("studio", "k1", "", 3*time.Second, 10, 503, false)
	add("studio", "k1", "", -time.Hour, 10, 200, false)
	add("other", "k1", "", 5*time.Second, 10, 200, false)
	add("studio", "k1", MediaKindImage, 10*time.Second, 30_000, 200, false) // starts first, finishes last
	add("studio", "k1", "", 20*time.Second+900*time.Millisecond, 250, 200, false)
	for range 3 {
		add("studio", "k1", "", 30*time.Second, 0, 200, false)
	}
	last, err := s.LastEventID(ctx)
	must(t, err)
	want := "@21.150 @30.000 @30.000 @30.000 image@40.000"
	for _, limit := range []int{1, 2, 3, 100} {
		if got := callRefs(countedAll(t, s, "studio", limit)); got != want {
			t.Errorf("pages of %d: %q, want %q", limit, got, want)
		}
	}
	add("studio", "k1", MediaKindSpeech, 15*time.Second, 0, 200, false)
	add("studio", "k-owner", "", 50*time.Second, 0, 200, false)
	calls, _, more, err := s.CountedPage(ctx, "studio", JournalPos{}, last, 100)
	if err != nil || more || callRefs(calls) != want {
		t.Errorf("up to the id before: %q %v %v, want %q", callRefs(calls), more, err, want)
	}
	now, err := s.LastEventID(ctx)
	must(t, err)
	since, err := s.CountedSince(ctx, "studio", last, now)
	if err != nil || callRefs(since) != "speech@15.000" {
		t.Errorf("since the id: %q %v, want the one new counted call", callRefs(since), err)
	}
}

// TestFriends: the boxes that joined through a referrer's invite link: enabled, no test box, no box
// from before the referrer and never the referrer itself.
func TestFriends(t *testing.T) {
	s, _ := openTest(t)
	ctx := t.Context()
	t0 := time.Date(2027, 1, 10, 12, 0, 0, 0, time.UTC)
	must(t, s.InsertBox(ctx, Box{Name: "kk-box", CreatedAt: t0, ReferredBy: "kk-box"}))
	for _, b := range []Box{{Name: "pal-two"}, {Name: "pal-one"}, {Name: "test-pal"}, {Name: "off-pal", Disabled: true}} {
		b.CreatedAt, b.ReferredBy = t0.Add(time.Minute), "kk-box"
		must(t, s.InsertBox(ctx, b))
	}
	must(t, s.InsertBox(ctx, Box{Name: "old-pal", CreatedAt: t0.Add(-time.Hour), ReferredBy: "kk-box"}))
	must(t, s.InsertBox(ctx, Box{Name: "stranger", CreatedAt: t0.Add(time.Minute)}))
	got, err := s.Friends(ctx, "kk-box")
	must(t, err)
	var names []string
	for _, f := range got {
		names = append(names, f.Name)
		if !f.CreatedAt.Equal(t0.Add(time.Minute)) {
			t.Errorf("%s was created at %v", f.Name, f.CreatedAt)
		}
	}
	if !slices.Equal(names, []string{"pal-one", "pal-two"}) {
		t.Errorf("friends %q", names)
	}
}

// TestRuleReadsUseIndexes: a page of a box's calls comes from the journal's index in the order they
// finished, and the new calls since an id from the journal's own ids, so neither walks a ledger.
func TestRuleReadsUseIndexes(t *testing.T) {
	s, _ := openTest(t)
	for query, want := range map[string]string{
		sqlCountedPage:  "events_box_kind_ts (box=? AND kind=? AND ts>? AND ts<?)",
		sqlPageEnd:      "COVERING INDEX events_box_kind_ts (box=? AND kind=? AND ts>?)",
		sqlCountedSince: "SEARCH e USING INTEGER PRIMARY KEY (rowid>? AND rowid<?)",
	} {
		args := make([]any, strings.Count(query, "?"))
		for i := range args {
			args[i] = 1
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
		}, `EXPLAIN QUERY PLAN `+query, args...))
		if got := strings.Join(plan, "\n"); !strings.Contains(got, want) || strings.Contains(got, "TEMP B-TREE") {
			t.Errorf("%s\nplan:\n%s\nwant %s", query, got, want)
		}
	}
}
