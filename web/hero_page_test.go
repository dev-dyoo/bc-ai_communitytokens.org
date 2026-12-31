package web

import (
	"regexp"
	"slices"
	"strings"
	"testing"
)

// TestHeroFloors: one page holds the directory and the profile. The directory stands there until the script
// knows whose page this is, so a visitor without a script reads where the way on is. The floors of a profile
// wait hidden, and so do their buttons in the taskbar.
func TestHeroFloors(t *testing.T) {
	page := parsePage(t, "hero.html", read(t, "hero.html"))
	main := page.find(byID("main"))[0]
	var shown, hidden []string
	for _, f := range main.find(byClass("floor")) {
		if _, off := f.attr["hidden"]; off {
			hidden = append(hidden, f.attr["id"])
		} else {
			shown = append(shown, f.attr["id"])
		}
	}
	if want := []string{"heroes"}; !slices.Equal(shown, want) {
		t.Errorf("the page opens on %q, want %q", shown, want)
	}
	if want := []string{"profile", "deeds", "treasures", "owner"}; !slices.Equal(hidden, want) {
		t.Errorf("the floors that wait are %q, want %q", hidden, want)
	}
	most := 0
	for _, a := range page.find(func(n *node) bool { return n.tag == "nav" && n.is("task") })[0].find(byClass("parts"))[0].find(byTag("a")) {
		if a.attr["href"] != "#directory-window" { // the frame leaves the rest to the page: a profile shows all others
			most++
		}
	}
	if most != 5 {
		t.Errorf("a profile has %d parts in its taskbar, want the five that a phone has room for", most)
	}
	html := squash(read(t, "hero.html"))
	for _, want := range []string{
		`<h1 class="neon" id="hero-wordmark">Heroes</h1>`,
		`This page needs JavaScript to read who shares a computer.`,
		`<p id="hero-error" class="message" role="status"></p>`,
		`<p id="edit-status" class="message" role="status"></p>`,
		`<p id="own-result" class="message" role="status"></p>`,
		`<p id="own-share-result" class="message" role="status"></p>`,
		"Wrap the badge strip in one link",
		"Say why you share it, and change its display name and city here.", "it stays on this page, for this request only",
	} {
		if !strings.Contains(html, want) {
			t.Errorf("hero.html lacks %q", want)
		}
	}
	// Other pages, other sites and ct-agent's own docs lead to these.
	for _, id := range []string{"hero-window", "hero-badges-window", "hero-embed-window", "own-window", "own-perf-window", "own-hw-window", "invite-a-friend"} {
		if len(page.find(byID(id))) != 1 {
			t.Errorf("hero.html lacks #%s", id)
		}
	}
}

// TestOneQuestionForOwners (ADR 0100): the last step of joining and "Edit profile" ask an owner the same question, of
// the same length, and say who reads the answer ahead of the button that saves it. The gateway keeps 160 characters.
func TestOneQuestionForOwners(t *testing.T) {
	for file, f := range map[string]struct{ field, save string }{"index.html": {"why", "why-save"}, "hero.html": {"edit-description", "edit-save"}} {
		html := squash(read(t, file))
		page := parsePage(t, file, read(t, file))
		ask := strings.Index(html, `<label for="`+f.field+`">Why do you share it?</label>`)
		who := strings.Index(html, "One sentence, for everyone to read on ")
		if save := strings.Index(html, `id="`+f.save+`"`); ask < 0 || who < ask || save < who {
			t.Errorf("%s: the question stands at %d, who reads the answer at %d and Save at %d", file, ask, who, save)
		}
		if at := page.find(byID(f.field)); len(at) != 1 || at[0].tag != "textarea" || at[0].attr["maxlength"] != "160" {
			t.Errorf("%s lacks a field #%s of 160 characters", file, f.field)
		}
	}
}

// TestOwnerKeyLetGo (ADR 0100): the page holds the key of a computer that comes back up to the last step. An
// enrollment that ends another way takes the key along, and the question and the offer to go online with it. The page shows none of this, so the test reads the code.
func TestOwnerKeyLetGo(t *testing.T) {
	js := read(t, "app.js")
	for name, wants := range map[string][]string{
		"clearEnrollment": {`en.ownerKey = "";`, `askWhy("", "");`, `offerOnline("", "");`},
		"expire":          {`en.ownerKey = "";`},
		"live":            {`en.ownerKey = "";`},
	} {
		_, body, _ := strings.Cut(js, "\n  function "+name+"(")
		body, _, found := strings.Cut(body, "\n  }\n")
		for _, want := range wants {
			if !found || !strings.Contains(body, want) {
				t.Errorf("%s in app.js lacks %s", name, want)
			}
		}
	}
}

// TestHeroPlaceApartFromChip (ADR 0083): the window with a hero's name and place says nothing of its chip.
// What the computer is made of stands in a window of its own.
func TestHeroPlaceApartFromChip(t *testing.T) {
	page := parsePage(t, "hero.html", read(t, "hero.html"))
	card, computer := page.find(byID("hero-window"))[0], page.find(byID("computer-window"))[0]
	if len(card.find(byID("hero-meta"))) != 1 || len(card.find(byID("hero-hardware"))) != 0 || len(computer.find(byID("hero-hardware"))) != 1 {
		t.Error("the place and the hardware stand in one window")
	}
}

// TestHeroRooms: a computer has the same room behind its window on the landing page and on its own page, so
// both scripts have one table of rooms.
func TestHeroRooms(t *testing.T) {
	rows := func(name string) []string {
		return regexp.MustCompile(`(?m)^\s*\{ did: \(u?\) => .*$`).FindAllString(read(t, name), -1)
	}
	home, hero := rows("home-heroes.js"), rows("rooms.js")
	if len(home) != 5 || !slices.Equal(home, hero) {
		t.Errorf("home-heroes.js has %d rows of rooms and rooms.js %d, or they differ", len(home), len(hero))
	}
}
