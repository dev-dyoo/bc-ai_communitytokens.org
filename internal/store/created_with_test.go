package store

import (
	"database/sql"
	"path/filepath"
	"testing"
)

// TestShowcaseEntryCreatedWith: what a maker used comes back from every list, and is empty where the maker
// left it out.
func TestShowcaseEntryCreatedWith(t *testing.T) {
	s, _ := openTest(t)
	for name, with := range map[string]string{"moss": "Godot and a Wacom tablet", "fern": ""} {
		e := testEntry("r-"+name, name, "k-"+name)
		e.CreatedWith = with
		sendEntry(t, s, e)
		same := func(where string, got ShowcaseEntry) {
			t.Helper()
			if got.CreatedWith != with {
				t.Errorf("%s of %s: created with %q, want %q", where, name, got.CreatedWith, with)
			}
		}
		same("the version", entryAt(t, s, e.Revision))
		queue, err := s.ShowcaseQueue(t.Context())
		must(t, err)
		same("the queue", queue[0])
		same("the decision", decideEntry(t, s, e.Revision, EntryLive, false))
		mine, err := s.ShowcaseEntriesOf(t.Context(), e.KeyID)
		must(t, err)
		same("the maker's list", mine[0])
		one, err := s.LiveShowcaseEntry(t.Context(), name)
		must(t, err)
		same("the live entry", one)
		shelf, err := s.LiveShowcaseEntries(t.Context())
		must(t, err)
		for _, l := range shelf {
			if l.Name == name {
				same("the shelf", l)
			}
		}
		must(t, s.RemoveShowcaseEntry(t.Context(), name, "", deskNow))
		_, err = s.UndoShowcaseDecision(t.Context(), name, deskNow)
		must(t, err)
		same("after Undo", entryAt(t, s, e.Revision))
	}
}

// TestShowcaseEntryCreatedWithIsForgotten: it is the maker's own words, and goes when the others do.
func TestShowcaseEntryCreatedWithIsForgotten(t *testing.T) {
	s, _ := openTest(t)
	e := testEntry("r1", "moss", "k1")
	e.Title, e.Line, e.Address, e.By, e.Made = "", "", "", "", "" // so that this line alone calls for it
	e.CreatedWith = "Godot"
	sendEntry(t, s, e)
	must(t, s.RemoveShowcaseEntry(t.Context(), "moss", "k1", entryDay))
	if got := entryAt(t, s, "r1").CreatedWith; got != "Godot" {
		t.Errorf("right after the removal it is %q", got)
	}
	must(t, s.PruneShowcaseEntries(t.Context(), entryDay.Add(1)))
	if got := entryAt(t, s, "r1").CreatedWith; got != "" {
		t.Errorf("after its time the row holds %q", got)
	}
}

// TestShowcaseEntryCreatedWithBesideAnOlderGateway: a database of the release before opens with its entries as
// they were. After a rollback that release goes on sending and deciding in it, and what it sent has no such line.
func TestShowcaseEntryCreatedWithBesideAnOlderGateway(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ct.db")
	old, err := sql.Open("sqlite", path)
	must(t, err)
	t.Cleanup(func() { _ = old.Close() })
	run := func(query string, args ...any) {
		t.Helper()
		_, err := old.ExecContext(t.Context(), query, args...)
		must(t, err)
	}
	send := func(revision, name string) {
		t.Helper()
		run(`INSERT INTO showcase_entries(revision,name,key_id,kind,category,trailer,shop,title,line,address,made_by,made,state,ip,paid,claims_pool,
cover,cover_type,sent_at) VALUES(?,?,'k1','app','book','','','T','L','https://x.example/','Ada','','waiting','',0,0,X'00','image/png',?)`, revision, name, entryDay.UnixNano())
	}
	run(olderEntries)
	for _, column := range []string{"category", "trailer", "shop"} { // what the release before this one added
		run(`ALTER TABLE showcase_entries ADD COLUMN ` + column + ` TEXT NOT NULL DEFAULT ''`)
	}
	send("r-before", "tide")

	s, err := Open(t.Context(), path)
	must(t, err)
	t.Cleanup(func() { _ = s.Close() })
	if e := entryAt(t, s, "r-before"); e.CreatedWith != "" || e.Title != "T" || e.Kind != "book" {
		t.Errorf("after the upgrade: %+v", e)
	}
	e := testEntry("r-new", "moss", "k2")
	e.CreatedWith = "Godot"
	sendEntry(t, s, e)

	run(`UPDATE showcase_entries SET state='live', decided_at=? WHERE revision='r-new'`, entryDay.UnixNano())
	send("r-later", "clock")
	if got := entryAt(t, s, "r-new"); got.State != EntryLive || got.CreatedWith != "Godot" {
		t.Errorf("after the older gateway approved it: %+v", got)
	}
	if got := entryAt(t, s, "r-later"); got.CreatedWith != "" || got.Title != "T" {
		t.Errorf("what the older gateway took: %+v", got)
	}
}
