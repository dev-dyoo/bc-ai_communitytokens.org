package web

import (
	"bytes"
	_ "embed"
	"fmt"
	"hash/fnv"
	"html/template"
	"slices"
	"strconv"
	"strings"
	"time"
)

// What stands in the frame (frame.go) on the landing page, on the shelves and on the page of one entry, and what
// they share. These are templates and stand apart from files, so the site serves the filled pages alone.
//
//go:embed index.html
var homeSource string

//go:embed showcase.html
var showcaseSource string

//go:embed entry.html
var entrySource string

//go:embed showcase-parts.html
var showcaseParts string

// The form for makers, as the template "add".
//
//go:embed showcase-add.html
var addSource string

var showcasePages = parsePages()

func parsePages() *template.Template {
	t := frames().Funcs(template.FuncMap{
		"day":    day,
		"number": func(i int) int { return i + 1 },
		"front":  func(e Entry) standing { return standing{e, sizesOf(e), false} },
		"shelf":  func(e Entry) standing { return standing{e, sizesOf(e), true} },
		"more":   func(e Entry) standing { return standing{e, "(max-width: 700px) 160px, 240px", true} },
		"home":   homeStanding,
		"kinds":  Kinds,
		"last":   func(i int, list []string) bool { return i == len(list)-1 },
	})
	template.Must(t.Parse(showcaseParts))
	template.Must(t.Parse(addSource))
	template.Must(t.New("home").Parse(homeSource))
	template.Must(t.New("showcase").Parse(showcaseSource))
	template.Must(t.New("entry").Parse(entrySource))
	return t
}

// fill writes one of the templates.
func fill(name string, data any) []byte { return fillFrom(showcasePages, name, data) }

func fillFrom(pages *template.Template, name string, data any) []byte {
	var b bytes.Buffer
	if err := pages.ExecuteTemplate(&b, name, data); err != nil {
		panic(err) // the templates are compiled in, and the tests fill them for every entry
	}
	return b.Bytes()
}

// day writes 2026-12-27 as 27 December 2026.
func day(s string) (string, error) {
	d, err := time.Parse(time.DateOnly, s)
	if err != nil {
		return "", err
	}
	return d.Format("2 January 2006"), nil
}

// standing is a box in its place on a page: how wide its cover shows there, and whether its pictures
// may wait until somebody scrolls near them.
type standing struct {
	Entry
	Sizes string
	Later bool
}

const shelfSizes = "(max-width: 700px) 160px, (max-width: 1290px) 240px, 320px"

// Add is what the form for makers has to know. Takes says that this gateway takes entries. Hub is
// otherwise the address of the showcase that does, such as https://communitytokens.org/showcase, and
// the page has no form and no link when it is empty too.
type Add struct {
	Takes bool
	Hub   string
}

// Form is where the empty box leads from a page other than /showcase: to the window for makers there, or
// to the hub's. It is empty where the gateway knows of no form.
func (a Add) Form() string {
	switch {
	case a.Takes:
		return "/showcase#add"
	case a.Hub != "":
		return a.Hub + "#add"
	}
	return ""
}

// Shown says that the page has the window for makers and the ways to it.
func (a Add) Shown() bool { return a.Takes || a.Hub != "" }

// Shelf is what stands on /showcase and on the landing page beside our own entries: the live entries of
// other makers, all of them with the newest first, and the Page of them that /showcase shows, counted from 1.
type Shelf struct {
	Site   string // the gateway's address, such as https://communitytokens.org, for the page's preview
	Makers []Entry
	Page   int
	Add    Add

	// Uncounted says that the entries of other makers could not be read, so nobody has counted them. The tabs
	// then stand without their numbers.
	Uncounted bool

	// Joining is the badge that a computer receives which joins now. The landing page offers it, and has no such
	// line when this is nil.
	Joining *Joining

	// NewYear is the year that began this week, which the landing page greets at the head of its ticker, and 0
	// for the rest of the year.
	NewYear int

	// Requests says that the landing page has the form with which somebody asks for an invite code. Without it
	// the three ways to ask open an email.
	Requests bool
}

// shelfPage is how many boxes of other makers one page holds. Plain links lead to the rest.
const shelfPage = 48

// guestSizes are shelfSizes for the covers of other makers. A phone has three pixels to one, and 120 of
// the 160 lead it to the half-size cover, which gives it 2.25 for each: a quarter of the bytes.
const guestSizes = "(max-width: 700px) 120px, (max-width: 1290px) 240px, 320px"

func sizesOf(e Entry) string {
	if e.Guest {
		return guestSizes
	}
	return shelfSizes
}

