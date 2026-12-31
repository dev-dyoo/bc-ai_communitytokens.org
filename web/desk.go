package web

import (
	_ "embed"
	"html/template"
	"regexp"
	"slices"
	"strings"
	"sync"
)

// The pages of the steward's desk (ADR 0090). They stand apart from files, so the site serves none of them:
// the gateway fills them and serves them on the desk's own host.
//
//go:embed desk.html
var deskSource string

//go:embed desk.css
var deskStyle []byte

//go:embed desk.js
var deskScript []byte

// deskPages are the desk's templates with the ones of the showcase, whose boxes and pages the desk shows.
var deskPages = sync.OnceValue(func() *template.Template {
	return template.Must(parsePages().New("desk").Funcs(template.FuncMap{"deskName": DeskName, "lower": strings.ToLower}).Parse(deskSource))
})

// DeskFrame is what every page of the desk has around it. Waits is how many versions wait, and Open says
// that somebody signed in.
type DeskFrame struct {
	Title string
	Waits int
	Open  bool
}

// DeskWord is a page that says one thing, such as why a press did nothing.
type DeskWord struct {
	DeskFrame
	Head, Text string
	Back, Way  string // where its button leads, and what it says
}

// DeskHome is the desk's first page.
type DeskHome struct {
	DeskFrame
	Queue, Live []DeskCard
	Undos       []DeskUndo
	Mails       DeskMails
}

// DeskCard is one entry in a list.
type DeskCard struct {
	Href, Picture, Title, By, Text string
	Front                          bool
}

// DeskUndo is a decision that can be taken back. Until counts in seconds since 1970, for the script.
type DeskUndo struct {
	At               int64 // when it was decided, by which Undo knows the decision that the steward saw
	Name, Title, Did string
	Minutes          int
	Until            int64
}

// DeskMails is how the mails stand. Waiting are those that the unit beside the gateway has yet to send, and
// Refused those that the mail service refused.
type DeskMails struct {
	On, Test         bool // Test says that a test mail was made a moment ago
	Last             string
	Waiting, Refused int
}

// DeskDress is what the form for the box offers and what it holds.
type DeskDress struct {
	Letterings       []string
	Letters, Place   string
	Near, Rest       []int // the sides near the picture's colour, and all others
	Side, Closer     int
	X, Y             int
	Lettered, Chosen bool // the letters can write the title; the steward chose this dress before
}

// Words says in a few words how the title stands.
func (d DeskDress) Words() string {
	switch {
	case !d.Lettered:
		return "Without this title"
	case d.Letters == "none":
		return "Without the title"
	case d.Place == "foot":
		return DeskName(d.Letters) + ", at the foot"
	}
	return DeskName(d.Letters) + ", at the top"
}

// DeskName is a lettering's name as the desk writes it.
func DeskName(letters string) string {
	if letters == "" {
		return ""
	}
	return string(letters[0]-'a'+'A') + letters[1:]
}

// Spoken is how the desk speaks of a work of this category, after "the" and after "New", in one word: an
// interactive experience is an experience, and a creative project a project.
func (k Kind) Spoken() string {
	words := strings.Fields(strings.ToLower(k.Called))
	return words[len(words)-1]
}

// Opens is what the desk's button says that opens the work: "Read the book".
func (k Kind) Opens() string {
	to := map[string]string{"Listen": " to", "Look": " at"}[k.Verb]
	return k.Verb + to + " the " + k.Spoken()
}

// Front is the maker's own word for the picture: cover, poster or picture.
func (k Kind) Front() string { return strings.ToLower(strings.Fields(k.Cover)[0]) }

// Finished says that community computers helped to make the work, which itself makes no calls. The steward
// looks for them in the ledger then.
func (k Kind) Finished() bool { return k.Strip == "Written with" || k.Strip == "Made with" }

// DeskChange is a field that a new version of a live entry changes.
type DeskChange struct{ What, Was, Now string }

// DeskEntry is one version, or a live entry, as the desk shows it.
type DeskEntry struct {
	DeskFrame
	Entry    Entry // as the shelf shows it, dressed with the values of the form
	Revision string
	View     string // the Name of one of Views
	Trying   bool   // the address holds values for the box
	Rules    string // the address of the Community Rules
	Query    string // the values of the form, for the addresses of the frame

	New         bool // no version of it is live
	Asked       bool // it was sent back for a change
	Newer       bool // the maker sent this one while the steward looked at another
	Claimed     bool // the maker claims community computers, and the strip waits for the steward's look
	Sent        string
	Costs, Pool string
	StripStays  bool
	Checks      []string
	Changes     []DeskChange
	Dress       DeskDress

	// The three links, spelled out in ASCII. The last two are empty where the maker gave none.
	Address, Trailer, Shop string
	CreatedWith            string // what the maker used, in the maker's words; empty when they left it out

	// Of a live entry, and of one that has its answer now.
	Action string // where the form of the box goes
	Next   string // the REVISION of a change to it that waits
	Share  string // the link to share
	Undo   *DeskUndo
	Front  *DeskFront
	Big    string // whose place the big box takes
	Full   bool   // as many stand in front as may

	Premiere string // the link of its premiere, empty while it has none

	State, Reason string // of a version that waits no longer
}

