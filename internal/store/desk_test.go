package store

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

var deskNow = entryDay.Add(2 * time.Hour)

func testLook(id string) ShowcaseLook {
	return ShowcaseLook{ID: id, Letters: "moonlight", Place: "top", Side: 7, Closer: 120, X: 50, Y: 40, Cover: []byte("dressed " + id), CoverType: "image/jpeg"}
}

// deskRows is everything that a decision may change about the entries, as text to compare.
func deskRows(t *testing.T, s *Store) string {
	t.Helper()
	var out []string
	for _, query := range []string{
		`SELECT revision||'|'||name||'|'||state||'|'||reason||'|'||ip||'|'||pool||'|'||decided_at||'|'||cover_type||'|'||COALESCE(hex(cover),'none')||'|'||title FROM showcase_entries ORDER BY revision`,
		`SELECT revision||'|'||id||'|'||hex(cover) FROM showcase_looks ORDER BY revision`,
		`SELECT name||'|'||since||'|'||until||'|'||big FROM showcase_features ORDER BY name`,
		`SELECT name||'|'||since FROM showcase_premieres ORDER BY name`,
	} {
		must(t, scanRows(t.Context(), s.db, scanString(&out), query))
	}
	return strings.Join(out, "\n")
}

// TestShowcaseUndo: a decision and its Undo leave every row as it was, the pictures that the decision
// dropped, the look and the place in front included.
func TestShowcaseUndo(t *testing.T) {
	for _, c := range []struct {
		name string
		act  func(s *Store) error
	}{
		{"approve the first version", func(s *Store) error {
			_, err := s.DecideShowcaseEntry(t.Context(), "new", EntryLive, "", true, deskNow)
			return err
		}},
		{"approve in place of the live one", func(s *Store) error {
			_, err := s.DecideShowcaseEntry(t.Context(), "r2", EntryLive, "", false, deskNow)
			return err
		}},
		{"ask", func(s *Store) error {
			_, err := s.DecideShowcaseEntry(t.Context(), "r2", EntryAsk, "because", false, deskNow)
			return err
		}},
		{"decline", func(s *Store) error {
			_, err := s.DecideShowcaseEntry(t.Context(), "r2", EntryDeclined, "because", false, deskNow)
			return err
		}},
		{"give the strip", func(s *Store) error {
			_, err := s.DecideShowcaseEntry(t.Context(), "r1", EntryLive, "", true, deskNow)
			return err
		}},
		{"take down", func(s *Store) error { return s.RemoveShowcaseEntry(t.Context(), "moss", "", deskNow) }},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, _ := openTest(t)
			sendEntry(t, s, testEntry("r1", "moss", "k1"))
			must(t, s.SetShowcaseLook(t.Context(), "r1", testLook("aa")))
			decideEntry(t, s, "r1", EntryLive, false)
			must(t, s.FeatureShowcaseEntry(t.Context(), "moss", ShowcaseFront{Since: deskNow, Until: deskNow.Add(time.Hour), Big: true}, true))
			sendEntry(t, s, testEntry("r2", "moss", "k1"))
			sendEntry(t, s, testEntry("new", "fern", "k2"))
			before := deskRows(t, s)
			must(t, c.act(s))
			if deskRows(t, s) == before {
				t.Fatal("the decision changed nothing")
			}
			must(t, s.PruneDesk(t.Context(), deskNow.Add(UndoTime-time.Second))) // what Undo needs stays until then
			name := "moss"
			if strings.HasPrefix(c.name, "approve the first") {
				name = "fern"
			}
			undos, err := s.ShowcaseUndos(t.Context(), deskNow.Add(time.Minute))
			must(t, err)
			if len(undos) == 0 || undos[0].Name != name || undos[0].Title != "Title "+name || !undos[0].Until.Equal(deskNow.Add(UndoTime)) {
				t.Errorf("what can be undone: %+v", undos)
			}
			undos, err = s.ShowcaseUndos(t.Context(), deskNow.Add(UndoTime))
			must(t, err)
			if len(undos) != 0 {
				t.Errorf("offered after its time: %+v", undos)
			}
			if _, err := s.UndoShowcaseDecision(t.Context(), name, deskNow.Add(UndoTime-time.Second)); err != nil {
				t.Fatal(err)
			}
			if got := deskRows(t, s); got != before {
				t.Errorf("after the decision and back:\n%s\nwant\n%s", got, before)
			}
			if _, err := s.UndoShowcaseDecision(t.Context(), name, deskNow.Add(time.Minute)); !errors.Is(err, ErrNoUndo) {
				t.Errorf("a second Undo: %v, want ErrNoUndo", err)
			}
		})
	}
}