// ShowcasePage is /showcase with our own entries and those of other makers behind them, in each group the
// ones on community computers first. Before those of other makers stand the ones that the steward put in front. Ours stand on the first page alone. A Page past the end is the last.
func ShowcasePage(s Shelf) []byte {
	all := frontFirst(poolFirst(slices.Clone(s.Makers)))
	last := max(1, (len(all)+shelfPage-1)/shelfPage)
	page := min(max(1, s.Page), last)
	d := shelves{Page: page, Left: max(0, len(all)-page*shelfPage), Add: s.Add, Uncounted: s.Uncounted}
	for _, e := range all[(page-1)*shelfPage : min(page*shelfPage, len(all))] {
		if e.Category().Shelf == shelfBooks {
			d.Books = append(d.Books, e)
		} else {
			d.Makers = append(d.Makers, e)
		}
	}
	ours := poolFirst(Entries())
	if page == 1 {
		d.Entries = ours
	}
	d.count(ours, all)
	return d.frame().writtenAt(s.Site, fill("showcase", d))
}

// showcasePage is the page with the boxes of list alone.
func showcasePage(list []Entry, add Add) []byte {
	d := shelves{Entries: poolFirst(list), Page: 1, Add: add}
	d.count(list)
	return d.frame().written(fill("showcase", d))
}

// frame is what /showcase says about itself. Its last part is the window for makers, where there is one.
func (d *shelves) frame() Frame {
	last := Part{To: "next", Name: "Next door", Brief: "Hall", Icon: "/img/showcase/icon-app.svg"}
	if d.Add.Shown() {
		last = Part{To: "add", Name: "Add yours", Brief: "Add", Icon: "/img/showcase/icon-add.svg"}
	}
	return Frame{
		Path:    "/showcase",
		Title:   "Showcase · Community Tokens",
		Line:    "Play, watch and read: games, apps, books and creative media. Community computers play in many of them, or helped to make them.",
		Name:    "Showcase",
		Sheets:  []string{"/showcase.css", "/entries.css"},
		Scripts: []string{"/showcase.js", "/showcase-lights.js", "/showcase-city.js"},
		Parts: []Part{
			{To: "featured", Name: "Featured", Brief: "City", Icon: "/img/showcase/icon-game.svg"},
			{To: "collection", Name: "Shelves", Brief: "Shop", Icon: "/img/showcase/icon-all.svg"},
			{To: "stories", Name: "Books", Icon: "/img/showcase/icon-story.svg"},
			last,
		},
	}
}

// shelves is what the page of the shelves is written from. Books are the makers' books of this page, which
// stand with the stories, and Makers what else of theirs does. Count has how many stand on each shelf of all
// pages, and Left is how many stand on the pages after this one.
type shelves struct {
	Entries, Makers, Books []Entry
	Count                  map[string]int
	Uncounted              bool
	Page, Left             int
	Add                    Add
}

func (d *shelves) count(lists ...[]Entry) {
	d.Count = map[string]int{}
	for _, list := range lists {
		for _, e := range list {
			d.Count[e.Category().Shelf]++
		}
	}
}

// Tally is the number on a tab, as text. It is empty while nobody has counted.
func (d shelves) Tally(shelf string) string {
	if d.Uncounted {
		return ""
	}
	return strconv.Itoa(d.Count[shelf])
}

// House is the evening in the opening.
func (d shelves) House() house { return cityHouse() }

// Next and Back are the numbers of the pages beside this one, and More is how many boxes the next one adds.
func (d shelves) Next() int { return d.Page + 1 }
func (d shelves) Back() int { return d.Page - 1 }
func (d shelves) More() int { return min(d.Left, shelfPage) }

// poolFirst sorts the entries on community computers to the front of list and keeps their order.
func poolFirst(list []Entry) []Entry {
	slices.SortStableFunc(list, func(a, b Entry) int {
		switch {
		case a.Pool == b.Pool:
			return 0
		case a.Pool:
			return -1
		}
		return 1
	})
	return list
}

// frontFirst sorts the entries that the steward put in front to the front of list and keeps their order.
func frontFirst(list []Entry) []Entry {
	slices.SortStableFunc(list, func(a, b Entry) int {
		switch {
		case a.Front == b.Front:
			return 0
		case a.Front:
			return -1
		}
		return 1
	})
	return list
}

// Sides is how many colours the side of another maker's box may have. They stand in showcase.css. A box
// that the steward has not dressed has one of the first boxSides.
const (
	Sides    = 48
	boxSides = 12
)

