package store

import (
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"
)

// premieredEntry makes an entry live and puts it in front for an hour from deskNow, with a premiere.
func premieredEntry(t *testing.T, s *Store, name string) {
	t.Helper()
	sendEntry(t, s, testEntry("r-"+name, name, "k-"+name))
	decideEntry(t, s, "r-"+name, EntryLive, false)
	must(t, s.FeatureShowcaseEntry(t.Context(), name, ShowcaseFront{Since: deskNow, Until: deskNow.Add(time.Hour)}, true))
}

// premiereOf is since when a live entry has a premiere, in every way to read it.
func premiereOf(t *testing.T, s *Store, name string) time.Time {
	t.Helper()
	e, err := s.LiveShowcaseEntry(t.Context(), name)
	must(t, err)
	es, err := s.LiveShowcaseEntries(t.Context())
	must(t, err)
	mine, err := s.ShowcaseEntriesOf(t.Context(), e.KeyID)
	must(t, err)
	for where, list := range map[string][]ShowcaseEntry{"the shelf": es, "the maker's list": mine} {
		for _, l := range list {
			if l.Revision == e.Revision && !l.Premiere.Equal(e.Premiere) {
				t.Errorf("%s: %s has a premiere since %v, and on its own since %v", where, name, l.Premiere, e.Premiere)
			}
			if l.Revision != e.Revision && l.State != EntryLive && !l.Premiere.IsZero() {
				t.Errorf("%s: the version %s, which is %s, has a premiere", where, l.Revision, l.State)
			}
		}
	}
	return e.Premiere
}

// TestShowcasePremierePress: one press gives an entry its place in front and its premiere, or neither. A press
// without the tick makes none and takes none away, and a second premiere of the same entry is the first one.
func TestShowcasePremierePress(t *testing.T) {
	s, _ := openTest(t)
	press := func(name string, from time.Duration, premiere bool) error {
		return s.FeatureShowcaseEntry(t.Context(), name, ShowcaseFront{Since: deskNow.Add(from)}, premiere)
	}
	if err := press("moss", 0, true); !errors.Is(err, ErrNoRows) {
		t.Errorf("an entry that is not live: %v, want ErrNoRows", err)
	}
	for i := range MaxFront + 1 {
		name := fmt.Sprintf("a-%d", i)
		sendEntry(t, s, testEntry("r-"+name, name, "k-"+name))
		decideEntry(t, s, "r-"+name, EntryLive, false)
	}
	must(t, press("a-0", 0, false))
	if at := premiereOf(t, s, "a-0"); !at.IsZero() {
		t.Errorf("a press without the tick made a premiere at %v", at)
	}
	must(t, press("a-0", time.Minute, true)) // through "Change it"
	if at := premiereOf(t, s, "a-0"); !at.Equal(deskNow.Add(time.Minute)) {
		t.Errorf("the premiere is since %v", at)
	}
	must(t, press("a-0", 2*time.Minute, true))
	must(t, press("a-0", 3*time.Minute, false))
	if at := premiereOf(t, s, "a-0"); !at.Equal(deskNow.Add(time.Minute)) {
		t.Errorf("after two more presses the premiere is since %v", at)
	}
	must(t, press("a-1", 0, false))
	must(t, press("a-2", 0, false))
	if err := press("a-3", 0, true); !errors.Is(err, ErrFrontFull) {
		t.Errorf("a fourth in front: %v, want ErrFrontFull", err)
	}
	if e, err := s.LiveShowcaseEntry(t.Context(), "a-3"); err != nil || !e.Front.Since.IsZero() || !e.Premiere.IsZero() {
		t.Errorf("the press that was refused left %v and %v, %v", e.Front, e.Premiere, err)
	}
	if n := count(t, s, "showcase_premieres"); n != 1 {
		t.Errorf("%d premieres, want 1", n)
	}
}

// TestShowcasePremiereOutlivesTheFront: the premiere stays when the time in front is over, when the steward
// stops it, and when the maker's next version goes live. It ends with a press of its own, once.
func TestShowcasePremiereOutlivesTheFront(t *testing.T) {
	s, _ := openTest(t)
	premieredEntry(t, s, "moss")
	must(t, s.PruneDesk(t.Context(), deskNow.Add(2*time.Hour)))
	if n := count(t, s, "showcase_features"); n != 0 {
		t.Fatalf("%d places in front after the hour", n)
	}
	if premiereOf(t, s, "moss").IsZero() {
		t.Error("the premiere ended with the time in front")
	}
	must(t, s.FeatureShowcaseEntry(t.Context(), "moss", ShowcaseFront{Since: deskNow}, false))
	must(t, s.UnfeatureShowcaseEntry(t.Context(), "moss"))
	sendEntry(t, s, testEntry("r-next", "moss", "k-moss"))
	if premiereOf(t, s, "moss").IsZero() {
		t.Error("the premiere ended when the steward stopped the place in front")
	}
	decideEntry(t, s, "r-next", EntryLive, false)
	if premiereOf(t, s, "moss").IsZero() {
		t.Error("the premiere ended with a new version")
	}
	must(t, s.EndShowcasePremiere(t.Context(), "moss"))
	if at := premiereOf(t, s, "moss"); !at.IsZero() {
		t.Errorf("after its end it is there since %v", at)
	}
	for _, name := range []string{"moss", "none"} {
		if err := s.EndShowcasePremiere(t.Context(), name); !errors.Is(err, ErrNoRows) {
			t.Errorf("the end of a premiere that %s lacks: %v, want ErrNoRows", name, err)
		}
	}
	must(t, s.FeatureShowcaseEntry(t.Context(), "moss", ShowcaseFront{Since: deskNow.Add(time.Hour)}, true))
	if at := premiereOf(t, s, "moss"); !at.Equal(deskNow.Add(time.Hour)) {
		t.Errorf("a new premiere is since %v", at)
	}
}

