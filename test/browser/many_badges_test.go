package browser

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/chromedp/chromedp"

	"github.com/past5/communitytokens.org/internal/badges"
	"github.com/past5/communitytokens.org/internal/store"
)

// cardBadges and rowBadges are how many badges a card and a leaderboard row show.
const cardBadges, rowBadges = 8, 6

// TestManyBadges: a box that holds every badge stays readable at 1920x1080 and 390x844. Its card on
// the dashboard, its row on the leaderboard and its card in the hero directory show the
// badges that come first in the show order, eight on a card and six on a row, in the order they
// were awarded, and say how many more there are; on the card and the row that is a link to the hero profile's badges. The hero profile
// shows every one. A box with few badges shows them all and no link.
//
//	CT_BROWSER=1 go test -v -count=1 -run TestManyBadges ./test/browser/
func TestManyBadges(t *testing.T) {
	if os.Getenv("CT_BROWSER") != "1" {
		t.Skip("set CT_BROWSER=1 to run the browser test: it starts headless Chrome")
	}
	s := badgeSite(t)
	for i, b := range badges.All() {
		source := store.SourceRule
		if b.Kind == badges.KindAdmin {
			source = store.SourceAdmin
		}
		if _, err := s.st.Award(t.Context(), store.Award{Box: box, Badge: b.ID, Source: source,
			AwardedAt: time.Date(2026, 12, 20, 18, i, 0, 0, time.UTC)}); err != nil {
			t.Fatal(err)
		}
	}
	held := awardIDs(t, s, box)
	if len(held) != len(badges.All()) {
		t.Fatalf("%s holds %d badges, want all %d", box, len(held), len(badges.All()))
	}
	few := func(room int) []string {
		first := slices.Clone(held)
		slices.SortFunc(first, func(a, b string) int { return badges.ShowOrder(a) - badges.ShowOrder(b) })
		return slices.DeleteFunc(slices.Clone(held), func(id string) bool { return !slices.Contains(first[:room], id) })
	}
	onCard, onRow := few(cardBadges), few(rowBadges)
	cardMore, rowMore := fmt.Sprintf("+%d more", len(held)-cardBadges), fmt.Sprintf("+%d", len(held)-rowBadges)
	studio := awardIDs(t, s, "studio")
	if len(studio) > rowBadges {
		t.Fatalf("studio holds %q, more than a row shows", studio)
	}

	for _, vp := range badgeViewports {
		vp.name = "many-badges-" + vp.name
		t.Run(vp.name, func(t *testing.T) {
			p := newTab(t, vp)
			p.name = "page"
			if dir := os.Getenv("CT_BADGES_SHOTS"); dir != "" {
				if err := os.MkdirAll(dir, 0o750); err != nil { //nolint:gosec // G703: dir is the operator's own CT_BADGES_SHOTS, a test setting
					t.Fatal(err)
				}
				p.dir = filepath.Clean(dir)
			}
			// row reads the badges in the element sel names: each one's id from its picture's file
			// name or its label, the words and address of what follows them, and whether any of it
			// runs past the element.
			row := func(what, sel string, wantIDs []string, wantMore, wantHref string) {
				t.Helper()
				var got struct {
					Labels     []string
					More, Href string
					Over       bool
				}
				raw := eval[string](p, what, `JSON.stringify((() => {
					const e = document.querySelector(`+jsString(sel)+`);
					const m = e.querySelector(".badge-more");
					const edge = e.getBoundingClientRect().right + 1;
					const name = (i) => i.alt || i.closest("a").getAttribute("aria-label").split(". ")[0];
					return { labels: [...e.querySelectorAll("img")].map(name), more: m ? m.textContent : "", href: (m && m.getAttribute("href")) || "",
						over: e.scrollWidth > e.clientWidth + 1 || [...e.children].some((c) => c.getBoundingClientRect().right > edge) };
				})())`)
				if err := json.Unmarshal([]byte(raw), &got); err != nil {
					t.Fatal(err)
				}
				var labels []string
				for _, id := range wantIDs {
					b, ok := badges.Get(id)
					if !ok {
						sticker, _ := badges.GetSticker(id)
						b.Label = sticker.Alt
					}
					labels = append(labels, b.Label)
				}
				if !slices.Equal(got.Labels, labels) || got.More != wantMore || got.Href != wantHref || got.Over {
					t.Errorf("%s shows %+v, want %q, then %q to %q, inside its box", what, got, labels, wantMore, wantHref)
				}
			}
			profile := "/hero/" + box + "#hero-badges-window"

			p.do("open the dashboard", chromedp.Navigate(s.origin+"/dashboard"))
			p.wait("the cards", `document.fonts.status === "loaded" && document.querySelectorAll("#box-`+box+` .badge-row img").length > 0 &&
				[...document.querySelectorAll(".badge-row img")].every((i) => i.complete && i.naturalWidth > 0)`, 10*time.Second)
			row("the card", "#box-"+box+" .badge-row", onCard, cardMore, profile)
			row("studio's card", "#box-studio .badge-row", studio, "", "")
			checkFits(t, p)
			p.snap("card", "#box-"+box)

			p.do("open the leaderboard", chromedp.Navigate(s.origin+"/leaderboard"))
			p.wait("the hall", `document.fonts.status === "loaded" && document.querySelectorAll("#hall-rows li img").length > 0 &&
				[...document.images].every((i) => i.complete)`, 10*time.Second)
			row("the leaderboard row", "#hall-rows li:first-child .lb-badges", onRow, rowMore, profile)
			row("studio's row", "#hall-rows li:nth-child(2) .lb-badges", studio, "", "")
			if hit := eval[string](p, "the shield's room", `(() => {
				const s = document.querySelector("#hall-rows li:first-child .lb-shield").getBoundingClientRect();
				const g = document.createRange();
				g.selectNodeContents(document.querySelector("#hall-rows li:first-child .lb-class"));
				return [...g.getClientRects()].some((r) => r.left < s.right && s.left < r.right && r.top < s.bottom && s.top < r.bottom)
					? "the class runs into the shield" : "";
			})()`); hit != "" {
				t.Error(hit)
			}
			checkTextSizes(t, p)
			p.snap("leaderboard", ".lb-hall")

			p.do("open the hero directory", chromedp.Navigate(s.origin+"/hero"))
			p.wait("the directory", `document.fonts.status === "loaded" && document.querySelectorAll(".hero-dir-card").length === 3 &&
				[...document.querySelectorAll(".hero-dir-badges img")].every((i) => i.complete)`, 10*time.Second)
			row("the directory card", `.hero-dir-card[href="/hero/`+box+`"] .hero-dir-badges`, append([]string{"modality-text"}, onCard...), cardMore, "")
			p.snap("directory", "#hero-window")

			// The row's link opens the profile at its badges, and every badge is there.
			p.do("open the leaderboard again", chromedp.Navigate(s.origin+"/leaderboard"))
			p.wait("the link", `document.querySelector("#hall-rows .badge-more") !== null`, 10*time.Second)
			p.click("#hall-rows .badge-more")
			p.wait("the profile's badges", `location.pathname === "/hero/`+box+`" && document.fonts.status === "loaded" &&
				document.querySelectorAll("#hero-badges-list .badge-entry").length === `+fmt.Sprint(len(held))+` &&
				Math.abs(document.querySelector("#hero-badges-window").getBoundingClientRect().top) < 60`, 10*time.Second)
			got := eval[[]string](p, "the profile", `[...document.querySelectorAll("#hero-badges-list .badge-entry")].map((e) => e.id.replace("held-", ""))`)
			if !slices.Equal(got, held) {
				t.Errorf("the profile shows %q, want %q", got, held)
			}
			p.snap("profile", "body")
			p.finish(s)
		})
	}
}
