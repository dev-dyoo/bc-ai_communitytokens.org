package gateway

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/past5/communitytokens.org/internal/store"
	"github.com/past5/communitytokens.org/web"
)

// TestCleanEntryKinds: each of the nine categories passes under its word. The two more links pass the checks
// of the main one, for the categories that have them, and a refusal names the link that it is about.
func TestCleanEntryKinds(t *testing.T) {
	t.Parallel()
	for _, k := range web.Kinds() {
		in := goodEntry()
		in.Kind = k.Word
		if got, err := cleanEntry(in); err != nil || got.Kind != k.Word || got.Trailer != "" || got.Shop != "" {
			t.Errorf("%s: %+v, %v", k.Word, got, err)
		}
		in.Trailer, in.Shop = " https://Video.Example.org/a ", "https://shop.example.org/b?c=1"
		got, err := cleanEntry(in)
		switch {
		case k.Trailer.Label != "" && k.Shop.Label != "":
			if err != nil || got.Trailer != "https://video.example.org/a" || got.Shop != "https://shop.example.org/b?c=1" {
				t.Errorf("%s with both links: %q and %q, %v", k.Word, got.Trailer, got.Shop, err)
			}
		case err == nil || !strings.HasPrefix(err.Error(), "trailer ") && !strings.HasPrefix(err.Error(), "shop "):
			t.Errorf("%s has a link that it has no place for: %v", k.Word, err)
		}
	}
	for _, c := range []struct{ link, want string }{
		{"http://video.example.org/", "must be a full web address that starts with https://"},
		{"https://ada@video.example.org/", "must not hold a login"},
		{"https://video.example.org:8443/", "must use a domain name without a port"},
		{"https://192.0.2.1/", "must use a public domain name"},
		{"https://video.example.org/a b", "must be in the form a browser copies it"},
		{"https://moss.communitytokens.org/", "must be on another site: this one is ours"},
		{"https://video.example.org/" + strings.Repeat("a", 300), "must be 300 characters or fewer"},
		{"javascript:alert(1)", "must be a full web address"},
	} {
		in := goodEntry()
		in.Kind, in.Trailer = "book", c.link
		if _, err := cleanEntry(in); err == nil || !strings.HasPrefix(err.Error(), "trailer "+c.want) {
			t.Errorf("a trailer at %q: %v, want %q", c.link, err, c.want)
		}
		in.Trailer, in.Shop = "", c.link
		if _, err := cleanEntry(in); err == nil || !strings.HasPrefix(err.Error(), "shop "+c.want) {
			t.Errorf("a shop at %q: %v, want %q", c.link, err, c.want)
		}
	}
	in := goodEntry()
	in.Kind = "hologram"
	if _, err := cleanEntry(in); err == nil || !strings.Contains(err.Error(), "game, app, book, blog, music, film, art, interactive, other") {
		t.Errorf("a category that there is none of: %v", err)
	}
}

// book is what an author sends.
func book(edit map[string]any) map[string]any {
	b := map[string]any{"kind": "book", "title": "The Salt Road", "line": "Two sisters walk to the sea.", "by": "Ada Moss", "address": "https://ada.example.org/salt-road", "made": "Ten winters.",
		"trailer": "https://video.example.org/salt", "shop": "https://books.example.com/salt", "pool": false, "paid": false}
	for k, v := range edit {
		b[k] = v
	}
	return b
}

