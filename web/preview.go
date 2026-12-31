package web

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"html/template"
	"net/http"
	"strings"
	"sync"
)

// Preview is what a shared link to a page shows in WhatsApp, on LinkedIn and wherever else people paste
// it: a title, a line that says what one finds there, and a picture (ADR 0080).
type Preview struct {
	Path        string // the page's path on the site
	Title, Line string
	Picture     string // its path on the site
	Alt         string // what the picture shows
	Type        string // the picture's media type; empty is image/png
	W, H        int    // its size in pixels; 0 is 1200 by 630. One that is taller than wide shows small
	Address     string // the page's whole address, when it is another than Path on the site
}

// previews holds the preview of every page. A new page needs an entry here and a picture in
// img/preview, and TestEveryPageHasAPreview fails without them. The pictures are drawn once, so they
// hold no figure that changes. The last entry has no path: it is for whatever page has none.
var previews = []Preview{
	{
		Path: "/", Title: "AI that runs on computers people share",
		Line:    "Chat free, play, or watch home computers play. Share your computer, or get a key for your own app.",
		Picture: "/img/preview/home.png",
		Alt:     "Smiling computers joined by lime lines over Vancouver at night, around a neon sign: AI that runs on computers people share",
	},
	{
		Path: "/showcase", Title: "Play, or watch home computers play",
		Line:    "Lead a battle, visit a pixel city, read a story. Games, apps, books and creative media. Show yours too.",
		Picture: "/img/preview/showcase.png",
		Alt:     "Games, a storybook and a framed picture on a shelf with an orange cat, under a lime neon sign: Play, watch, read, make",
	},
	{
		Path: "/dashboard", Title: "Watch the community's computers at work",
		Line:    "See which computers are online, the calls they answer and the tokens they serve, as it happens.",
		Picture: "/img/preview/dashboard.png",
		Alt:     "Five characters at the desk of a control room, under a big screen that says: The network, live",
	},
	{
		Path: "/messenger", Title: "Ask public AI a question",
		Line:    "Chat in your browser. The answer comes from a computer that somebody in the community shares.",
		Picture: "/img/preview/messenger.png",
		Alt:     "A chat window in which a lizard in a wizard's hat waits for a question",
	},
	{
		Path: "/badges", Title: "Earn badges for sharing your computer",
		Line:    "See every badge, how a computer earns it, and the code to show yours on your own site.",
		Picture: "/img/preview/badges.png",
		Alt:     "Pixel badges in a lit glass case under the words: Earn a badge",
	},
	{
		Path: "/leaderboard", Title: "See who tops the community leaderboard",
		Line:    "Meet the founding players, and see which computers answered the most calls. There is room for yours too.",
		Picture: "/img/preview/leaderboard.png",
		Alt:     "Three smiling computers on a winners' podium under the word: Leaderboard",
	},
	{
		Path: "/hero", Title: "Meet the heroes behind the answers",
		Line:    "Look up any shared computer: its badges, and what it did for the community. Yours gets a page too.",
		Picture: "/img/preview/heroes.png",
		Alt:     "Three computers in capes on a roof at night, below a lime signal in the sky",
	},
	{
		Path: "/faq", Title: "Questions, with short answers",
		Line:    "Ask what it is, what it costs, who can read what you write, and how to share a computer.",
		Picture: "/img/preview/faq.png",
		Alt:     "A booth at night with five characters at its counter, a cat on the awning, and a neon sign: Questions? Short answers",
	},
	{
		Path: "/security", Title: "What happens to what you ask?",
		Line:    "See who can read what you ask, what we keep, and what to know before you share a computer.",
		Picture: "/img/preview/security.png",
		Alt:     "Two knights guard a castle door that has a face, under the words: Security and privacy",
	},
	{
		Path: "/donate", Title: "Support public AI",
		Line:    "Help pay for the servers and the people that keep AI open to everybody.",
		Picture: "/img/preview/donate.png",
		Alt:     "Two hands hold up a glowing heart over Vancouver at night, and the words: Support public AI",
	},
	{
		Path: "/sysop", Title: "Message the Sysop",
		Line:    "Ask for help, join the compute network, show your creation, or tell us what you think. You need no key.",
		Picture: "/img/preview/sysop.png",
		Alt:     "A desk at night with its green lamp lit, a cat, and a screen that says: Message the Sysop, our human team",
	},
	{
		Path: "/bbs", Title: "Call our BBS, an old-style text menu",
		Line:    "Ask the AI, play, join with a computer, or message the Sysop: type a letter, or tap a line.",
		Picture: "/img/preview/bbs.png",
		Alt:     "A window with a green screen over Vancouver at night. It says: Call our BBS. Ask the AI, play a game, join in",
	},
	{
		Path: "/browser-node", Title: "Run AI in a browser tab",
		Line:    "Load a small AI model into a tab and ask it a question. It runs on your own computer, and you need no key.",
		Picture: "/img/preview/browser-node.png",
		Alt:     "A laughing computer between shelves of books inside a browser window, under the words: AI in a browser tab",
	},
	{
		Title: "Community Tokens", Line: "Chat, play, or share your computer. Public AI by the people, for the people.",
		Picture: "/img/preview/any-page.png",
		Alt:     "The community's computer with its lime token on a roof at night, beside a bear, a bunny and a lizard in a wizard's hat",
	},
}