// TestShowcaseUndoEnds: Undo is gone after its time, after the maker did something, and once the steward
// wants the pictures forgotten.
func TestShowcaseUndoEnds(t *testing.T) {
	for _, c := range []struct {
		name string
		then func(s *Store) error
		at   time.Duration
		left string // the state of r1 afterwards
	}{
		{"late", func(*Store) error { return nil }, UndoTime, "declined"},
		{"swept", func(s *Store) error { return s.PruneDesk(t.Context(), deskNow.Add(UndoTime)) }, time.Minute, "declined"},
		{"forgotten", func(s *Store) error { return s.ForgetShowcaseUndo(t.Context(), "moss") }, time.Minute, "declined"},
		{"a new version", func(s *Store) error {
			return s.SendShowcaseEntry(t.Context(), testEntry("r2", "moss", "k1"), DefaultEntryLimits)
		}, time.Minute, "declined"},
		{"a new name", func(s *Store) error {
			return s.RenameShowcaseEntry(t.Context(), testEntry("r2", "fern", "k1"), "moss", DefaultEntryLimits)
		}, time.Minute, "declined"},
	} {
		s, _ := openTest(t)
		sendEntry(t, s, testEntry("r1", "moss", "k1"))
		must(t, s.SetShowcaseLook(t.Context(), "r1", testLook("aa")))
		_, err := s.DecideShowcaseEntry(t.Context(), "r1", EntryDeclined, "no", false, deskNow)
		must(t, err)
		must(t, c.then(s))
		if _, err := s.UndoShowcaseDecision(t.Context(), "moss", deskNow.Add(c.at)); !errors.Is(err, ErrNoUndo) {
			t.Errorf("%s: %v, want ErrNoUndo", c.name, err)
		}
		if got := entryAt(t, s, "r1").State; got != c.left {
			t.Errorf("%s: r1 is %s", c.name, got)
		}
		must(t, s.PruneDesk(t.Context(), deskNow.Add(UndoTime)))
		for _, table := range []string{"showcase_undo", "showcase_undo_rows"} {
			if n := count(t, s, table); n != 0 {
				t.Errorf("%s: %s has %d rows left", c.name, table, n)
			}
		}
		if _, err := s.ShowcaseLookOf(t.Context(), "r1"); !errors.Is(err, ErrNoRows) {
			t.Errorf("%s: the declined version keeps its look: %v", c.name, err)
		}
	}

	// A maker who takes the entry down means all of it, at once.
	s, _ := openTest(t)
	sendEntry(t, s, testEntry("r1", "moss", "k1"))
	decideEntry(t, s, "r1", EntryLive, false)
	sendEntry(t, s, testEntry("r2", "moss", "k1"))
	_, err := s.DecideShowcaseEntry(t.Context(), "r2", EntryLive, "", false, deskNow)
	must(t, err)
	must(t, s.RemoveShowcaseEntry(t.Context(), "moss", "k1", deskNow))
	if n := count(t, s, "showcase_undo_rows"); n != 0 {
		t.Errorf("the maker took the entry down, and %d pictures stay for Undo", n)
	}
	if _, err := s.UndoShowcaseDecision(t.Context(), "moss", deskNow); !errors.Is(err, ErrNoUndo) {
		t.Errorf("the steward undid it: %v", err)
	}
}

// TestShowcaseUndoFullShelf: an entry that was taken down comes back only while the shelf has room.
func TestShowcaseUndoFullShelf(t *testing.T) {
	s, _ := openTest(t)
	sendEntry(t, s, testEntry("r1", "moss", "k1"))
	decideEntry(t, s, "r1", EntryLive, false)
	must(t, s.RemoveShowcaseEntry(t.Context(), "moss", "", deskNow))
	for i := range MaxLiveShowcaseEntries {
		_, err := s.db.ExecContext(t.Context(), `INSERT INTO showcase_entries(revision,name,key_id,kind,state,sent_at) VALUES(?,?,'k','game','live',1)`,
			fmt.Sprintf("x%d", i), fmt.Sprintf("x%d", i))
		must(t, err)
	}
	if _, err := s.UndoShowcaseDecision(t.Context(), "moss", deskNow); !errors.Is(err, ErrEntryShelfFull) {
		t.Errorf("onto a full shelf: %v, want ErrEntryShelfFull", err)
	}
	if got := entryAt(t, s, "r1").State; got != EntryRemoved {
		t.Errorf("r1 is %s", got)
	}
}