// TestEntryOfAnAuthor: a book goes from the form to the shelf of books and to a page of its own, with its two
// links. Whoever sent it meets no word on the way that is for games or apps alone.
func TestEntryOfAnAuthor(t *testing.T) {
	t.Parallel()
	e := newShelfEnv(t)
	key := e.maker("ada")
	sent := e.send(key, book(nil))
	if sent.Kind != "book" || sent.Trailer != "https://video.example.org/salt" || sent.Shop != "https://books.example.com/salt" {
		t.Errorf("the author's own answer: %+v", sent)
	}
	e.mustAdmin("showcase-approve", sent.Revision, "--pool")
	if got := e.live(); len(got) != 1 || got[0].Kind != "book" || got[0].Trailer != sent.Trailer || got[0].Shop != sent.Shop {
		t.Errorf("the public list: %+v", got)
	}
	shelf := string(e.do("GET", "/showcase", nil).want(t, http.StatusOK).body)
	_, books, _ := strings.Cut(shelf, `id="stories"`)
	if !strings.Contains(books, `data-entry="the-salt-road" data-kind="book" data-shelf="books"`) || !strings.Contains(books, "Written with <br>community computers") {
		t.Error("the book stands away from the shelf of books, or its strip has other words")
	}
	page := string(e.do("GET", "/showcase/the-salt-road", nil).want(t, http.StatusOK).body)
	for _, want := range []string{"Book by <bdi>Ada Moss</bdi>", ">Read<span", "Watch the trailer<span", "Buy or read<span", "video.<wbr>example.<wbr>org", "books.<wbr>example.<wbr>com", "How it was written", "The back cover",
		`href="https://books.example.com/salt" target="_blank" rel="noopener noreferrer nofollow"`} {
		if !strings.Contains(page, want) {
			t.Errorf("the page of the book lacks %q", want)
		}
	}
	// A game has no place for a shop.
	if got := e.as(key, entryTestAddr, "POST", entriesPath, entryBody(t, map[string]any{"title": "Tide", "shop": "https://shop.example.org/"})).want(t, http.StatusBadRequest); !strings.Contains(string(got.body), "shop") {
		t.Errorf("a game with a shop: %s", got.body)
	}
}

// TestEntryOfAnAuthorIsText: whatever an author types is text on the shelf and on the page, and the two links
// stay links.
func TestEntryOfAnAuthorIsText(t *testing.T) {
	t.Parallel()
	e := newShelfEnv(t)
	const mark = `"><script>alert(1)</script>'`
	sent := e.send(e.maker("ada"), book(map[string]any{"name": "salt", "title": "Salt " + mark, "line": mark, "by": mark, "made": mark, "trailer": "https://video.example.org/'onclick='x?a=1&lt;b", "shop": "https://books.example.com/#javascript:alert(1)"}))
	e.mustAdmin("showcase-approve", sent.Revision, "--pool")
	for _, path := range []string{"/showcase", "/showcase/salt", "/"} {
		page := string(e.do("GET", path, nil).want(t, http.StatusOK).body)
		if strings.Contains(page, "<script>alert") || strings.Contains(page, mark) {
			t.Errorf("%s has the author's markup", path)
		}
		if !strings.Contains(page, "&lt;script&gt;alert(1)") {
			t.Errorf("%s lacks the author's words", path)
		}
	}
	page := string(e.do("GET", "/showcase/salt", nil).want(t, http.StatusOK).body)
	for _, want := range []string{`href="https://video.example.org/%27onclick=%27x?a=1&amp;lt;b" target="_blank" rel="noopener noreferrer nofollow"`, `href="https://books.example.com/#javascript:alert%281%29" target="_blank"`} {
		if !strings.Contains(page, want) {
			t.Errorf("the page lacks the link %s", want)
		}
	}
}

// TestEntryAnswersFitEveryMaker: what the gateway refuses, it refuses in words that fit a book as they fit a game.
func TestEntryAnswersFitEveryMaker(t *testing.T) {
	t.Parallel()
	e := newEntryEnv(t)
	key := e.maker("ada")
	for _, edit := range []map[string]any{{"title": ""}, {"title": "Box Fighters"}, {"line": ""}, {"by": ""}, {"by": "Community Tokens"}, {"address": "http://x.example.org/"}, {"address": "https://communitytokens.org/"},
		{"trailer": "x"}, {"shop": "x"}, {"name": "add"}, {"accept": false}, {"cover": ""}, {"title": "月"}} {
		e.clock.Advance(entryPruneEvery)
		msg := errMessage(t, string(e.as(key, entryTestAddr, "POST", entriesPath, entryBody(t, book(edit))).want(t, http.StatusBadRequest).body))
		for _, w := range strings.FieldsFunc(strings.ToLower(msg), func(r rune) bool { return r < 'a' || r > 'z' }) {
			if slices.Contains([]string{"game", "games", "app", "apps", "play", "box", "boxes"}, w) {
				t.Errorf("%v: an author reads %q", edit, msg)
			}
		}
	}
	e.gw.ShowcaseEntries = false
	if msg := string(e.as(key, entryTestAddr, "POST", entriesPath, entryBody(t, book(nil))).want(t, http.StatusNotFound).body); strings.Contains(msg, "game") || strings.Contains(msg, "app ") {
		t.Errorf("a gateway that takes none answers %s", msg)
	}
}