// DeskView is one of the ways to look at a box.
type DeskView struct{ Name, Label string }

// Views are the ways to look at the box.
func (DeskEntry) Views() []DeskView {
	return []DeskView{{"phone", "Phone"}, {"laptop", "Laptop"}, {"page", "Its page"}, {"premiere", "Premiere"}}
}

// Here is the address of the page itself.
func (e DeskEntry) Here() string {
	if e.Action != "" {
		return "/n/" + e.Entry.Name
	}
	return "/e/" + e.Revision
}

// QueryURL is Query for an address in the page. The gateway wrote it from checked values.
func (e DeskEntry) QueryURL() template.URL { return template.URL(e.Query) } //nolint:gosec // G203: numbers and words of a fixed list

// DressOpen says that the form for the box stands open: the steward came back from trying a dress.
func (e DeskEntry) DressOpen() bool { return e.Trying }

// DeskSide is a colour in the form.
type DeskSide struct {
	N  int
	On bool
}

// Side is the colour with that number.
func (e DeskEntry) Side(n int) DeskSide { return DeskSide{n, n == e.Dress.Side} }

// Sheets are the two in which the steward writes to the maker.
func (e DeskEntry) Sheets() []DeskReason {
	var out []DeskReason
	for _, what := range []string{"decline", "ask"} {
		out = append(out, DeskReason{Revision: e.Revision, Title: e.Entry.Title, What: what, Ready: DeskReady(what, e.Entry)})
	}
	return out
}

// DeskReady are the words about e that the steward can take up with one press.
func DeskReady(what string, e Entry) []string {
	k := e.Category()
	if what != "ask" {
		return []string{"It does not follow the Community Rules.", "The link does not work.", "We cannot tell that the " + k.Spoken() + " is yours to show."}
	}
	out := []string{"The " + k.Front() + " is hard to read when it is small. Please send a simpler one.",
		"The link opens something else. Please send the address of the " + k.Spoken() + " itself."}
	for _, x := range e.Extras() {
		out = append(out, "The link for “"+x.Verb+"” opens something else. Please check it.")
	}
	return append(out, "It costs money. Please tick that box, so that people know before they press.",
		"Another category fits it better. Please choose that one.")
}

// DeskFront says until when an entry stands in front.
type DeskFront struct {
	Until string // empty for no end
	Big   bool
}

// DeskReason is the sheet in which the steward writes to a maker.
type DeskReason struct {
	DeskFrame
	Revision, Title, What string // What is ask or decline
	Ready                 []string
	Text, Fault           string
}

// DeskDoor is the page that asks for a passkey, and the one that registers it.
type DeskDoor struct {
	DeskFrame
	Register bool
}

// DeskInvite is the page on which the steward answers a request for an invite (ADR 0099). The request itself
// stays in the link's fragment, from which desk.js fills the page in.
type DeskInvite struct {
	DeskFrame
	From string // the address that the answer comes from
}

// DeskPage fills a page of the desk.
func DeskPage(name string, data any) []byte { return fillFrom(deskPages(), "desk-"+name, data) }

// deskScripts are the scripts of the site's own pages. The desk shows those pages without them.
var deskScripts = regexp.MustCompile(`<script src="[^"]*"(?: defer)?></script>\n?`)

// DeskShelf is the shelf with one maker's box on it, and ours beside it.
func DeskShelf(e Entry) []byte {
	return DeskPage("shelf", struct {
		Entry Entry
		Ours  []Entry
	}{e, Entries()[:5]})
}

// DeskEntryPage is the entry's own page on the showcase as visitors would see it.
func DeskEntryPage(e Entry) []byte {
	return stillPage(EntryPage(EntryHead{Guest: true, Kind: e.Kind, Verb: e.Verb, Title: e.Title, Line: e.Line, Body: EntryBody(e)}))
}

// DeskPremierePage is a premiere as it stands at the end of its opening, which takes the script that the desk leaves out.
func DeskPremierePage(p Premiere) []byte { return stillPage(PremierePage(p)) }

// takesFocus is a tag of our markup with autofocus among its attributes. A maker's words stand between tags or in
// quotes, so the same word there is none.
var takesFocus = regexp.MustCompile(`(<[a-z][a-z0-9]*(?:\s+[a-z-]+(?:="[^"]*")?)*?)\s+autofocus([\s>])`)

// stillPage is a page of the site for a frame that runs no script and takes no focus.
func stillPage(page []byte) []byte {
	return takesFocus.ReplaceAll(deskScripts.ReplaceAll(page, nil), []byte("$1$2"))
}

// deskShares are the files of the site that the desk's pages use, beside its pictures and fonts.
var deskShares = []string{"/frame.css", "/showcase.css", "/entries.css", "/entry.css", "/premiere.css"}

// DeskShares reports whether the desk serves that file of the site.
func DeskShares(path string) bool { return slices.Contains(deskShares, path) }

// DeskFile is one of the desk's own files by its address, with its type.
func DeskFile(path string) (body []byte, ctype string, ok bool) {
	switch path {
	case "/desk.css":
		return deskStyle, types[".css"], true
	case "/desk.js":
		return deskScript, types[".js"], true
	}
	return nil, "", false
}
