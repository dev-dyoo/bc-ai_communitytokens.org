package web

import (
	"bytes"
	"context"
	_ "embed"
	"html/template"
	"net/http"
	"slices"
)

// The page for an address that leads nowhere: an alley of the city with an empty shop, a cat, and ways on
// (ADR 0092). The gateway sends it with the status 404 (internal/gateway/lost.go). It repeats nothing of the
// wrong address, since that may hold a key or the words of whoever made the link.

//go:embed lost.html
var lostSource string

// lostPath is where the page says that it stands: every wrong address counts as this one.
const lostPath = "/404"

// The kinds of place that a wrong address may have meant.
const (
	NearPage     = "page"
	NearGame     = "game" // or anything else on the showcase
	NearComputer = "computer"
)

// Near is a place of the site that has a name: what somebody may have looked for.
type Near struct{ Kind, Name, Address string }

// way is a line of the window: where one can go from here.
type way struct{ Name, Address, Picture, Line string }

var lostFrame = Frame{
	Path:   lostPath,
	Title:  "Page not found · Community Tokens",
	Line:   "This address leads nowhere. Here are the ways back into the city.",
	Name:   "404",
	Sheets: []string{"/lost.css"},
	Parts: []Part{
		{To: "ways", Name: "Ways out", Brief: "Ways", Icon: "/img/icons/globe-24.png", Window: true},
		{To: "/#share-your-computer", Name: "Share your computer", Brief: "Share", Icon: "/img/icons/server-stack-24.png"},
	},
	Walkers: []string{"raccoon", "ghost", "frog"}, // the cat sits on the window
}

var lostPage = template.Must(frames().New("lost").Parse(lostSource))

// LostPage is the page as a gateway at site serves it, with a hint when near is not nil. No search engine is to
// keep it.
func LostPage(site string, near *Near) []byte {
	var b bytes.Buffer
	if err := lostPage.Execute(&b, struct {
		Near *Near
		Ways []way
	}{near, lostWays()}); err != nil {
		panic(err) // compiled in, and TestLostPage writes it
	}
	p, _ := PreviewOf(lostPath)
	f := lostFrame
	p.Title, p.Line = "Page not found", f.Line // the title it counts under
	f.Tags = `<meta name="robots" content="noindex">` + "\n" + p.Tags(site)
	return f.written(b.Bytes())
}

// lostWays lead to the pages that help most from here, in the words of their previews, and to the human team in the
// words that every menu has under its name.
func lostWays() []way {
	var out []way
	for _, w := range []way{
		{Name: "Main page", Address: "/", Picture: "/img/logo.webp"},
		{Name: "Showcase", Address: "/showcase", Picture: "/img/showcase/icon-game.svg"},
		{Name: "Messenger", Address: "/messenger", Picture: "/img/icons/transcript-24.png"},
		{Name: "Message the Sysop", Address: "/sysop", Picture: "/img/showcase/icon-letter.svg", Line: "Contact our human team"},
	} {
		p, ok := PreviewOf(w.Address)
		if !ok {
			continue
		}
		if w.Line == "" {
			w.Line = p.Title
		}
		out = append(out, w)
	}
	return out
}

// Places are the pages by the names that people know, for an address that is nearly one of them: the lines of the
// Start menu, and every page with a preview that the menu lacks.
func Places() []Near {
	var out []Near
	for _, p := range places {
		out = append(out, Near{NearPage, p.Name, p.Address})
	}
	for _, p := range previews {
		if p.Path != "" && !slices.ContainsFunc(out, func(n Near) bool { return n.Address == p.Path }) {
			out = append(out, Near{NearPage, p.Title, p.Path})
		}
	}
	return out
}

type nowhereKey struct{}

// Nowhere is r with h to answer it when Handler has nothing at its address. Without one the answer is a line of
// plain text.
func Nowhere(r *http.Request, h http.HandlerFunc) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), nowhereKey{}, h))
}

func nowhere(w http.ResponseWriter, r *http.Request) {
	if h, ok := r.Context().Value(nowhereKey{}).(http.HandlerFunc); ok {
		h(w, r)
		return
	}
	http.NotFound(w, r)
}
