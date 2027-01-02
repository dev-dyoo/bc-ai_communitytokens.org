package web

import (
	"regexp"
	"slices"
	"strings"
	"testing"
)

// forGamesAlone are the words that fit a game or an app alone. An author, a musician or a painter meets none.
var forGamesAlone = regexp.MustCompile(`(?i)\b(games?|apps?|application|play|plays|played|player|level|box|boxes|install|download)\b`)

// makerWords are all the words that a maker of one kind reads in the form and that its page shows.
func makerWords(k Kind) []string {
	return []string{k.Called, k.Noun, k.Verb, k.Strip, k.Back, k.Yours, k.Title, k.By, k.Cover, k.Line, k.Made, k.Where, k.Pool,
		k.Trailer.Label, k.Trailer.Verb, k.Shop.Label, k.Shop.Verb}
}

// TestKinds: a maker chooses from nine categories. Each has one plain word, stands on one of the shelves, and
// has a verb, an icon and every word that the form and the pages need.
func TestKinds(t *testing.T) {
	var got []string
	for _, k := range Kinds() {
		got = append(got, k.Word+"|"+k.Choice+"|"+k.Shelf+"|"+k.Verb+"|"+k.Object)
	}
	want := []string{
		"game|Game|games|Play|box",
		"app|App|apps|Open|box",
		"book|Book or written work|books|Read|book",
		"blog|Blog or publication|books|Read|book",
		"music|Music or audio|media|Listen|record",
		"film|Film or video|media|Watch|tape",
		"art|Digital artwork|media|Look|frame",
		"interactive|Interactive experience|media|Open|box",
		"other|Another creative project|media|Open|box",
	}
	if !slices.Equal(got, want) {
		t.Errorf("the categories are\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	css := read(t, "showcase.css")
	for _, k := range Kinds() {
		for i, w := range makerWords(k)[:13] {
			if w == "" {
				t.Errorf("%s lacks word %d", k.Word, i)
			}
		}
		for _, o := range []Offer{k.Trailer, k.Shop} {
			if (o.Label == "") != (o.Verb == "") {
				t.Errorf("%s: a link with half of its words: %+v", k.Word, o)
			}
		}
		served(t, "/img/showcase/icon-"+k.Word+".svg")
		served(t, "/img/showcase/icon-"+k.Sign()+".svg")
		served(t, "/img/showcase/icon-"+k.Sign()+"-lime.svg")
		if k.Object != "box" && !strings.Contains(css, ".as-"+k.Object+" ") {
			t.Errorf("showcase.css draws no %s", k.Object)
		}
		if !strings.Contains(k.Strip+" community computers", " ") || strings.HasPrefix(k.Strip, "Play with") != (k.Word == "game") {
			t.Errorf("the strip of a %s says %q", k.Word, k.Strip)
		}
	}
	for word, want := range map[string]string{"book": "book", "game": "game", "": "other", "hologram": "other"} {
		if got := KindOf(word); got.Word != want {
			t.Errorf("%q is a %s, want %s", word, got.Word, want)
		}
	}
}

// TestKindsSpeakToTheirMakers: whoever sends a book, a blog, music, a film or a picture reads no word that
// is for games or apps alone.
func TestKindsSpeakToTheirMakers(t *testing.T) {
	for _, k := range Kinds() {
		if k.Word == "game" || k.Word == "app" {
			continue
		}
		for _, w := range makerWords(k) {
			if m := forGamesAlone.FindString(w); m != "" {
				t.Errorf("%s: %q has the word %q", k.Word, w, m)
			}
		}
	}
	book := KindOf("book")
	for what, c := range map[string][2]string{"the author": {book.By, "Author"}, "the title": {book.Title, "Title of the book or series"}, "the cover": {book.Cover, "Cover"},
		"the trailer": {book.Trailer.Verb, "Watch the trailer"}, "the shop": {book.Shop.Verb, "Buy or read"}} {
		if c[0] != c[1] {
			t.Errorf("%s of a book reads %q, want %q", what, c[0], c[1])
		}
	}
}

// kindGuest is a maker's live entry of this kind, with both of the extra links.
func kindGuest(k Kind) Entry {
	e := guest(k.Word+"-one", true)
	e.Kind, e.Verb, e.Address, e.Trailer, e.Shop, e.Made = k.Word, k.Verb, "https://ada.example.org/", "https://video.example.org/x", "https://shop.example.com/y", []string{"Slowly."}
	return e
}

// TestKindsOnTheShelves: a maker's book or blog stands with the stories, and the rest beside our boxes. Each
// stands as the object of its category, with the verb and the strip of it, and each tab counts its own.
func TestKindsOnTheShelves(t *testing.T) {
	var list []Entry
	for _, k := range Kinds() {
		list = append(list, kindGuest(k))
	}
	root := parsePage(t, "showcase.html", string(ShowcasePage(Shelf{Makers: list})))
	for _, k := range Kinds() {
		found := root.find(func(n *node) bool { return n.attr["data-entry"] == k.Word+"-one" })
		if len(found) != 1 || found[0].attr["data-shelf"] != k.Shelf {
			t.Fatalf("%s stands %d times, with the shelf %v", k.Word, len(found), found)
		}
		b := found[0]
		text := squash(b.textContent())
		if !strings.Contains(text, " "+k.Verb+" The "+k.Word+"-one, opens in a new tab") || !strings.Contains(text, k.Strip+" community computers.") {
			t.Errorf("%s: the box says %q", k.Word, text)
		}
		if n := len(b.find(byClass("as-" + k.Object))); (n == 1) != (k.Object != "box") {
			t.Errorf("%s stands as %d of its kind", k.Word, n)
		}
		rack := root.find(func(n *node) bool { return n.is("rack") && len(n.find(func(m *node) bool { return m == b })) > 0 })
		if want := map[bool]string{true: "stories", false: "games"}[k.Shelf == "books"]; len(rack) != 1 || rack[0].attr["id"] != want {
			t.Errorf("%s stands away from the rack %s", k.Word, want)
		}
	}
	var tabs []string
	for _, b := range root.find(func(n *node) bool { return n.attr["data-show"] != "" }) {
		n := b.find(byTag("span"))[0]
		tabs = append(tabs, b.attr["data-show"]+" "+n.textContent()+n.attr["data-makers"])
	}
	if want := []string{"all ", "games 7", "apps 2", "books 2", "media 6"}; !slices.Equal(tabs, want) {
		t.Errorf("the tabs count %q, want %q", tabs, want)
	}
}

// TestKindPages: the page of each category has its own words, its verb and its icon, and the extra links that
// it has a place for. The maker of a book, a film or a picture reads nothing there that is for games or apps.
func TestKindPages(t *testing.T) {
	for _, k := range Kinds() {
		e := kindGuest(k)
		page := squash(string(EntryPage(EntryHead{Guest: true, Kind: e.Kind, Verb: e.Verb, Title: e.Title, Line: e.Line, Body: EntryBody(e)})))
		own, _, _ := strings.Cut(page, `class="more-boxes"`)
		for _, want := range []string{"<p>" + k.Called + " by <bdi>Ada</bdi></p>", "icon-" + k.Word + ".svg", "icon-" + k.Sign() + ".svg", ">" + k.Verb + `<span class="visually-hidden">`, k.Back, "<h3>" + k.Made + "</h3>",
			k.Strip + " <br>community computers", "<dt>" + k.Strip + "</dt><dd>Community computers</dd>", `<i class="brief">` + k.Verb + "</i>"} {
			if !strings.Contains(page, want) {
				t.Errorf("%s: the page lacks %q", k.Word, want)
			}
		}
		for _, o := range []struct {
			Offer
			address, host string
		}{{k.Trailer, e.Trailer, "video.<wbr>example.<wbr>org"}, {k.Shop, e.Shop, "shop.<wbr>example.<wbr>com"}} {
			link := `href="` + o.address + `" target="_blank" rel="noopener noreferrer nofollow">` + o.Verb + `<span class="visually-hidden"> of <bdi>The ` + k.Word + `-one</bdi>, opens in a new tab</span>`
			if has := strings.Contains(own, link) && strings.Contains(own, o.host); has != (o.Verb != "") {
				t.Errorf("%s: the link %q is there: %v", k.Word, o.Verb, has)
			}
		}
		_, own, _ = strings.Cut(own, "<main")
		own, _, _ = strings.Cut(own, `<footer class="road">`)
		if k.Word == "game" || k.Word == "app" {
			continue
		}
		if m := forGamesAlone.FindString(strings.ReplaceAll(visible(own), "Shelves", "")); m != "" && (k.Object != "box" || !strings.EqualFold(m, "box")) {
			t.Errorf("the page of a %s says %q", k.Word, m)
		}
	}
	for _, e := range Entries() { // ours have no extra links, and keep their words
		if page := string(EntryBody(e)); strings.Contains(page, `class="extras"`) || strings.Contains(page, " as-") {
			t.Errorf("%s has something of a maker's entry", e.Name)
		}
	}
}

// TestFormSpeaksOfEveryKind: the button of each category holds the words that the script puts in the form, none
// is chosen before the maker chooses, and what stands there until then fits all of them.
func TestFormSpeaksOfEveryKind(t *testing.T) {
	add := addSection(t, Add{Takes: true})
	radios := add.find(func(n *node) bool { return n.attr["name"] == "kind" })
	if len(radios) != len(Kinds()) {
		t.Fatalf("the form has %d categories", len(radios))
	}
	for i, k := range Kinds() {
		r := radios[i].attr
		if _, checked := r["checked"]; checked || r["value"] != k.Word {
			t.Errorf("button %d is %v", i, r)
		}
		for name, want := range map[string]string{"object": k.Object, "sign": k.Sign(), "verb": k.Verb, "strip": k.Strip, "yours": k.Yours, "title": k.Title, "by": k.By, "cover": k.Cover, "line": k.Line,
			"made": k.Made, "where": k.Where, "pool": k.Pool, "trailer": k.Trailer.Label, "shop": k.Shop.Label} {
			if _, whole := r["data-whole"]; whole != k.Whole() {
				t.Errorf("%s: the form shows all of the picture: %v", k.Word, whole)
			}
			if r["data-"+name] != want {
				t.Errorf("%s: data-%s is %q, want %q", k.Word, name, r["data-"+name], want)
			}
		}
		if want := map[bool]string{false: "We may set your title on it."}[k.Whole()]; r["data-titled"] != want { // whoever sends a book's cover reads no such line
			t.Errorf("%s: of the title the form says %q, want %q", k.Word, r["data-titled"], want)
		}
	}
	js := read(t, "showcase-add.js")
	for _, n := range add.find(func(n *node) bool { return n.attr["data-says"] != "" }) {
		if _, ok := radios[0].attr["data-"+n.attr["data-says"]]; !ok {
			t.Errorf("the form asks a category for %q, which none has", n.attr["data-says"])
		}
	}
	const help = "Our community team can help you add your book, game, application or creative project." // it names them all
	text := squash(add.textContent())
	if strings.Count(text, help) != 1 {
		t.Errorf("the help beside the form lacks %q", help)
	}
	text = strings.Replace(text, help, "", 1)
	text = strings.ReplaceAll(text, "email app", "") // the maker's own, which the help opens
	for _, k := range Kinds() {
		text = strings.Replace(text, k.Choice, "", 1)
	}
	for where, s := range map[string]string{"the form": text, "the script": strings.Join(regexp.MustCompile(`"[A-Z][^"]*"`).FindAllString(js, -1), " ")} {
		if m := regexp.MustCompile(`(?i)[^.]*` + forGamesAlone.String() + `[^.]*`).FindString(s); m != "" {
			t.Errorf("%s says %q to every maker", where, m)
		}
	}
	for _, want := range []string{"Showcase your creation", "Your creation here", "Link to your creative project", "It stays on your own site, and we link to it.", "Create living worlds"} {
		if !strings.Contains(text, want) {
			t.Errorf("the form lacks %q", want)
		}
	}
}

// TestKeyNotice: the form makes a key too, so it shows the notice that the landing page shows, word for word.
func TestKeyNotice(t *testing.T) {
	const notice = "Your prompts are processed on a volunteer's own computer, whose owner can read them."
	for name, page := range map[string]string{"the landing page": served(t, "/"), "the form": addPage(Add{Takes: true})} {
		if n := strings.Count(page, notice); n != 1 {
			t.Errorf("%s has the notice %d times", name, n)
		}
	}
}

// TestKindsOnTheBoard: the board of a premiere says what a work of each category is before its maker's name, with
// its article. Nobody but the maker of a game or an app reads the word for one there.
func TestKindsOnTheBoard(t *testing.T) {
	want := map[string]string{"game": "A game by", "app": "An app by", "book": "A book by", "blog": "A publication by", "music": "Music by",
		"film": "A film by", "art": "An artwork by", "interactive": "An interactive experience by", "other": "A creative project by"}
	for _, k := range Kinds() {
		if got := k.Billed(); got != want[k.Word] {
			t.Errorf("%s: the board says %q, want %q", k.Word, got, want[k.Word])
		}
	}
	if len(want) != len(Kinds()) {
		t.Errorf("the site has %d categories, and the test knows %d", len(Kinds()), len(want))
	}
}
