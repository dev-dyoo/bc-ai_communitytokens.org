package web

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// TestOurFilm: First Light is a film, and its box, its card and its page say so. Community computers helped to make
// it, and the visitor's own device draws it, so it claims nowhere that they think in it.
func TestOurFilm(t *testing.T) {
	e, ok := EntryNamed("first-light")
	if !ok {
		t.Fatal("the showcase has no first-light")
	}
	boxes := onShelf(t, string(ShowcasePage(Shelf{})))
	box := boxes[len(boxes)-1]
	if box.attr["data-entry"] != e.Name || box.attr["data-shelf"] != "media" || len(box.find(byClass("as-tape"))) != 0 {
		t.Errorf("the last box of ours is %v", box.attr)
	}
	card := squash(box.textContent())
	whole := string(EntryPage(e.Head("")))
	page, _, _ := strings.Cut(whole, `class="more-boxes"`) // the next boxes have words of their own
	page = visible(page)
	for where, text := range map[string]string{"card": card, "page": page} {
		if strings.Contains(text, "Thinks on") || strings.Contains(text, "Who thinks") {
			t.Errorf("the %s says that computers think in it: %q", where, text)
		}
		if !strings.Contains(text, "Made with community computers") {
			t.Errorf("the %s has no strip for a film: %q", where, text)
		}
	}
	if !strings.Contains(card, "Made with: "+e.On) {
		t.Errorf("the card does not say what community computers did: %q", card)
	}
	for _, want := range []string{"Film by Economy of Wisdom Foundation", "Who helped", "The box", "How it was made", e.Think} {
		if !strings.Contains(visible(whole), want) { // the taskbar stands at the foot of it
			t.Errorf("the page lacks %q", want)
		}
	}
}

// TestOurFilmSize: the size on the plate of the film is the one that its own page names, which a test beside that page
// checks against the file.
func TestOurFilmSize(t *testing.T) {
	page, err := os.ReadFile("../apps/first-light/web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	said := regexp.MustCompile(`\((\d+ KB)\)`).FindStringSubmatch(string(page))
	e, _ := EntryNamed("first-light")
	if said == nil || !slices.Contains(e.Facts, Fact{"Size", said[1] + " for all of it"}) {
		t.Errorf("the film's page says %q, and its plate %+v", said, e.Facts)
	}
}

// TestLostFilm: an address near the name of one of our creations may have meant a film as well as a game, so the
// question names no kind.
func TestLostFilm(t *testing.T) {
	page := visible(string(LostPage(firstSite, &Near{Kind: NearGame, Name: "First Light", Address: "/showcase/first-light"})))
	if want := "Did you look for this on the Showcase? First Light"; !strings.Contains(page, want) {
		t.Errorf("the page says %q, want %q in it", page, want)
	}
}
