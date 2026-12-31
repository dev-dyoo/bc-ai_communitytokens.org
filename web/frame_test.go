package web

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// inFrame are the pages that stand in the frame, by their files, each parsed.
func inFrame(t *testing.T) map[string]*node {
	t.Helper()
	out := map[string]*node{}
	for file, html := range allPages(t) {
		if framed(file) {
			out[file] = parsePage(t, file, html)
		}
	}
	out["chat/messenger.html"] = parsePage(t, "chat/messenger.html", readChat(t, "messenger.html")) // from its own handler
	if len(out) < 4 {
		t.Fatalf("%d pages stand in the frame", len(out))
	}
	return out
}

func byID(id string) func(*node) bool { return func(n *node) bool { return n.attr["id"] == id } }

// TestEveryPageCopy: the licences, the operator, the Foundation's logo and the line on receipts stand on every
// page. The pages in the frame name the operator in the foot, and the older ones in the head too.
func TestEveryPageCopy(t *testing.T) {
	for file, html := range allPages(t) {
		want := []string{
			`lang="en-CA"`,
			`© 2026 Economy of Wisdom Foundation · Code under <a href="https://www.gnu.org/licenses/agpl-3.0.en.html" rel="license">AGPL-3.0</a> · Artwork under <a href="https://creativecommons.org/licenses/by-nc-nd/4.0/">CC BY-NC-ND 4.0</a>`,
			`<link rel="license" href="https://www.gnu.org/licenses/agpl-3.0.en.html">`,
			`<p data-donate-line hidden><a data-donate target="_blank" rel="noopener noreferrer">Donate</a> · The Economy of Wisdom Foundation is a not-for-profit society, so it does not issue tax receipts.</p>`,
			`<link rel="icon" type="image/png" sizes="32x32" href="/img/favicon-32.png">`,
			`<link rel="apple-touch-icon" href="/img/apple-touch-icon.png">`,
			`alt="Economy of Wisdom Foundation logo"`,
			`<a href="https://github.com/economyofwisdom/communitytokens.org" target="_blank" rel="noopener noreferrer">Contribute on GitHub</a>`,
			`An initiative under the Economy of Wisdom Foundation`,
			`<p id="announce" class="visually-hidden" role="status" aria-live="polite"></p>`,
		}
		if framed(file) {
			want = append(want, `<link rel="stylesheet" href="/frame.css">`, "OpenStreetMap contributors</a>")
		} else {
			want = append(want, `<link rel="stylesheet" href="/style.css">`, ">CommunityTokens.org<")
		}
		if file == "dashboard.html" || file == "badges.html" || file == "leaderboard.html" {
			if !framed(file) {
				want = append(want, "Community Tokens, an initiative under the Economy of Wisdom Foundation")
			}
		}
		page := squash(html)
		for _, w := range want {
			if !strings.Contains(page, w) {
				t.Errorf("%s lacks %q", file, w)
			}
		}
	}
}

