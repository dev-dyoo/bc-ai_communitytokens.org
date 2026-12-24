package browser

// Badges on the dashboard's cards and in Recent Activity, and the /badges page, against a real
// gateway whose database already holds the records that earn them.
//
//	CT_BROWSER=1 go test -v -count=1 -run 'TestBadgeRow|TestBadgesPage' ./test/browser/

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	cdpbrowser "github.com/chromedp/cdproto/browser"
	"github.com/chromedp/chromedp"

	"github.com/past5/communitytokens.org/internal/badges"
	"github.com/past5/communitytokens.org/internal/gateway"
	"github.com/past5/communitytokens.org/internal/proto"
	"github.com/past5/communitytokens.org/internal/store"
)

// fileWidthJS defines fileWidth(src) in a page: the width of the image file at src in its own
// pixels, from a fresh Image with no srcset. An <img>'s naturalWidth is divided by the density
// its srcset chose, so it reads 88 for the 176-pixel 2x file.
const fileWidthJS = `const fileWidth = (src) => new Promise((done) => {
	const im = new Image();
	im.onload = () => done(im.naturalWidth);
	im.onerror = () => done(0);
	im.src = src;
});`

// badgeViewports are the projector and a phone, as the room sees the pages.
var badgeViewports = []viewport{
	{name: "1920x1080", width: 1920, height: 1080, scale: 1},
	{name: "390x844", width: 390, height: 844, scale: 2, mobile: true},
}

// badgeSite is a gateway over a database with history, as the demo's will hold it: sevslaptop,
// created on 9 December, has a card that reports a GPU, 25 hours online and 100 consumer calls,
// and the Foundation granted it two badges, so it holds seven; studio holds Genesis
// Member and Community Builder; garage, created after the Genesis deadline, holds none. The boxes
// are written straight into the store with fixed creation times, so the awards are the same on
// any day the test runs.
func badgeSite(t *testing.T) *site {
	t.Helper()
	s := startSite(t)
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	created := time.Date(2026, 12, 9, 18, 0, 0, 0, time.UTC) // 10:00 on 9 December in Vancouver
	cardJSON := func(gpu bool) string {
		c := proto.Card{Hostname: "studio-mbp", Hardware: proto.Hardware{Chip: "Apple M4 Pro", MemoryGB: 48, OS: "macOS 15.7.4", Arch: "arm64"},
			Engine: proto.EngineInfo{Name: "Ollama", Version: "0.40.21"}, Models: []proto.Model{{Name: model}}}
		if gpu {
			c.Hardware.GPU, c.Hardware.GPUCores = "Apple M4 Pro", 20
		}
		b, err := json.Marshal(c)
		must(err)
		return string(b)
	}
	for _, b := range []store.Box{
		{Name: box, DisplayName: "Studio laptop", Location: "Vancouver", OwnerKeyID: "owner-" + box, CardJSON: cardJSON(true), CreatedAt: created},
		{Name: "studio", OwnerKeyID: "owner-studio", CardJSON: cardJSON(false), CreatedAt: created},
		{Name: "garage", OwnerKeyID: "owner-garage", CardJSON: cardJSON(false), CreatedAt: time.Date(2027, 1, 2, 18, 0, 0, 0, time.UTC)},
	} {
		must(s.st.InsertBox(ctx, b))
	}
	id, err := s.st.OpenConnection(ctx, box, created.Add(time.Minute))
	must(err)
	must(s.st.CloseConnection(ctx, id, created.Add(25*time.Hour+time.Minute)))
	for i := range 100 {
		must(s.st.InsertUsage(ctx, store.Usage{ID: fmt.Sprintf("u%03d", i), TS: created.Add(2*time.Hour + time.Duration(i)*30*time.Second),
			Box: box, KeyID: "k-consumer", Model: model, DurationMS: 1500, Status: 200}))
	}
	s.hub.StartBadgeSweep(ctx)
	for deadline := time.Now().Add(10 * time.Second); len(awardIDs(t, s, box)) < 5 || len(awardIDs(t, s, "studio")) < 1; pause(ctx, 50*time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the start sweep awarded %q and %q", awardIDs(t, s, box), awardIDs(t, s, "studio"))
		}
	}
	for _, args := range [][]string{{"award", box, "eow-founder", "first producer"}, {"award", box, "community-builder"},
		{"award", "studio", "community-builder"}} {
		var out bytes.Buffer
		must(gateway.Admin(ctx, s.st, args, &out))
	}
	want := []string{"genesis-member", "compute-provider", "public-ai-supporter", "network-node", "gpu-contributor", "eow-founder", "community-builder"}
	if got := awardIDs(t, s, box); !slices.Equal(got, want) {
		t.Fatalf("%s holds %q, want %q", box, got, want)
	}
	return s
}

