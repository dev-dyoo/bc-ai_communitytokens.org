package web

import (
	"regexp"
	"strings"
	"testing"
)

// The short words of the site begin with what the visitor can do. Sev, 28 December 2026: "it says home computers
// play games, but also give a chance to the audience to play. You can play or watch home computers."

// invites begins a short text with something to do. Meet and Support are done with the page itself.
var invites = regexp.MustCompile(`^(?:Ask|Chat|Earn|Follow|Help|Lead|Load|Look|Meet|Pick|Place|Plan|Play|Run|See|Support|Talk|Visit|Watch|You)\b`)

// TestPreviewsInvite: the line under each shared link begins with what the visitor can do there, and so does the
// title of the home page. The title of the showcase names both ways, to play and to watch, and its line all that
// stands on the shelves.
func TestPreviewsInvite(t *testing.T) {
	for _, p := range Previews() {
		if !invites.MatchString(p.Line) {
			t.Errorf("%q: the line %q begins with something else than what one can do", p.Path, p.Line)
		}
		if m := regexp.MustCompile(`\d`).FindString(p.Title + p.Line); m != "" {
			t.Errorf("%q: the title or the line holds a number, which would grow old", p.Path)
		}
	}
	p, _ := PreviewOf("/showcase")
	if want := "Play, or watch home computers play"; p.Title != want {
		t.Errorf("the showcase's title is %q, want %q", p.Title, want)
	}
	if !strings.Contains(p.Line, "Games, apps, books and creative media") || !strings.Contains(p.Line, "yours") {
		t.Errorf("the showcase's line %q leaves out what stands there, or that makers may add theirs", p.Line)
	}
	if home, _ := PreviewOf("/"); home.Title != "AI that runs on computers people share" || !strings.HasPrefix(home.Line, "Chat free, play, or watch home computers play.") {
		t.Errorf("the home page shows %q and %q", home.Title, home.Line)
	}
}

// TestEntriesInvite: the lines and the lead of each of our games, apps and films begin with the visitor's part, and
// the facts on a game's page name it. The verb on the button, the line and the strip agree on whether one plays
// or watches.
func TestEntriesInvite(t *testing.T) {
	watched := map[string]bool{"vancouver-pixels": true, "solnechnogorsk-pixels": true, "bear-bunny-lizard": true}
	for _, e := range Entries() {
		for what, s := range map[string]string{"line": e.Line, "short line": e.Brief, "lead": e.Say} {
			if !invites.MatchString(s) {
				t.Errorf("%s: the %s %q begins with something else than what one can do", e.Name, what, s)
			}
		}
		if e.Name == "project-picket" && e.Brief != "You command. AI flies the drones." {
			t.Errorf("%s: %q reads as if one bought something", e.Name, e.Brief)
		}
		verb, strip := "Play", "Play with community computers"
		switch {
		case e.Kind == "app":
			verb, strip = "Talk", "Thinks on community computers"
		case e.Kind == "film":
			verb, strip = "Watch", "Made with community computers"
		case watched[e.Name]:
			verb, strip = "Watch", "Watch community computers play"
		}
		if e.Verb != verb || strings.Join(e.StripWords(), " ") != strip {
			t.Errorf("%s: the button says %q and the strip %q, want %q and %q", e.Name, e.Verb, e.StripWords(), verb, strip)
		}
		page := squash(string(EntryPage(e.Head("https://communitytokens.org"))))
		if got := strings.Count(page, strings.Join(e.StripWords(), " <br>")); got < 2 { // on the front and on the back of its box
			t.Errorf("%s: its page has the strip %d times, want 2 and more", e.Name, got)
		}
		if strings.Contains(page, "Played by") {
			t.Errorf("%s: its page says that computers alone play", e.Name)
		}
		for _, f := range e.Facts {
			if f.Name == "Your part" && f != e.Facts[0] {
				t.Errorf("%s: the visitor's part stands behind %q", e.Name, e.Facts[0].Name)
			}
		}
	}
}

// TestShortWords: the sign over the shelves names every kind of work, on the landing page and on /showcase. The
// landing page says of its own shelf what stands there, and its button names the rest.
func TestShortWords(t *testing.T) {
	const sign = "Showcase Games, apps, books and creative media"
	home, shelves := served(t, "/"), addPage(Add{Takes: true})
	for name, c := range map[string]struct {
		page, sign string
		want       []string
	}{
		"the landing page": {string(HomePage(Shelf{Add: Add{Takes: true}})), "games-title", []string{"Pick one to play or watch", "See the whole Showcase", "with books and creative media"}},
		"the showcase":     {shelves, "sign", []string{"Pick one to play, watch or read", "Play with community computers", "Played or made with community computers"}},
	} {
		found := parsePage(t, name, c.page).find(func(n *node) bool { return n.attr["id"] == c.sign })
		if len(found) != 1 || found[0].tag != "h2" || words(found[0]) != sign {
			t.Errorf("%s: its sign is not %q", name, sign)
		}
		text := visible(c.page)
		for _, want := range append(c.want, "Create living worlds", "Your creation here", "It stays on your own site. Send us the link, and we look at it and set it up here.") {
			if !strings.Contains(squash(text), want) {
				t.Errorf("%s lacks %q", name, want)
			}
		}
		for _, bad := range []string{"Games and apps", "Played by", "Take one off the shelf"} {
			if strings.Contains(text, bad) {
				t.Errorf("%s still says %q", name, bad)
			}
		}
	}
	for name, page := range map[string]string{"the landing page": home, "the showcase": served(t, "/showcase")} {
		if strings.Contains(page, "Create living worlds") {
			t.Errorf("%s calls makers where no gateway takes what they make", name)
		}
	}
}
