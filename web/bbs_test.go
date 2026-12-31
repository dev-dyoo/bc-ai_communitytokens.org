package web

import (
	"bytes"
	"io/fs"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"testing"

	"golang.org/x/image/webp"
)

// bbsMenuLines are the lines of the menu in the page as the gateway sends it.
func bbsMenuLines(t *testing.T) (*node, []*node) {
	t.Helper()
	page := parsePage(t, "bbs.html", read(t, "bbs.html"))
	menu := page.find(byClass("menu-lines"))
	if len(menu) != 1 || menu[0].tag != "ul" || menu[0].attr["role"] != "list" || menu[0].attr["aria-label"] != "Menu" {
		t.Fatalf("%d menus that are a list with a name", len(menu))
	}
	return page, menu[0].find(byTag("a"))
}

// TestBBSMenu: the menu has the seven lines that Sev approved on 30 December 2026, each a link to a page that exists,
// all of them in the page before any script runs.
func TestBBSMenu(t *testing.T) {
	page, lines := bbsMenuLines(t)
	var got []string
	for _, a := range lines {
		part := func(class string) string { return asRead(a.find(byClass(class))[0]) }
		got = append(got, strings.Join([]string{a.attr["data-key"], part("name"), part("about"), a.attr["href"]}, " | "))
	}
	want := []string{
		"A | Ask the AI | A volunteer's computer answers. | /messenger",
		"W | Which computers are awake | Volunteers share them. | /hero",
		"G | Games and Showcase | See what people made. | /showcase",
		"J | Join with a computer | Share yours, with an invite code. | /#share-your-computer",
		"S | Message the Sysop | By email. A person reads it. | /sysop",
		"? | Help and rules | Short answers, and our rules. | /faq",
		"X | Exit | Back to the main page. | /",
	}
	if !slices.Equal(got, want) {
		t.Errorf("the menu has\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	home := parsePage(t, "index.html", read(t, "index.html"))
	typed := map[string]string{}
	for _, a := range lines {
		where, part, named := strings.Cut(a.attr["href"], "#")
		if where != "/messenger" && !slices.Contains(pagePaths(), where) || named && len(home.find(byID(part))) != 1 {
			t.Errorf("%q leads to %s, which is not there", asRead(a), a.attr["href"])
		}
		for _, w := range append(strings.Fields(a.attr["data-words"]), a.attr["data-key"]) {
			if other, ok := typed[w]; ok || w != strings.ToUpper(w) {
				t.Errorf("%q typed means %s and %s", w, other, a.attr["href"])
			}
			typed[w] = a.attr["href"]
		}
		// The sign in brackets is drawn, and a screen reader hears it as a word behind the name.
		said := ", letter " + a.attr["data-key"] + "."
		if a.attr["data-key"] == "?" {
			said = ", question mark."
		}
		if b := a.find(byTag("b")); len(b) != 1 || b[0].attr["aria-hidden"] != "true" || strings.TrimSpace(asRead(a.find(byClass("visually-hidden"))[0])) != said {
			t.Errorf("%q says its letter to a screen reader otherwise than %q", asRead(a), said)
		}
	}
	for _, id := range []string{"count", "line"} { // a script fills the first and serves the second
		if n := page.find(byID(id)); len(n) != 1 || !n[0].is("needs-js") {
			t.Errorf("#%s stands there without a script", id)
		}
	}
	if out := page.find(byID("foot-exit")); len(out) != 1 || out[0].attr["href"] != "/" {
		t.Error("the window has no way out at its foot")
	}
	if h := page.find(byTag("h1")); asRead(h[0]) != "Community Tokens BBS" {
		t.Errorf("the page is headed %q", asRead(h[0]))
	}
}

// TestBBSText: /bbs.txt has the lines of the same table with whole addresses under the gateway's own, as plain text, and
// it fits a terminal of 80 columns on every gateway.
func TestBBSText(t *testing.T) {
	text := func(site string) string {
		rec := httptest.NewRecorder()
		Handler().ServeHTTP(rec, At(httptest.NewRequestWithContext(t.Context(), "GET", "/bbs.txt", nil), site))
		if ct := rec.Header().Get("Content-Type"); rec.Code != 200 || ct != "text/plain; charset=utf-8" {
			t.Fatalf("/bbs.txt: %d as %q", rec.Code, ct)
		}
		return rec.Body.String()
	}
	want := `COMMUNITY TOKENS BBS
Our site as an old-style text menu.

Ask the AI                 https://communitytokens.org/messenger
Which computers are awake  https://communitytokens.org/hero
Games and Showcase         https://communitytokens.org/showcase
Join with a computer       https://communitytokens.org/#share-your-computer
Message the Sysop          https://communitytokens.org/sysop
Help and rules             https://communitytokens.org/faq

Main page                  https://communitytokens.org
`
	if got := text("https://communitytokens.org"); got != want {
		t.Errorf("/bbs.txt reads\n%s\nwant\n%s", got, want)
	}
	_, lines := bbsMenuLines(t)
	for _, site := range []string{"https://communitytokens.org", "https://frankfurt.communitytokens.org", "https://singapore.communitytokens.org"} {
		got := text(site)
		for line := range strings.Lines(got) {
			if n := len(strings.TrimSuffix(line, "\n")); n > 80 || regexp.MustCompile(`[^\n -~]`).MatchString(line) {
				t.Errorf("under %s a line has %d letters, or one that a terminal may lack: %s", site, n, line)
			}
		}
		at := -1
		for _, a := range lines { // Exit is the main page there
			name, address := asRead(a.find(byClass("name"))[0]), site+strings.TrimSuffix(a.attr["href"], "/")
			if name == "Exit" {
				name = "Main page"
			}
			i := strings.Index(got, "\n"+name+" ")
			if j := strings.Index(got, "\n"+name+"\n"); i < 0 {
				i = j
			}
			if i <= at || !strings.HasPrefix(strings.TrimLeft(got[i+1+len(name):], " \n"), address+"\n") {
				t.Errorf("under %s the text lacks %q with %s, or has it out of order", site, name, address)
			}
			at = i
		}
	}
}

// TestBBSSays: the page promises what is built, says that boards are missing, and names no computer and nobody.
func TestBBSSays(t *testing.T) {
	js, words := read(t, "bbs.js"), visible(read(t, "bbs.html"))
	for _, want := range []string{"Welcome, caller!", "Our site as an old-style text menu.", "Click a line, or type its letter and press Enter:",
		"Tap a line. Or type its letter here:", "BBS is short for bulletin board system.", "Exit to the main page"} {
		if !strings.Contains(words, want) {
			t.Errorf("bbs.html reads without %q", want)
		}
	}
	for _, want := range []string{"That looks like a question.", "That is not on the menu.", "We have no boards yet.", "We have no private messages.",
		"Chat rooms open with a code, in the Messenger.", "We have no news to show right now.", "This gateway waits for its first computer.",
		"The gateway gives no answer. The lines below still work.", "It answers when a computer is awake."} {
		if !strings.Contains(js, want) {
			t.Errorf("bbs.js lacks %q", want)
		}
	}
	for _, re := range []*regexp.Regexp{boxNames, regexp.MustCompile(`\b(Sev|April)\b`), regexp.MustCompile(`localStorage|sessionStorage|document\.cookie`)} {
		if m := re.FindString(words + js); m != "" {
			t.Errorf("the page has %q", m)
		}
	}
}

// TestBBSPictures: the view shows Vancouver, so the sheet puts it on that gateway alone. Both sizes are pixel for pixel
// as tools/art/bbs.py draws them, and light.
func TestBBSPictures(t *testing.T) {
	css := read(t, "bbs.css")
	for name, size := range map[string][2]int{"view.webp": {960, 240}, "view-phone.webp": {400, 210}} {
		b, err := fs.ReadFile(files, "img/bbs/"+name)
		if err != nil {
			t.Fatal(err)
		}
		if c, err := webp.DecodeConfig(bytes.NewReader(b)); err != nil || c.Width != size[0] || c.Height != size[1] || len(b) > 32_000 {
			t.Errorf("%s is %d by %d with %d bytes: %v", name, c.Width, c.Height, len(b), err)
		}
		if n, own := strings.Count(css, `url("/img/bbs/`+name+`")`), strings.Count(css, `.vancouver .view { background: url("/img/bbs/`+name+`")`); n != 1 || own != 1 {
			t.Errorf("the sheet names %s %d times, %d of them for Vancouver", name, n, own)
		}
	}
}

// TestBBSDoor: BBS.EXE stands in the Start menu of every page, with a line that says what it is. The landing page leads
// there from nowhere else: a line of its own waits for a test with newcomers (ADR 0105).
func TestBBSDoor(t *testing.T) {
	for file, page := range inFrame(t) {
		doors := page.find(attrIs("href", "/bbs"))
		menu := page.find(byID("menu"))[0].find(attrIs("href", "/bbs"))
		if len(menu) != 1 || asRead(menu[0]) != "BBS.EXEOld-style text menu" && asRead(menu[0]) != "BBS.EXE Old-style text menu" {
			t.Errorf("%s has %d doors to the BBS in its Start menu", file, len(menu))
		}
		if len(doors) != 1 && file != "faq.html" {
			t.Errorf("%s has %d links to the BBS, want the one in the Start menu", file, len(doors))
		}
	}
}

// TestBBSMenuKeepsToThePhone: the Start menu counts its height in what the browser's bars leave of the screen, so its
// first line stays in sight on a phone whose bars are showing.
func TestBBSMenuKeepsToThePhone(t *testing.T) {
	css := read(t, "frame.css")
	if !strings.Contains(css, "--tall: 100dvh;") {
		t.Error("the sheet knows no height without the bars of a phone")
	}
	for _, block := range regexp.MustCompile(`(?s)\.menu[^{}]*\{[^}]*\}`).FindAllString(css, -1) {
		if regexp.MustCompile(`(max-|min-)?height:[^;]*100vh`).MatchString(block) {
			t.Errorf("the menu counts with the bars of a phone away: %s", block)
		}
	}
}
