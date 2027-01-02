package web

import (
	"cmp"
	"html/template"
	"image"
	_ "image/jpeg" // the pictures that a shared link shows are JPEG
	_ "image/png"  // or PNG
	"net/url"
	"slices"
	"strings"
	"unicode/utf8"
)

// EntryHead is what a page of the showcase says about itself: its title and line, the address it is
// shared under, and the picture that goes with it, with its size in pixels. URL and Image start with
// the address of the gateway that serves the page, since the sites that read them take no shorter form.
type EntryHead struct {
	Title, Line, URL, Image string
	ImageW, ImageH          int
	Guest                   bool   // another maker sent the entry
	Kind, Verb              string // the entry's own
	Body                    template.HTML
}

// Category is the entry's category with its words.
func (h EntryHead) Category() Kind { return KindOf(h.Kind) }

// Tags are the tags of the page's preview (preview.go).
func (h EntryHead) Tags() template.HTML {
	return Preview{Title: h.Title, Line: h.Line, Address: h.URL, Picture: h.Image, W: h.ImageW, H: h.ImageH,
		Alt: "The box of " + h.Title + " on a lit shelf"}.Tags("")
}

// EntryPage is the whole page under that head. It stands complete without a script.
func EntryPage(h EntryHead) []byte {
	h.Verb = cmp.Or(h.Verb, h.Category().Verb)
	parts := []Part{
		{To: "/showcase#collection", Name: "Shelves", Brief: "Shop", Icon: "/img/showcase/icon-all.svg"},
		{To: "top", Name: h.Title, Typed: true, Brief: h.Verb, Icon: "/img/showcase/icon-" + h.Category().Word + ".svg"},
	}
	if !h.Guest {
		who := Part{To: "inside", Name: "Who thinks", Brief: "Cast", Icon: "/img/showcase/icon-app.svg"}
		if h.Category().Helped() != "Thinks on" {
			who.Name, who.Brief = "Who helped", "Made"
		}
		parts = append(parts, who)
	}
	last := Part{To: "box", Name: "The back", Brief: "About", Icon: "/img/showcase/icon-story.svg"}
	if !h.Guest || h.Category().Object == "box" { // all of ours are boxes (Entry.Object)
		last.Name, last.Brief = "The box", "Box"
	}
	return Frame{
		Path:    "/showcase/",
		Title:   h.Title + " · Community Tokens Showcase",
		Line:    h.Line,
		Name:    "Showcase",
		Tags:    h.Tags(),
		Sheets:  []string{"/showcase.css", "/entry.css", "/entries.css"},
		Scripts: []string{"/entry.js"},
		Class:   "entry",
		Parts:   append(parts, last),
	}.written([]byte("<main id=\"main\">\n" + string(h.Body) + "\n</main>"))
}

// EntryBody is what the page tells of one of our entries, with the way to the next ones on the shelf.
func EntryBody(e Entry) template.HTML {
	return template.HTML(fill("entry", entryBody{e})) //nolint:gosec // html/template wrote and escaped it
}

// Head is the entry's page as a gateway at site, such as https://communitytokens.org, serves it.
func (e Entry) Head(site string) EntryHead {
	h := EntryHead{Title: e.Title, Line: e.Line, URL: site + "/showcase/" + e.Name, Image: site + pictureAddress(e.Wide),
		Kind: e.Kind, Verb: e.Verb, Body: EntryBody(e)}
	f, err := files.Open(strings.TrimPrefix(e.Wide, "/"))
	if err != nil {
		panic(err) // compiled in, and TestShowcaseEntryPages reads every entry's
	}
	defer func() { _ = f.Close() }()
	size, _, err := image.DecodeConfig(f)
	if err != nil {
		panic(err) // as above
	}
	h.ImageW, h.ImageH = size.Width, size.Height
	return h
}

// entryBody is an entry with what its page works out from it.
type entryBody struct{ Entry }

// Host is the name of the site that Play opens, in its parts, so that a narrow card breaks it between two.
func (e Entry) Host() []string { return hostOf(e.Address) }

func hostOf(address string) []string {
	u, err := url.Parse(address)
	if err != nil || u.Host == "" {
		return nil
	}
	return strings.Split(u.Hostname(), ".")
}

// siteLetters is how much of a site's name the card on the shelf has room for.
const siteLetters = 40

// Site is Host as the card shows it. A long name loses its beginning, since its end says whose site it is.
func (e Entry) Site() []string {
	parts := e.Host()
	from := max(0, len(parts)-2)
	for from > 0 && len(strings.Join(parts[from-1:], ".")) <= siteLetters {
		from--
	}
	if from == 0 {
		return parts
	}
	parts = slices.Clone(parts[from:])
	parts[0] = "..." + parts[0]
	return parts
}

// moreBoxes is how many other boxes stand at the foot of a page.
const moreBoxes = 4

// Others are the next boxes in shelf order, going round at its end.
func (e entryBody) Others() []Entry {
	list := Entries()
	at := slices.IndexFunc(list, func(o Entry) bool { return o.Name == e.Name })
	list = append(list[at+1:], list[:max(at, 0)]...)
	return list[:min(len(list), moreBoxes)]
}

// ByComputer says whether the cards of the cast are computers. In a game where any free computer may
// answer they are sides or people, and the kinds of computers stand in a list.
func (e entryBody) ByComputer() bool {
	return slices.ContainsFunc(e.Cast, func(g Group) bool { return g.Chip != "" })
}

// LongTitle says that the title takes a few lines, so the page letters it smaller.
func (e entryBody) LongTitle() bool { return utf8.RuneCountInString(e.Title) > 24 }

// TallShot says whether the first picture on the back is taller than wide, so it stands in a column.
func (e entryBody) TallShot() bool { return e.Pictures[0].H > e.Pictures[0].W }

// LogoSize is the name's lettering as the page shows it, two or three of its pixels to one: a name on
// one line is lettered larger.
func (e entryBody) LogoSize() Picture {
	times := 2
	if e.Logo.H < 40 {
		times = 3
	}
	return Picture{W: e.Logo.W * times, H: e.Logo.H * times}
}

// movingPicture is a picture on the back of the box that moves as one of the entry's scenes.
type movingPicture struct {
	Picture
	View   string
	Number int
}

// Reel is the scene that a picture moves as, or nil for one that stands still.
func (e entryBody) Reel(p Picture) *movingPicture {
	for i, s := range e.Scenes {
		if p.Scene != "" && s.Name == p.Scene {
			return &movingPicture{p, s.View, i + 1}
		}
	}
	return nil
}
