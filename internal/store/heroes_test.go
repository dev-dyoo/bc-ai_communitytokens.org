package store

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"testing"
	"time"
)

// heroNoon is the moment the hero tests start from.
var heroNoon = time.Date(2026, 12, 28, 19, 0, 0, 0, time.UTC)

const heroDay = "2026-12-28"

// ready makes a box that may be hero of the day: joined at joined, connected now, and with one answered
// call for somebody else.
func ready(t *testing.T, s *Store, name string, joined time.Time) {
	t.Helper()
	must(t, s.InsertBox(t.Context(), Box{Name: name, OwnerKeyID: "owner-" + name, CreatedAt: joined}))
	_, err := s.OpenConnection(t.Context(), name, joined)
	must(t, err)
	answered(t, s, name, "consumer", joined.Add(time.Minute))
}

func answered(t *testing.T, s *Store, box, key string, at time.Time) {
	t.Helper()
	must(t, s.InsertUsage(t.Context(), Usage{ID: box + key + at.String(), TS: at, Box: box, KeyID: key, Status: 200}))
}

// hero asks for the hero of day at now, as the gateway does: the one that stands, or the one picked then.
func hero(t *testing.T, s *Store, day string, now time.Time) string {
	t.Helper()
	name, err := s.DayHero(t.Context(), day)
	must(t, err)
	if name != "" {
		return name
	}
	_, err = s.PickDayHero(t.Context(), day, now)
	must(t, err)
	name, err = s.DayHero(t.Context(), day)
	must(t, err)
	return name
}

func wantHero(t *testing.T, s *Store, day string, now time.Time, want string) {
	t.Helper()
	if got := hero(t, s, day, now); got != want {
		t.Fatalf("the hero of %s at %s is %q, want %q", day, now.Format(time.RFC3339), got, want)
	}
}

// TestPickDayHeroQueue: a box is in the queue when it is enrolled, switched on, shown, no test box, has
// answered a call for somebody else and was connected at some moment of the last 24 hours. Each case
// breaks one of these, which leaves the day with no hero, and mending it gives the day to the box.
func TestPickDayHeroQueue(t *testing.T) {
	joined := heroNoon.Add(-72 * time.Hour)
	exec := func(t *testing.T, s *Store, q string, args ...any) {
		t.Helper()
		_, err := s.db.ExecContext(t.Context(), q, args...)
		must(t, err)
	}
	edit := func(t *testing.T, s *Store, q string, args ...any) { // changes the ledger's rows by hand, so the totals are made again
		t.Helper()
		exec(t, s, q, args...)
		exec(t, s, `DROP TRIGGER usage_totals_add`)
		must(t, migrate(t.Context(), s.db))
	}
	sleptAt := func(at time.Time) func(*testing.T, *Store) {
		return func(t *testing.T, s *Store) { exec(t, s, `UPDATE connections SET disconnected_at=?`, at.Unix()) }
	}
	for _, tc := range []struct {
		name  string
		box   string
		spoil func(t *testing.T, s *Store)
		mend  func(t *testing.T, s *Store)
	}{
		{"switched off by the steward", "sev", func(t *testing.T, s *Store) { must(t, s.SetBoxSwitchedOff(t.Context(), "sev", true)) },
			func(t *testing.T, s *Store) { must(t, s.SetBoxSwitchedOff(t.Context(), "sev", false)) }},
		{"taken off the front page", "sev", func(t *testing.T, s *Store) { must(t, s.SetBoxFeatureOff(t.Context(), "sev", true)) },
			func(t *testing.T, s *Store) { must(t, s.SetBoxFeatureOff(t.Context(), "sev", false)) }},
		{"no call answered", "sev", func(t *testing.T, s *Store) { edit(t, s, `DELETE FROM usage`) },
			func(t *testing.T, s *Store) { answered(t, s, "sev", "consumer", joined.Add(time.Hour)) }},
		{"calls with its own key alone", "sev", func(t *testing.T, s *Store) { edit(t, s, `UPDATE usage SET key_id='owner-sev'`) },
			func(t *testing.T, s *Store) { answered(t, s, "sev", "consumer", joined.Add(time.Hour)) }},
		{"a failed call alone", "sev", func(t *testing.T, s *Store) { edit(t, s, `UPDATE usage SET status=502`) },
			func(t *testing.T, s *Store) { answered(t, s, "sev", "consumer", joined.Add(time.Hour)) }},
		{"calls of an earlier holder of the name", "sev", func(t *testing.T, s *Store) { edit(t, s, `UPDATE usage SET ts=?`, joined.Add(-time.Hour).Unix()) },
			func(t *testing.T, s *Store) { answered(t, s, "sev", "consumer", joined.Add(time.Hour)) }},
		{"asleep for 24 hours", "sev", sleptAt(heroNoon.Add(-24 * time.Hour)), sleptAt(heroNoon.Add(-24*time.Hour + time.Second))},
		{"never connected", "sev", func(t *testing.T, s *Store) { exec(t, s, `DELETE FROM connections`) },
			func(t *testing.T, s *Store) {
				_, err := s.OpenConnection(t.Context(), "sev", heroNoon)
				must(t, err)
			}},
		{"disabled", "sev", func(t *testing.T, s *Store) { must(t, s.DisableBox(t.Context(), "sev")) }, nil},
		{"a test box", "test-sev", func(*testing.T, *Store) {}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := openTest(t)
			ready(t, s, tc.box, joined)
			tc.spoil(t, s)
			wantHero(t, s, heroDay, heroNoon, "")
			if tc.mend != nil {
				tc.mend(t, s)
				wantHero(t, s, heroDay, heroNoon, tc.box)
			}
		})
	}
}

