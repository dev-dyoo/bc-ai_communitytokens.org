package web

import (
	_ "embed"
	"fmt"
	"strings"
)

//go:embed bbs.html
var bbsSource string

// bbsWhat says what the BBS is, on the page and in the text for a terminal.
const bbsWhat = "Our site as an old-style text menu."

// bbsLine is a line of the menu of BBS.EXE (ADR 0105). Each leads to a page that stands on its own.
type bbsLine struct {
	Key     string // the sign that one types for it
	Name    string
	About   string // what one finds there
	Address string // on this site
	Words   string // what else one may type for it, in capitals
}

// bbsLines are the one table of the menu: the page at /bbs and the text at /bbs.txt are both written from it.
var bbsLines = []bbsLine{
	{"A", "Ask the AI", "A volunteer's computer answers.", "/messenger", "ASK AI CHAT MESSENGER"},
	{"W", "Which computers are awake", "Volunteers share them.", "/hero", "WHO ONLINE AWAKE COMPUTERS"},
	{"G", "Games and Showcase", "See what people made.", "/showcase", "GAMES GAME PLAY SHOWCASE DOOR DOORS"},
	{"J", "Join with a computer", "Share yours, with an invite code.", "/#share-your-computer", "JOIN SHARE"},
	{"S", "Message the Sysop", "By email. A person reads it.", "/sysop", "SYSOP MESSAGE MAIL CONTACT"},
	{"?", "Help and rules", "Short answers, and our rules.", "/faq", "HELP RULES FAQ"},
	{"X", "Exit", "Back to the main page.", "/", "EXIT QUIT BYE GOODBYE LOGOFF LOGOUT OFF Q HOME BACK"},
}

// Spoken is the line's sign for whoever hears the page.
func (l bbsLine) Spoken() string {
	if l.Key == "?" {
		return "question mark"
	}
	return "letter " + l.Key
}

// BBS.EXE: the site as a menu of the old kind, in a window with a green screen.
var _ = stand(bbsSource, Frame{
	Path:    "/bbs",
	Title:   "BBS.EXE · Community Tokens",
	Line:    "Community Tokens as an old-style text menu: ask the AI, see which computers are awake, play, join, or message the Sysop.",
	Name:    "BBS",
	Sheets:  []string{"/bbs.css"},
	Scripts: []string{"/bbs.js"},
	Early:   []string{"/api/stats", "/api/boxes"},
	Scene:   "city",
	Parts:   []Part{{To: "bbs", Name: "BBS.EXE", Icon: "/img/bbs/icon.svg", Window: true}},
})

const (
	bbsTextPath = "/bbs.txt"
	terminal    = 80 // the columns of a terminal, as one opens
)

// bbsText is the menu for a terminal, with the whole address of each page on the gateway at site. Where a line would
// not fit, the address stands below the name.
func bbsText(site string) []byte {
	name, most := 0, 0
	for _, l := range bbsLines {
		name, most = max(name, len(l.Name)), max(most, len(site+l.Address))
	}
	form := fmt.Sprintf("%%-%ds  %%s\n", name)
	if name+2+most > terminal {
		form = "%s\n  %s\n"
	}
	var b strings.Builder
	b.WriteString("COMMUNITY TOKENS BBS\n" + bbsWhat + "\n\n")
	for _, l := range bbsLines {
		if l.Address == "/" { // a terminal has nothing to exit from
			fmt.Fprintf(&b, "\n"+form, "Main page", site)
			continue
		}
		fmt.Fprintf(&b, form, l.Name, site+l.Address)
	}
	return []byte(b.String())
}
