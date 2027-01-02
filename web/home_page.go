package web

import (
	"slices"
	"strconv"
	"strings"
)

// homeMakers is how many boxes of other makers stand on the landing page: those that the steward put in
// front, then the newest. At most three stand in front, so one place or more is a newcomer's.
const homeMakers = 4

// homeRow is how many boxes stand in a row of that shelf on a laptop.
const homeRow = 4

// HomePage is the landing page at /: our own entries in shelf order, those of other makers in front and the
// newest behind them, and the empty box where s knows of a form. A big box of another maker has the first
// and largest place, and ours move on. Where a few boxes would begin a row that they do not fill,
// the last of ours make room for them. It has one shelf, so s.Page counts for nothing.
func HomePage(s Shelf) []byte { return homeFrame.writtenAt(s.Site, homeBody(s)) }

// homePage is HomePage without the tags of its preview, which Handler writes for each request.
func homePage(s Shelf) []byte { return homeFrame.written(homeBody(s)) }

// homeBody is what the landing page has in the frame.
func homeBody(s Shelf) []byte {
	makers := frontFirst(slices.Clone(s.Makers))
	d := homeShelves{Entries: Entries(), Makers: makers[:min(homeMakers, len(makers))], Add: s.Add, Joining: s.Joining, Requests: s.Requests, NewYear: s.NewYear}
	d.More = len(d.Entries) + len(makers)
	if i := slices.IndexFunc(d.Makers, func(e Entry) bool { return e.Big }); i >= 0 {
		d.First = []Entry{d.Makers[i]}
		d.Makers = slices.Delete(slices.Clone(d.Makers), i, i+1)
	}
	all := len(d.First) + len(d.Entries) + len(d.Makers)
	if d.Add.Form() != "" {
		all++
	}
	if over := all % homeRow; all-over >= 2*homeRow {
		d.Entries = d.Entries[:len(d.Entries)-over]
	}
	d.More -= len(d.First) + len(d.Entries) + len(d.Makers)
	if s.Uncounted {
		d.More = 0
	}
	d.Credits = creditsOf(slices.Concat(d.Entries, d.First, d.Makers))
	return fill("home", d)
}

// homeFrame is what the landing page says about itself. A closed window comes back from its place in the
// taskbar, and Recent Activity from a small button there.
var homeFrame = Frame{
	Path:    "/",
	Title:   "Community Tokens",
	Line:    "Chat with public AI, play, or watch home computers play. People share the computers that answer, and a public ledger counts the calls.",
	Sheets:  []string{"/network-map.css", "/showcase.css", "/entries.css", "/home.css", "/home-heroes.css"},
	Early:   []string{"/api/stats", "/api/boxes"},
	First:   []string{"/invite-link.js"},
	Scripts: []string{"/network-map.js", "/home-heroes.js", "/app.js", "/home.js", "/letter.js", "/invite-request.js"},
	Parts: []Part{
		{To: "network-window", Name: "Network", Window: true, Icon: "/img/showcase/mac-on.svg", H: 16},
		{To: "games-title", Name: "Showcase", Brief: "Shelf", Icon: "/img/showcase/icon-all.svg"},
		{To: "the-heroes", Name: "Heroes", Class: "heroes-part", Icon: "/img/icons/people-star-24.png", W: 24, H: 24},
		{To: "how-it-works", Name: "How it works", Brief: "How", Window: true, Class: "how-part", Icon: "/img/showcase/icon-story.svg"},
		{To: "share-your-computer", Name: "Share your computer", Brief: "Share", Icon: "/img/showcase/pc-on.svg", W: 26},
		{To: "get-an-api-key", Name: "Get an API key", Brief: "Key", Icon: "/img/showcase/icon-app.svg"},
		{To: "home-activity", Name: "Recent Activity", Beside: "network-window", Icon: "/img/showcase/icon-activity.svg"},
	},
	Walkers:  []string{"raccoon", "robot", "frog"},
	OwnHead:  true,
	Partners: true,
}

// homeShelves is what the landing page is written from.
type homeShelves struct {
	First           []Entry // the big box of another maker, or none
	Entries, Makers []Entry
	More            int // how many more creations stand on the showcase, 0 where nobody counted them
	Add             Add
	Credits         credits
	Joining         *Joining // as Shelf has it
	Requests        bool     // as Shelf has it
	NewYear         int      // as Shelf has it
}

// Place is where the box number i of our own stands on the shelf, counted from 0.
func (d homeShelves) Place(i int) int { return i + len(d.First) }

// homeStanding is an entry in its place on the landing page, where the first box is the largest. The card
// there has no line about the computers.
func homeStanding(i int, e Entry) standing {
	e.On = ""
	switch {
	case e.Guest && i == 0:
		return standing{e, "(max-width: 700px) 120px, (max-width: 900px) 160px, (max-width: 1239px) 240px, 320px", true}
	case e.Guest: // smaller on a phone, as guestSizes are
		return standing{e, "(max-width: 700px) 120px, (max-width: 1239px) 160px, (max-width: 1919px) 240px, 320px", true}
	case i == 0:
		return standing{e, "(max-width: 900px) 160px, (max-width: 1239px) 240px, 320px", true}
	}
	return standing{e, "(max-width: 1239px) 160px, (max-width: 1919px) 240px, 320px", true}
}

// credits say who made the boxes on the landing page, from the entries' own By fields. Maker made most of
// them, some With somebody else. The Others are the boxes of other makers, each credited as its By says.
type credits struct {
	Maker  string
	With   []joint
	Others []Entry
}

// joint are the boxes that somebody made together with the maker.
type joint struct {
	Who    string
	Titles []string
}

// creditsOf reads the maker from the first entry of list.
func creditsOf(list []Entry) credits {
	var c credits
	c.Maker, _, _ = strings.Cut(list[0].By, " and ")
	for _, e := range list {
		who, together := strings.CutPrefix(e.By, c.Maker+" and ")
		switch {
		case e.Guest, !together && e.By != c.Maker:
			c.Others = append(c.Others, e)
		case together:
			i := slices.IndexFunc(c.With, func(j joint) bool { return j.Who == who })
			if i < 0 {
				i = len(c.With)
				c.With = append(c.With, joint{Who: who})
			}
			c.With[i].Titles = append(c.With[i].Titles, e.Title)
		}
	}
	for _, j := range c.With { // a title with a comma reads as two in the middle of a list
		slices.SortStableFunc(j.Titles, func(a, b string) int { return strings.Count(a, ",") - strings.Count(b, ",") })
	}
	return c
}

// Rest are the makers of the Others, each once.
func (c credits) Rest() []string {
	var names []string
	for _, e := range c.Others {
		if !slices.Contains(names, e.By) {
			names = append(names, e.By)
		}
	}
	return names
}

// Many is how many boxes they made together, in words where there are few.
func (j joint) Many() string {
	words := []string{"none", "one", "two", "three", "four", "five", "six", "seven", "eight", "nine"}
	if n := len(j.Titles); n < len(words) {
		return words[n]
	}
	return strconv.Itoa(len(j.Titles))
}
