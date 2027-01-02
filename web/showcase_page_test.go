package web

import (
	"fmt"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// served is a file of the site as a visitor's browser gets it.
func served(t *testing.T, path string) string {
	t.Helper()
	rec := httptest.NewRecorder()
	Handler().ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), "GET", path, nil))
	if rec.Code != 200 {
		t.Fatalf("GET %s: %d", path, rec.Code)
	}
	return rec.Body.String()
}

func byClass(class string) func(*node) bool { return func(n *node) bool { return n.is(class) } }
func byTag(tag string) func(*node) bool     { return func(n *node) bool { return n.tag == tag } }

// TestShowcaseBoxes: the boxes are in the page that the server sends, so they are there without a
// script: all our entries in their order, the ones on community computers first with the lime strip.
// The title leads to the box's page and the button opens the game in a tab of its own.
func TestShowcaseBoxes(t *testing.T) {
	root := parsePage(t, "showcase.html", served(t, "/showcase"))
	shelves := root.find(func(n *node) bool { return n.attr["id"] == "play" })
	if len(shelves) != 1 {
		t.Fatalf("the page has %d shelves of games and apps, want one", len(shelves))
	}
	boxes := shelves[0].find(func(n *node) bool { return n.is("slot") && n.attr["data-entry"] != "" })
	want := Entries() // all of ours run on community computers; TestShowcasePoolFirst has some that do not
	if len(boxes) != len(want) {
		t.Fatalf("the shelf holds %d boxes, want %d", len(boxes), len(want))
	}
	for i, e := range want {
		b := boxes[i]
		if b.attr["data-entry"] != e.Name || b.attr["data-kind"] != e.Kind {
			t.Errorf("box %d is %s, a %s; want %s, a %s", i+1, b.attr["data-entry"], b.attr["data-kind"], e.Name, e.Kind)
			continue
		}
		links := b.find(byTag("a"))
		if len(links) != 2 || links[0].attr["href"] != "/showcase/"+e.Name || strings.TrimSpace(links[0].textContent()) != e.Title {
			t.Errorf("%s: the title does not lead to its page", e.Name)
			continue
		}
		play := links[1]
		if play.attr["href"] != e.Address || play.attr["target"] != "_blank" || play.attr["rel"] != "noopener noreferrer" ||
			strings.Join(strings.Fields(play.textContent()), " ") != e.Verb+" "+e.Title+", opens in a new tab" {
			t.Errorf("%s: the button %q leads to %q", e.Name, play.textContent(), play.attr["href"])
		}
		if text := b.textContent(); !strings.Contains(text, e.Line) || !strings.Contains(text, e.Note) || strings.Contains(text, strings.Join(e.StripWords(), " ")) != e.Pool {
			t.Errorf("%s: the box says %q", e.Name, text)
		}
		if img := b.find(byTag("img")); len(img) == 0 || img[0].attr["srcset"] != e.CoverSet() {
			t.Errorf("%s: the box has no cover", e.Name)
		}
	}
}

// TestShowcasePoolFirst: entries on community computers stand first, each group in the order it came in,
// and only they carry the lime strip on their cover.
func TestShowcasePoolFirst(t *testing.T) {
	entry := func(name string, pool bool) Entry {
		return Entry{Name: name, Kind: "game", Title: name, Line: "A line.", Address: "https://" + name + ".example.org/", Verb: "Play", Pool: pool, Cover: "/img/showcase/" + name + "-320.webp"}
	}
	page := string(showcasePage([]Entry{entry("one", false), entry("two", true), entry("three", false), entry("four", true)}, Add{}))
	var got []string
	for _, b := range parsePage(t, "showcase.html", page).find(func(n *node) bool { return n.is("slot") && n.attr["data-entry"] != "" }) {
		got = append(got, fmt.Sprint(b.attr["data-entry"], " ", len(b.find(byClass("cover"))[0].find(byClass("lime"))), " ", strings.Contains(b.textContent(), "Play with")))
	}
	if want := []string{"two 1 true", "four 1 true", "one 0 false", "three 0 false"}; !slices.Equal(got, want) {
		t.Errorf("the shelf holds %q, want %q", got, want)
	}
}