// TestFrame: a page in the frame has one of each thing that the frame's script and the messages of a page
// look for, the skip link first, one mark for the page one is on, and a taskbar that leads to parts that are
// there. The count of computers waits for the gateway.
func TestFrame(t *testing.T) {
	for file, page := range inFrame(t) {
		for _, id := range []string{"main", "announce", "menu", "awake", "clock"} {
			if n := len(page.find(byID(id))); n != 1 {
				t.Errorf("%s has %d elements with the id %s, want one", file, n, id)
			}
		}
		seen := map[string]bool{}
		for _, n := range page.find(func(n *node) bool { return n.attr["id"] != "" }) {
			if id := n.attr["id"]; seen[id] {
				t.Errorf("%s gives the id %s twice", file, id)
			} else {
				seen[id] = true
			}
		}
		regions := map[string]bool{}
		for _, n := range page.find(func(n *node) bool { return n.tag == "section" && n.attr["aria-labelledby"] != "" }) {
			id := n.attr["aria-labelledby"]
			if !seen[id] {
				t.Errorf("%s: a section takes its name from #%s, which the page lacks", file, id)
			}
			if regions[id] {
				t.Errorf("%s: two sections have the name of #%s, and a screen reader tells them as two regions", file, id)
			}
			regions[id] = true
		}
		links := page.find(byTag("a"))
		if links[0].attr["href"] != "#main" || !links[0].is("skip") {
			t.Errorf("%s begins with a link to %q, want the skip link", file, links[0].attr["href"])
		}
		if n := len(page.find(byTag("main"))); n != 1 {
			t.Errorf("%s has %d main elements", file, n)
		}
		if n := len(page.find(byTag("h1"))); n != 1 {
			t.Errorf("%s has %d headings of the first rank", file, n)
		}
		if head := page.find(byTag("header")); len(head) == 0 || !head[0].is("window") {
			t.Errorf("%s has no header.window", file)
		}
		here := page.find(func(n *node) bool { return n.attr["aria-current"] == "page" })
		want := 1
		switch file {
		case "entry.html", "premiere.html", "lost.html":
			want = 0 // the menu has no line for one entry and its premiere, and none for a wrong address
		case "donate.html", "sysop.html":
			want = 2 // the head keeps the two for giving and for help on every page
		}
		if len(here) != want {
			t.Errorf("%s marks %d links as this page, want %d", file, len(here), want)
		}
		tasks := page.find(func(n *node) bool { return n.tag == "nav" && n.is("task") })
		if len(tasks) != 1 {
			t.Errorf("%s has %d taskbars", file, len(tasks))
			continue
		}
		if tray := page.find(byClass("tray"))[0]; len(tray.find(byID("clock"))) != 1 {
			t.Errorf("%s has no clock in its tray, where presence.js puts the light of an owner", file)
		}
		if awake := page.find(byID("awake"))[0]; awake.textContent() != "" {
			t.Errorf("%s says %q before the gateway has", file, awake.textContent())
		} else if _, hidden := awake.attr["hidden"]; !hidden {
			t.Errorf("%s shows an empty count of computers", file)
		}
		parts := tasks[0].find(byClass("parts"))[0].find(byTag("a"))
		most := 5
		if file == "index.html" || file == "hero.html" { // a phone leaves out Heroes on the first, and the other is two pages: TestHomeTaskbar, TestHeroFloors
			most = 6
		}
		if len(parts) == 0 || len(parts) > most {
			t.Errorf("%s has %d parts in its taskbar, want one to %d", file, len(parts), most)
		}
		for _, a := range parts {
			if id, ok := strings.CutPrefix(a.attr["href"], "#"); ok && !seen[id] {
				t.Errorf("%s: the taskbar leads to #%s, which the page lacks", file, id)
			}
			if brief := a.find(byClass("brief")); len(brief) == 1 && len(brief[0].textContent()) > 7 {
				t.Errorf("%s: %q is long for a phone's taskbar, which has room for seven letters", file, brief[0].textContent())
			}
		}
	}
}

// TestFramePlaces: the head has every place but the page's own, and the Start menu has them all, each with
// its picture and with a line above each group.
func TestFramePlaces(t *testing.T) {
	names := func(list []place) string {
		var out []string
		for _, p := range list {
			out = append(out, p.Name)
		}
		return strings.Join(out, ", ")
	}
	for path, want := range map[string]string{
		"/security":  "Dashboard, Messenger, Showcase, Badges, Leaderboard, Heroes, Share your computer",
		"/dashboard": "Messenger, Showcase, Badges, Leaderboard, Heroes, Share your computer",
		"/showcase/": "Dashboard, Messenger, Badges, Leaderboard, Heroes, Share your computer",
		"/donate":    "Dashboard, Messenger, Showcase, Badges, Leaderboard, Heroes, Share your computer",
	} {
		if got := names(Frame{Path: path}.HeadPlaces()); got != want {
			t.Errorf("the head of %s has %s, want %s", path, got, want)
		}
	}
	all := Frame{}.MenuPlaces()
	if got, want := names(all), "Home, How it works, Share your computer, Get an API key, Dashboard, Messenger, Showcase, BrowserNode.exe, BBS.EXE, Badges, Leaderboard, Heroes, Questions, Security, Support Public AI, Message the Sysop"; got != want {
		t.Errorf("the menu has %s, want %s", got, want)
	}
	for _, p := range all {
		if p.Picture == "" {
			t.Errorf("%s has no picture in the menu", p.Name)
		}
		if path, _, part := strings.Cut(p.Address, "#"); !part && path != "/messenger" && !slices.Contains(pagePaths(), path) {
			t.Errorf("%s leads to %s, which is no page", p.Name, path)
		}
	}
	for path, want := range map[string]string{"/security": "/", "/showcase": "/", "/showcase/": "/showcase", "/": "/"} {
		if got := (Frame{Path: path}).Up(); got != want {
			t.Errorf("the name in the head of %s leads to %s, want %s", path, got, want)
		}
	}
}