// TestDayHeroStands: a day keeps its hero however the queue changes, through a new process on the same
// file, and each next day goes to whoever has waited longest since its last turn or since it joined. A box
// that slept keeps its place.
func TestDayHeroStands(t *testing.T) {
	s, path := openTest(t)
	first := heroNoon.Add(-72 * time.Hour)
	ready(t, s, "zoe", first)
	ready(t, s, "apr", first.Add(time.Hour))
	ready(t, s, "kim", first.Add(time.Hour)) // as long as apr: the name decides
	day := func(n int) string { return fmt.Sprintf("2027-01-%02d", n) }
	at := func(n int) time.Time { return time.Date(2027, 1, n, 7, 0, 5, 0, time.UTC) }
	wantHero(t, s, day(1), at(1), "zoe")

	must(t, s.InsertBox(t.Context(), Box{Name: "abe", OwnerKeyID: "owner-abe", CreatedAt: first.Add(-time.Hour)})) // older than all, and ready from now on
	_, err := s.OpenConnection(t.Context(), "abe", at(1))
	must(t, err)
	answered(t, s, "abe", "consumer", at(1))
	s2, err := Open(t.Context(), path)
	must(t, err)
	defer func() { _ = s2.Close() }()
	for _, st := range []*Store{s, s2} {
		wantHero(t, st, day(1), at(1).Add(20*time.Hour), "zoe")
	}

	wantHero(t, s, day(2), at(2), "abe")
	_, err = s.db.ExecContext(t.Context(), `UPDATE connections SET disconnected_at=? WHERE box='apr'`, at(1).Unix())
	must(t, err)
	wantHero(t, s, day(3), at(3), "kim") // apr sleeps through its turn
	_, err = s.OpenConnection(t.Context(), "apr", at(3).Add(time.Hour))
	must(t, err)
	wantHero(t, s, day(3), at(3).Add(2*time.Hour), "kim")
	wantHero(t, s, day(4), at(4), "apr")
	wantHero(t, s, day(5), at(5), "zoe")
}

// TestDayHeroStepsDown: a hero that the steward takes off, switches off or disables, and one that leaves,
// steps down at once and the next in the queue has the rest of the day. Taken back the same day, it is
// that day's hero again. A name that is taken again starts to wait from its new joining.
func TestDayHeroStepsDown(t *testing.T) {
	joined := heroNoon.Add(-72 * time.Hour)
	for _, tc := range []struct {
		name string
		off  func(ctx context.Context, s *Store) error
		on   func(ctx context.Context, s *Store) error
	}{
		{"feature-off", func(ctx context.Context, s *Store) error { return s.SetBoxFeatureOff(ctx, "apr", true) }, func(ctx context.Context, s *Store) error { return s.SetBoxFeatureOff(ctx, "apr", false) }},
		{"box-off", func(ctx context.Context, s *Store) error { return s.SetBoxSwitchedOff(ctx, "apr", true) }, func(ctx context.Context, s *Store) error { return s.SetBoxSwitchedOff(ctx, "apr", false) }},
		{"disable-box", func(ctx context.Context, s *Store) error { return s.DisableBox(ctx, "apr") }, nil},
		{"release", func(ctx context.Context, s *Store) error { return s.ReleaseBox(ctx, "apr") }, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := openTest(t)
			ready(t, s, "apr", joined)
			ready(t, s, "kim", joined.Add(time.Hour))
			ready(t, s, "zoe", joined.Add(2*time.Hour))
			wantHero(t, s, heroDay, heroNoon, "apr")
			must(t, tc.off(t.Context(), s))
			if name, err := s.DayHero(t.Context(), heroDay); err != nil || name != "" {
				t.Fatalf("the hero that stepped down still stands: %q %v", name, err)
			}
			wantHero(t, s, heroDay, heroNoon.Add(time.Hour), "kim")
			if tc.on != nil {
				must(t, tc.on(t.Context(), s))
				wantHero(t, s, heroDay, heroNoon.Add(2*time.Hour), "apr")
			} else if tc.name == "release" { // the name's next holder has had no turn
				ready(t, s, "apr", heroNoon)
				wantHero(t, s, heroDay, heroNoon.Add(2*time.Hour), "kim")
			}
			wantHero(t, s, "2026-12-29", heroNoon.Add(24*time.Hour), "zoe")
		})
	}
}

