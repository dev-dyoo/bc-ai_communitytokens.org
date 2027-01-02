package web

import (
	"html"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// homeShelf is the section of the landing page with the boxes of the games and apps.
func homeShelf(t *testing.T, page string) *node {
	t.Helper()
	found := parsePage(t, "index.html", page).find(func(n *node) bool { return n.attr["id"] == "community-showcase" })
	if len(found) != 1 {
		t.Fatalf("the landing page has %d shelves, want one", len(found))
	}
	return found[0]
}

func slotsOf(section *node) []string {
	var got []string
	for _, b := range section.find(byClass("slot")) {
		if b.is("room-for") {
			got = append(got, "room")
			continue
		}
		got = append(got, b.attr["data-entry"])
	}
	return got
}

// roomLinks are where the ways to the window for makers lead on the landing page.
func roomLinks(section *node) []string {
	var got []string
	for _, a := range section.find(byTag("a")) {
		if strings.Contains(a.attr["href"], "#add") {
			got = append(got, a.attr["href"])
		}
	}
	return got
}

// TestHomePageShelf: our boxes stand on the landing page in the order of entries.json, then at most four
// of other makers in the order they came in, then the empty box. It leads to the form of this gateway or
// of the hub, and where neither takes entries it is absent. Where a few boxes would begin a third row that
// they do not fill, the last of ours make room for them.
func TestHomePageShelf(t *testing.T) {
	var ours []string
	for _, e := range Entries() {
		ours = append(ours, e.Name)
	}
	for name, c := range map[string]struct {
		makers int
		add    Add
		ours   int
		want   []string
		link   []string
	}{
		"takes entries":    {0, Add{Takes: true}, 7, []string{"room"}, []string{"/showcase#add"}},
		"has one maker":    {1, Add{Takes: true}, 6, []string{"guest-001", "room"}, []string{"/showcase#add"}},
		"has two makers":   {2, Add{Takes: true}, 5, []string{"guest-001", "guest-002", "room"}, []string{"/showcase#add"}},
		"has three makers": {3, Add{Takes: true}, 8, []string{"guest-001", "guest-002", "guest-003", "room"}, []string{"/showcase#add"}},
		"has many makers":  {60, Add{Takes: true}, 7, []string{"guest-001", "guest-002", "guest-003", "guest-004", "room"}, []string{"/showcase#add"}},
		"names the hub":    {0, Add{Hub: hubShowcase}, 7, []string{"room"}, []string{hubShowcase + "#add"}},
		"has no form":      {2, Add{}, 6, []string{"guest-001", "guest-002"}, nil},
	} {
		makers := guests(c.makers)
		if len(makers) > 1 {
			makers[1].Pool = true // the strip gives a box no better place here
		}
		s := homeShelf(t, string(HomePage(Shelf{Makers: makers, Page: 2, Add: c.add})))
		if got, want := slotsOf(s), append(slices.Clone(ours[:c.ours]), c.want...); !slices.Equal(got, want) {
			t.Errorf("a gateway that %s: the shelf holds %q, want %q", name, got, want)
		}
		if n := len(slotsOf(s)); n%homeRow != 0 {
			t.Errorf("a gateway that %s: the last row of %d boxes has a hole", name, n)
		}
		if got := roomLinks(s); !slices.Equal(got, c.link) {
			t.Errorf("a gateway that %s: the empty box leads to %q, want %q", name, got, c.link)
		}
	}
}

// TestHomePageShowsTheFilm: First Light stands second of our boxes on the landing page, however many boxes of other
// makers there are, with the form and without it, and with a big box before ours.
func TestHomePageShowsTheFilm(t *testing.T) {
	for n := range 7 {
		for _, add := range []Add{{}, {Takes: true}, {Hub: hubShowcase}} {
			for _, big := range []bool{false, n > 0} {
				makers, at := guests(n), 1
				if big {
					makers[0].Front, makers[0].Big = true, true
					at = 2
				}
				got := slotsOf(homeShelf(t, string(HomePage(Shelf{Makers: makers, Add: add}))))
				if len(got) <= at || got[at-1] != "vancouver-pixels" || got[at] != "first-light" {
					t.Errorf("with %d boxes of makers, the form %+v and a big box %v the shelf holds %q", n, add, big, got)
				}
			}
		}
	}
}

// TestHomePageBoxes: a box on the landing page has the cover, the title that leads to its page, the
// button that opens it in a tab of its own, and its line. Below the shelf stand what the strip means and
// the way to the showcase.
func TestHomePageBoxes(t *testing.T) {
	s := homeShelf(t, string(HomePage(Shelf{Makers: append([]Entry{guest("moss", true)}, guests(2)...), Add: Add{Takes: true}}))) // three full rows
	boxes := s.find(byClass("slot"))
	for i, e := range append(Entries(), guest("moss", true)) {
		b := boxes[i]
		links := b.find(byTag("a"))
		if len(links) != 2 || links[0].attr["href"] != "/showcase/"+e.Name || words(links[0]) != e.Title ||
			html.UnescapeString(links[1].attr["href"]) != e.Address || links[1].attr["target"] != "_blank" || words(links[1]) != e.Verb+" "+e.Title+", opens in a new tab" {
			t.Errorf("%s: the links of its box are not the title and %s", e.Name, e.Verb)
		}
		if text := words(b); !strings.Contains(text, e.Line) || !strings.Contains(text, e.Note) || !strings.Contains(text, strings.Join(e.StripWords(), " ")+".") || strings.Contains(text, "Thinks on: ") {
			t.Errorf("%s: the box says %q", e.Name, text)
		}
		cover := b.find(byClass("cover"))[0].find(byTag("img"))
		if len(cover) == 0 || html.UnescapeString(cover[0].attr["srcset"]) != e.CoverSet() || cover[0].attr["loading"] != "lazy" || cover[0].attr["sizes"] == "" {
			t.Errorf("%s: the box has no cover that waits until somebody scrolls near", e.Name)
		}
	}
	sign := parsePage(t, "index.html", served(t, "/")).find(func(n *node) bool { return n.attr["id"] == s.attr["aria-labelledby"] })
	if len(sign) != 1 || sign[0].tag != "h2" || words(sign[0]) != "Showcase Games, apps, books and creative media" {
		t.Error("the shelf does not go by the name of the sign over it")
	}
	text := words(s)
	for _, want := range []string{"Pick one to play or watch", "Lime strip: volunteers' computers think in this one, or helped to make it."} {
		if !strings.Contains(text, want) {
			t.Errorf("the shelf lacks %q", want)
		}
	}
	last := s.find(byTag("a"))
	if a := last[len(last)-1]; a.attr["href"] != "/showcase" || words(a) != "See the whole Showcase with books and creative media" {
		t.Errorf("the last link of the shelf is %q to %q", words(a), a.attr["href"])
	}
}

// makersLine is the line under the shelf in its long and its short form.
func makersLine(t *testing.T, s Shelf) (long, short string) {
	t.Helper()
	line := homeShelf(t, string(HomePage(s))).find(byClass("makers"))
	if len(line) != 1 || len(line[0].elements()) != 2 {
		t.Fatal("the shelf has no line of its makers in two forms")
	}
	return words(line[0].elements()[0]), words(line[0].elements()[1])
}

// TestHomeCredits: the line under the shelf gives every box the makers of its By field, name for name. A
// title with a comma in it stands last, where it cannot read as two.
func TestHomeCredits(t *testing.T) {
	long, short := makersLine(t, Shelf{})
	if want := "By Sev Geraskin. Vancouver Pixels, Solnechnogorsk Pixels and Bear, Bunny & Lizard with April Ai. First Light by the Economy of Wisdom Foundation."; long != want {
		t.Errorf("the line says %q, want %q", long, want)
	}
	if want := "By Sev Geraskin, three of them with April Ai. More by the Economy of Wisdom Foundation."; short != want {
		t.Errorf("the short line says %q, want %q", short, want)
	}
	maker, with, ok := strings.Cut(strings.TrimPrefix(strings.TrimSuffix(long, "."), "By "), ". ")
	titles, partner, _ := strings.Cut(with, " with ")
	partner, others, _ := strings.Cut(partner, ". ")
	if !ok {
		t.Fatalf("the line %q has one sentence", long)
	}
	for _, e := range Entries() {
		by := maker
		if strings.Contains(titles, e.Title) {
			by += " and " + partner
		}
		if title, who, _ := strings.Cut(others, " by "); title == e.Title {
			by = who
		}
		if by != e.By {
			t.Errorf("the line credits %s to %q, and entries.json to %q", e.Title, by, e.By)
		}
	}

	ada, bo, again, cy := guest("moss", false), guest("fern", false), guest("reed", false), guest("sedge", false)
	bo.By, cy.By = "Bo", "Cy"
	long, short = makersLine(t, Shelf{Makers: []Entry{ada, bo, again, cy}, Add: Add{Takes: true}})
	if want := " with April Ai. First Light by the Economy of Wisdom Foundation. The moss by Ada. The fern by Bo. The reed by Ada. The sedge by Cy."; !strings.HasSuffix(long, want) {
		t.Errorf("with four boxes of other makers the line says %q, want %q at its end", long, want)
	}
	if want := "By Sev Geraskin, three of them with April Ai. More by the Economy of Wisdom Foundation, Ada, Bo and Cy."; short != want {
		t.Errorf("with four boxes of other makers the short line says %q, want %q", short, want)
	}
}

// TestCreditsOf: an entry with another maker is told of by itself, so the line claims it for nobody else.
func TestCreditsOf(t *testing.T) {
	c := creditsOf([]Entry{{Title: "One", By: "Ada and Bo"}, {Title: "Two", By: "Ada"}, {Title: "Three", By: "Adam"}, {Title: "Four", By: "Cy and Ada"}, {Title: "Five", By: "Ada and Di"}})
	if c.Maker != "Ada" || len(c.With) != 2 || c.With[0].Who != "Bo" || !slices.Equal(c.With[1].Titles, []string{"Five"}) {
		t.Errorf("the credits are %+v", c)
	}
	if len(c.Others) != 2 || c.Others[0].Title != "Three" || c.Others[1].By != "Cy and Ada" {
		t.Errorf("the entries of others are %+v", c.Others)
	}
}

// TestHomePageGuestIsText: what a maker typed stands on the landing page as text, in an order of its own.
func TestHomePageGuestIsText(t *testing.T) {
	odd := `</a><script>alert(1)</script>" onload="x" ${{.}} שלום`
	e := guest("odd", false)
	e.Title, e.Line, e.By = odd, odd, odd
	plain, page := string(HomePage(Shelf{})), string(HomePage(Shelf{Makers: []Entry{e}}))
	if got, want := strings.Count(page, "<script"), strings.Count(plain, "<script"); got != want {
		t.Errorf("the page has %d scripts, want the site's own %d", got, want)
	}
	// The card has the title, its button and the line; the line of the makers has the title and the maker,
	// and its short form the maker.
	if got := strings.Count(page, "<bdi>"+html.EscapeString(odd)+"</bdi>"); got != 6 {
		t.Errorf("the maker's words stand apart from the words around them %d times, want 6", got)
	}
	for _, n := range homeShelf(t, page).find(func(n *node) bool { return n.attr["onload"] != "" || n.tag == "script" }) {
		t.Errorf("<%s> came out of the maker's text", n.tag)
	}
	e.Address = "javascript:alert(1)"
	if strings.Contains(string(HomePage(Shelf{Makers: []Entry{e}})), "javascript:") {
		t.Error("the page links to a javascript: address")
	}
}

// TestHomeWithoutPlayer: the landing page has the boxes in place of the featured stories and of the
// player of Box Fighters, and app.js reads neither.
func TestHomeWithoutPlayer(t *testing.T) {
	page := served(t, "/")
	for _, bad := range []string{"<iframe", "data-play-live", "play-live", "home-showcase", "CommunityShowcase.exe"} {
		if strings.Contains(page, bad) {
			t.Errorf("the landing page still has %q", bad)
		}
	}
	for file, bad := range map[string]string{"app.js": `"/api/showcase"`, "common.js": "playLive", "home.css": "home-showcase"} {
		if strings.Contains(read(t, file), bad) {
			t.Errorf("%s still has %q", file, bad)
		}
	}
}

// TestHomeIsTheHandlersPage: the site by itself serves the page with our boxes alone, and the template that it
// is written from has no address.
func TestHomeIsTheHandlersPage(t *testing.T) {
	page := served(t, "/")
	if page != string(HomePage(Shelf{})) {
		t.Error("the site serves another landing page than the gateway without makers' entries")
	}
	if strings.Contains(page, "{{") || strings.Contains(page, "ZgotmplZ") {
		t.Error("the page has a trace of its template")
	}
	ids := map[string]bool{}
	for _, m := range regexp.MustCompile(`\sid="([^"]*)"`).FindAllStringSubmatch(page, -1) {
		if ids[m[1]] {
			t.Errorf("two elements have the id %s", m[1])
		}
		ids[m[1]] = true
	}
	rec := httptest.NewRecorder()
	Handler().ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), "GET", "/index.html", nil))
	if rec.Code != 404 {
		t.Errorf("/index.html answers %d", rec.Code)
	}
}