// TestShowcaseNewTabs: every Play that opens another tab says so to somebody who cannot see its arrow,
// in the opening, on the shelves and on the page of each entry.
func TestShowcaseNewTabs(t *testing.T) {
	pages := map[string]string{"/showcase": served(t, "/showcase")}
	for _, e := range Entries() {
		pages["/showcase/"+e.Name] = string(EntryPage(e.Head("")))
	}
	for path, page := range pages {
		n := 0
		for _, a := range parsePage(t, path, page).find(func(n *node) bool { return n.tag == "a" && n.is("go") && n.attr["target"] == "_blank" }) {
			if a.attr["id"] == "reader-open" {
				continue // its own words say it
			}
			n++
			if text := strings.Join(strings.Fields(a.textContent()), " "); !strings.HasSuffix(text, ", opens in a new tab") {
				t.Errorf("%s: a link that opens another tab reads %q", path, text)
			}
		}
		if n == 0 {
			t.Errorf("%s has no Play", path)
		}
	}
}

// TestShowcaseTabs: five tabs filter the shelves, each a button that says whether it is chosen, and
// the counts are those of the entries. The books and everything have no count before the site has told of
// the stories, which stand with them; how many of the books are makers' waits beside the number.
func TestShowcaseTabs(t *testing.T) {
	root := parsePage(t, "showcase.html", served(t, "/showcase"))
	var got []string
	for _, b := range root.find(func(n *node) bool { return n.tag == "button" && n.attr["data-show"] != "" }) {
		got = append(got, b.attr["data-show"]+"|"+b.attr["aria-pressed"]+"|"+strings.Join(strings.Fields(b.textContent()), " "))
	}
	count := map[string]int{}
	for _, e := range Entries() {
		count[e.Kind]++
	}
	want := []string{"all|true|EverythingAll", fmt.Sprintf("games|false|Games %d", count["game"]), fmt.Sprintf("apps|false|Apps %d", count["app"]),
		"books|false|Books", fmt.Sprintf("media|false|Creative mediaMedia %d", count["film"])}
	if !slices.Equal(got, want) {
		t.Errorf("tabs %q, want %q", got, want)
	}
}

