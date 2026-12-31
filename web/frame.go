package web

import (
	"bytes"
	_ "embed"
	"html/template"
	"path"
	"slices"
	"strings"
)

// frameSource is the frame of every page: its head, the Start menu, the street and the taskbar (ADR 0082).
//
//go:embed frame.html
var frameSource string

// Frame is what a page says about itself. The frame writes the rest, from the first line to the last, around
// what the page's own file holds: its <main id="main"> and whatever stands beside it.
type Frame struct {
	Path  string // where it stands, such as /security. The menus and the preview (preview.go) know it by this
	Title string // what the browser's tab says
	Line  string // the description for search engines
	Name  string // the lime word after the site's name in the head

	Sheets  []string // the style sheets after /frame.css
	Scripts []string // the scripts between /frame.js and /window-buttons.js
	Modules []string // those of them that import another file, after Scripts
	Early   []string // what the page asks the API for on its first screen, by the addresses its scripts call: the browser asks with the page itself, ahead of sheets, scripts and pictures
	First   []string // scripts that run at once, ahead of the sheets and all others; /common.js may be one

	Parts    []Part   // the buttons of the taskbar, five at most; the landing page has a sixth, which a phone leaves out
	Scene    string   // the wall behind the page: brick, shop or city, or none for walls of the page's own
	Class    string   // of the body
	Walkers  []string // three of the cast on the street: cast-<name>.webp in img/showcase
	Foot     bool     // brick above the pavement, the foot of the house
	NoStreet bool     // a page that fills one screen has no street and no footer, and gives its credits elsewhere
	OwnHead  bool     // the page's file holds its head, with the skip link and #announce
	Partners bool     // the footer names the partners (ADR 0027), as the landing page does
	Typing   bool     // one types on it all the time, so a phone's keyboard makes the page lower and covers none of it

	Tags template.HTML // the tags of the preview, for a page that brings its own; see written
	Body template.HTML // what stands between the head and the street
}

// Part is a button of the taskbar. It leads to a part of the page.
type Part struct {
	To     string // the id of the part, or the address of another page
	Name   string
	Brief  string // the word on a phone, of seven letters at most; empty shows Name there too
	Icon   string
	W, H   int    // the size of the icon on the page, 20 by 20 when 0
	Class  string // of the button
	Typed  bool   // somebody typed Name, so its letters may run from right to left
	Window bool   // To is a window, and this button brings it back when somebody has closed it
	Beside string // a small button that shows while the window To is closed, and the part that does its work where there is no room
}

// Href is where the button leads.
func (p Part) Href() string {
	if strings.HasPrefix(p.To, "/") {
		return p.To
	}
	return "#" + p.To
}

// place is a line of the Start menu.
type place struct {
	Name, Address string
	Second        string // a line under the name, for a word that few people know
	Picture       string
	Line          bool // a line stands above it
}

var places = []place{
	{Name: "Home", Address: "/", Picture: "/img/logo.webp"},
	{Name: "How it works", Address: "/#how-it-works", Picture: "/img/showcase/icon-story.svg"},
	{Name: "Share your computer", Address: "/#share-your-computer", Picture: "/img/icons/server-stack-24.png"},
	{Name: "Get an API key", Address: "/#get-an-api-key", Picture: "/img/icons/lightning-bolt-24.png"},
	{Name: "Dashboard", Address: "/dashboard", Picture: "/img/icons/speed-gauge-24.png", Line: true},
	{Name: "Messenger", Address: "/messenger", Picture: "/img/icons/transcript-24.png"},
	{Name: "Showcase", Address: "/showcase", Picture: "/img/showcase/icon-game.svg"},
	{Name: "BrowserNode.exe", Address: "/browser-node", Picture: "/img/icons/gpu-chip-24.png"},
	{Name: "BBS.EXE", Second: "Old-style text menu", Address: "/bbs", Picture: "/img/bbs/icon.svg"},
	{Name: "Badges", Address: "/badges", Picture: "/img/icons/shield-check-24.png", Line: true},
	{Name: "Leaderboard", Address: "/leaderboard", Picture: "/img/icons/laurel-24.png"},
	{Name: "Heroes", Address: "/hero", Picture: "/img/icons/people-star-24.png"},
	{Name: "Questions", Address: "/faq", Picture: "/img/faq/page.svg", Line: true},
	{Name: "Security", Address: "/security", Picture: "/img/icons/tools-24.png"},
	{Name: "Support Public AI", Address: "/donate", Picture: "/img/icons/seedling-24.png"},
	{Name: "Message the Sysop", Second: "Contact our human team", Address: "/sysop", Picture: "/img/showcase/icon-letter.svg"},
}

