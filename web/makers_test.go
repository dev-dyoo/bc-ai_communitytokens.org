package web

import (
	"fmt"
	"html"
	"image/color"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// guest is an entry that a maker sent, as the gateway gives it to the pages.
func guest(name string, pool bool) Entry {
	return Entry{Guest: true, Name: name, Kind: "game", Title: "The " + name, Line: "A line about it.", Address: "https://play." + name + ".example.org/start?a=1&b=2",
		By: "Ada", Verb: "Play", Pool: pool, Cover: "/api/showcase/entries/" + name + "/cover?v=rev_1"}
}

// guests are n of them, a game each but every tenth an app.
func guests(n int) []Entry {
	list := make([]Entry, n)
	for i := range list {
		list[i] = guest(fmt.Sprintf("guest-%03d", i+1), false)
		if i%10 == 9 {
			list[i].Kind, list[i].Verb = "app", "Open"
		}
	}
	return list
}

// onShelf are the boxes of the games and apps on a page of the showcase.
func onShelf(t *testing.T, page string) []*node {
	t.Helper()
	shelves := parsePage(t, "showcase.html", page).find(func(n *node) bool { return n.attr["id"] == "play" })
	if len(shelves) != 1 {
		t.Fatalf("the page has %d shelves of games and apps, want one", len(shelves))
	}
	return shelves[0].find(func(n *node) bool { return n.is("slot") && n.attr["data-entry"] != "" })
}

func namesOf(boxes []*node) []string {
	var names []string
	for _, b := range boxes {
		names = append(names, b.attr["data-entry"])
	}
	return names
}

// TestMakersBoxes: the boxes of other makers stand after ours, those on community computers first and
// each group in the order it came in. A box shows the maker's cover, the strip where the steward gave
// it, the price where the maker named one, and the site that Play opens in a tab of its own.
func TestMakersBoxes(t *testing.T) {
	paid := guest("paid", false)
	paid.Paid, paid.Kind, paid.Verb = true, "app", "Open"
	boxes := onShelf(t, string(ShowcasePage(Shelf{Makers: []Entry{paid, guest("plain", false), guest("lit", true)}})))
	var want []string
	for _, e := range Entries() {
		want = append(want, e.Name)
	}
	if got := namesOf(boxes); !slices.Equal(got, append(want, "lit", "paid", "plain")) {
		t.Fatalf("the shelf holds %q", got)
	}
	for i, e := range []Entry{guest("lit", true), paid, guest("plain", false)} {
		b := boxes[len(want)+i]
		text := squash(b.textContent())
		if !b.is("guest") || b.attr["data-kind"] != e.Kind {
			t.Errorf("%s stands there as %q, a %s", e.Name, b.attr["class"], b.attr["data-kind"])
		}
		if n, err := strconv.Atoi(b.attr["data-side"]); err != nil || n < 1 || n > boxSides {
			t.Errorf("%s: the side of the box is %q, want 1 to %d", e.Name, b.attr["data-side"], boxSides)
		}
		imgs := b.find(byClass("cover"))[0].find(byTag("img"))
		if len(imgs) == 0 || imgs[0].attr["src"] != e.Cover || imgs[0].attr["loading"] != "lazy" || imgs[0].attr["width"] != "720" || imgs[0].attr["height"] != "960" || html.UnescapeString(imgs[0].attr["srcset"]) != e.Cover+"&w=360 360w, "+e.Cover+" 720w" || imgs[0].attr["sizes"] != guestSizes {
			t.Errorf("%s: the cover is %v", e.Name, imgs)
		}
		links := b.find(byTag("a"))
		if len(links) != 2 || links[0].attr["href"] != "/showcase/"+e.Name || strings.TrimSpace(links[0].textContent()) != e.Title {
			t.Fatalf("%s: the title does not lead to its page", e.Name)
		}
		if play := links[1]; html.UnescapeString(play.attr["href"]) != e.Address || play.attr["target"] != "_blank" || play.attr["rel"] != "noopener noreferrer nofollow" ||
			strings.TrimSpace(squash(play.textContent())) != e.Verb+" "+e.Title+", opens in a new tab" {
			t.Errorf("%s: the button %q leads to %q with rel %q", e.Name, squash(play.textContent()), play.attr["href"], play.attr["rel"])
		}
		if strip := len(b.find(byClass("cover"))[0].find(byClass("lime"))) == 1; strip != e.Pool || strings.Contains(text, e.Category().Strip+" community computers.") != e.Pool {
			t.Errorf("%s: the strip is on its box: %v, want %v", e.Name, strip, e.Pool)
		}
		if strings.Contains(text, "Costs money") != e.Paid {
			t.Errorf("%s: the card says %q", e.Name, text)
		}
		if !strings.Contains(text, e.Line) || !strings.Contains(text, "play."+e.Name+".example.org") {
			t.Errorf("%s: the card lacks the line or the site: %q", e.Name, text)
		}
	}
}

// TestCreationsComeFirst: the note on the strip and the empty box stand after every creation, so a shelf opens
// with what somebody made.
func TestCreationsComeFirst(t *testing.T) {
	page := string(ShowcasePage(Shelf{Makers: []Entry{guest("moss", true), guest("plain", false)}, Add: Add{Takes: true}}))
	shelf := parsePage(t, "showcase.html", page).find(func(n *node) bool { return n.attr["id"] == "play" })[0]
	var got []string
	for _, n := range shelf.find(byClass("slot")) {
		got = append(got, n.attr["data-entry"])
	}
	want := append(entryNamesOf(Entries()), "moss", "plain", "", "")
	if !slices.Equal(got, want) {
		t.Errorf("the shelf holds %q, want %q", got, want)
	}
}

func entryNamesOf(list []Entry) []string {
	var names []string
	for _, e := range list {
		names = append(names, e.Name)
	}
	return names
}

// TestShelfOfOursStays: without entries of other makers the page is the one it was, the note included.
func TestShelfOfOursStays(t *testing.T) {
	page := string(ShowcasePage(Shelf{}))
	if page != served(t, "/showcase") {
		t.Error("a gateway without makers' entries serves another page than the site's own")
	}
	if strings.Contains(page, "guest") || strings.Contains(page, "?page=") {
		t.Error("the page has a trace of makers' boxes")
	}
}

// TestShelfClaimsNoMoreThanItKnows: a game or an app need not use community computers, and a box without the
// strip may still call them, since the strip waits for the steward to see it. The page's own words leave
// room for both.
func TestShelfClaimsNoMoreThanItKnows(t *testing.T) {
	page := squash(string(ShowcasePage(Shelf{Makers: []Entry{guest("plain", false)}, Add: Add{Takes: true}})))
	for _, want := range []string{`<p class="kicker">Play, watch or read. Many have AI <br>that runs on computers people share</p>`,
		`<meta name="description" content="Play, watch and read: games, apps, books and creative media. Community computers play in many of them, or helped to make them.">`,
		"We add the strip once we see the calls."} {
		if !strings.Contains(page, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	for _, bad := range []string{"that think on", "runs some other way"} {
		if strings.Contains(page, bad) {
			t.Errorf("the page says %q of every box", bad)
		}
	}
	if ours := string(ShowcasePage(Shelf{})); strings.Contains(ours, "We add the strip") {
		t.Error("a shelf of ours alone tells how a maker's box gets the strip")
	}
}

// TestShelfPages: a page holds 48 makers' boxes, and plain links lead on to the next ones and back.
// Ours stand on the first page alone. A number that no page has leads to the nearest one.
func TestShelfPages(t *testing.T) {
	list, ours := guests(100), len(Entries())
	name := func(i int) string { return list[i-1].Name }
	for _, c := range []struct {
		page, ours, first, last int
		links                   []string
	}{
		{0, ours, 1, 48, []string{"/showcase?page=2#collection|48 more"}},
		{1, ours, 1, 48, []string{"/showcase?page=2#collection|48 more"}},
		{2, 0, 49, 96, []string{"/showcase#collection|Back", "/showcase?page=3#collection|4 more"}},
		{3, 0, 97, 100, []string{"/showcase?page=2#collection|Back"}},
		{99, 0, 97, 100, []string{"/showcase?page=2#collection|Back"}},
		{-4, ours, 1, 48, []string{"/showcase?page=2#collection|48 more"}},
	} {
		page := string(ShowcasePage(Shelf{Makers: list, Page: c.page}))
		got := namesOf(onShelf(t, page))
		if len(got) != c.ours+c.last-c.first+1 || got[c.ours] != name(c.first) || got[len(got)-1] != name(c.last) {
			t.Errorf("page %d holds %d boxes, %s to %s", c.page, len(got), got[min(c.ours, len(got)-1)], got[len(got)-1])
		}
		var links []string
		for _, a := range parsePage(t, "showcase.html", page).find(func(n *node) bool { return n.tag == "a" && n.is("turn") }) {
			links = append(links, a.attr["href"]+"|"+strings.TrimSpace(squash(a.textContent())))
		}
		if !slices.Equal(links, c.links) {
			t.Errorf("page %d has the links %q, want %q", c.page, links, c.links)
		}
		// The tabs count what is on the shelves of all pages.
		for tab, want := range map[string]string{"games": "Games " + strconv.Itoa(ours-2+90), "apps": "Apps 11"} {
			b := parsePage(t, "showcase.html", page).find(func(n *node) bool { return n.attr["data-show"] == tab })
			if got := strings.TrimSpace(squash(b[0].textContent())); got != want {
				t.Errorf("page %d: the tab says %q, want %q", c.page, got, want)
			}
		}
	}
	if page := string(ShowcasePage(Shelf{Makers: guests(48)})); strings.Contains(page, "?page=") {
		t.Error("a shelf that is full to the last place leads to an empty page")
	}
	if page := string(ShowcasePage(Shelf{Makers: guests(49)})); !strings.Contains(squash(page), "One more</a>") {
		t.Error("the 49th box has no link to it")
	}
}

// TestShelfWeight: five hundred live entries with the longest words a maker may send leave the page
// itself under 150 KB, a fifth of what a phone fetches before anybody scrolls.
func TestShelfWeight(t *testing.T) {
	list := guests(500)
	for i := range list {
		list[i].Title, list[i].Line = strings.Repeat("Ж", 60), strings.Repeat("Щ", 140)
	}
	page := ShowcasePage(Shelf{Makers: list})
	if len(page) > 150_000 {
		t.Errorf("the page has %d bytes", len(page))
	}
	if n := strings.Count(string(page), list[0].Title); n < 48 {
		t.Errorf("the page holds the title %d times", n)
	}
}

// TestMakersWordsAreText: what a maker typed stands on the shelf as text, markup and quotes included,
// and in an order of its own, so that right-to-left words leave what is around them alone.
func TestMakersWordsAreText(t *testing.T) {
	odd := `</a><script>alert(1)</script>" onload="x" ${{.}} שלום`
	e := guest("odd", false)
	e.Title, e.Line, e.By = odd, odd, odd
	plain := string(ShowcasePage(Shelf{Makers: []Entry{guest("odd", false)}}))
	page := string(ShowcasePage(Shelf{Makers: []Entry{e}}))
	if got, want := strings.Count(page, "<script"), strings.Count(plain, "<script"); got != want {
		t.Errorf("the page has %d scripts, want the site's own %d", got, want)
	}
	if got := strings.Count(page, "<bdi>"+html.EscapeString(odd)+"</bdi>"); got < 2 {
		t.Errorf("the title and the line stand apart from the words around them %d times, want 2 or more", got)
	}
	box := onShelf(t, page)[len(Entries())]
	if got := strings.TrimSpace(box.find(byTag("h3"))[0].textContent()); got != odd {
		t.Errorf("the title reads %q, want %q", got, odd)
	}
	for _, n := range box.elements() {
		if n.attr["onload"] != "" || n.tag == "script" {
			t.Errorf("<%s> came out of the maker's text", n.tag)
		}
	}
	e.Address = "javascript:alert(1)"
	if strings.Contains(string(ShowcasePage(Shelf{Makers: []Entry{e}})), "javascript:") || strings.Contains(string(EntryBody(e)), "javascript:") {
		t.Error("a page links to a javascript: address")
	}
}

// TestShortSite: a card shows the site whole when it is short. A longer one loses its beginning, since
// the end of a name says whose site it is.
func TestShortSite(t *testing.T) {
	e := guest("x", false)
	for address, want := range map[string]string{
		"https://moss.example.org/play":                                             "moss.example.org",
		"https://" + strings.Repeat("a", 60) + ".communitytokens.org.evil.example/": "...communitytokens.org.evil.example",
	} {
		e.Address = address
		text := squash(onShelf(t, string(ShowcasePage(Shelf{Makers: []Entry{e}})))[len(Entries())].textContent())
		if !strings.Contains(text, want) || strings.Contains(text, "aaaa") {
			t.Errorf("%s: the card says %q, want %q in it", address, text, want)
		}
	}
}

// TestBoxSides: the side of a maker's box has one of a fixed set of colours, chosen from its name or by the
// steward. All of them are in the style sheet, and the letters on each read at 4.5:1.
func TestBoxSides(t *testing.T) {
	css := served(t, "/showcase.css")
	rules := regexp.MustCompile(`(?s)\[data-side="(\d+)"\] \{\s*--side-colour: (#[0-9a-f]{6});\s*--ink: (#[0-9a-f]{6});\s*\}`).FindAllStringSubmatch(css, -1)
	colours := map[string]bool{}
	for i, m := range rules {
		colours[m[2]] = true
		if m[1] != strconv.Itoa(i+1) {
			t.Errorf("rule %d is for side %s", i+1, m[1])
		}
		if r := contrast(m[3], m[2]); r < 4.5 {
			t.Errorf("side %s: %s on %s is %.2f:1, under 4.5:1", m[1], m[3], m[2], r)
		}
	}
	if len(colours) != Sides {
		t.Errorf("the sheet has %d sides, want %d", len(colours), Sides)
	}
	used := map[int]bool{}
	for _, e := range guests(200) {
		used[e.BoxSide()] = true
		if e.BoxSide() < 1 || e.BoxSide() > boxSides {
			t.Errorf("%s has side %d", e.Name, e.BoxSide())
		}
	}
	if len(used) != boxSides {
		t.Errorf("200 names use %d of %d sides", len(used), boxSides)
	}
	dressed := guest("moss", false)
	dressed.Dressed = Sides
	if got := string(ShowcasePage(Shelf{Makers: []Entry{dressed}})); !strings.Contains(got, `data-entry="moss" data-kind="game" data-shelf="games" data-side="48"`) {
		t.Error("a box that the steward gave side 48 stands on the shelf with another")
	}
	if !strings.Contains(string(EntryBody(dressed)), `data-side="48"`) {
		t.Error("its page shows another side")
	}
	if side, ink := SideColours(48); side == ink || side != func() color.RGBA { s, _ := dressed.BoxColours(); return s }() {
		t.Errorf("side 48 is %v with letters in %v", side, ink)
	}
}

// TestMakerEntryBody: the page of a maker's entry tells who made it, how, and which site Play opens. It
// has no cast and no computers, and says what the maker left out nowhere.
func TestMakerEntryBody(t *testing.T) {
	e := guest("moss", true)
	e.Paid, e.Made = true, []string{"One evening.\nThen a night.", "Two mornings."}
	page := squash(string(EntryPage(EntryHead{Guest: true, Title: e.Title, Line: e.Line, URL: "https://x/showcase/moss", Image: "https://x/showcase/moss/preview.png?v=1", ImageW: 1200, ImageH: 630, Body: EntryBody(e)})))
	for _, want := range []string{
		"Game by <bdi>Ada</bdi>", "<bdi>The moss</bdi>", "<bdi>A line about it.</bdi>", `target="_blank" rel="noopener noreferrer nofollow"`,
		"play.<wbr>moss.<wbr>example.<wbr>org", "another site", "How it was made", "One evening. Then a night.</p>", "<p>Two mornings.</p>", "Costs money", "Play with <br>community computers",
		"<h3>Where it opens</h3><p>It opens at play.", "It costs money, on its maker's own site.",
		`href="mailto:showcase@communitytokens.org?subject=Showcase%20entry%20moss"`, "belong to their maker",
		`<meta name="twitter:card" content="summary_large_image">`, `<meta property="og:image" content="https://x/showcase/moss/preview.png?v=1">`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	if strings.Contains(page, `href="#inside"`) {
		t.Error("the taskbar leads to a cast that the page lacks")
	}
	own, _, _ := strings.Cut(page, "More boxes") // the boxes at the foot are ours
	for _, bad := range []string{`id="inside"`, "Thinks on", "computers inside", "Sharing on", "Asked first", "What it is", "Play here", "What you need", "A browser"} {
		if strings.Contains(own, bad) {
			t.Errorf("the page of a maker's entry says %q", bad)
		}
	}
	if got := regexp.MustCompile(`href="/showcase/([^"]+)"`).FindAllString(page, -1); len(got) != moreBoxes {
		t.Errorf("the page leads to %d more boxes, want %d", len(got), moreBoxes)
	}

	bare, _, _ := strings.Cut(squash(string(EntryBody(guest("bare", false)))), "More boxes")
	for _, bad := range []string{"How it was made", "osts money", "community computers", "<dl"} {
		if strings.Contains(bare, bad) {
			t.Errorf("the page of an entry with none says %q", bad)
		}
	}
	if ours := string(EntryPage(Entries()[0].Head(""))); !strings.Contains(ours, `content="summary_large_image"`) || !strings.Contains(ours, `href="#inside"`) || strings.Contains(ours, "nofollow") {
		t.Error("the page of one of ours changed with those of other makers")
	} else if !strings.Contains(squash(ours), "<h3>What you need</h3><p>A browser. It opens at") {
		t.Error("the page of one of ours does not say what it needs")
	}
	for _, fault := range append(fileFaults(page), readerFaults(visible(page))...) {
		t.Errorf("the page has %s", fault)
	}
}