// BoxSide is the colour of the box's side, from 1 to Sides: the one that the steward gave it, or else one
// that comes from the entry's name, so that a box keeps its colour.
func (e Entry) BoxSide() int {
	if e.Dressed > 0 {
		return e.Dressed
	}
	h := fnv.New32a()
	_, _ = h.Write([]byte(e.Name)) // it returns no error
	return int(h.Sum32()%boxSides) + 1
}

// house is the evening that the opening of /showcase replays: the city's house as it stood on the day
// Seen, and who thought there on which kind of computer.
type house struct {
	Seen  string
	Seats []seat
	Rooms []room
}

// seat is one of the computers over the rooms.
type seat struct {
	Computer
	Number int
	Sign   string
	First  bool // the one that thinks when the page opens
}

// room is a room of the house, in the order of its picture. Who thinks in it takes a Turn at the
// computer of that Seat, and Brings is the small picture of the thing they have at hand there. Last says
// that the city named the computer as the one that thought for them last, and had none free just then.
type room struct {
	Who, Brings string
	Turn, Seat  int
	Last        bool
	Line        string // what the window says of it
}

// cityHouse seats the characters at the computers that the city's own entry gives them.
func cityHouse() house {
	city, _ := EntryNamed("vancouver-pixels")
	h := house{Seen: city.Seen, Rooms: []room{
		{Who: "Wizard Lizard", Turn: 2, Brings: "note"}, {Who: "Hinge Henry", Turn: 4, Brings: "key", Last: true},
		{}, {},
		{Who: "Grubble", Turn: 3, Brings: "corn"}, {Who: "Typhoon Raccoon", Turn: 1, Brings: "broom"},
	}}
	for i, chip := range []string{"GTX 1080 Ti", "Apple M5", "NVIDIA RTX 3090"} {
		for _, c := range city.Computers {
			if c.Chip != chip {
				continue
			}
			s := seat{Computer: c, Number: i + 1, Sign: "pc"}
			s.Chip = strings.TrimPrefix(chip, "NVIDIA ")
			if c.Kind == "Mac" {
				s.Sign = "mac"
			}
			for r := range h.Rooms {
				if who := h.Rooms[r].Who; who != "" && slices.Contains(strings.Split(c.Plays, ", "), who) {
					h.Rooms[r].Seat = s.Number
					verb := " was thinking on "
					if h.Rooms[r].Last {
						verb = " last thought on "
					}
					h.Rooms[r].Line = who + verb + c.AKind() + "."
					s.First = s.First || h.Rooms[r].Turn == 1
				}
			}
			h.Seats = append(h.Seats, s)
		}
	}
	return h
}

// Says is the line under the rooms when the page opens.
func (h house) Says() string {
	for _, r := range h.Rooms {
		if r.Turn == 1 {
			return r.Line
		}
	}
	return ""
}

// AKind is the computer in a sentence: "a gaming PC", "a Mac".
func (c Computer) AKind() string {
	if strings.HasPrefix(c.Kind, "Mac") {
		return "a " + c.Kind
	}
	return "a " + strings.ToLower(c.Kind[:1]) + c.Kind[1:]
}

// entrySheet is /entries.css: the colours of each box, the scenery behind its cast and the pictures of
// its world. The site's policy refuses inline styles, so what differs from entry to entry stands here.
func entrySheet() []byte {
	var b bytes.Buffer
	b.WriteString("/* Written by the gateway from web/entries.json. */\n")
	for _, e := range Entries() {
		fmt.Fprintf(&b, "\n[data-entry=%q] {\n  --side-colour: %s;\n  --ink: %s;\n", e.Name, e.Side, e.Ink)
		if e.Floor != "" {
			fmt.Fprintf(&b, "  --floor: url(%q);\n", e.Floor)
		}
		b.WriteString("}\n")
		if e.Phone != "" && e.Large != "" {
			fmt.Fprintf(&b, "\n:root {\n  --%s-phone: url(%q);\n  --%s-large: url(%q);\n}\n", e.Name, e.Phone, e.Name, e.Large)
		}
		for i, s := range e.Scenes {
			fmt.Fprintf(&b, "\n[data-scene=\"%s-%d\"] {\n  --w: %d;\n  --h: %d;\n  --frames: %d;\n  --seconds: %gs;\n  --centre: %d;\n  --narrow: %d;\n  --ground: %d;\n  background-image: url(%q);\n}\n",
				e.Name, i+1, s.W, s.H/s.Frames, s.Frames, s.Seconds, s.Centre, s.Narrow, s.Ground, s.Src)
		}
	}
	return b.Bytes()
}
