package gateway

import (
	"net/http"
	"strings"
	"testing"

	"github.com/past5/communitytokens.org/internal/store"
)

// TestCleanEntryCreatedWith: the line on what a maker used is cleaned as the other lines are, may be left out,
// and holds 60 letters at most. One that draws nothing counts as left out.
func TestCleanEntryCreatedWith(t *testing.T) {
	t.Parallel()
	for typed, want := range map[string]string{
		"":                                 "",
		" \n ":                             "",
		"\u202eGodot,\n  a  tablet\u200b ": "Godot, a tablet",
		"\u0301\u0301":                     "",
		"Кисти и <b>чай</b>":               "Кисти и <b>чай</b>",
		strings.Repeat("я", 60):            strings.Repeat("я", 60),
	} {
		in := goodEntry()
		in.CreatedWith = typed
		if got, err := cleanEntry(in); err != nil || got.CreatedWith != want {
			t.Errorf("%+q comes out as %+q, %v; want %+q", typed, got.CreatedWith, err, want)
		}
	}
	in := goodEntry()
	in.CreatedWith = strings.Repeat("я", 61)
	if _, err := cleanEntry(in); err == nil || err.Error() != "created_with must be 60 characters or fewer: this one has 61" {
		t.Errorf("61 letters: %v", err)
	}
}

// TestEntryCreatedWith: the line goes from the maker through the API to the terminal's queue and the desk's
// slip, and comes back in both lists. It is text wherever it stands. The mail leaves it out.
func TestEntryCreatedWith(t *testing.T) {
	t.Parallel()
	e := newDeskEnv(t)
	ada := e.maker("ada")
	const with = `Godot & a <b onclick="x">tablet</b>`
	sent := e.send(ada, map[string]any{"created_with": with})
	if sent.CreatedWith != with {
		t.Errorf("the maker's answer has %q", sent.CreatedWith)
	}
	if got := e.mine(ada)[0].CreatedWith; got != with {
		t.Errorf("the maker's list has %q", got)
	}
	if out := e.mustAdmin("showcase-queue"); !strings.Contains(out, "\n  with     "+with+"\n  made     One evening.\n") {
		t.Errorf("the queue says\n%s", out)
	}
	raw := e.at("GET", "/e/"+sent.Revision, nil)
	wantStatus(t, "the slip", raw, http.StatusOK, "<dt>Created with</dt><dd><bdi>"+with+"</bdi></dd>")
	if strings.Contains(raw.Body.String(), "<b onclick") {
		t.Error("on the desk a maker's words are markup")
	}
	m, err := e.gw.alertMail(t.Context(), []store.ShowcaseEntry{must2entry(t, e, sent.Revision)}, false)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(m.Text, "Godot") {
		t.Errorf("the mail has the line:\n%s", m.Text)
	}
	e.mustAdmin("showcase-approve", sent.Revision)
	if got := e.live(); len(got) != 1 || got[0].CreatedWith != with {
		t.Errorf("the public list: %+v", got)
	}

	next := e.change(ada, "moss-garden", map[string]any{"created_with": "Two brushes"})
	wantStatus(t, "a change", e.at("GET", "/e/"+next.Revision, nil), http.StatusOK,
		`<th scope="row">Created with</th><td><bdi>`+with+`</bdi></td><td><bdi>Two brushes</bdi></td>`, "New: created with.")
	none := e.change(ada, "moss-garden", nil)
	if none.CreatedWith != "" {
		t.Errorf("a version without the line has %q", none.CreatedWith)
	}
	if a := e.at("GET", "/e/"+none.Revision, nil); strings.Contains(a.page, "<dt>Created with</dt>") {
		t.Error("the slip has a place for a line that the maker left out")
	}
	if out := e.mustAdmin("showcase-queue"); strings.Contains(out, "\n  with ") {
		t.Errorf("the queue has a place for it:\n%s", out)
	}
	body := string(e.as(ada, entryTestAddr, "POST", entriesPath, entryBody(t, map[string]any{"title": "Long", "created_with": strings.Repeat("x", 61)})).want(t, http.StatusBadRequest).body)
	if !strings.Contains(body, "created_with must be 60 characters or fewer") {
		t.Errorf("61 letters are refused with %s", body)
	}
}
