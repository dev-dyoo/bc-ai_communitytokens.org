package gateway

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/past5/communitytokens.org/internal/store"
)

const (
	mossPremiere = "https://" + deskDomain + "/showcase/moss-garden/premiere"
	premiereTick = `<input type="checkbox" name="premiere" value="1"`
)

// TestDeskOpensAPremiere: the press that puts an entry in front opens it with a premiere too, on a tick that is
// on from the start. The page then has its link, above the link of the entry. Stopping the place in front leaves
// it, and a press of its own ends it.
func TestDeskOpensAPremiere(t *testing.T) {
	t.Parallel()
	e := newDeskEnv(t)
	sent := e.sent(nil)
	goes(t, "the approval", e.at("POST", "/e/"+sent.Revision+"/approve", formValues(t, e.at("GET", "/e/"+sent.Revision, nil).page)), "/n/moss-garden")
	page := func(what string, has ...string) string {
		t.Helper()
		a := e.at("GET", "/n/moss-garden", nil)
		wantStatus(t, what, a, http.StatusOK, has...)
		return a.page
	}
	lacks := func(what, page string, words ...string) {
		t.Helper()
		for _, w := range words {
			if strings.Contains(page, w) {
				t.Errorf("%s: the page has %q", what, w)
			}
		}
	}
	first := page("before the press", premiereTick+" checked>", "<b>Open it with a premiere,</b> ")
	lacks("before the press", first, mossPremiere, "End the premiere")

	goes(t, "in front", e.at("POST", "/n/moss-garden/front", url.Values{"days": {"7"}, "premiere": {"1"}}), "/n/moss-garden")
	after := page("in front", "It stands in front", "Its premiere", `<p class="url" id="premiere">`+mossPremiere+"</p>", `data-share="premiere"`, `data-copy="premiere"`,
		`<a class="btn" href="`+mossPremiere+`" target="_blank" rel="noopener">See it</a>`, "End the premiere")
	lacks("in front", after, premiereTick)
	if at, entry := strings.Index(after, `id="premiere"`), strings.Index(after, `id="share"`); at > entry {
		t.Error("the premiere's link stands below the entry's")
	}
	if at, form := strings.Index(after, `id="premiere"`), strings.Index(after, `id="front-title"`); at > form {
		t.Error("the premiere's link stands below the form that made it, which on a phone is off the first screen")
	}

	goes(t, "stopped", e.at("POST", "/n/moss-garden/unfront", nil), "/n/moss-garden")
	lacks("stopped, with its premiere", page("stopped", "Put it in front", mossPremiere), premiereTick)
	goes(t, "taken down", e.at("POST", "/n/moss-garden/remove", nil), "/e/"+sent.Revision)
	goes(t, "undone", e.takeBack("/e/"+sent.Revision, "undo"), "/n/moss-garden")
	page("after Undo", mossPremiere)

	goes(t, "the end", e.at("POST", "/n/moss-garden/premiere-end", nil), "/n/moss-garden")
	lacks("after the end", page("after the end", premiereTick+" checked>"), mossPremiere)
	goes(t, "the end pressed twice", e.at("POST", "/n/moss-garden/premiere-end", nil), "/n/moss-garden")
	wantStatus(t, "the end of what is not there", e.at("POST", "/n/nothing/premiere-end", nil), http.StatusNotFound, "There is no such entry")

	// Of an entry that stands in front without one the tick is off, so that a change of the days starts none.
	goes(t, "without the tick", e.at("POST", "/n/moss-garden/front", url.Values{"days": {"7"}}), "/n/moss-garden")
	lacks("without the tick", page("without the tick", "It stands in front", premiereTick+">"), mossPremiere, premiereTick+" checked")
	goes(t, "with Change it", e.at("POST", "/n/moss-garden/front", url.Values{"days": {"30"}, "premiere": {"1"}}), "/n/moss-garden")
	page("with Change it", mossPremiere)

	acts := e.mustAdmin("desk-log")
	for act, want := range map[string]int{"  in front  passkey 1\n": 3, "  premiere  passkey 1\n": 2, "  premiere ended  passkey 1\n": 1} {
		if n := strings.Count(acts, "  "+sent.Revision+act); n != want {
			t.Errorf("the log has %q %d times, want %d:\n%s", act, n, want, acts)
		}
	}
}

// TestDeskPremiereNeedsAPlace: when three stand in front already, the press gives neither the place nor the
// premiere, and the page offers none.
func TestDeskPremiereNeedsAPlace(t *testing.T) {
	t.Parallel()
	e := newDeskEnv(t)
	for i, title := range []string{"One Box", "Two Box", "Red Box", "Blue Box"} {
		sent := e.send(e.maker(title[:3]), map[string]any{"title": title})
		e.decide(sent.Revision, store.EntryLive, "", false)
		if i < 3 {
			e.mustAdmin("showcase-feature", sent.Name, "--no-premiere")
		}
	}
	wantStatus(t, "a fourth", e.at("POST", "/n/blue-box/front", url.Values{"days": {"14"}, "premiere": {"1"}}), http.StatusConflict, "Three stand in front already")
	a := e.at("GET", "/n/blue-box", nil)
	wantStatus(t, "its page", a, http.StatusOK)
	for _, w := range []string{premiereTick, "Its premiere", "End the premiere"} { // the view of one is there for each entry
		if strings.Contains(a.page, w) {
			t.Errorf("its page has %q", w)
		}
	}
}

// TestAdminShowcasePremiere: the terminal opens an entry with a premiere too, unless it is told otherwise,
// names the address, and ends it.
func TestAdminShowcasePremiere(t *testing.T) {
	t.Parallel()
	e := newShelfEnv(t)
	if err := e.gw.RecordSite(t.Context()); err != nil {
		t.Fatal(err)
	}
	sent := e.send(e.maker("ada"), nil)
	e.wantAdminError("no entry moss-garden is live", "showcase-premiere-end", "moss-garden")
	e.decide(sent.Revision, store.EntryLive, "", false)
	front := "moss-garden stands in front until " + e.clock.Now().UTC().AddDate(0, 0, 14).Format("2 January 2006") + "\n"
	address := "its premiere is at " + mossPremiere + "\n"
	wantText(t, "without a premiere", e.mustAdmin("showcase-feature", "moss-garden", "--no-premiere"), front)
	e.wantAdminError("moss-garden has no premiere", "showcase-premiere-end", "moss-garden")
	wantText(t, "with one", e.mustAdmin("showcase-feature", "moss-garden"), front+address)
	wantText(t, "with the one that it has", e.mustAdmin("showcase-feature", "moss-garden", "--no-premiere"), front+address)
	e.mustAdmin("showcase-unfeature", "moss-garden")
	e.clock.Advance(time.Minute)
	wantText(t, "the end", e.mustAdmin("showcase-premiere-end", "moss-garden"), "the premiere of moss-garden is over; its link leads to the entry's page\n")
	e.wantAdminError("moss-garden has no premiere", "showcase-premiere-end", "moss-garden")
	e.wantAdminError("showcase-premiere-end needs one argument, the entry's NAME", "showcase-premiere-end")
	e.wantAdminError("showcase-feature takes NAME", "showcase-feature", "moss-garden", "--no-premiere", "--no-premiere")
	acts := e.mustAdmin("desk-log")
	for act, want := range map[string]int{"  premiere  terminal\n": 1, "  premiere ended  terminal\n": 1} {
		if n := strings.Count(acts, act); n != want {
			t.Errorf("the log has %q %d times, want %d:\n%s", act, n, want, acts)
		}
	}
}