// TestShowcaseLook: a look comes back with its cover, lists have it without the cover, a version keeps its
// own, and a version that is gone takes none.
func TestShowcaseLook(t *testing.T) {
	s, _ := openTest(t)
	if err := s.SetShowcaseLook(t.Context(), "r1", testLook("aa")); !errors.Is(err, ErrNoRows) {
		t.Errorf("a look for an unknown version: %v, want ErrNoRows", err)
	}
	sendEntry(t, s, testEntry("r1", "moss", "k1"))
	if _, err := s.ShowcaseLookOf(t.Context(), "r1"); !errors.Is(err, ErrNoRows) {
		t.Errorf("a version without a look: %v, want ErrNoRows", err)
	}
	must(t, s.SetShowcaseLook(t.Context(), "r1", testLook("aa")))
	must(t, s.SetShowcaseLook(t.Context(), "r1", testLook("bb")))
	got, err := s.ShowcaseLookOf(t.Context(), "r1")
	must(t, err)
	if fmt.Sprintf("%+v", got) != fmt.Sprintf("%+v", testLook("bb")) {
		t.Errorf("read back %+v", got)
	}
	decideEntry(t, s, "r1", EntryLive, false)
	live, err := s.LiveShowcaseEntry(t.Context(), "moss")
	must(t, err)
	if live.Look.ID != "bb" || string(live.Look.Cover) != "dressed bb" || string(live.Cover) != "picture r1" {
		t.Errorf("the live entry: look %+v, own cover %q", live.Look, live.Cover)
	}
	lists := map[string]func() ([]ShowcaseEntry, error){
		"the shelf": func() ([]ShowcaseEntry, error) { return s.LiveShowcaseEntries(t.Context()) },
		"the key's": func() ([]ShowcaseEntry, error) { return s.ShowcaseEntriesOf(t.Context(), "k1") },
	}
	for name, list := range lists {
		es, err := list()
		must(t, err)
		if len(es) != 1 || es[0].Look.ID != "bb" || es[0].Look.Side != 7 || es[0].Look.Cover != nil {
			t.Errorf("%s: %+v", name, es)
		}
	}
	must(t, s.SetShowcaseLook(t.Context(), "r1", testLook("cc"))) // the shelf sees a box that was dressed again
	if es, err := s.LiveShowcaseEntries(t.Context()); err != nil || es[0].Look.ID != "cc" {
		t.Errorf("after a new look: %+v, %v", es, err)
	}
	must(t, s.RemoveShowcaseEntry(t.Context(), "moss", "", deskNow))
	if err := s.SetShowcaseLook(t.Context(), "r1", testLook("dd")); !errors.Is(err, ErrStale) {
		t.Errorf("a look for a version that was taken down: %v, want ErrStale", err)
	}
}

// TestShowcaseFront: up to three live entries stand in front, one of them as the big box, until their time
// is over or the entry goes. A new version keeps the place.
func TestShowcaseFront(t *testing.T) {
	s, _ := openTest(t)
	front := func(name string, from, long time.Duration, big bool) error {
		f := ShowcaseFront{Since: deskNow.Add(from), Big: big}
		if long > 0 {
			f.Until = f.Since.Add(long)
		}
		return s.FeatureShowcaseEntry(t.Context(), name, f, false)
	}
	if err := front("a-1", 0, 0, false); !errors.Is(err, ErrNoRows) {
		t.Errorf("an entry that does not exist: %v, want ErrNoRows", err)
	}
	for i := range 5 {
		name := fmt.Sprintf("a-%d", i+1)
		sendEntry(t, s, testEntry("r"+name, name, "key"+name))
		decideEntry(t, s, "r"+name, EntryLive, false)
	}
	must(t, front("a-1", 0, time.Hour, true))
	must(t, front("a-2", time.Second, 0, true)) // takes the big place over
	must(t, front("a-3", 2*time.Second, 0, false))
	if err := front("a-4", 3*time.Second, 0, false); !errors.Is(err, ErrFrontFull) {
		t.Errorf("a fourth: %v, want ErrFrontFull", err)
	}
	must(t, front("a-3", 4*time.Second, 0, false)) // one that stands there already has its place
	must(t, front("a-4", 2*time.Hour, 0, false))   // the first one's hour is over
	state := func() string {
		t.Helper()
		es, err := s.LiveShowcaseEntries(t.Context())
		must(t, err)
		var out []string
		for _, e := range es {
			if e.Front.At(deskNow.Add(2 * time.Hour)) {
				out = append(out, fmt.Sprintf("%s %v", e.Name, e.Front.Big))
			}
		}
		slices.Sort(out)
		return strings.Join(out, ", ")
	}
	if got := state(); got != "a-2 true, a-3 false, a-4 false" {
		t.Errorf("in front: %s", got)
	}
	sendEntry(t, s, testEntry("next", "a-2", "keya-2"))
	decideEntry(t, s, "next", EntryLive, false)
	if got := state(); got != "a-2 true, a-3 false, a-4 false" {
		t.Errorf("after a new version: %s", got)
	}
	must(t, s.RemoveShowcaseEntry(t.Context(), "a-2", "keya-2", deskNow))
	must(t, s.UnfeatureShowcaseEntry(t.Context(), "a-3"))
	if err := s.UnfeatureShowcaseEntry(t.Context(), "a-3"); !errors.Is(err, ErrNoRows) {
		t.Errorf("stopping it twice: %v, want ErrNoRows", err)
	}
	if got := state(); got != "a-4 false" {
		t.Errorf("after one was taken down and one was stopped: %s", got)
	}
	if n := count(t, s, "showcase_features"); n != 2 { // a-1, whose time is over, and a-4
		t.Errorf("%d rows of features", n)
	}
	must(t, s.PruneDesk(t.Context(), deskNow.Add(3*time.Hour)))
	if n := count(t, s, "showcase_features"); n != 1 {
		t.Errorf("%d rows of features after the sweep", n)
	}
}