// Previews are the previews of all pages, and last the one for a page that has none.
func Previews() []Preview { return append([]Preview(nil), previews...) }

// PreviewOf is the preview of the page at path. It says false for a page that has none of its own, and
// gives the one that says what the site is.
func PreviewOf(path string) (Preview, bool) {
	for _, p := range previews {
		if p.Path == path && path != "" {
			return p, true
		}
	}
	p := previews[len(previews)-1]
	p.Path = path
	return p, false
}

// firstSite is the address that a handler gives when no gateway names its own, as in a test.
const firstSite = "https://communitytokens.org"

var previewTags = template.Must(template.New("preview").Parse(`<meta property="og:type" content="website">
<meta property="og:site_name" content="Community Tokens">
<meta property="og:title" content="{{.Title}}">
<meta property="og:description" content="{{.Line}}">
<meta property="og:url" content="{{.Address}}">
<meta property="og:image" content="{{.Picture}}">
<meta property="og:image:type" content="{{.Type}}">
<meta property="og:image:width" content="{{.W}}">
<meta property="og:image:height" content="{{.H}}">
<meta property="og:image:alt" content="{{.Alt}}">
<meta property="og:locale" content="en_CA">
<meta name="twitter:card" content="{{if gt .W .H}}summary_large_image{{else}}summary{{end}}">
`))

// pictureVersions holds a hash of each picture in the repository that a shared link shows, by its path.
var pictureVersions = sync.OnceValue(func() map[string]string {
	out := map[string]string{}
	add := func(name string) {
		body, err := File(strings.TrimPrefix(name, "/"))
		if err != nil {
			panic(err) // compiled in, and TestPictureAddress reads every one
		}
		sum := sha256.Sum256(body)
		out[name] = hex.EncodeToString(sum[:8])
	}
	for _, p := range previews {
		add(p.Picture)
	}
	for _, e := range Entries() {
		add(e.Wide)
	}
	return out
})

// pictureAddress is the address of a picture on the site, with its version. The sites that show a link
// keep a picture by its address, so a picture drawn anew needs another one. An address that the gateway
// made, as for a drawn picture, holds its version already.
func pictureAddress(name string) string {
	if v, ok := pictureVersions()[name]; ok {
		return name + "?v=" + v
	}
	return name
}

// Tags writes the preview for the head of a page that a gateway at site, such as
// https://communitytokens.org, serves. The sites that read the tags take whole addresses alone.
func (p Preview) Tags(site string) template.HTML {
	if p.Address == "" {
		p.Address = site + p.Path
	}
	p.Picture = site + pictureAddress(p.Picture)
	if p.Type == "" {
		p.Type = "image/png"
	}
	if p.W == 0 || p.H == 0 {
		p.W, p.H = 1200, 630
	}
	var b bytes.Buffer
	if err := previewTags.Execute(&b, p); err != nil {
		panic(err) // the template is compiled in and takes any words
	}
	return template.HTML(b.String()) //nolint:gosec // html/template wrote and escaped it
}

// PreviewTags are the tags of the page at path on a gateway at site, for a page that is a template of
// its own.
func PreviewTags(path, site string) template.HTML {
	if site == "" {
		site = firstSite
	}
	p, _ := PreviewOf(path)
	return p.Tags(site)
}

// tagged is the page with tags in its head, right below its title.
func tagged(page []byte, tags template.HTML) []byte {
	const title = "</title>\n"
	above, below, ok := bytes.Cut(page, []byte(title))
	if !ok {
		panic("a page has no title") // compiled in, and TestEveryPageHasAPreview reads every page
	}
	return bytes.Join([][]byte{above, []byte(title), []byte(tags), below}, nil)
}

// shared is what a gateway says of the page that a request asks for.
type shared struct {
	site string
	own  *Preview
}

type sharedKey struct{}

// At is r with the address of the gateway that serves it, under which Handler and Chat write the
// preview of the page.
func At(r *http.Request, site string) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), sharedKey{}, shared{site: site}))
}

// As is At for a page with a preview of its own, such as the messenger of one box.
func As(r *http.Request, site string, p Preview) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), sharedKey{}, shared{site, &p}))
}

// siteOf is the address of the gateway that serves r.
func siteOf(r *http.Request) string {
	s, _ := r.Context().Value(sharedKey{}).(shared)
	if s.site == "" {
		return firstSite
	}
	return s.site
}

// withPreview is the page for r with the tags of its preview: the one the gateway gave with the
// request, and otherwise the table's for path.
func withPreview(r *http.Request, page file, path string) file {
	s, _ := r.Context().Value(sharedKey{}).(shared)
	s.site = siteOf(r)
	if s.own == nil {
		p, _ := PreviewOf(path)
		if isHeroBoxPath(r.URL.Path) {
			p.Address = s.site + r.URL.Path
		}
		s.own = &p
	}
	return newFile(WithVisits(r, tagged(withRates(r, page.body), s.own.Tags(s.site))), page.ctype).pack()
}
