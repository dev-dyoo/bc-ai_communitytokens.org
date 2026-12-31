package web

import (
	"bytes"
	"compress/gzip"
	"html"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// boxFightersPremiere is the premiere of one of our entries, for the tests that read every page of the site.
func boxFightersPremiere(t *testing.T) string {
	t.Helper()
	e, ok := EntryNamed("box-fighters")
	if !ok {
		t.Fatal("the showcase has no box-fighters")
	}
	return string(PremierePage(Premiere{Name: e.Name, Title: e.Title, Line: e.Line, MadeBy: e.By, CreatedWith: "Pixels", Kind: e.Category(), Address: e.Address,
		Cover: e.Cover, CoverW: 320, CoverH: 400, Page: "/showcase/" + e.Name, Self: firstSite + "/showcase/" + e.Name + "/premiere", Card: firstSite + e.Wide}))
}

// madeUpPremiere is one of a maker who does not exist.
func madeUpPremiere() Premiere {
	return Premiere{Name: "moon-garden", Title: "Moon Garden", Line: "Plant by moonlight.", MadeBy: "Ada", CreatedWith: "squared paper", Kind: KindOf("game"),
		Address: "https://tide.pool.example.org/play?a=1", Cover: "/showcase/moon-garden/cover?v=look_1", CoverW: 720, CoverH: 960, Page: "/showcase/moon-garden",
		Self: "https://ct.example.org/showcase/moon-garden/premiere", Card: "https://ct.example.org/showcase/moon-garden/premiere.png?v=1"}
}

// heardIn is what a screen reader comes past in the main part of the page, in order: its words, and the pictures that
// have some. Lines that are empty stay out.
func heardIn(n *node) string {
	var b strings.Builder
	var walk func(*node)
	walk = func(n *node) {
		if n.attr["aria-hidden"] == "true" {
			return
		}
		if n.tag == "p" || n.tag == "h1" {
			b.WriteByte(' ')
		}
		if n.tag == "img" && n.attr["alt"] != "" {
			b.WriteString(" [" + n.attr["alt"] + "] ")
		}
		if n.tag == "" {
			b.WriteString(n.text)
		}
		for _, k := range n.kids {
			walk(k)
		}
	}
	walk(n)
	return strings.TrimSpace(squash(b.String()))
}

// TestPremierePage: the page says who made what, shows the cover, and leads to the maker's own site, whose name it
// says, and to the entry's page. It reads in that order, and the parade, the board's first words and the box
// office stay out of a screen reader's way.
func TestPremierePage(t *testing.T) {
	p := madeUpPremiere()
	page := parsePage(t, "premiere.html", string(PremierePage(p)))
	main := page.find(byTag("main"))[0]
	want := "Premiere Moon Garden A game by Ada [The picture of Moon Garden] Plant by moonlight. Created with squared paper " +
		"Play Moon Garden, in a new tab Opens tide.pool.example.org Copy the link More about it: Moon Garden"
	if got := heardIn(main); got != want {
		t.Errorf("a screen reader hears\n%q\nwant\n%q", got, want)
	}
	if h := page.find(byTag("h1")); len(h) != 1 || h[0].textContent() != "Moon Garden" {
		t.Errorf("the page has %d headings", len(h))
	}
	links := main.find(byTag("a"))
	if len(links) != 2 || links[0].attr["href"] != "https://tide.pool.example.org/play?a=1" || links[0].attr["target"] != "_blank" ||
		links[0].attr["rel"] != "noopener noreferrer nofollow" || links[1].attr["href"] != "/showcase/moon-garden" {
		t.Errorf("the page has %d links, the first to %v", len(links), links[0].attr)
	}
	cover := main.find(byClass("cover"))
	if len(cover) != 1 || cover[0].attr["src"] != p.Cover || cover[0].attr["width"] != "720" || cover[0].attr["height"] != "960" {
		t.Errorf("the cover is %v", cover)
	}
	skip := page.find(func(n *node) bool { return n.tag == "button" && n.is("skips") })
	if len(skip) != 1 || skip[0].textContent() != "Skip" || !skip[0].is("needs-js") {
		t.Errorf("the head has %d buttons to skip with", len(skip))
	}
	if len(page.find(func(n *node) bool { return n.tag == "footer" && n.is("road") })) != 1 {
		t.Error("the page lacks the foot with the licences and the credits")
	}
	if len(page.find(byClass("ground"))) != 0 {
		t.Error("the page has the street of the frame below its own")
	}
	costs := p
	costs.Paid = true
	if got := heardIn(parsePage(t, "premiere.html", string(PremierePage(costs))).find(byClass("go"))[0]); got != "Play Moon Garden, in a new tab Opens tide.pool.example.org Costs money" {
		t.Errorf("a game that costs money has the button %q", got)
	}
	if strings.Contains(string(PremierePage(p)), "Costs money") {
		t.Error("a game that is free costs money")
	}
}

// TestPremiereLeavesOut: what the maker left out leaves neither its line nor its words behind.
func TestPremiereLeavesOut(t *testing.T) {
	p := madeUpPremiere()
	p.CreatedWith, p.Line = "", ""
	page := string(PremierePage(p))
	if strings.Contains(page, "Created with") {
		t.Error("the page says Created with and nothing after it")
	}
	if n := len(parsePage(t, "premiere.html", page).find(byClass("poster"))[0].find(byTag("p"))); n != 0 {
		t.Errorf("the poster has %d empty lines", n)
	}
}

// TestPremiereKinds: each category has its own words on the board, its verb and its icon on the button, and its sign
// in the parade, on the poster and in the taskbar.
func TestPremiereKinds(t *testing.T) {
	for _, k := range Kinds() {
		p := madeUpPremiere()
		p.Kind = k
		page := string(PremierePage(p))
		sign := "/img/showcase/premiere-sign-" + k.Word + ".webp"
		served(t, sign)
		if n := strings.Count(page, `src="`+sign+`"`); n != 3 {
			t.Errorf("%s: the sign stands %d times", k.Word, n)
		}
		root := parsePage(t, "premiere.html", page)
		if got := squash(root.find(byClass("by"))[0].textContent()); got != k.Billed()+" Ada" {
			t.Errorf("%s: the board says %q", k.Word, got)
		}
		if got := heardIn(root.find(byClass("go"))[0]); !strings.HasPrefix(got, k.Verb+" ") || !strings.Contains(page, "/img/showcase/icon-"+k.Sign()+".svg") {
			t.Errorf("%s: the button says %q", k.Word, got)
		}
		if alt := root.find(byClass("cover"))[0].attr["alt"]; alt != "The "+k.Front()+" of Moon Garden" {
			t.Errorf("%s: the cover is told as %q", k.Word, alt)
		}
		if k.Word == "game" || k.Word == "app" {
			continue
		}
		if m := forGamesAlone.FindString(heardIn(root.find(byTag("main"))[0])); m != "" {
			t.Errorf("%s: its premiere says %q, a word for games and apps", k.Word, m)
		}
	}
}

// TestPremiereShowsTextAsTyped: a title, a name, a line and the tools are a stranger's words, and stand as text
// wherever the page puts them.
func TestPremiereShowsTextAsTyped(t *testing.T) {
	odd := `</title><script>alert(1)</script>" onload="x" ${{.}} שלום`
	p := madeUpPremiere()
	plain := string(PremierePage(p))
	p.Title, p.MadeBy, p.Line, p.CreatedWith, p.Address = odd, odd, odd, odd, "javascript:alert(1)"
	page := string(PremierePage(p))
	if got, want := strings.Count(page, "<script"), strings.Count(plain, "<script"); got != want {
		t.Errorf("the page has %d scripts, want its own %d", got, want)
	}
	if strings.Contains(page, "javascript:") {
		t.Error("the page links to a javascript: address")
	}
	root := parsePage(t, "premiere.html", page)
	for _, n := range root.find(func(n *node) bool { return n.attr["onload"] != "" }) {
		t.Errorf("<%s> took an onload from the text", n.tag)
	}
	if n := strings.Count(page, "<bdi>"+html.EscapeString(odd)+"</bdi>"); n != 7 { // the title three times and the maker twice, the line and the tools once
		t.Errorf("the words of the maker stand apart from ours %d times, want 7", n)
	}
	if got := root.find(byTag("h1"))[0].textContent(); got != odd {
		t.Errorf("the heading reads %q", got)
	}
}

// TestPremiereDirection: a mark that turns the letters round changes neither our words nor the name of the picture.
// The gateway drops such marks when a maker sends an entry, and the page drops them again.
func TestPremiereDirection(t *testing.T) {
	p := madeUpPremiere()
	p.Title, p.MadeBy, p.Line, p.CreatedWith = "Moon\u202e Garden\u2067", "\u200fAda\u202d", "Plant\u2066 it.", "\u202bpaper"
	page := string(PremierePage(p))
	if m := regexp.MustCompile(`[\x{200e}\x{200f}\x{202a}-\x{202e}\x{2066}-\x{2069}\x{061c}]`).FindString(page); m != "" {
		t.Errorf("the page has the mark %q", m)
	}
	if !strings.Contains(page, "<bdi>Moon Garden</bdi>") {
		t.Error("the title went with its marks")
	}
}

// TestPremiereSizes: the words have a size by their length, and a word that nobody can break counts for itself.
// A Chinese letter is as wide as two of ours and may stand at the end of any line.
func TestPremiereSizes(t *testing.T) {
	for title, want := range map[string]int{
		"M": 1, "Moon Garden": 1, "Last Ferry to Juniper": 2, "The Lighthouse That Hummed": 3, "The Lighthouse That Hummed All Night": 4, "A Lighthouse That Hums All Night": 3,
		"Featherstonehaughs Garden": 4, "The Lighthouse That Hummed All Night for a Boat": 4,
		"The Extraordinarily Slow Correspondence of Two Small Harbours": 5, strings.Repeat("W", 60): 5, strings.Repeat("o", 22): 5,
		"月の庭": 1, "月の庭のお手入れのしかた": 2, strings.Repeat("月", 60): 5, "Ёлка на Солнечногорской": 3, "Ο κήπος του φεγγαριού": 2,
	} {
		if got := premiereStep(title); got != want {
			t.Errorf("%q has size %d, want %d", title, got, want)
		}
	}
	p := madeUpPremiere()
	if page := string(PremierePage(p)); !strings.Contains(page, `<main id="main" class="night" data-title="1" data-by="1" data-phone="1" data-small="1" data-wide="1" data-low="1" data-words="1">`) {
		t.Error("short words have another size")
	}
	p.Title, p.MadeBy, p.Line = strings.Repeat("Harbour ", 7), strings.Repeat("Ada ", 9), strings.Repeat("A line. ", 16)
	if page := string(PremierePage(p)); !strings.Contains(page, `<main id="main" class="night" data-title="5" data-by="2" data-phone="3" data-small="3" data-wide="1" data-low="1" data-words="2">`) {
		t.Error("long words have another size")
	}
}

// TestPremiereBoardGrows: the board is as high as its lines need. A title of a middling length takes three lines on a phone
// when a long word stands in it, and a long maker takes a second line in a wide window too.
func TestPremiereBoardGrows(t *testing.T) {
	const long = "Bartholomew Featherstonehaugh and the Night Ferry Collective"
	for _, c := range []struct {
		title, by string
		want      premiereBoard
	}{
		{"Moon Garden", "Ada and the Tide Pool Club", premiereBoard{Title: 1, By: 1, Phone: 1, Small: 1, Wide: 1, Low: 1}},
		{"The Lighthouse That Hummed", "Wren Halloway", premiereBoard{Title: 3, By: 1, Phone: 1, Small: 1, Wide: 1, Low: 1}},
		{"Little Misunderstandings Abroad", "Wren Halloway", premiereBoard{Title: 3, By: 1, Phone: 3, Small: 3, Wide: 1, Low: 1}},
		{"Ёлка на Солнечногорской улице", "Мария Соколова", premiereBoard{Title: 3, By: 1, Phone: 3, Small: 3, Wide: 1, Low: 1}},
		{"Moon Garden", long, premiereBoard{Title: 1, By: 2, Phone: 3, Small: 3, Wide: 2, Low: 2}},
	} {
		p := madeUpPremiere()
		p.Title, p.MadeBy, p.Kind = c.title, c.by, KindOf("book")
		if got := (premierePage{Premiere: p}).Board(); got != c.want {
			t.Errorf("%q by %q has the board %+v, want %+v", c.title, c.by, got, c.want)
		}
	}
}

// TestPremiereShared: a shared link has the premiere's own title, line, address and picture.
func TestPremiereShared(t *testing.T) {
	p := madeUpPremiere()
	page := string(PremierePage(p))
	got := tagsOf(page)
	for tag, want := range map[string]string{
		"og:title": "Moon Garden: the premiere", "og:description": p.Line, "og:url": p.Self, "og:image": p.Card, "og:image:type": "image/png",
		"og:image:width": "1200", "og:image:height": "630", "og:image:alt": "A cinema at night, whose board says: Moon Garden, a game by Ada",
	} {
		if !slices.Equal(got[tag], []string{want}) {
			t.Errorf("%s is %q, want %q", tag, got[tag], want)
		}
	}
	if !strings.Contains(page, "<title>Moon Garden: the premiere · Community Tokens Showcase</title>") {
		t.Error("the tab has another title")
	}
	if !strings.Contains(page, `data-link="`+p.Self+`"`) {
		t.Error("the button copies another address than the premiere's")
	}
}

// TestPremiereStartsBeforeThePaint: the script that starts the opening runs in the head, ahead of the sheets, so the
// last picture never flashes up first. Without the class that it sets the sheet shows that picture: whatever
// moves asks for the class, but for the lamps, and those rest with everything else.
func TestPremiereStartsBeforeThePaint(t *testing.T) {
	head, _, _ := strings.Cut(boxFightersPremiere(t), "<body")
	script, sheet := strings.Index(head, `<script src="/premiere.js"></script>`), strings.Index(head, `<link rel="stylesheet"`)
	if script < 0 || script > sheet {
		t.Errorf("the script stands at %d and the first sheet at %d", script, sheet)
	}
	css := read(t, "premiere.css")
	_, moves, ok := strings.Cut(css, "@media (prefers-reduced-motion: no-preference) {\n")
	if !ok {
		t.Fatal("the sheet moves nothing")
	}
	moves, _, _ = strings.Cut(moves, "@keyframes")
	for _, m := range cssRule.FindAllStringSubmatch(moves, -1) {
		sel := strings.TrimSpace(m[1])
		if strings.Contains(m[2], "animation") && !strings.HasPrefix(sel, ".play ") && !strings.HasPrefix(sel, ".play.held ") && sel != ":root:not(.still) .lamps::after" {
			t.Errorf("%s moves without the opening", sel)
		}
	}
	js := read(t, "premiere.js")
	if !strings.Contains(js, `getItem("ct.showcase.paused.v1")`) || !strings.Contains(read(t, "frame.js"), `"ct.showcase.paused.v1"`) {
		t.Error("the opening does not ask for the pause that the frame remembers")
	}
	if strings.Contains(js, "setItem") || strings.Contains(js, "removeItem") {
		t.Error("the opening writes to the browser's storage")
	}
}

// TestPremiereStandsApart: the landing page, the shelves and the page of an entry load no file of the premiere.
func TestPremiereStandsApart(t *testing.T) {
	for _, name := range []string{"index.html", "showcase.html", "entry.html"} {
		if m := regexp.MustCompile(`"/[^"]*premiere[^"]*\.(?:css|js|webp|svg|png)`).FindString(read(t, name)); m != "" {
			t.Errorf("%s loads %s", name, m)
		}
	}
}

// TestPremiereWeight: the page with its sheet and script takes 14 KB packed at the most, and its own art 8 KB.
func TestPremiereWeight(t *testing.T) {
	text := 0
	for _, s := range []string{boxFightersPremiere(t), read(t, "premiere.css"), read(t, "premiere.js")} {
		var b bytes.Buffer
		z := gzip.NewWriter(&b)
		if _, err := z.Write([]byte(s)); err != nil || z.Close() != nil {
			t.Fatal(err)
		}
		text += b.Len()
	}
	art := 0
	names := []string{"doors.webp", "drape.webp", "valance.webp", "crowd.webp", "confetti.webp", "boots.webp", "lamps-row.svg", "lamps-row-turned.svg", "lamps-col.svg", "lamps-col-turned.svg", "sign-other.webp"}
	for _, n := range names {
		art += len(read(t, "img/showcase/premiere-"+n))
	}
	t.Logf("the page, its sheet and its script weigh %d bytes packed, and its art %d", text, art)
	if text > 14<<10 || art > 8<<10 {
		t.Errorf("the page weighs %d bytes, and its art %d", text, art)
	}
}
