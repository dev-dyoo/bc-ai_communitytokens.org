package web

import (
	"strings"
	"testing"
)

// TestPremiereSign: a maker's box with a premiere has a sign on its card that leads there and says of what. It
// stands behind the line and before Play. A box without one has no such sign, and neither names a file of the cinema.
func TestPremiereSign(t *testing.T) {
	lit := guest("lit", false)
	lit.Title, lit.Front, lit.Premiere = `Lit "Box"`, true, true
	for _, b := range onShelf(t, string(ShowcasePage(Shelf{Makers: []Entry{lit, guest("plain", false)}}))) {
		signs := b.find(func(n *node) bool { return n.tag == "a" && n.is("now-showing") })
		if b.attr["data-entry"] != "lit" {
			if len(signs) != 0 {
				t.Errorf("%s has a sign", b.attr["data-entry"])
			}
			continue
		}
		if len(signs) != 1 || signs[0].attr["href"] != "/showcase/lit/premiere" || signs[0].attr["target"] != "" {
			t.Fatalf("the box has %d signs", len(signs))
		}
		if got := squash(signs[0].textContent()); got != `Premiere of Lit "Box"` {
			t.Errorf("the sign says %q", got)
		}
		var order []string
		for _, n := range b.find(func(n *node) bool {
			return n.tag == "h3" || n.is("line") || n.is("now-showing") || n.is("till") || n.is("btn")
		}) {
			order = append(order, n.tag)
		}
		if got := strings.Join(order, " "); got != "h3 p a div a" {
			t.Errorf("the card reads in the order %q", got)
		}
	}
	page := string(HomePage(Shelf{Makers: []Entry{lit}}))
	if !strings.Contains(page, `href="/showcase/lit/premiere"`) {
		t.Error("the landing page has no sign")
	}
	for _, file := range []string{"/premiere.css", "/premiere.js", "/img/showcase/premiere-"} {
		if strings.Contains(page, file) || strings.Contains(read(t, "showcase.css"), file) || strings.Contains(read(t, "home.css"), file) {
			t.Errorf("the landing page names %s", file)
		}
	}
}

// TestPremiereFromTheEntry: the entry's page leads to its premiere with one button, and has none without one.
func TestPremiereFromTheEntry(t *testing.T) {
	e := guest("lit", false)
	if strings.Contains(string(EntryBody(e)), "premiere") {
		t.Error("the page of an entry without a premiere speaks of one")
	}
	e.Premiere = true
	body := string(EntryBody(e))
	if n := strings.Count(body, `href="/showcase/lit/premiere"`); n != 1 || !strings.Contains(body, "See its premiere") {
		t.Errorf("the page leads to the premiere %d times", n)
	}
}
