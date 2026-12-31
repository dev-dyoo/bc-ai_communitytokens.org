package browser

import (
	"math/rand/v2"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/chromedp/chromedp"

	"github.com/past5/communitytokens.org/web"
)

// boardCase is what the board of a premiere says, with the sizes that the page gives the words.
type boardCase struct {
	Title, Billed, By, Sizes string
}

var premiereSizes = regexp.MustCompile(`<main id="main" class="night"([^>]*)>`)

// boardCases are titles and makers for the board: the ones that somebody once found cut, wide letters, and a few
// hundred out of common words in three scripts, up to the 60 letters that the form takes.
func boardCases() []boardCase {
	var out []boardCase
	add := func(title, by, kind string) {
		page := web.PremierePage(web.Premiere{Name: "game", Title: title, MadeBy: by, Line: "A line.", Kind: web.KindOf(kind), Address: "https://a.example/",
			Cover: "/for-a-test/game.png", CoverW: 720, CoverH: 960, Page: "/showcase/game", Self: "https://a.example/", Card: "https://a.example/"})
		out = append(out, boardCase{title, web.KindOf(kind).Billed(), by, string(premiereSizes.FindSubmatch(page)[1])})
	}
	for _, title := range []string{"Ёлка на Солнечногорской улице", "Little Misunderstandings Abroad", "Seven Characteristics Compared", "Our Extraordinary Day", "The Lighthouse That Hummed",
		"Moon Garden", "Mammoth Swim", "Swimming Mammoth Museums", "WWWWWW MMMMMM WWWWWW", "WWWW MMMMMMM", "Женщины Щукино", strings.Repeat("W", 60), strings.Repeat("Щ", 32)} {
		add(title, "Мария Соколова", "film")
		add(title, "Bartholomew Featherstonehaugh and the Night Ferry Collective", "interactive")
	}
	words := [][]string{
		strings.Fields("a I the of and in on to my our two last long night moon small garden winter window harbour letters wandering lighthouse whispers mushroom neighbour adventures orchestra photography constellation conversations extraordinary"),
		strings.Fields("и в на о мы я дом сад снег двор ёлка море река зима песня город письма девочка сказка фонари приключения путешествие женщина обыкновенный солнечногорский"),
		strings.Fields("ο η το και σε φως νύχτα φάρος κήπος θάλασσα φεγγάρι τραγούδι παραμύθι γειτονιά περιπέτειες φωτογραφία"),
	}
	kinds := []string{"game", "app", "book", "interactive", "film", "art", "music", "blog", "other"}
	r := rand.New(rand.NewPCG(481, 101)) //nolint:gosec // G404: the same words in each run
	phrase := func(from []string, most int) string {
		s := ""
		for {
			w := from[r.IntN(len(from))]
			if s != "" {
				w = s + " " + w
			}
			if len([]rune(w)) > most {
				return strings.ToUpper(string([]rune(s)[:1])) + string([]rune(s)[1:])
			}
			s = w
		}
	}
	for i := range 600 {
		from := words[i%len(words)]
		add(phrase(from, 16+r.IntN(45)), phrase(from, 16+r.IntN(45)), kinds[i%len(kinds)])
	}
	return out
}

// TestPremiereBoard: whatever the title and the maker, the whole of both stands on the board, the lit one and the dark one, from
// a small phone to a wide window. It fills one page with one pair after the other.
func TestPremiereBoard(t *testing.T) {
	skipWithoutBrowser(t)
	s := startPremieres(t)
	cases := boardCases()
	list := make([]string, len(cases))
	for i, c := range cases {
		list[i] = "[" + strings.Join([]string{jsString(c.Title), jsString(c.Billed), jsString(c.By), jsString(c.Sizes)}, ",") + "]"
	}
	fill := `(() => {
		const main = document.querySelector("main"), one = (sel) => document.querySelector(sel), out = [];
		const cut = (els) => {
			const f = one(".panel").getBoundingClientRect();
			let far = 0;
			for (const el of els) {
				const empty = parseFloat(getComputedStyle(el).fontSize) / 10, range = document.createRange(); // over the letters of a line, and below them
				const over = /[ЁЙ]|(?![A-ZА-ЯΑ-Ω])\p{Lu}/u.test(el.textContent) ? 0 : empty; // the dots of a capital stand there
				range.selectNodeContents(el);
				for (const r of range.getClientRects()) if (r.width > 1) far = Math.max(far, f.top - r.top - over, r.bottom - empty - f.bottom, f.left - r.left, r.right - f.right);
			}
			return far;
		};
		for (const [title, billed, by, sizes] of [` + strings.Join(list, ",") + `]) {
			for (const [, name, step] of sizes.matchAll(/data-(\w+)="(\d)"/g)) main.dataset[name] = step;
			one(".panel h1 bdi").textContent = title;
			one(".panel .by").firstChild.data = billed + " ";
			one(".panel .by bdi").textContent = by;
			one(".before span").textContent = billed;
			one(".before b bdi").textContent = by;
			const lit = cut([one(".panel h1"), one(".panel .by")]), dark = cut([one(".before span"), one(".before b")]);
			if (lit > 1 || dark > 1) out.push([title, billed, by].join(" | ") + sizes + ": " + lit.toFixed(1) + " px on the lit board, " + dark.toFixed(1) + " px on the dark one");
		}
		return out;
	})()`
	p := newTab(t, viewport{name: "premiere-board", width: 1440, height: 900, scale: 1})
	for _, size := range [][2]int64{{320, 568}, {360, 740}, {390, 844}, {430, 932}, {768, 1024}, {1024, 768}, {844, 390}, {1181, 760}, {1200, 700}, {1280, 591}, {1280, 720}, {1440, 900}, {1920, 1080}} {
		p.do("size", chromedp.EmulateViewport(size[0], size[1]))
		openShowcase(p, s.origin+"/for-a-test/game")
		cut := eval[[]string](p, "the words that leave the board", fill)
		if len(cut) > 0 {
			t.Errorf("%d by %d: %d of %d boards cut their words, such as\n%s", size[0], size[1], len(cut), len(cases), strings.Join(slices.Compact(cut)[:min(len(cut), 12)], "\n"))
		}
	}
	p.finish(s)
}
