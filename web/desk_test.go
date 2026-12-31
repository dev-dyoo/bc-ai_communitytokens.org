package web

import (
	"regexp"
	"strings"
	"testing"
)

// TestDeskBars: every title bar of the desk begins with the picture of its window, as those of the site do (ADR
// 0094), and the site has that picture.
func TestDeskBars(t *testing.T) {
	bars := regexp.MustCompile(`class="titlebar">\s*(<[^>]*>)`).FindAllStringSubmatch(deskSource, -1)
	picture := regexp.MustCompile(`^<img src="/([^"]+)" width="\d+" height="\d+" alt="">$`)
	for _, bar := range bars {
		m := picture.FindStringSubmatch(bar[1])
		if m == nil {
			t.Errorf("a title bar begins with %s, want its picture", bar[1])
		} else if name := strings.Replace(m[1], "{{.Entry.Category.Word}}", "game", 1); len(read(t, name)) == 0 {
			t.Errorf("the site has no %s", m[1])
		}
	}
	if len(bars) < 14 {
		t.Errorf("the desk has %d title bars, so the check looks past them", len(bars))
	}
}

// TestDeskKeepsTheWords: what stands in the desk's frames takes no focus, and a maker's words stay whole there, also
// those that are a word of our markup.
func TestDeskKeepsTheWords(t *testing.T) {
	const title = `Lens autofocus Garden autofocus>`
	e := guest("lens", false)
	e.Title = title
	p := madeUpPremiere()
	p.Title = title
	for name, page := range map[string][]byte{"the entry's page": DeskEntryPage(e), "the premiere": DeskPremierePage(p)} {
		root := parsePage(t, "still.html", string(page))
		if got := root.find(byTag("h1"))[0].textContent(); got != title {
			t.Errorf("%s has the title %q", name, got)
		}
		if n := len(root.find(func(n *node) bool { _, ok := n.attr["autofocus"]; return ok })); n != 0 {
			t.Errorf("%s takes the focus in %d places", name, n)
		}
	}
}

// TestDeskSheets: every page of the steward's desk, and what stands in its frames, takes the windows, buttons and
// fields from the frame's sheet, ahead of all others, and the desk's host serves each sheet that they name. The
// page of an entry stands there without a script.
func TestDeskSheets(t *testing.T) {
	e := Entry{Guest: true, Name: "moss-grove", Kind: "game", Title: "Moss Grove", Line: "A garden of moss.", Address: "https://moss.example.org/", By: "Ada", Verb: "Play", Cover: "/img/showcase/moss.webp"}
	sheet := regexp.MustCompile(`<link rel="stylesheet" href="([^"]+)">`)
	for name, page := range map[string][]byte{
		"a word":          DeskPage("word", DeskWord{Head: "Hello", Text: "Nothing waits.", Back: "/", Way: "Back"}),
		"the shelf":       DeskShelf(e),
		"an entry's page": DeskEntryPage(e),
	} {
		var sheets []string
		for _, m := range sheet.FindAllStringSubmatch(string(page), -1) {
			sheets = append(sheets, m[1])
			if _, _, own := DeskFile(m[1]); !own && !DeskShares(m[1]) {
				t.Errorf("%s names %s, which the desk does not serve", name, m[1])
			}
		}
		if len(sheets) < 2 || sheets[0] != "/frame.css" {
			t.Errorf("%s has the sheets %q, want the frame's first", name, sheets)
		}
		if name == "an entry's page" && strings.Contains(string(page), "<script") {
			t.Errorf("%s has a script", name)
		}
	}
}