// inHead are the places that the head has room for, in its order. Those for giving and for help stand behind them
// on every page (frame.html).
var inHead = []string{"Dashboard", "Messenger", "Showcase", "Badges", "Leaderboard", "Heroes", "Share your computer"}

// MenuPlaces are the lines of the Start menu.
func (f Frame) MenuPlaces() []place { return places }

// HeadPlaces are the links in the head: every place of inHead but the one that the page is, or belongs to.
func (f Frame) HeadPlaces() []place {
	var out []place
	for _, name := range inHead {
		for _, p := range places {
			if p.Name == name && p.Address != f.Path && !strings.HasPrefix(f.Path, p.Address+"/") {
				out = append(out, p)
			}
		}
	}
	return out
}

// Up is where the site's name leads: to the landing page, and from a page of the showcase to its shelves.
func (f Frame) Up() string { return path.Dir(f.Path) }

// BodyClass is the class of the body: the page's own, and the wall of its Scene.
func (f Frame) BodyClass() string {
	if f.Scene == "" {
		return f.Class
	}
	return strings.TrimSpace(f.Class + " scene-" + f.Scene)
}

// frames is a fresh set of the templates in frame.html. A set takes no further template once it has written.
func frames() *template.Template {
	return template.Must(template.New("frame").Funcs(template.FuncMap{
		"inbox":         func() string { return Inbox },
		"computeInbox":  func() string { return ComputeInbox },
		"showcaseInbox": func() string { return ShowcaseInbox },
		"securityInbox": func() string { return SecurityInbox },
		"bbsWhat":       func() string { return bbsWhat },
		"bbsLines":      func() []bbsLine { return bbsLines },
	}).Parse(frameSource))
}

var framePage = frames()

// Wait is how a script waits for the page. Chrome fetches a script that waits after the sheets, side by side with the
// pictures, and the figures of a page appear once its last script has come. So where a page has figures (Early) its
// scripts come with the sheets.
func (f Frame) Wait() template.HTMLAttr {
	if len(f.Early) > 0 {
		return `defer fetchpriority="high"`
	}
	return "defer"
}

// CommonLater says that /common.js waits with the other scripts, since First does not name it.
func (f Frame) CommonLater() bool { return !slices.Contains(f.First, "/common.js") }

// written is the whole page around body, without the tags of its preview: Handler writes those for each
// request, under the address of the gateway that serves it.
func (f Frame) written(body []byte) []byte {
	if f.Walkers == nil {
		f.Walkers = []string{"bear", "robot", "frog"}
	}
	f.Body = template.HTML(body) //nolint:gosec // html/template wrote and escaped it
	var b bytes.Buffer
	if err := framePage.ExecuteTemplate(&b, "page", f); err != nil {
		panic(err) // the template is compiled in, and the tests write every page
	}
	return b.Bytes()
}

// writtenAt is written with the tags of the preview, for a page that a gateway at site writes anew for each
// request, as it does the landing page and the shelves.
func (f Frame) writtenAt(site string, body []byte) []byte {
	return tagged(f.written(body), PreviewTags(f.Path, site))
}

// standingPage is a page that stays as it is from one request to the next. A file in Go of its own hands its
// Frame and its HTML to stand, such as security.go, and Handler serves it at its Path.
type standingPage struct {
	Frame
	source string
}

var standingPages []standingPage

// stand puts a page into the frame. Its source may use the templates of frame.html, such as "buttons".
func stand(source string, f Frame) Frame {
	standingPages = append(standingPages, standingPage{f, source})
	return f
}

func (p standingPage) page() []byte {
	t := template.Must(frames().New("body").Parse(p.source))
	var b bytes.Buffer
	if err := t.Execute(&b, p.Frame); err != nil {
		panic(err) // compiled in, as above
	}
	return p.written(b.Bytes())
}