// TestSetBoxFeatureOff: the steward's choice is one column of the box's row that every read of it carries,
// and an unknown name is ErrNoRows.
func TestSetBoxFeatureOff(t *testing.T) {
	s, _ := openTest(t)
	ready(t, s, "sev", heroNoon)
	if err := s.SetBoxFeatureOff(t.Context(), "nobody", true); !errors.Is(err, ErrNoRows) {
		t.Fatalf("an unknown box: %v, want ErrNoRows", err)
	}
	for _, off := range []bool{true, true, false, false} {
		must(t, s.SetBoxFeatureOff(t.Context(), "sev", off))
		b, err := s.GetBox(t.Context(), "sev")
		if err != nil || b.FeatureOff != off || b.Disabled || b.SwitchedOff {
			t.Fatalf("GetBox after feature off %v: %+v %v", off, b, err)
		}
		if bs, err := s.ListBoxes(t.Context()); err != nil || len(bs) != 1 || bs[0].FeatureOff != off {
			t.Fatalf("ListBoxes after feature off %v: %+v %v", off, bs, err)
		}
	}
}

// TestPickDayHeroOnce: many processes that pick at once on one file agree, and one turn is spent.
func TestPickDayHeroOnce(t *testing.T) {
	s, path := openTest(t)
	for i := range 5 {
		ready(t, s, fmt.Sprintf("box-%d", i), heroNoon.Add(time.Duration(i-80)*time.Hour))
	}
	stores := []*Store{s}
	for range 3 {
		other, err := Open(t.Context(), path)
		must(t, err)
		defer func() { _ = other.Close() }()
		stores = append(stores, other)
	}
	type answer struct {
		picked bool
		err    error
	}
	got := make(chan answer)
	for _, st := range stores {
		go func() {
			picked, err := st.PickDayHero(t.Context(), heroDay, heroNoon)
			got <- answer{picked, err}
		}()
	}
	picks := 0
	for range stores {
		a := <-got
		must(t, a.err)
		if a.picked {
			picks++
		}
	}
	if picks != 1 {
		t.Errorf("%d of %d processes picked, want one", picks, len(stores))
	}
	for _, st := range stores {
		wantHero(t, st, heroDay, heroNoon, "box-0")
	}
	wantHero(t, s, "2026-12-29", heroNoon.Add(24*time.Hour), "box-1")
}

// TestHeroYear plays a year with a join about every ten days, where each box is awake on its own share of
// days. Every day goes to a box that was awake and had waited longest, as a plain list of last turns
// says it, and boxes that were awake all year and joined before it have turns within one of each other.
func TestHeroYear(t *testing.T) {
	t.Parallel()
	s, _ := openTest(t)
	_, err := s.db.ExecContext(t.Context(), `PRAGMA synchronous=OFF`) // a year of writes to a file that is thrown away
	must(t, err)
	rng := rand.New(rand.NewPCG(1, 2)) //nolint:gosec // G404: a repeatable year for a test
	start := time.Date(2027, 1, 1, 7, 0, 0, 0, time.UTC)
	since := map[string]time.Time{} // since its last turn, or since it joined
	share := map[string]float64{}
	var names []string
	join := func(at time.Time, awake float64) {
		name := fmt.Sprintf("b%03d", len(names))
		ready(t, s, name, at)
		names, since[name], share[name] = append(names, name), at, awake
	}
	for i := range 15 {
		awake := 1.0
		if i >= 5 {
			awake = 0.2 + 0.8*rng.Float64()
		}
		join(start.Add(time.Duration(i-20)*24*time.Hour), awake)
	}
	turns := map[string]int{}
	for d := range 365 {
		now := start.Add(time.Duration(d) * 24 * time.Hour)
		want, awake := "", ","
		for _, n := range names {
			if rng.Float64() >= share[n] {
				continue
			}
			awake += n + ","
			if want == "" || since[n].Before(since[want]) {
				want = n
			}
		}
		_, err := s.db.ExecContext(t.Context(), `UPDATE connections SET disconnected_at=CASE WHEN instr(?, ','||box||',')>0 THEN ? ELSE ? END`,
			awake, now.Add(-time.Hour).Unix(), now.Add(-30*time.Hour).Unix())
		must(t, err)
		wantHero(t, s, now.Format(time.DateOnly), now, want)
		since[want] = now
		turns[want]++
		if rng.Float64() < 0.1 {
			join(now.Add(time.Hour), 0.2+0.8*rng.Float64())
		}
	}
	var all []int
	for _, n := range names[:5] {
		all = append(all, turns[n])
	}
	if lo, hi := slices.Min(all), slices.Max(all); hi-lo > 1 || lo < 5 {
		t.Errorf("the five boxes awake all year had %v turns, want them within one of each other", all)
	}
	for _, n := range names {
		if turns[n] == 0 && since[n].Before(start.Add(200*24*time.Hour)) {
			t.Errorf("%s joined at %s, was awake on %.0f %% of days and had no turn", n, since[n].Format(time.DateOnly), 100*share[n])
		}
	}
	t.Logf("%d boxes after the year; turns of the five that never slept: %v", len(names), all)
}
