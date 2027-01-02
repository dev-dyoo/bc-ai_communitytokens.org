package web

import (
	"bytes"
	"cmp"
	"encoding/binary"
	"image"
	"io/fs"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// words are all the texts of an entry that a visitor reads, without the credit.
func (e Entry) words() []string {
	w := []string{e.Title, e.Line, e.Brief, e.Note, e.On, e.Think, e.Say, e.Warn, e.ScenesName, e.CastTitle, e.CastLine, e.StepsTitle, e.StepsLine, e.Back}
	w = append(w, e.About...)
	w = append(w, e.Made...)
	w = append(w, e.Steps...)
	for _, c := range e.Computers {
		w = append(w, c.Kind, c.Chip, c.Plays)
	}
	for _, p := range e.Pictures {
		w = append(w, p.Alt, p.Title, p.Text)
	}
	for _, f := range e.Facts {
		w = append(w, f.Name, f.Text)
	}
	for _, s := range e.Scenes {
		w = append(w, s.Name)
	}
	for _, g := range e.Cast {
		w = append(w, g.Title, g.Chip, g.Note)
		for _, f := range g.Figures {
			w = append(w, f.Name, f.Does)
		}
	}
	return w
}

// pictures are the addresses of all the pictures that an entry names.
func (e Entry) pictures() []string {
	srcs := append([]string{e.Wide, e.Logo.Src}, e.Walkers...)
	for _, one := range strings.Split(e.CoverSet(), ", ") {
		src, _, _ := strings.Cut(one, " ")
		srcs = append(srcs, src)
	}
	for _, src := range []string{e.Phone, e.Large, e.Floor} {
		if src != "" {
			srcs = append(srcs, src)
		}
	}
	for _, p := range e.Pictures {
		srcs = append(srcs, p.Src)
	}
	for _, s := range e.Scenes {
		srcs = append(srcs, s.Src)
	}
	for _, g := range e.Cast {
		for _, f := range g.Figures {
			srcs = append(srcs, f.Src)
		}
	}
	return srcs
}

// pictureSize is the true size of a picture that is compiled in: a WebP by its first chunk, and a
// PNG or a JPEG by the decoders that entry_page.go brings.
func pictureSize(t *testing.T, src string) (w, h int) {
	t.Helper()
	b, err := fs.ReadFile(files, strings.TrimPrefix(src, "/"))
	if err != nil {
		t.Errorf("%s: %v", src, err)
		return 0, 0
	}
	if path.Ext(src) != ".webp" {
		c, _, err := image.DecodeConfig(bytes.NewReader(b))
		if err != nil {
			t.Errorf("%s: %v", src, err)
		}
		return c.Width, c.Height
	}
	if len(b) < 30 || string(b[:4]) != "RIFF" || string(b[8:12]) != "WEBP" {
		t.Errorf("%s is not a WebP", src)
		return 0, 0
	}
	switch string(b[12:16]) {
	case "VP8L": // without loss: 14 bits each, less one, after the signature
		n := binary.LittleEndian.Uint32(b[21:])
		return int(n&0x3fff) + 1, int(n>>14&0x3fff) + 1
	case "VP8 ": // with loss: 14 bits each after the frame's start code
		return int(binary.LittleEndian.Uint16(b[26:]) & 0x3fff), int(binary.LittleEndian.Uint16(b[28:]) & 0x3fff)
	case "VP8X": // with extras: 24 bits each, less one
		return int(b[24]) | int(b[25])<<8 | int(b[26])<<16 + 1, int(b[27]) | int(b[28])<<8 | int(b[29])<<16 + 1
	}
	t.Errorf("%s is a WebP of a kind this test cannot read", src)
	return 0, 0
}

// shelf is the order of our eight entries, and who gets the credit for each, letter for letter: seven as Sev
// decided on 27 December 2026. First Light stands second since Sev asked for it there on 1 January 2027, so that
// the landing page shows it.
var shelf = []struct{ title, by string }{
	{"Vancouver Pixels", "Sev Geraskin and April Ai"},
	{"First Light", "the Economy of Wisdom Foundation"},
	{"Box Fighters", "Sev Geraskin"},
	{"Bear, Bunny & Lizard", "Sev Geraskin and April Ai"},
	{"Battlehorn", "Sev Geraskin"},
	{"Solnechnogorsk Pixels", "Sev Geraskin and April Ai"},
	{"Project Picket", "Sev Geraskin"},
	{"Wisdom Orb", "Sev Geraskin"},
}

// TestEntries: our games, our app and our film stand in the order and with the credits of the design. Each
// lives on its own address under app.communitytokens.org, and only Box Fighters plays in the page.
func TestEntries(t *testing.T) {
	entries := Entries()
	if len(entries) != len(shelf) {
		t.Fatalf("%d entries, want %d", len(entries), len(shelf))
	}
	names := map[string]bool{}
	for i, e := range entries {
		if e.Title != shelf[i].title || e.By != shelf[i].by {
			t.Errorf("entry %d is %q by %q, want %q by %q", i, e.Title, e.By, shelf[i].title, shelf[i].by)
		}
		if !regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,38}[a-z0-9]$`).MatchString(e.Name) || names[e.Name] {
			t.Errorf("%s: the name %q is taken or no name", e.Title, e.Name)
		}
		names[e.Name] = true
		u, err := url.Parse(e.Address)
		if err != nil || u.Scheme != "https" || !strings.HasSuffix(u.Host, ".app.communitytokens.org") || u.Path != "/" || u.RawQuery != "" {
			t.Errorf("%s: address %q", e.Name, e.Address)
		}
		if want := e.Title == "Box Fighters"; e.InPage != want {
			t.Errorf("%s: InPage is %v", e.Name, e.InPage)
		}
		if want := cmp.Or(map[string]string{"Wisdom Orb": "app", "First Light": "film"}[e.Title], "game"); e.Kind != want {
			t.Errorf("%s is a %q, want %q", e.Name, e.Kind, want)
		}
		if !e.Pool || e.Paid {
			t.Errorf("%s: Pool %v, Paid %v; ours run on community computers and are free", e.Name, e.Pool, e.Paid)
		}
		if !slices.Contains([]string{"Play", "Watch", "Talk"}, e.Verb) {
			t.Errorf("%s: verb %q", e.Name, e.Verb)
		}
		for what, text := range map[string]string{"line": e.Line, "short line": e.Brief, "lead": e.Say, "computers on the card": e.On, "back of the box": e.Back, "thinking": e.Think} {
			if text == "" {
				t.Errorf("%s has no %s", e.Name, what)
			}
		}
		if n := utf8.RuneCountInString(e.Line); n > 140 {
			t.Errorf("%s: a line of %d characters, and makers get 140", e.Name, n)
		}
		if len(e.About) == 0 || len(e.Made) == 0 || len(e.Pictures) == 0 {
			t.Errorf("%s: %d paragraphs about it, %d on how it was made, %d pictures", e.Name, len(e.About), len(e.Made), len(e.Pictures))
		}
		if got, ok := EntryNamed(e.Name); !ok || got.Title != e.Title {
			t.Errorf("EntryNamed(%q) gives %q, %v", e.Name, got.Title, ok)
		}
	}
	if got, ok := EntryNamed("nope"); ok || got.Name != "" {
		t.Errorf("EntryNamed of an unknown name gives %q, %v", got.Name, ok)
	}
}

// TestEntriesListNotServed: the list is a part of the gateway, so the site has no such file.
func TestEntriesListNotServed(t *testing.T) {
	if _, err := files.Open("entries.json"); err == nil {
		t.Error("entries.json is among the files the site serves")
	}
}

// TestEntriesRefuseAnUnknownField: a field spelled wrongly in entries.json stops the build's first
// test, since the page would silently lack it.
func TestEntriesRefuseAnUnknownField(t *testing.T) {
	if got := readEntries([]byte(`[{"name": "a", "inPage": true}]`)); len(got) != 1 || !got[0].InPage {
		t.Errorf("a list of one entry reads as %+v", got)
	}
	defer func() {
		if recover() == nil {
			t.Error("a list with an unknown field was read")
		}
	}()
	readEntries([]byte(`[{"name": "a", "in_page": true}]`))
}

// TestEntriesAreCopies: whoever changes what Entries gave changes nothing for the next request.
func TestEntriesAreCopies(t *testing.T) {
	first := Entries()
	title := first[0].Title
	first[0].Title = "changed"
	if got := Entries()[0].Title; got != title {
		t.Errorf("the first title is now %q", got)
	}
}

// TestEntryComputers: the kinds of computers carry the day they were read. Bear, Bunny & Lizard shows
// the ones that the game asks first, whether or not they answered, so it claims no day. A figure's
// card names one of the entry's kinds or none. The page shows no figure for them, since the entries hold none.
func TestEntryComputers(t *testing.T) {
	for _, e := range Entries() {
		if len(e.Computers) == 0 {
			t.Errorf("%s names no kind of computer", e.Name)
		}
		day, err := time.Parse(time.DateOnly, e.Seen)
		if e.Name == "bear-bunny-lizard" {
			if e.Seen != "" || !strings.Contains(e.CastLine, "asks these first") {
				t.Errorf("%s: its computers were read on %q, and the page says %q", e.Name, e.Seen, e.CastLine)
			}
		} else if err != nil || day.Before(time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC)) {
			t.Errorf("%s: its computers were read on %q", e.Name, e.Seen)
		}
		for _, c := range e.Computers {
			if c.Kind == "" || c.Chip == "" {
				t.Errorf("%s has a computer without a kind or a chip: %+v", e.Name, c)
			}
		}
		for _, g := range e.Cast {
			if g.Chip == "" {
				continue
			}
			var who []string
			for _, f := range g.Figures {
				who = append(who, f.Name)
			}
			if want := (Computer{g.Title, g.Chip, strings.Join(who, ", ")}); !slices.Contains(e.Computers, want) {
				t.Errorf("%s: the card %+v is no computer of the entry", e.Name, want)
			}
		}
	}
}

// TestEntryPictures: every picture is compiled in under img/showcase with the size and the words the
// entry gives. A cover comes in the five widths that the page shows on 1x, 2x and 3x screens, and a
// link shared elsewhere gets a PNG or a JPEG of 1200 by 630.
func TestEntryPictures(t *testing.T) {
	check := func(name string, p Picture, words bool) {
		t.Helper()
		if !strings.HasPrefix(p.Src, "/img/showcase/") {
			t.Errorf("%s: a picture at %q", name, p.Src)
			return
		}
		if w, h := pictureSize(t, p.Src); w != p.W || h != p.H {
			t.Errorf("%s: %s is %d by %d, and the entry says %d by %d", name, p.Src, w, h, p.W, p.H)
		}
		if words && strings.TrimSpace(p.Alt) == "" {
			t.Errorf("%s: %s has no words for those who cannot see it", name, p.Src)
		}
	}
	for _, e := range Entries() {
		if !strings.HasSuffix(e.Cover, "-320.webp") {
			t.Errorf("%s: the cover is %q, want the one 320 wide", e.Name, e.Cover)
		}
		set := strings.Split(e.CoverSet(), ", ")
		if len(set) != len(coverWidths) {
			t.Errorf("%s: %d covers in %q", e.Name, len(set), e.CoverSet())
		}
		for i, one := range set {
			src, wide, _ := strings.Cut(one, " ")
			if w := coverWidths[i]; wide != strconv.Itoa(w)+"w" {
				t.Errorf("%s: cover %q, want one %d wide", e.Name, one, w)
			} else {
				check(e.Name, Picture{Src: src, W: w, H: w * 5 / 4}, false)
			}
		}
		if ext := path.Ext(e.Wide); ext != ".png" && ext != ".jpg" {
			t.Errorf("%s: a shared link shows %q, and many sites read PNG and JPEG alone", e.Name, e.Wide)
		}
		check(e.Name, Picture{Src: e.Wide, W: 1200, H: 630}, false)
		check(e.Name, e.Logo, false)
		scenes := map[string]bool{}
		for _, p := range e.Pictures {
			check(e.Name, p, true)
			if p.Title == "" || p.Text == "" {
				t.Errorf("%s: %s has no caption", e.Name, p.Src)
			}
		}
		for _, s := range e.Scenes {
			if scenes[s.Name] || s.Frames < 1 || s.H%s.Frames != 0 || (s.Frames > 1) != (s.Seconds > 0) {
				t.Errorf("%s: scene %+v", e.Name, s)
			}
			scenes[s.Name] = true
			check(e.Name, Picture{Src: s.Src, W: s.W, H: s.H}, false)
		}
		if len(e.Scenes) == 0 || !scenes[e.Opens] {
			t.Errorf("%s opens on %q, which is none of its scenes", e.Name, e.Opens)
		}
		for _, p := range e.Pictures {
			if p.Scene != "" && !scenes[p.Scene] {
				t.Errorf("%s: %s moves as %q, which is none of its scenes", e.Name, p.Src, p.Scene)
			}
		}
		if e.Floor != "" {
			if w, h := pictureSize(t, e.Floor); w == 0 || h == 0 {
				t.Errorf("%s: the floor %q", e.Name, e.Floor)
			}
		}
		for _, src := range e.Walkers {
			check(e.Name, Picture{Src: src, W: 768, H: 84}, false)
		}
		for _, g := range e.Cast {
			if len(g.Figures) == 0 || g.Wide < 1 || g.Wide > 8 {
				t.Errorf("%s: the card %q has %d figures and is %d wide", e.Name, g.Title, len(g.Figures), g.Wide)
			}
			for _, f := range g.Figures { // eight steps of 96 by 84, side by side
				check(e.Name, Picture{Src: f.Src, W: 768, H: 84}, false)
				if f.Name == "" || f.Does == "" {
					t.Errorf("%s: a figure without a name: %+v", e.Name, f)
				}
			}
		}
	}
}

// boxNames are the boxes that the published stories and guides credit, as /api/showcase gave them on
// 27 December 2026. Volunteers' names stay with the stories and off the game pages. The name of
// Sev's own box is left out here, since it is a part of the credit. Four more stand in no
// story, and two of them think in the cities. The two after them answered in the trial of First Light. A box that
// joins later needs its name here.
var boxNames = regexp.MustCompile(`(?i)\b(apr|astrophage|athena-mac-mini|confidunce|dread-pirate-roberts|kk-macbook|krugpalace|rocky|sev-mac-mini|warden|xenonite|treeislandai|pandorasbox|kk-m2|runeweave-ai|wall-e)\b`)

// TestEntryWords: the entries keep the house rules, name no volunteer's box, and promise nothing that
// is absent: samples, places for other makers, a maker who is a team.
func TestEntryWords(t *testing.T) {
	absent := regexp.MustCompile(`(?i)add yours|room for yours|your (game|app) here|\bsamples?\b|community tokens team|coming soon`)
	opener := regexp.MustCompile(`(^|[.!?:] )(No|Nothing|Never)\b`)
	for _, e := range Entries() {
		texts := e.words()
		if len(texts) < 20 {
			t.Errorf("%s: %d texts to read", e.Name, len(texts))
		}
		for _, s := range texts {
			for _, fault := range append(fileFaults(s), readerFaults(s)...) {
				t.Errorf("%s has %s in %q", e.Name, fault, s)
			}
			for what, re := range map[string]*regexp.Regexp{"a box": boxNames, "what is absent": absent, "an opening No, Nothing or Never": opener, "a contrast": regexp.MustCompile(`, not `), "a second blank": regexp.MustCompile(`\s\s|^\s|\s$`)} {
				if m := re.FindString(s); m != "" {
					t.Errorf("%s has %s: %q in %q", e.Name, what, m, s)
				}
			}
		}
	}
	if boxNames.FindString("on krugpalace now") == "" || boxNames.FindString("now Xenonite.") == "" || opener.FindString("Yes. No luck.") == "" {
		t.Error("the patterns of this test find nothing")
	}
}

// TestEntryPictureBytes: the pictures leave room for the limits of the first screen, 1.5 MB on a
// laptop and 700 KB on a phone, of which fonts, styles and scripts take about 370 KB.
func TestEntryPictureBytes(t *testing.T) {
	size := func(src string) int {
		b, err := fs.ReadFile(files, strings.TrimPrefix(src, "/"))
		if err != nil {
			t.Error(err)
		}
		return len(b)
	}
	var phone, laptop int
	for _, e := range Entries() {
		for i, one := range strings.Split(e.CoverSet(), ", ") {
			src, _, _ := strings.Cut(one, " ")
			switch coverWidths[i] {
			case 480: // a phone at three pixels to one
				phone += size(src)
			case 640: // a laptop at two to one
				laptop += size(src)
			}
		}
		if n := size(e.Wide); n > 300<<10 {
			t.Errorf("%s: the picture for shared links has %d KB, want 300 at most", e.Name, n>>10)
		}
	}
	city, ok := EntryNamed("vancouver-pixels")
	if !ok || city.Phone == "" {
		t.Fatal("the city has no picture for phones")
	}
	if n := phone + size(city.Phone); n > 250<<10 {
		t.Errorf("a phone loads %d KB of covers and city, want 250 at most", n>>10)
	}
	night := 0
	for _, s := range city.Scenes {
		if s.Name == city.Opens {
			night = size(s.Src)
		}
	}
	if n := laptop + night; night == 0 || n > 400<<10 {
		t.Errorf("a laptop loads %d KB of covers and city, want 400 at most", n>>10)
	}
}