// TestFrameParts: what a page says of itself shows where the frame puts it, and what somebody typed stands
// there as text.
func TestFrameParts(t *testing.T) {
	f := Frame{
		Path: "/a-page", Title: "A & B", Line: `Say "hi"`, Name: "<b>Name", Class: "own", Scene: "brick", Foot: true,
		Sheets: []string{"/a.css"}, Scripts: []string{"/a.js"}, First: []string{"/first.js", "/common.js"}, Modules: []string{"/m.js"}, Walkers: []string{"cat", "ghost", "slime"},
		Parts: []Part{
			{To: "one", Name: "The first", Brief: "First", Icon: "/i.svg"},
			{To: "/other", Name: "<i>typed", Typed: true, Brief: "Other", Icon: "/i.svg", W: 26, H: 18},
			{To: "win", Name: "A window", Window: true, Icon: "/i.svg", Class: "wide"},
			{To: "win", Name: "Small", Beside: "one", Icon: "/i.svg"},
		},
	}
	html := squash(string(f.written([]byte(`<main id="main"><p>Mine</p></main>`))))
	for _, want := range []string{
		"<title>A &amp; B</title>", `<meta name="description" content="Say &#34;hi&#34;">`, `<b>&lt;b&gt;Name</b>`, `<body class="own scene-brick">`,
		`<script src="/first.js"></script> <script src="/common.js"></script> <link rel="stylesheet" href="/frame.css"> <link rel="stylesheet" href="/a.css"> <script src="/presence.js" defer></script> <script src="/frame.js" defer></script> <script src="/a.js" defer></script> <script type="module" src="/m.js" defer></script> <script src="/window-buttons.js" defer></script>`,
		`<main id="main"><p>Mine</p></main>`, `<div class="house-foot" aria-hidden="true"></div>`, "cast-cat.webp", "cast-ghost.webp", "cast-slime.webp",
		`<a class="btn" href="#one"><img src="/i.svg" width="20" height="20" alt=""><span><i class="long">The first</i><i class="brief">First</i></span></a>`,
		`<a class="btn" href="/other"><img src="/i.svg" width="26" height="18" alt=""><span><bdi class="long">&lt;i&gt;typed</bdi><i class="brief">Other</i></span></a>`,
		`<a class="btn wide" href="#win" data-window="win"><img src="/i.svg" width="20" height="20" alt=""><span>A window</span></a>`,
		`<button type="button" class="btn tile" data-window="win" data-beside="one" title="Small">`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("the page lacks %s", want)
		}
	}
	if strings.Contains(html, `"marks"`) || strings.Contains(html, `property="og:`) {
		t.Error("the page names partners, or has a preview that Handler writes")
	}
	if at := string(f.writtenAt("https://a.example", nil)); !strings.Contains(at, `<meta property="og:url" content="https://a.example/a-page">`) {
		t.Error("a page that the gateway writes at each request lacks its preview")
	}
	bare := string(Frame{Path: "/donate", NoStreet: true, OwnHead: true}.written(nil))
	for _, gone := range []string{"<header", `class="ground"`, "<footer", "donate-head"} {
		if strings.Contains(bare, gone) {
			t.Errorf("a page with a head of its own and no street has %s", gone)
		}
	}
	if on := string(Frame{Path: "/donate"}.written(nil)); strings.Contains(on, "donate-head") || !strings.Contains(on, "<header") {
		t.Error("the donation page leads to itself from its head")
	}
}

// TestFrameSizes: text is 16 px at the least and 20 px on a screen 1920 px wide, which the frame's sheet sets
// once for all pages. The Showcase keeps 16 px there until it moves.
func TestFrameSizes(t *testing.T) {
	css := read(t, "frame.css")
	if !strings.Contains(css, "html {\n  font-size: 16px;") ||
		!regexp.MustCompile(`(?s)@media \(min-width: 1920px\) \{\n  :root \{\n    --page: 1840px;\n  \}\n\n  html \{\n    font-size: 20px;`).MatchString(css) {
		t.Error("frame.css does not set 16 px, and 20 px from 1920 px on")
	}
	for _, name := range lookSheets() {
		if name == "showcase.css" || name == "home.css" || name == "frame.css" {
			continue
		}
		if m := regexp.MustCompile(`(?m)^\s*(html|:root) \{\s*font-size:`).FindString(read(t, name)); m != "" {
			t.Errorf("%s sets a root size of its own", name)
		}
	}
	for _, name := range lookSheets() {
		for _, m := range regexp.MustCompile(`(?:font-size: |font: (?:\d+ )?)(0?\.\d+)rem`).FindAllStringSubmatch(read(t, name), -1) {
			t.Errorf("%s has text of %s rem, under 16 px", name, m[1])
		}
	}
}

