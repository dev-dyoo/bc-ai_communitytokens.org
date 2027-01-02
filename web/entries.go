package web

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
)

// Computer is one kind of computer that thinks in a game, and the part it plays there. Plays is
// empty where any computer that is free may answer.
type Computer struct {
	Kind, Chip, Plays string // "Mac", "Apple M5", "Repair Bear"
}

// Picture is one picture of an entry, with its size in pixels. The ones on the back of the box have
// a caption, and those that move name the Scene of the entry that they are taken from.
type Picture struct {
	Src, Alt    string
	W, H        int
	Title, Text string
	Scene       string
}

// Fact is one line of the table under the lead: "Landmarks", "55, all over the city".
type Fact struct{ Name, Text string }

// Scene is a view of the game's world. W and H are the size of the file, in which Frames pictures
// stand under each other and play once in Seconds. A scene of one frame stands still. View says how it
// fills the page: "sky" covers it, "tiles" repeats sideways, "fades" has soft edges, and a wide scene has
// none of these. Centre is the column to keep in view, Narrow the same on a phone, and Ground the row
// that the figures stand on.
type Scene struct {
	Name, Src              string
	W, H, Frames           int
	Seconds                float64
	View                   string
	Centre, Narrow, Ground int
}

// Figure is somebody who plays, drawn in eight steps of 96 by 84 pixels, side by side.
type Figure struct {
	Src, Name, Does string
}

// Group is one card of the cast. With a Chip it is a computer, of the kind that Title names; without
// one, Note says who the figures are. Wide is its part of a row of eight.
type Group struct {
	Title, Chip, Note string
	Sign              string // pc, mac or station, or empty
	Wide              int
	Figures           []Figure
}

// Entry is one of our own games and apps, or what another maker sent, as the showcase tells it.
type Entry struct {
	Name, Kind, Title, Line, Address, By string // Kind: the word of its category (kinds.go)
	Verb                                 string // Play where the visitor takes part, Watch where they look on, or Talk; on another maker's entry it is the category's
	Pool, Paid, InPage                   bool
	About, Made                          []string // paragraphs
	Computers                            []Computer
	Seen                                 string    // the day Computers was read, 2026-12-27; empty where they are the ones the game asks first
	Cover, Wide                          string    // paths under /img/showcase/: the cover 320 wide, and the picture for shared links
	Pictures                             []Picture // on the back of the box

	Brief, Note string   // the line for a narrow card, and a line under it that the visitor has to know
	On          string   // what the card says of the computers
	Signs       []string // the kinds of computers drawn beside Think: pc, mac or station
	Think       string   // who answers, on the back of the box
	Side, Ink   string   // the colour of the box's side and of the letters on it
	Logo        Picture  // the name as it is lettered on the cover

	Say, Warn  string // the lead of the entry's page, and what to know before one starts
	Facts      []Fact
	ScenesName string // what the scenes are a choice of; empty when there is none to choose
	Scenes     []Scene
	Opens      string // the scene that shows first
	// Phone and Large are that scene cut for a phone and for a large screen, where the entry has them.
	// The opening of the shelves shows them, by the names that /entries.css gives them. Like all scenes
	// of the city they are drawn two pixels of the page to one.
	Phone, Large string
	Walkers      []string // the figures who stand on the entry's window

	CastTitle, CastLine string
	Cast                []Group
	Steps               []string // the way of the words, for an app without a cast
	StepsTitle          string   // the heading over Steps, where "One question, one answer" is untrue
	StepsLine           string
	Floor               string // the scenery behind the figures
	Back                string // the heading on the back of the box

	// Dressed is the number of the side that the steward gave another maker's box (internal/store/desk.go), or 0.
	// Front and Big say that the box stands in front of the others, and has the landing page's first place.
	Dressed    int
	Front, Big bool

	// Premiere says that a sign or a button leads to the entry's premiere (premiere_page.go).
	Premiere bool

	// Trailer and Shop are two more links on another maker's own site or on somebody else's, empty where there
	// is none.
	Trailer, Shop string

	// Guest says that another maker sent the entry, and the steward approved it. Its cover is the one that
	// the gateway made of the maker's picture, and it has none of the fields above that tell of our own art.
	Guest bool
}

// entriesSource holds our own games and apps. It stands apart from files, so the site serves the
// pages made from it and leaves the list itself out.
//
//go:embed entries.json
var entriesSource []byte

var entries = readEntries(entriesSource)

func readEntries(source []byte) []Entry {
	d := json.NewDecoder(bytes.NewReader(source))
	d.DisallowUnknownFields()
	var list []Entry
	if err := d.Decode(&list); err != nil {
		panic(err) // the list is compiled in; a failure here is a build error
	}
	return list
}

// Entries are our own games and apps in shelf order.
func Entries() []Entry { return slices.Clone(entries) }

// EntryNamed is the entry whose page is /showcase/<name>.
func EntryNamed(name string) (Entry, bool) {
	for _, e := range entries {
		if e.Name == name {
			return e, true
		}
	}
	return Entry{}, false
}

// Category is the entry's category with its words.
func (e Entry) Category() Kind { return KindOf(e.Kind) }

// StripWords is what the lime strip says, in its two lines. A game that one watches says so, and the visitor
// has a part in every other one.
func (e Entry) StripWords() []string {
	if e.Kind == "game" && e.Verb == "Watch" {
		return []string{"Watch community", "computers play"}
	}
	return []string{e.Category().Strip, "community computers"}
}

// Object is how another maker's entry stands on the shelf, as the box template takes it: book, record, tape or
// frame. It is empty for a box, which all of ours are.
func (e Entry) Object() string {
	if o := e.Category().Object; e.Guest && o != "box" {
		return o
	}
	return ""
}

// extra is one of the two links beside the main one, as the entry's page shows it.
type extra struct {
	Verb, Address string
	Host          []string
}

// Extras are the links beside the main one that the entry's category has a verb for.
func (e Entry) Extras() []extra {
	var out []extra
	for _, x := range []struct {
		Offer
		address string
	}{{e.Category().Trailer, e.Trailer}, {e.Category().Shop, e.Shop}} {
		if x.Verb != "" && x.address != "" {
			out = append(out, extra{x.Verb, x.address, hostOf(x.address)})
		}
	}
	return out
}

// coverWidths are the widths each cover comes in. The page shows a cover 160, 240 or 320 pixels wide.
// The art is 160 wide, so on screens of one, two and three pixels to one each of these is a whole
// multiple of it, except 240, which is cut anew at its own size.
var coverWidths = []int{160, 240, 320, 480, 640}

// CoverSet is the cover in all its widths, as the srcset of an <img>.
func (e Entry) CoverSet() string {
	if e.Guest {
		return e.SmallCover() + " 360w, " + e.Cover + " 720w"
	}
	stem := strings.TrimSuffix(e.Cover, "-320.webp")
	set := make([]string, 0, len(coverWidths))
	for _, w := range coverWidths {
		n := strconv.Itoa(w)
		set = append(set, stem+"-"+n+".webp "+n+"w")
	}
	return strings.Join(set, ", ")
}

// PremierePath is the address of the entry's premiere.
func (e Entry) PremierePath() string { return "/showcase/" + e.Name + "/premiere" }

// SmallCover is the address of another maker's cover at half its size. The gateway gives covers an address
// that ends in the version, as in /cover?v=rev_1.
func (e Entry) SmallCover() string { return e.Cover + "&w=360" }