// awardIDs is the badges box holds, in award order.
func awardIDs(t *testing.T, s *site, name string) []string {
	t.Helper()
	as, err := s.st.Awards(t.Context(), name)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, a := range as {
		out = append(out, a.Badge)
	}
	return out
}

// TestBadgeRow: on the dashboard at 1920x1080 and 390x844, each card shows its box's badges in
// award order as 88x31 images, the 2x image on the phone's dense screen, drawn without smoothing.
// Each badge is a link to its entry on /badges, with the box named for the embed code, and its
// accessible name says the label, how the badge is earned and the day it was awarded. The rows
// wrap inside their cards with nothing running over; a card with no badges shows no row. Recent
// Activity says which box received which badge, and the dashboard's nav links to /badges.
func TestBadgeRow(t *testing.T) {
	if os.Getenv("CT_BROWSER") != "1" {
		t.Skip("set CT_BROWSER=1 to run the browser test: it starts headless Chrome")
	}
	s := badgeSite(t)
	for _, vp := range badgeViewports {
		vp.name = "badge-row-" + vp.name // screenshots badge-row-<size>-dash-NN-<step>.png
		t.Run(vp.name, func(t *testing.T) {
			d := newTab(t, vp)
			d.name = "dash"
			d.do("open the dashboard", chromedp.Navigate(s.origin+"/dashboard"))
			card := "#box-" + box
			d.wait("the badges on the cards", `document.fonts.status === "loaded" &&
				document.querySelectorAll("`+card+` .badge-row img").length === 7 &&
				[...document.querySelectorAll(".badge-row img")].every((i) => i.complete && i.naturalWidth > 0) &&
				document.querySelector("#dash-status").textContent.startsWith("Live")`, 10*time.Second)

			var row []struct {
				Href, Path, Hash, Box, Label, Title, Src, Alt string
				File, Width, Height                           float64
				Rendering                                     string
			}
			got := run(d, "the badge row", chromedp.Evaluate[string](`(async () => { `+fileWidthJS+` return JSON.stringify(await Promise.all(
				[...document.querySelectorAll("`+card+` .badge-row a")].map(async (a) => {
					const img = a.querySelector("img");
					const r = img.getBoundingClientRect();
					return { href: a.getAttribute("href"), path: a.pathname, hash: a.hash, box: new URLSearchParams(a.search).get("box"),
						label: a.getAttribute("aria-label"), title: a.title, src: img.currentSrc, alt: img.alt, file: await fileWidth(img.currentSrc),
						width: r.width, height: r.height, rendering: getComputedStyle(img).imageRendering };
				}))); })()`, chromedp.EvalAwaitPromise))
			if err := json.Unmarshal([]byte(got), &row); err != nil {
				t.Fatal(err)
			}
			as, err := s.st.Awards(t.Context(), box)
			if err != nil {
				t.Fatal(err)
			}
			if len(row) != len(as) {
				t.Fatalf("the card shows %d badges, want %d", len(row), len(as))
			}
			// One pixel of the image to each pixel of the screen: the 88x31 file at 1x, the 176x62
			// file on the phone's 2x screen.
			suffix, file := ".png", 88.0
			if vp.scale == 2 {
				suffix, file = "@2x.png", 176
			}
			for i, a := range as {
				b, _ := badges.Get(a.Badge)
				g := row[i]
				name := b.Label + ". " + b.HowEarned + " Awarded " + a.AwardedAt.In(time.Local).Format("2 January 2006") + "."
				if g.Path != "/badges" || g.Hash != "#"+b.ID || g.Box != box {
					t.Errorf("badge %d (%s) links to %q, want /badges?box=%s#%s", i, b.ID, g.Href, box, b.ID)
				}
				if g.Label != name || g.Title != name || g.Alt != "" {
					t.Errorf("badge %d is named %q (title %q, alt %q), want %q", i, g.Label, g.Title, g.Alt, name)
				}
				if !strings.HasSuffix(g.Src, "/img/badges/"+b.ID+suffix) || g.File != file {
					t.Errorf("badge %d shows %s, a file %v px wide, want %s%s at %v px", i, g.Src, g.File, b.ID, suffix, file)
				}
				if g.Width != 88 || g.Height != 31 || g.Rendering != "pixelated" {
					t.Errorf("badge %d drawn %vx%v with %s, want 88x31 pixelated", i, g.Width, g.Height, g.Rendering)
				}
			}

			// Every row wraps inside its card; nothing runs over the card's edge or makes it scroll.
			var fit struct {
				Problems []string
				Rows     int // the lines sevslaptop's badges take
				Shown    map[string]int
			}
			got = eval[string](d, "the rows' fit", `JSON.stringify((() => {
				const problems = [];
				const shown = {};
				for (const c of document.querySelectorAll(".card")) {
					const cr = c.getBoundingClientRect();
					const ul = c.querySelector(".badge-row");
					const fact = c.querySelector("[data-f=badges-fact]");
					shown[c.id] = fact.hidden ? 0 : ul.children.length;
					if (c.scrollWidth > c.clientWidth + 1) problems.push(c.id + " scrolls sideways");
					if (ul.scrollWidth > ul.clientWidth + 1) problems.push(c.id + "'s row is wider than its box");
					for (const img of ul.querySelectorAll("img")) {
						const r = img.getBoundingClientRect();
						if (r.left < cr.left - 0.5 || r.right > cr.right + 0.5) problems.push(c.id + ": " + img.currentSrc + " runs over the card");
					}
				}
				const tops = new Set([...document.querySelectorAll("`+card+` .badge-row img")].map((i) => Math.round(i.getBoundingClientRect().top)));
				return { problems: problems, rows: tops.size, shown: shown };
			})())`)
			if err := json.Unmarshal([]byte(got), &fit); err != nil {
				t.Fatal(err)
			}
			for _, pr := range fit.Problems {
				t.Errorf("%s: %s", vp.name, pr)
			}
			t.Logf("%s: sevslaptop's seven badges take %d lines", vp.name, fit.Rows)
			if vp.mobile && fit.Rows < 2 {
				t.Errorf("%s: seven badges on one line of a phone", vp.name)
			}
			if want := map[string]int{"box-" + box: 7, "box-studio": 2, "box-garage": 0}; fmt.Sprint(fit.Shown) != fmt.Sprint(want) {
				t.Errorf("badges shown per card %v, want %v", fit.Shown, want)
			}

			// Recent Activity, newest first: the Foundation's grants, then the GPU the sweep found.
			lines := eval[[]string](d, "recent activity", `[...document.querySelectorAll("#activity li")].map((li) => li.textContent)`)
			for i, want := range []string{"studio received the Community Builder badge", box + " received the Community Builder badge"} {
				if i >= len(lines) || !strings.HasSuffix(lines[i], want) {
					t.Errorf("Recent Activity reads %q, want line %d to end %q", lines, i+1, want)
				}
			}
			if href := eval[string](d, "the nav link", `document.querySelector('.dash-head nav a[href="/badges"]')?.textContent || ""`); href != "Badges" {
				t.Errorf("the dashboard's nav has no Badges link: %q", href)
			}
			checkPage(t, d)
			checkTextSizes(t, d)
			checkFits(t, d)
			if !vp.mobile {
				d.snap("screen", "")
			}
			d.snap("activity", "#activity-window")
			d.snap("card", card)
			d.snap("cards", "#compute-you-can-use")

			// A badge on the card opens its entry on /badges, with the box named in its embed code.
			d.click(card + ` .badge-row a[href$="#compute-provider"]`)
			d.wait("the badge's entry", `location.pathname === "/badges" && location.search === "?box=`+box+`" &&
				document.querySelector("#compute-provider.chosen") !== null &&
				document.querySelector("#embed-compute-provider").textContent.includes("/hero/`+box+`")`, 10*time.Second)
			d.finish(s)
		})
	}
}

