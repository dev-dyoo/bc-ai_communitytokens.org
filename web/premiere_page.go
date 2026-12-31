package web

import (
	_ "embed"
	"html/template"
	"strings"
	"sync"
	"unicode"
)

// The premiere of a creation that stands in front on the showcase (ADR 0101): a cinema on the street of the landing
// page, which opens for it in five seconds.
//
//go:embed premiere.html
var premiereSource string

var premierePages = sync.OnceValue(func() *template.Template {
	return template.Must(parsePages().New("premiere").Parse(premiereSource))
})

// Premiere is what the page of a premiere shows. The words are the maker's own.
type Premiere struct {
	Name                             string // the entry's, of a to z, digits and hyphens
	Title, Line, MadeBy, CreatedWith string // the last one may be empty
	Kind                             Kind
	Address                          string // of the creation, on its maker's own site
	Paid                             bool
	Cover                            string // the path of the dressed cover
	CoverW, CoverH                   int
	Page                             string // of the entry: /showcase/NAME
	Self                             string // the whole address of the premiere
	Card                             string // the whole address of the picture that a shared link shows, 1200 by 630
}

// premierePage is a premiere with what its page works out from it.
type premierePage struct {
	Premiere
	Frame Frame
}

// PremierePage is the whole page. What it shows without its script is the last picture of the opening.
func PremierePage(p Premiere) []byte {
	for _, s := range []*string{&p.Title, &p.Line, &p.MadeBy, &p.CreatedWith} {
		*s = undirected(*s)
	}
	d := premierePage{Premiere: p}
	d.Frame = Frame{
		Path:  "/showcase/",
		Title: p.Title + ": the premiere · Community Tokens Showcase",
		Line:  p.Line,
		Name:  "Showcase",
		Tags: Preview{Title: p.Title + ": the premiere", Line: p.Line, Address: p.Self, Picture: p.Card,
			Alt: "A cinema at night, whose board says: " + p.Title + ", " + strings.ToLower(p.Kind.Billed()) + " " + p.MadeBy}.Tags(""),
		Sheets:   []string{"/premiere.css"},
		First:    []string{"/premiere.js"},
		Class:    "premiere",
		OwnHead:  true,
		NoStreet: true, // the page has one of its own, and the footer below it
		Parts:    []Part{{To: "main", Name: "Premiere", Icon: d.Sign(), W: 24, H: 20}},
	}
	return d.Frame.written(fillFrom(premierePages(), "premiere", d))
}

// undirected is s without the marks that turn the direction of the letters after them. The gateway takes them out
// of what a maker sends, and the names of pictures and the tags of a shared link have no other guard.
func undirected(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Bidi_Control, r) {
			return -1
		}
		return r
	}, s)
}

// Sign is the picture that the parade carries and that stands on the poster and in the taskbar. tools/art/premiere.py
// draws one for each category.
func (p premierePage) Sign() string { return "/img/showcase/premiere-sign-" + p.Kind.Word + ".webp" }

// Host is the name of the site that the button opens, in its parts.
func (p premierePage) Host() []string { return Entry{Address: p.Address}.Site() }

// neighbour is a shop beside the cinema, with a computer in its window.
type neighbour struct{ At, Computer, Room string }

// Shops are the ones on both sides. premiere.css knows their places and their rooms.
func (p premierePage) Shops() []neighbour {
	return []neighbour{{"c", "pc", "sounds-1"}, {"a", "mac", "books-1"}, {"b", "pc", "pictures-1"}, {"d", "mac", "plain-2"}}
}

// WordsStep is 2 where the poster is full.
func (p premierePage) WordsStep() int {
	line, _ := measure(p.Line)
	made, _ := measure(p.CreatedWith)
	if line+made > 120 {
		return 2
	}
	return 1
}