// TestShowcasePremiereAndTheShelf: the premiere of an entry that the steward took down waits as long as Undo
// does, and comes back with it. It ends with the entry in every other way to leave the shelf.
func TestShowcasePremiereAndTheShelf(t *testing.T) {
	down := func(s *Store, t *testing.T) error { return s.RemoveShowcaseEntry(t.Context(), "moss", "", deskNow) }
	for _, c := range []struct {
		name string
		do   []func(s *Store, t *testing.T) error
		left int
	}{
		{"taken down, within the time of Undo", []func(s *Store, t *testing.T) error{down, func(s *Store, t *testing.T) error {
			return s.PruneDesk(t.Context(), deskNow.Add(UndoTime-time.Second))
		}}, 1},
		{"taken down and undone", []func(s *Store, t *testing.T) error{down, func(s *Store, t *testing.T) error {
			_, err := s.UndoShowcaseDecision(t.Context(), "moss", deskNow.Add(time.Minute))
			if err == nil && premiereOf(t, s, "moss").IsZero() {
				err = errors.New("it came back without its premiere")
			}
			return err
		}}, 1},
		{"taken down for good", []func(s *Store, t *testing.T) error{down, func(s *Store, t *testing.T) error {
			return s.PruneDesk(t.Context(), deskNow.Add(UndoTime))
		}}, 0},
		{"forgotten", []func(s *Store, t *testing.T) error{down, func(s *Store, t *testing.T) error {
			return s.ForgetShowcaseUndo(t.Context(), "moss")
		}}, 0},
		{"sent again by its maker", []func(s *Store, t *testing.T) error{down, func(s *Store, t *testing.T) error {
			return s.SendShowcaseEntry(t.Context(), testEntry("r-again", "moss", "k-moss"), DefaultEntryLimits)
		}}, 0},
		{"taken down by its maker", []func(s *Store, t *testing.T) error{func(s *Store, t *testing.T) error {
			return s.RemoveShowcaseEntry(t.Context(), "moss", "k-moss", deskNow)
		}}, 0},
		{"the approval taken back", []func(s *Store, t *testing.T) error{func(s *Store, t *testing.T) error {
			_, err := s.UndoShowcaseDecision(t.Context(), "moss", entryDay.Add(time.Hour+time.Minute))
			return err
		}}, 0},
		{"taken down by an older release", []func(s *Store, t *testing.T) error{func(s *Store, t *testing.T) error {
			_, err := s.db.ExecContext(t.Context(), `UPDATE showcase_entries SET state='removed' WHERE name='moss'`)
			return err
		}, func(s *Store, t *testing.T) error { // the older one drops the place in front too
			_, err := s.db.ExecContext(t.Context(), `DELETE FROM showcase_features; DELETE FROM showcase_undo; DELETE FROM showcase_undo_rows`)
			return err
		}, func(s *Store, t *testing.T) error { return s.PruneDesk(t.Context(), deskNow) }}, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, _ := openTest(t)
			premieredEntry(t, s, "moss")
			premieredEntry(t, s, "fern") // which nothing here is about
			for _, do := range c.do {
				must(t, do(s, t))
			}
			if n := count(t, s, "showcase_premieres"); n != c.left+1 {
				t.Errorf("%d premieres, want %d", n, c.left+1)
			}
			if premiereOf(t, s, "fern").IsZero() {
				t.Error("another entry lost its premiere")
			}
		})
	}
}

// TestShowcasePremiereNeedsTheTable: a database of the release before gets the table when it opens, with its
// entries in front as they were, and they have no premiere.
func TestShowcasePremiereNeedsTheTable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ct.db")
	s, err := Open(t.Context(), path)
	must(t, err)
	premieredEntry(t, s, "moss")
	must(t, s.Close())
	old, err := sql.Open("sqlite", path)
	must(t, err)
	_, err = old.ExecContext(t.Context(), `DROP TABLE showcase_premieres`)
	must(t, err)
	must(t, old.Close())
	s, err = Open(t.Context(), path)
	must(t, err)
	t.Cleanup(func() { _ = s.Close() })
	e, err := s.LiveShowcaseEntry(t.Context(), "moss")
	must(t, err)
	if !e.Front.At(deskNow) || !e.Premiere.IsZero() {
		t.Errorf("after the upgrade: %+v, a premiere since %v", e.Front, e.Premiere)
	}
}