// TestFrameClasses: a class that the frame draws means one thing. The pages of the Showcase had other uses
// for some of the names, and those have new ones.
func TestFrameClasses(t *testing.T) {
	entry := read(t, "entry.css")
	for _, was := range []string{".floor ", ".facts "} {
		if strings.Contains(entry, "\n"+was) {
			t.Errorf("entry.css draws %sin a way of its own", was)
		}
	}
	if strings.Contains(read(t, "showcase.css"), ".led ") || strings.Contains(read(t, "showcase.css"), ".led{") {
		t.Error("showcase.css draws .led in a way of its own")
	}
}

// TestPixelFont: Pixelify Sans, from which Pixelify CT is made, and its licence are the files at google/fonts commit
// 0bedc6c6c759146230b4ccf176ae6e2054dd5ea2, ofl/pixelifysans, unchanged.
func TestPixelFont(t *testing.T) {
	for name, want := range map[string]string{
		"fonts/PixelifySans.ttf":     "9ba86cd010a4de309d263ceff8e8044092c9db7efda869620cb9ff1c4389e8a5",
		"fonts/OFL-PixelifySans.txt": "b66ba46f511a851ab09998b5a5a9fdbb102545a3864cb993095e1745996873a7",
	} {
		if sum := sha256.Sum256([]byte(read(t, name))); hex.EncodeToString(sum[:]) != want {
			t.Errorf("%s: sha256 %x, want %s", name, sum, want)
		}
	}
}

// TestEarly: a page that shows figures on its first screen asks for them ahead of its sheets and scripts, each by
// an address that a script of its own calls. A preload that no call takes up would ask the gateway twice. Safari's
// engine hands one over only when neither side names CORS and the call names no cache mode, so the link has no
// crossorigin, and both scripts that call the API make the first call that way (call in common.js, getJSON in messenger.js).
func TestEarly(t *testing.T) {
	early := regexp.MustCompile(`<link rel="preload" href="([^"]*)" as="fetch">`)
	check := func(name, html, scripts string, want []string) {
		t.Helper()
		var got []string
		for _, m := range early.FindAllStringSubmatch(html, -1) {
			got = append(got, m[1])
			if !strings.Contains(scripts, `"`+m[1]+`"`) {
				t.Errorf("%s asks early for %s, which none of its scripts calls", name, m[1])
			}
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s asks early for %q, want %q", name, got, want)
		}
		if n := strings.Count(html, `rel="preload"`); n != len(want) {
			t.Errorf("%s has %d preloads, want %d", name, n, len(want))
		}
		if len(want) > 0 && strings.Index(html, `rel="preload"`) > min(strings.Index(html, "<script"), strings.Index(html, `rel="stylesheet"`)) {
			t.Errorf("%s asks for a script or a sheet before its figures", name)
		}
	}
	for _, p := range sitePages {
		scripts := ""
		for name := range strings.FieldsSeq(p.scripts) {
			scripts += read(t, strings.TrimRight(name, "!*"))
		}
		check(p.file, read(t, p.file), scripts, strings.Fields(p.early))
	}
	check("the messenger", chatAnswer(t, "/messenger"), chatAnswer(t, "/_/messenger.js"), []string{"/api/boxes", "/api/browser-nodes"})
	const takes = `mode: "no-cors", credentials: "include", cache: "default"`
	for name, js := range map[string]string{"common.js": read(t, "common.js"), "messenger.js": chatAnswer(t, "/_/messenger.js")} {
		if strings.Count(js, takes) != 1 || !strings.Contains(js, "early.delete(") || !strings.Contains(js, "early.clear()") {
			t.Errorf("%s does not take up the early answers once, with %s", name, takes)
		}
	}
	// A box's own address has none of the site's API.
	check("the messenger of a box", chatAnswer(t, "/"), "", nil)
}
