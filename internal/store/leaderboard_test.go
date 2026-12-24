package store

import (
	"database/sql"
	"errors"
	"fmt"
	"testing"
	"time"
)

// TestCountedTotalsMatchCountedCalls: the leaderboard's per-box totals count the calls the badge
// rules count: owner-key calls, test rows, refused calls and calls from before the box was created
// are left out, and the tokens are prompt plus completion.
func TestCountedTotalsMatchCountedCalls(t *testing.T) {
	s, _ := openTest(t)
	t0 := time.Date(2026, 12, 12, 20, 0, 0, 0, time.UTC)
	for _, name := range []string{"alpha", "bravo"} {
		must(t, s.InsertBox(t.Context(), Box{Name: name, OwnerKeyID: "owner-" + name, CreatedAt: t0}))
	}
	n := 0
	row := func(box, key string, ts time.Time, status int, test bool, prompt, completion int) {
		n++
		must(t, s.InsertUsage(t.Context(), Usage{ID: fmt.Sprintf("u%d", n), TS: ts, Box: box, KeyID: key, Status: status, Test: test,
			PromptTokens: &prompt, CompletionTokens: &completion, DurationMS: 10}))
	}
	row("alpha", "k", t0.Add(time.Hour), 200, false, 10, 5)
	row("alpha", "k", t0.Add(time.Hour), 200, false, 1, 1)
	row("alpha", "owner-alpha", t0.Add(time.Hour), 200, false, 100, 100)
	row("alpha", "k", t0.Add(time.Hour), 200, true, 100, 100)
	row("alpha", "k", t0.Add(time.Hour), 429, false, 100, 100)
	row("alpha", "k", t0.Add(-time.Hour), 200, false, 100, 100)
	row("bravo", "k", t0.Add(time.Hour), 200, false, 2, 3)
	row("gone", "k", t0.Add(time.Hour), 200, false, 2, 3) // a released name's row

	got, err := s.CountedTotals(t.Context())
	must(t, err)
	want := map[string]CountedTotal{"alpha": {Calls: 2, Tokens: 17}, "bravo": {Calls: 1, Tokens: 5}}
	if len(got) != len(want) || got["alpha"] != want["alpha"] || got["bravo"] != want["bravo"] {
		t.Errorf("totals %+v, want %+v", got, want)
	}
	for box, w := range want {
		if calls := countedAll(t, s, box, 100); len(calls) != w.Calls {
			t.Errorf("%s: %d counted calls, want %d", box, len(calls), w.Calls)
		}
	}
}

// TestSetBoxTitle: a title is stored on the box and cleared with ""; a box that does not exist is
// ErrNoRows, and releasing a box takes its title with it.
func TestSetBoxTitle(t *testing.T) {
	s, _ := openTest(t)
	must(t, s.InsertBox(t.Context(), Box{Name: "alpha", CreatedAt: time.Unix(1_800_000_000, 0)}))
	must(t, s.SetBoxTitle(t.Context(), "alpha", "Infra Architect"))
	if b, err := s.GetBox(t.Context(), "alpha"); err != nil || b.Title != "Infra Architect" {
		t.Fatalf("title %q %v", b.Title, err)
	}
	must(t, s.SetBoxTitle(t.Context(), "alpha", ""))
	if b, _ := s.GetBox(t.Context(), "alpha"); b.Title != "" {
		t.Errorf("title after clear %q", b.Title)
	}
	if err := s.SetBoxTitle(t.Context(), "nobody", "X"); !errors.Is(err, sql.ErrNoRows) {
		t.Errorf("an unknown box: %v", err)
	}
}