// TestBadgesPage: /badges at 1920x1080 and 390x844, in the site's window style. It lists every
// badge from /api/badges with its image (2x, and 4x on the phone), label, kind and how it is
// earned, and the code that shows it on another site, which Copy copies. The code links to the
// verified hero profile of the box named in ?box= when the page is opened from a card, and has
// YOUR-BOX in its place otherwise; the entry named in the address is marked and scrolled to. The icon library
// follows by group, each master at four times its size and each mark at full size, with its description and id.
func TestBadgesPage(t *testing.T) {
	if os.Getenv("CT_BROWSER") != "1" {
		t.Skip("set CT_BROWSER=1 to run the browser test: it starts headless Chrome")
	}
	s := badgeSite(t)
	var lib []struct {
		ID        string `json:"id"`
		Label     string `json:"label"`
		Kind      string `json:"kind"`
		HowEarned string `json:"how_earned"`
		Picture   *struct {
			PNG, PNG2x, WebP, WebP2x string
			Width, Height            float64
			Alt                      string
		} `json:"picture"`
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, s.server+"/api/badges", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	err = json.NewDecoder(resp.Body).Decode(&lib)
	_ = resp.Body.Close()
	if err != nil || len(lib) != len(badges.All()) {
		t.Fatalf("/api/badges: %d badges, %v", len(lib), err)
	}
	var icons []struct{ ID, Group, Alt, Master string }
	raw, err := os.ReadFile(filepath.Join("..", "..", "web", "img", "icons", "icons.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &icons); err != nil {
		t.Fatal(err)
	}
	snippet := func(name, id, label string) string {
		return `<a href="` + s.origin + `/hero/` + name + `"><img src="` + s.origin + `/img/badges/` + id +
			`.png" width="88" height="31" alt="` + label + `"></a>`
	}
	kinds := map[string]string{badges.KindRule: "Rule badge", badges.KindAdmin: "Foundation badge"}

	for _, vp := range badgeViewports {
		vp.name = "badges-page-" + vp.name // screenshots badges-page-<size>-page-NN-<step>.png
		t.Run(vp.name, func(t *testing.T) {
			p := newTab(t, vp)
			p.name = "page"
			if dir := os.Getenv("CT_BADGES_SHOTS"); dir != "" {
				if err := os.MkdirAll(dir, 0o750); err != nil { //nolint:gosec // G703: dir is the operator's own CT_BADGES_SHOTS, a test setting
					t.Fatal(err)
				}
				p.dir = dir
			}
			p.do("open /badges", chromedp.Navigate(s.origin+"/badges"))
			ready := `document.fonts.status === "loaded" && document.querySelectorAll(".badge-entry").length === ` + fmt.Sprint(len(lib)) + ` &&
				document.querySelectorAll(".icon-list li").length === ` + fmt.Sprint(len(icons)) + ` &&
				[...document.querySelectorAll("main img")].every((i) => i.complete && i.naturalWidth > 0)`
			p.wait("the badges and icons", ready, 10*time.Second)

			var entries []struct {
				ID, Label, Kind, How, Code, Copy, Src string
				File, Width, Height                   float64
			}
			got := run(p, "the entries", chromedp.Evaluate[string](`(async () => { `+fileWidthJS+` return JSON.stringify(await Promise.all(
				[...document.querySelectorAll(".badge-entry")].map(async (e) => {
					const img = e.querySelector("img");
					const r = img.getBoundingClientRect();
					return { id: e.id, label: e.querySelector("h3").textContent, kind: e.querySelector(".badge-kind").textContent,
						how: e.querySelector(".badge-how").textContent, code: e.querySelector("code").textContent,
						copy: e.querySelector("button.copy").getAttribute("aria-label"), src: img.currentSrc, file: await fileWidth(img.currentSrc),
						width: r.width, height: r.height };
				}))); })()`, chromedp.EvalAwaitPromise))
			if err := json.Unmarshal([]byte(got), &entries); err != nil {
				t.Fatal(err)
			}
			// Shown at twice the badge's size: the 2x file at 1x, the 4x file on the phone's 2x screen.
			suffix, file := "@2x.png", 176.0
			if vp.scale == 2 {
				suffix, file = "@4x.png", 352
			}
			for i, b := range lib {
				if i >= len(entries) {
					break
				}
				g := entries[i]
				if g.ID != b.ID || g.Label != b.Label || g.Kind != kinds[b.Kind] || g.How != b.HowEarned {
					t.Errorf("entry %d reads %+v, want %s: %q, %q, %q", i, g, b.ID, b.Label, kinds[b.Kind], b.HowEarned)
				}
				if want := snippet("YOUR-BOX", b.ID, b.Label); g.Code != want {
					t.Errorf("%s's code %q, want %q", b.ID, g.Code, want)
				}
				if g.Copy != "Copy the code for "+b.Label {
					t.Errorf("%s's Copy is named %q", b.ID, g.Copy)
				}
				if !strings.HasSuffix(g.Src, "/img/badges/"+b.ID+suffix) || g.File != file || g.Width != 176 || g.Height != 62 {
					t.Errorf("%s shows %s (a file %v px wide) at %vx%v, want %s%s at 176x62", b.ID, g.Src, g.File, g.Width, g.Height, b.ID, suffix)
				}
			}
			checkArt(t, p, vp, lib2art(lib))
			if got := p.text("#embed-for"); got != "To show a badge on your own site, copy its code and put your box's name in place of YOUR-BOX. Each badge links to that box's verified hero profile." {
				t.Errorf("the line above the badges reads %q", got)
			}

			// The icon library, by group in the design's order, each master at 4x and each mark at full size, with its words.
			var groups []struct {
				Group string
				Icons []struct {
					Src, Caption, ID string
					Natural, Width   float64
				}
			}
			got = eval[string](p, "the icons", `JSON.stringify([...document.querySelectorAll(".icon-group")].map((g) => ({
				group: g.querySelector("h3").textContent,
				icons: [...g.querySelectorAll("li")].map((li) => {
					const img = li.querySelector("img");
					return { src: img.getAttribute("src"), caption: li.querySelector(".icon-alt").textContent,
						id: li.querySelector(".icon-id").textContent, natural: img.naturalWidth, width: img.getBoundingClientRect().width };
				}),
			})))`)
			if err := json.Unmarshal([]byte(got), &groups); err != nil {
				t.Fatal(err)
			}
			order := []string{"mascots", "compute", "servers", "network", "contribution", "status", "people", "data", "tools", "marks"}
			var want []string
			for _, g := range order {
				for _, ic := range icons {
					if ic.Group == g {
						src := ic.Master
						if g == "marks" {
							src = "/img/icons/" + ic.ID + "-96.png"
						}
						want = append(want, strings.ToUpper(g[:1])+g[1:]+" "+ic.ID+" "+src+" "+ic.Alt)
					}
				}
			}
			var shown []string
			for _, g := range groups {
				for _, ic := range g.Icons {
					shown = append(shown, g.Group+" "+ic.ID+" "+ic.Src+" "+ic.Caption)
					// A master shows at 4x; a mark shows its 96-pixel source (192 for dense screens) at 1x.
					natural := 24.0
					if g.Group == "Marks" {
						natural = 96
					}
					if ic.Natural != natural || ic.Width != 96 {
						t.Errorf("%s: a %v px picture drawn %v px wide, want %v at 96", ic.ID, ic.Natural, ic.Width, natural)
					}
				}
			}
			if !slices.Equal(shown, want) {
				t.Errorf("the icon library shows %q, want %q", shown, want)
			}
			if cur := eval[string](p, "the nav", `document.querySelector('nav a[aria-current="page"]')?.getAttribute("href") || ""`); cur != "/badges" {
				t.Errorf("the nav marks %q as this page", cur)
			}
			checkPage(t, p)
			checkTextSizes(t, p)
			checkCode(t, p)
			p.snap("top", "")
			p.snap("badges", "#badges-window")
			p.snap("foundation", "#group-admin")
			p.snap("icons", "#icons-window")

			// Copy copies the code as shown.
			for _, perm := range []string{"clipboard-read", "clipboard-write"} {
				if _, err := chromedp.CallBrowser(p.ctx, cdpbrowser.SetPermission, cdpbrowser.SetPermissionParams{
					Permission: &cdpbrowser.PermissionDescriptor{Name: perm}, Setting: cdpbrowser.PermissionSettingGranted, Origin: s.origin}); err != nil {
					t.Fatal(err)
				}
			}
			p.click("#genesis-member button.copy")
			p.wait("Copied", `document.querySelector("#genesis-member button.copy").textContent === "Copied"`, 5*time.Second)
			b, _ := badges.Get("genesis-member")
			if copied := run(p, "clipboard", chromedp.Evaluate[string](`navigator.clipboard.readText()`, chromedp.EvalAwaitPromise)); copied != snippet("YOUR-BOX", b.ID, b.Label) {
				t.Errorf("Copy copied %q", copied)
			}

			// Opened from a card: the codes link to that box's hero profile, and its badge's entry is marked
			// and at the top of the screen.
			p.do("open /badges from a card", chromedp.Navigate(s.origin+"/badges?box="+box+"#gpu-contributor"))
			p.wait("the marked entry", ready+` && document.querySelector("#gpu-contributor.chosen") !== null &&
				document.querySelectorAll(".badge-entry.chosen").length === 1 &&
				Math.abs(document.querySelector("#gpu-contributor").getBoundingClientRect().top) < 60`, 10*time.Second)
			gpu, _ := badges.Get("gpu-contributor")
			if code := p.text("#embed-gpu-contributor"); code != snippet(box, gpu.ID, gpu.Label) {
				t.Errorf("the code from a card %q, want %q", code, snippet(box, gpu.ID, gpu.Label))
			}
			if got := p.text("#embed-for"); got != "Each code links to the verified hero profile of "+box+". Open "+box+" hero profile" {
				t.Errorf("the line above the badges from a card reads %q", got)
			}
			if href := eval[string](p, "the hero profile link", `document.querySelector("#embed-for a")?.getAttribute("href") || ""`); href != "/hero/"+box {
				t.Errorf("the hero profile link points to %q, want /hero/%s", href, box)
			}
			p.snap("from-a-card", "")
			// A name that is not a box name leaves the placeholder.
			p.do("open /badges with a bad name", chromedp.Navigate(s.origin+"/badges?box=Not%20a%20box%22%3E"))
			p.wait("the badges", ready, 10*time.Second)
			if code := p.text("#embed-gpu-contributor"); code != snippet("YOUR-BOX", gpu.ID, gpu.Label) {
				t.Errorf("the code with a bad name %q", code)
			}
			// The code's link reaches the box's verified hero profile.
			p.do("follow a code's link", chromedp.Navigate(s.origin+"/hero/"+box))
			p.wait("the hero profile", `!document.querySelector("#hero-profile").hidden &&
				document.querySelector("#hero-name").textContent.trim() === "Studio laptop"`, 10*time.Second)
			p.do("back to /badges", chromedp.Navigate(s.origin+"/badges"))
			p.wait("the badges", ready, 10*time.Second)
			p.snap("page-full", "body")
			p.finish(s)
		})
	}
}

// artWant is a badge's picture as /api/badges gives it.
type artWant struct {
	ID, Alt, PNG, PNG2x, WebP, WebP2x string
	Width, Height                     float64
}

// lib2art lists the badges that have a picture.
func lib2art(lib []struct {
	ID        string `json:"id"`
	Label     string `json:"label"`
	Kind      string `json:"kind"`
	HowEarned string `json:"how_earned"`
	Picture   *struct {
		PNG, PNG2x, WebP, WebP2x string
		Width, Height            float64
		Alt                      string
	} `json:"picture"`
}) []artWant {
	var out []artWant
	for _, b := range lib {
		if b.Picture != nil {
			out = append(out, artWant{b.ID, b.Picture.Alt, b.Picture.PNG, b.Picture.PNG2x, b.Picture.WebP, b.Picture.WebP2x, b.Picture.Width, b.Picture.Height})
		}
	}
	return out
}

// checkArt: on /badges each badge with supplied art shows its picture beside its row, at the size
// the manifest gives, from the WebP file at the screen's density, with the badge's words as alt
// text; the other rows show none; and the EoW emblem heads the Foundation badges group, 120 px wide
// with the alt text "EoW", before the group's first row. Nothing runs past the screen.
func checkArt(t *testing.T, p *tab, vp viewport, want []artWant) {
	t.Helper()
	if len(want) != 2 {
		t.Fatalf("%d badges carry a picture, want EoW Founder and EoW Member", len(want))
	}
	type shown struct {
		Alt, Src          string
		File, W, H, Right float64
	}
	var got map[string]shown
	raw := run(p, "the pictures", chromedp.Evaluate[string](`(async () => { `+fileWidthJS+` const out = {};
		for (const e of document.querySelectorAll(".badge-entry")) {
			const img = e.querySelector("img.badge-art");
			if (img) {
				const r = img.getBoundingClientRect();
				out[e.id] = { alt: img.alt, src: img.currentSrc, file: await fileWidth(img.currentSrc), w: r.width, h: r.height, right: r.right };
			}
		}
		return JSON.stringify(out); })()`, chromedp.EvalAwaitPromise))
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatal(err)
	}
	suffix := ""
	if vp.scale == 2 {
		suffix = "@2x"
	}
	if len(got) != len(want) {
		t.Errorf("%d rows show a picture, want %d: %v", len(got), len(want), got)
	}
	for _, w := range want {
		g, ok := got[w.ID]
		if !ok {
			t.Errorf("%s shows no picture", w.ID)
			continue
		}
		file := strings.TrimSuffix(w.WebP, ".webp") + suffix + ".webp"
		if g.Alt != w.Alt || !strings.HasSuffix(g.Src, file) || g.File != w.Width*float64(vp.scale) || g.W != w.Width || g.H != w.Height || g.Right > float64(vp.width) {
			t.Errorf("%s shows %+v, want alt %q from %s, %v px wide at %vx%v", w.ID, g, w.Alt, file, w.Width*float64(vp.scale), w.Width, w.Height)
		}
	}
	emblem := eval[string](p, "the emblem", `(() => { const g = document.getElementById("group-admin"); const i = g && g.querySelector("img.group-emblem");
		if (!i) { return "none"; }
		const r = i.getBoundingClientRect(), first = g.querySelector(".badge-entry");
		return [i.alt, i.complete && i.naturalWidth > 0, r.width, r.height, i.currentSrc.split("/").pop(),
			!!(i.compareDocumentPosition(first) & Node.DOCUMENT_POSITION_FOLLOWING), g.querySelector("h3").textContent].join("|"); })()`)
	file := "eow-emblem.webp"
	if vp.scale == 2 {
		file = "eow-emblem@2x.webp"
	}
	if wantE := "EoW|true|120|130|" + file + "|true|Foundation badges"; emblem != wantE {
		t.Errorf("the Foundation group's emblem reads %q, want %q", emblem, wantE)
	}
	if n := eval[int](p, "the emblems", `document.querySelectorAll("img.group-emblem").length`); n != 1 {
		t.Errorf("%d emblems on the page, want 1", n)
	}
}