// TestDeskLog: the log holds who decided what and when, the newest first, and forgets after 400 days.
func TestDeskLog(t *testing.T) {
	s, _ := openTest(t)
	must(t, s.LogDesk(t.Context(), DeskAct{At: deskNow, Revision: "r1", Act: "live", Passkey: 2}))
	must(t, s.LogDesk(t.Context(), DeskAct{At: deskNow.Add(time.Hour), Revision: "r1", Act: "undo"}))
	got, err := s.DeskLog(t.Context(), deskNow.Add(-time.Hour))
	must(t, err)
	if len(got) != 2 || got[0].Act != "undo" || got[1].Passkey != 2 || !got[1].At.Equal(deskNow) {
		t.Errorf("the log: %+v", got)
	}
	must(t, s.PruneDesk(t.Context(), deskNow.Add(deskLogTime+time.Minute)))
	if n := count(t, s, "desk_log"); n != 1 {
		t.Errorf("%d lines after 400 days, want the later one", n)
	}
}

func count(t *testing.T, s *Store, table string) int {
	t.Helper()
	var n int
	must(t, s.db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM `+table).Scan(&n))
	return n
}

// TestShowcaseFrontNeedsALiveEntry: a place in front ends when its entry leaves the shelf by any way: when an
// approval is taken back, and when an older release, which knows of no places, took the entry down. It then
// holds no place against others, and a later approval under the name starts without it.
func TestShowcaseFrontNeedsALiveEntry(t *testing.T) {
	s, _ := openTest(t)
	live := func(name string) {
		t.Helper()
		sendEntry(t, s, testEntry("r"+name, name, "key"+name))
		decideEntry(t, s, "r"+name, EntryLive, false)
	}
	front := func(name string) error {
		return s.FeatureShowcaseEntry(t.Context(), name, ShowcaseFront{Since: deskNow, Big: true}, false)
	}
	live("a-1")
	must(t, front("a-1"))
	_, err := s.UndoShowcaseDecision(t.Context(), "a-1", entryDay.Add(time.Hour+time.Minute))
	must(t, err)
	if n := count(t, s, "showcase_features"); n != 0 {
		t.Errorf("%d places in front after the approval was taken back", n)
	}
	decideEntry(t, s, "ra-1", EntryLive, false)
	e, err := s.LiveShowcaseEntry(t.Context(), "a-1")
	must(t, err)
	if !e.Front.Since.IsZero() {
		t.Errorf("approved again it stands in front since %v", e.Front.Since)
	}

	must(t, front("a-1"))
	for _, name := range []string{"a-2", "a-3"} {
		live(name)
		must(t, front(name))
	}
	live("a-4")
	_, err = s.db.ExecContext(t.Context(), `UPDATE showcase_entries SET state='removed' WHERE name='a-1'`) // as the older release does
	must(t, err)
	if err := front("a-4"); err != nil {
		t.Errorf("a place that an entry off the shelf held: %v", err)
	}
	must(t, s.PruneDesk(t.Context(), deskNow))
	if n := count(t, s, "showcase_features"); n != 3 {
		t.Errorf("%d places after the sweep, want 3", n)
	}
}