// TestShowcasePromises: the page shows what is built, on a gateway that takes entries, on one that names the
// hub, and on one with neither, which has no place for other makers. None has a sample or a figure that
// nobody counted.
func TestShowcasePromises(t *testing.T) {
	page := served(t, "/showcase")
	text := visible(page)
	if m := regexp.MustCompile(`(?i)add yours|room for yours|your (game|app) here|setup wizard`).FindString(page); m != "" {
		t.Errorf("the page says %q", m)
	}
	for name, page := range map[string]string{"neither": page, "the form": addPage(Add{Takes: true}), "the link": addPage(Add{Hub: hubShowcase})} {
		if m := regexp.MustCompile(`(?i)\bsamples?\b|community tokens team|coming soon`).FindString(page); m != "" {
			t.Errorf("%s: the page says %q", name, m)
		}
		if m := regexp.MustCompile(`\d+ computers? awake`).FindString(visible(page)); m != "" {
			t.Errorf("%s: the page says %q before the gateway has counted them", name, m)
		}
	}
	for _, want := range []string{"Featured game.", "From the city, 27 December 2026", "Play with community computers", "Books, stories and guides",
		"OpenStreetMap contributors", "Open Government Licence – Vancouver", "Contribute on GitHub"} {
		if !strings.Contains(text, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	for _, want := range []string{`href="https://vancouver-pixels.app.communitytokens.org/" target="_blank" rel="noopener noreferrer"`, `href="/showcase/vancouver-pixels"`} {
		if !strings.Contains(page, want) {
			t.Errorf("the opening lacks %q", want)
		}
	}
}

// TestShowcaseMapCredits: the pictures of the two pixel cities are drawn from open data, so every page
// that shows them gives the credits that the cities' own pages give, each with its link.
func TestShowcaseMapCredits(t *testing.T) {
	pages := map[string]string{"/showcase": served(t, "/showcase")}
	for _, e := range Entries() {
		pages["/showcase/"+e.Name] = string(EntryPage(e.Head("")))
	}
	for path, page := range pages {
		_, foot, _ := strings.Cut(page, `<footer class="road">`)
		foot, _, _ = strings.Cut(foot, "</footer>")
		for _, want := range []string{
			`Map data of the cities © <a href="https://www.openstreetmap.org/copyright">OpenStreetMap contributors</a>.`,
			`Contains information licensed under the <a href="https://opendata.vancouver.ca/pages/licence/">Open Government Licence – Vancouver</a>.`,
			`Terrain: <a href="https://registry.opendata.aws/terrain-tiles/">Terrain Tiles on AWS</a>.`,
			`Weather: <a href="https://open-meteo.com/">Open-Meteo</a>.`,
		} {
			if !strings.Contains(foot, want) {
				t.Errorf("the foot of %s lacks %s", path, want)
			}
		}
	}
}

// TestShowcaseHouse: the house replays who thought on which kind of computer on the day the entry
// names. Each moment is one of the city's own cards, and the page opens on the first of them.
func TestShowcaseHouse(t *testing.T) {
	city, _ := EntryNamed("vancouver-pixels")
	if city.Seen != "2026-12-27" {
		t.Fatalf("the city's computers were read on %s", city.Seen)
	}
	root := parsePage(t, "showcase.html", served(t, "/showcase"))
	seats := map[string]string{} // the kind and the chip stand on two lines
	for _, li := range root.find(func(n *node) bool { return n.attr["data-seat"] != "" && n.tag == "li" }) {
		seats[li.attr["data-seat"]] = strings.TrimSpace(li.textContent())
	}
	rooms := root.find(func(n *node) bool { return n.is("room") && n.attr["data-who"] != "" })
	if len(seats) != 3 || len(rooms) != 4 {
		t.Fatalf("the house has %d computers and %d moments, want 3 and 4", len(seats), len(rooms))
	}
	var lines []string
	for _, r := range rooms {
		who := r.attr["data-who"]
		ok := slices.ContainsFunc(city.Computers, func(c Computer) bool {
			return slices.Contains(strings.Split(c.Plays, ", "), who) && c.Kind+strings.TrimPrefix(c.Chip, "NVIDIA ") == seats[r.attr["data-seat"]]
		})
		if !ok {
			t.Errorf("%s thought on %q, and the entry says otherwise", who, seats[r.attr["data-seat"]])
		}
		if first := r.attr["data-turn"] == "1"; first != (r.attr["data-on"] == "on") {
			t.Errorf("%s: turn %s, lit %q", who, r.attr["data-turn"], r.attr["data-on"])
		} else if first && !strings.Contains(visible(served(t, "/showcase")), r.attr["data-line"]) {
			t.Errorf("the page does not open with %q", r.attr["data-line"])
		}
		lines = append(lines, r.attr["data-turn"]+" "+r.attr["data-line"])
	}
	// The city's own panel of that evening said "last on" for Hinge Henry, and "now" for the others.
	slices.Sort(lines)
	want := []string{"1 Typhoon Raccoon was thinking on a Mac.", "2 Wizard Lizard was thinking on a gaming PC.", "3 Grubble was thinking on a gaming PC.", "4 Hinge Henry last thought on a gaming PC."}
	if !slices.Equal(lines, want) {
		t.Errorf("the house says %q, want %q", lines, want)
	}
}

// TestShowcaseSheets: the style sheets of the frame and of the pages in it may have shadows and gradients
// (ADR 0077, ADR 0082). Like the older one, they move something only for visitors who take motion, load from this site alone, and
// keep the title-bar buttons' hit area.
func TestShowcaseSheets(t *testing.T) {
	for _, name := range lookSheets() {
		css := served(t, "/"+name)
		outside := regexp.MustCompile(`(?s)@media \(prefers-reduced-motion: no-preference\) \{.*?\n\}\n`).ReplaceAllString(css, "")
		for _, m := range regexp.MustCompile(`(animation|animation-name|scroll-behavior|transition)\s*:.*|@keyframes.*|navigation: auto`).FindAllString(outside, -1) {
			if !strings.Contains(m, "none") {
				t.Errorf("%s moves outside prefers-reduced-motion: no-preference: %s", name, strings.TrimSpace(m))
			}
		}
		for _, m := range regexp.MustCompile(`url\(([^)]*)\)`).FindAllStringSubmatch(css, -1) {
			if u := strings.Trim(m[1], `"' `); !strings.HasPrefix(u, "/fonts/") && !strings.HasPrefix(u, "/img/") {
				t.Errorf("%s loads %q", name, u)
			}
		}
		for _, bad := range []string{"@import", "http://", "https://"} {
			if strings.Contains(css, bad) {
				t.Errorf("%s has %q", name, bad)
			}
		}
	}
	// With forced colours the browser drops our backgrounds, so what is chosen takes the system's highlight.
	for name, state := range map[string]string{"frame.css": `.tabs button[aria-pressed="true"]`, "entry.css": ".clockset input:checked + span"} {
		_, forced, _ := strings.Cut(served(t, "/"+name), "@media (forced-colors: active) {\n")
		forced, _, _ = strings.Cut(forced, "\n}\n")
		if !strings.Contains(forced, state) || !strings.Contains(forced, "background: Highlight;") {
			t.Errorf("%s: with forced colours %s looks like its neighbours", name, state)
		}
	}
	css := served(t, "/frame.css")
	if !strings.Contains(css, "animation:") || !strings.Contains(css, "@media (prefers-reduced-motion: no-preference) {\n") {
		t.Error("the check on motion finds nothing to check in frame.css")
	}
	if !regexp.MustCompile(`(?s)\.title-buttons button \{[^}]*width: 1\.875rem;[^}]*height: 1\.75rem;`).MatchString(css) {
		t.Error("the title-bar buttons are under 24 px each way")
	}
}

// TestEntrySheet: the gateway writes each entry's colours, scenes and scenery into a style sheet, so
// the pages need no inline style. The letters on the side of each box read at 4.5:1.
func TestEntrySheet(t *testing.T) {
	css := served(t, "/entries.css")
	for _, e := range Entries() {
		for what, src := range map[string]string{"phone": e.Phone, "large": e.Large} {
			name := "--" + e.Name + "-" + what
			if src != "" && (!strings.Contains(css, name+": url(\""+src+"\");") || !strings.Contains(served(t, "/showcase.css"), "var("+name+")")) {
				t.Errorf("%s: the shelves do not take the %s picture that the entry names", e.Name, what)
			}
		}
		if !strings.Contains(css, `[data-entry="`+e.Name+`"] {`) || !strings.Contains(css, "--side-colour: "+e.Side+";") {
			t.Errorf("the sheet lacks the colours of %s", e.Name)
		}
		if r := contrast(e.Ink, e.Side); r < 4.5 {
			t.Errorf("%s: %s on %s is %.2f:1, under 4.5:1", e.Name, e.Ink, e.Side, r)
		}
		for i, s := range e.Scenes {
			rule := regexp.MustCompile(`(?s)\[data-scene="` + fmt.Sprintf("%s-%d", e.Name, i+1) + `"\] \{(.*?)\}`).FindString(css)
			if !strings.Contains(rule, `url("`+s.Src+`")`) {
				t.Errorf("%s: the sheet lacks the scene %s", e.Name, s.Name)
			}
		}
	}
}

// TestShowcaseRemembersPause: the pause of all motion is the one thing the frame keeps in the browser. It holds a 1 or nothing, and the security page tells of it.
func TestShowcaseRemembersPause(t *testing.T) {
	js := read(t, "frame.js")
	got := ourStorage(js)
	want := []string{"return window.localStorage.getItem(PAUSED) === \"1\";", "window.localStorage.setItem(PAUSED, \"1\");", "window.localStorage.removeItem(PAUSED);"}
	if !slices.Equal(got, want) {
		t.Errorf("frame.js names storage in %q, want %q", got, want)
	}
	if !strings.Contains(visible(read(t, "security.html")), "Pause motion") {
		t.Error("security.html does not tell of the pause that the pages remember")
	}
}

// TestShowcaseFont: Pixelify CT is Pixelify Sans with letters drawn again, under a name of its own and
// beside the licence of the original.
func TestShowcaseFont(t *testing.T) {
	licence := served(t, "/fonts/OFL-PixelifyCT.txt")
	for _, want := range []string{"SIL Open Font License, Version 1.1", "The Pixelify Sans Project Authors", "Pixelify CT", "changed"} {
		if !strings.Contains(licence, want) {
			t.Errorf("the font's licence lacks %q", want)
		}
	}
	font := read(t, "fonts/PixelifyCT.ttf")
	name := func(s string) string { // the name table holds UTF-16
		var b strings.Builder
		for _, r := range s {
			b.WriteByte(0)
			b.WriteByte(byte(r)) //nolint:gosec // the names asked for are ASCII
		}
		return b.String()
	}
	if !strings.Contains(font, name("Pixelify CT")) || strings.Contains(font, name("Pixelify Sans Regular")) {
		t.Error("the changed font still goes by the name of the original")
	}
}