// TestAdminShowcaseKinds: the queue names the category and gives the two links in full, says what the maker
// ticked for the strip, and marks a category that this gateway has never heard. That one can be decided on
// like any other, and stands on the shelf as another creative project.
func TestAdminShowcaseKinds(t *testing.T) {
	t.Parallel()
	e := newShelfEnv(t)
	key := e.maker("ada")
	sent := e.send(key, book(map[string]any{"pool": true}))
	out := e.mustAdmin("showcase-queue")
	for _, want := range []string{sent.Revision + "  a new book\n", "\n  trailer  https://video.example.org/salt\n", "\n  shop     https://books.example.com/salt\n",
		"\n  strip    claimed: the maker ticked \"Community computers helped to write it\"\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("the queue lacks %q:\n%s", want, out)
		}
	}
	if out := e.mustAdmin("showcase-approve", sent.Revision); !strings.Contains(out, "once you have seen the calls, run showcase-approve "+sent.Revision+" --pool") {
		t.Errorf("the approval says %s", out)
	}
	e.change(key, sent.Name, book(nil))
	if out := e.mustAdmin("showcase-queue"); !strings.Contains(out, "  a change to a live book\n") {
		t.Errorf("the queue says\n%s", out)
	}

	row := store.ShowcaseEntry{Revision: "rev_new", Name: "ghost", KeyID: "key_ada", Kind: "holo\x1bgram", Title: "Ghost", Line: "x", Address: "https://x.example.org/", By: "Ada",
		Trailer: "https://x.example.org/\x1b[2J", Cover: []byte("x"), CoverType: "image/png", SentAt: e.clock.Now()}
	if err := e.st.SendShowcaseEntry(t.Context(), row, store.DefaultEntryLimits); err != nil {
		t.Fatal(err)
	}
	out = e.mustAdmin("showcase-queue")
	if !strings.Contains(out, "rev_new  a new creative project\n") || !strings.Contains(out, "\n  check    this gateway does not know the category \"hologram\"\n") || strings.Contains(out, "\x1b") {
		t.Errorf("the queue says\n%q", out)
	}
	e.mustAdmin("showcase-approve", "rev_new")
	if page := string(e.do("GET", "/showcase/ghost", nil).want(t, http.StatusOK).body); !strings.Contains(page, "Creative project by <bdi>Ada</bdi>") {
		t.Error("an unknown category has no page")
	}
}

// TestShowcaseCountsOnlyWhatItCounted: with the store down nobody has counted the makers' entries, so the tabs
// have no numbers. Before that the shelf of creative media counts our own film.
func TestShowcaseCountsOnlyWhatItCounted(t *testing.T) {
	t.Parallel()
	e := newShelfEnv(t)
	const media = `<b class="few">Media</b> <span>`
	if page := string(e.do("GET", "/showcase", nil).want(t, http.StatusOK).body); !strings.Contains(page, media+"1</span>") {
		t.Error("a counted shelf with our film alone does not say 1")
	}
	if err := e.st.Close(); err != nil {
		t.Fatal(err)
	}
	if page := string(e.do("GET", "/showcase", nil).want(t, http.StatusOK).body); !strings.Contains(page, media+"</span>") || !strings.Contains(page, `data-makers=""`) {
		t.Error("a shelf that nobody could count has a number")
	}
}
