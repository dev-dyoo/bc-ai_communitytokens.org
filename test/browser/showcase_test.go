package browser

// The /showcase gallery in headless Chrome at desktop (1280x900) and mobile (375x812) viewports
// against a stub /api/showcase returning three community builds with multiple volunteer boxes and
// roles, served beside the embedded site files under the gateway's Content-Security-Policy.
//
//	CT_BROWSER=1 go test -v -count=1 -run TestShowcaseGallery ./test/browser/

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/chromedp"

	"github.com/past5/communitytokens.org/web"
)

const showcasePreviewCSP = "sandbox; default-src 'none'; img-src data:; media-src data:; style-src 'unsafe-inline'; " +
	"font-src 'none'; script-src 'none'; connect-src 'none'; base-uri 'none'; form-action 'none'; frame-ancestors 'self'"

func startShowcaseStub(t *testing.T) string {
	t.Helper()
	files := web.Handler()
	builds := []map[string]any{
		{
			"id":      "pnw-field-guide",
			"title":   "Pacific Northwest Field Guide",
			"summary": "Illustrated guide to coastal trees, intertidal life, and cedar trails compiled across community boxes.",
			"nodes": []map[string]any{
				{"box": "cedar-rig", "model": "qwen3:32b", "role": "code"},
				{"box": "harbour-gpu", "model": "flux-schnell", "role": "images"},
				{"box": "kits-studio", "model": "qwen2.5-vl:7b", "role": "vision+ocr (4"},
				{"box": "burnaby-lab", "model": "qwen3:14b", "role": "editing"},
			},
			"item_count":   48,
			"updated_at":   "2026-12-22T16:15:00Z",
			"preview_url":  "/api/showcase/pnw-field-guide/preview",
			"download_url": "/api/showcase/pnw-field-guide/download",
		},
		{
			"id":      "civic-transit-atlas",
			"title":   "Civic Transit Atlas",
			"summary": "Plain-language neighbourhood transit guide with accessible stop tables.",
			"nodes": []map[string]any{
				{"box": "cedar-rig", "model": "qwen3:32b", "role": "code"},
				{"box": "eastvan-mini", "model": "llama3.3:70b", "role": "research"},
			},
			"item_count":   19,
			"updated_at":   "2026-12-22T15:05:00Z",
			"preview_url":  "/api/showcase/civic-transit-atlas/preview",
			"download_url": "/api/showcase/civic-transit-atlas/download",
		},
		{
			"id":           "community-seed-swap",
			"title":        "Community Seed Swap Catalogue",
			"summary":      "Printable heirloom seed cards and seasonal planting calendar.",
			"code_box":     "surrey-node",
			"code_model":   "qwen3:8b",
			"image_box":    "harbour-gpu",
			"image_model":  "flux-schnell",
			"item_count":   33,
			"updated_at":   "2026-12-22T14:20:00Z",
			"preview_url":  "/api/showcase/community-seed-swap/preview",
			"download_url": "/api/showcase/community-seed-swap/download",
		},
	}
	// Totals across builds:
	// - builds: 3
	// - items: 48 + 19 + 33 = 100
	// - unique boxes: cedar-rig, harbour-gpu, kits-studio, burnaby-lab, eastvan-mini, surrey-node = 6
	payload, err := json.Marshal(builds)
	if err != nil {
		t.Fatal(err)
	}

	previewHTML := map[string]string{
		"pnw-field-guide":     "<!doctype html><html><body style=\"font-family:sans-serif;padding:16px\"><h1>Pacific Northwest Field Guide</h1><p>Sandboxed community preview.</p></body></html>",
		"civic-transit-atlas": "<!doctype html><html><body style=\"font-family:sans-serif;padding:16px\"><h1>Civic Transit Atlas</h1><p>Sandboxed community preview.</p></body></html>",
		"community-seed-swap": "<!doctype html><html><body style=\"font-family:sans-serif;padding:16px\"><h1>Community Seed Swap Catalogue</h1><p>Sandboxed community preview.</p></body></html>",
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/site", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"donate_url":""}`)
	})
	mux.HandleFunc("GET /api/showcase", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(payload)
	})
	mux.HandleFunc("GET /api/showcase/{id}/preview", func(w http.ResponseWriter, r *http.Request) {
		body, ok := previewHTML[r.PathValue("id")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Security-Policy", showcasePreviewCSP)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(body))
	})
	mux.HandleFunc("GET /api/showcase/{id}/download", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		body, ok := previewHTML[id]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Security-Policy", showcasePreviewCSP)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="`+id+`.html"`)
		_, _ = w.Write([]byte(body))
	})
	mux.Handle("/", files)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/api/showcase/") {
			w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self'; font-src 'self'; img-src 'self' data:; "+
				"connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		}
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func TestShowcaseGallery(t *testing.T) {
	if os.Getenv("CT_BROWSER") != "1" {
		t.Skip("set CT_BROWSER=1 to run the browser test: it starts headless Chrome")
	}
	origin := startShowcaseStub(t)

	t.Run("desktop-1280x900", func(t *testing.T) {
		vp := viewport{name: "showcase-1280x900", width: 1280, height: 900, scale: 1}
		p := newTab(t, vp)
		p.do("open /showcase", chromedp.Navigate(origin+"/showcase"))
		p.wait("showcase cards loaded", `document.fonts.status === "loaded" &&
			document.querySelectorAll("#showcase-list .showcase-card").length === 3 &&
			document.querySelector("#showcase-stats") &&
			!document.querySelector("#showcase-stats").hidden`, 10*time.Second)

		// Status line reports live builds without repeating the sandbox disclaimer.
		status := p.text("#showcase-status")
		if status != "Showing 3 live community builds" {
			t.Errorf("status = %q, want %q", status, "Showing 3 live community builds")
		}

		// Measured stats strip shows exact computed totals: 3 builds, 100 items, 6 unique boxes.
		statsText := p.text("#showcase-stats")
		for _, want := range []string{"3", "community builds", "100", "items produced", "6", "volunteer boxes credited"} {
			if !strings.Contains(statsText, want) {
				t.Errorf("#showcase-stats %q lacks %q", statsText, want)
			}
		}

		// Featured spotlight is full-width, remaining 2 cards sit side-by-side in .showcase-grid.
		var layout struct {
			FeaturedCount int     `json:"featuredCount"`
			GridCardCount int     `json:"gridCardCount"`
			FeaturedW     float64 `json:"featuredW"`
			ListW         float64 `json:"listW"`
			GridLeftTop   float64 `json:"gridLeftTop"`
			GridRightTop  float64 `json:"gridRightTop"`
			GridLeftRight float64 `json:"gridLeftRight"`
			GridRightLeft float64 `json:"gridRightLeft"`
			BadgeText     string  `json:"badgeText"`
			ImpactText    string  `json:"impactText"`
			SandboxHref   string  `json:"sandboxHref"`
			OpenDrawers   int     `json:"openDrawers"`
			Drawers       int     `json:"drawers"`
			Overflow      float64 `json:"overflow"`
			NormalizedOK  bool    `json:"normalizedOK"`
		}
		raw := eval[string](p, "desktop gallery geometry", `JSON.stringify((() => {
			const list = document.querySelector("#showcase-list");
			const feat = document.querySelector(".showcase-card.is-featured");
			const gridCards = [...document.querySelectorAll(".showcase-grid .showcase-card")];
			const fr = feat ? feat.getBoundingClientRect() : { width: 0 };
			const lr = list ? list.getBoundingClientRect() : { width: 0 };
			const g0 = gridCards[0] ? gridCards[0].getBoundingClientRect() : { top: 0, right: 0 };
			const g1 = gridCards[1] ? gridCards[1].getBoundingClientRect() : { top: 0, left: 0 };
			const badge = feat ? feat.querySelector(".showcase-featured-badge") : null;
			const impact = feat ? feat.querySelector(".showcase-impact") : null;
			const noteLink = document.querySelector(".showcase-sandbox-note a");
			const drawers = [...document.querySelectorAll("details.showcase-provenance-drawer")];
			return {
				featuredCount: document.querySelectorAll(".showcase-card.is-featured").length,
				gridCardCount: gridCards.length,
				featuredW: fr.width,
				listW: lr.width,
				gridLeftTop: g0.top,
				gridRightTop: g1.top,
				gridLeftRight: g0.right,
				gridRightLeft: g1.left,
				badgeText: badge ? badge.textContent.trim() : "",
				impactText: impact ? impact.textContent.trim() : "",
				sandboxHref: noteLink ? noteLink.getAttribute("href") : "",
				openDrawers: drawers.filter((d) => d.open).length,
				drawers: drawers.length,
				overflow: document.documentElement.scrollWidth - window.innerWidth,
				normalizedOK: !!impact && impact.textContent.includes("vision+ocr") && !impact.textContent.includes("vision+ocr (4"),
			};
		})())`)
		if err := json.Unmarshal([]byte(raw), &layout); err != nil {
			t.Fatal(err)
		}
		if layout.FeaturedCount != 1 || layout.GridCardCount != 2 {
			t.Errorf("card split: featured=%d grid=%d, want 1 and 2", layout.FeaturedCount, layout.GridCardCount)
		}
		if layout.FeaturedW < layout.ListW-2 {
			t.Errorf("featured card width %.1f is narrower than list %.1f", layout.FeaturedW, layout.ListW)
		}
		if diff := layout.GridLeftTop - layout.GridRightTop; diff < -2 || diff > 2 {
			t.Errorf("gallery cards are not side-by-side: top %.1f vs %.1f", layout.GridLeftTop, layout.GridRightTop)
		}
		if layout.GridRightLeft < layout.GridLeftRight-1 {
			t.Errorf("gallery card 2 left %.1f overlaps card 1 right %.1f", layout.GridRightLeft, layout.GridLeftRight)
		}
		if layout.BadgeText != "Featured build" {
			t.Errorf("featured badge = %q, want Featured build", layout.BadgeText)
		}
		if !layout.NormalizedOK {
			t.Errorf("truncated role was not normalized cleanly in impact strip: %q", layout.ImpactText)
		}
		if layout.SandboxHref != "/security" {
			t.Errorf("sandbox note link = %q, want /security", layout.SandboxHref)
		}
		if layout.Drawers != 3 || layout.OpenDrawers != 0 {
			t.Errorf("provenance drawers: total=%d open=%d, want 3 total and 0 open initially", layout.Drawers, layout.OpenDrawers)
		}
		if layout.Overflow > 0 {
			t.Errorf("desktop horizontal overflow %.0f px", layout.Overflow)
		}

		// Clicking the first provenance drawer summary expands it and reveals clickable /hero/<box> links.
		p.click(".showcase-card.is-featured details.showcase-provenance-drawer summary")
		p.wait("featured provenance drawer expanded", `document.querySelector(".showcase-card.is-featured details.showcase-provenance-drawer").open`, 5*time.Second)

		heroLinks := eval[[]string](p, "featured hero links", `[...document.querySelectorAll(".showcase-card.is-featured .showcase-provenance a")].map((a) => a.getAttribute("href"))`)
		wantHrefs := []string{"/hero/cedar-rig", "/hero/harbour-gpu", "/hero/kits-studio", "/hero/burnaby-lab"}
		if fmt.Sprint(heroLinks) != fmt.Sprint(wantHrefs) {
			t.Errorf("featured hero links = %v, want %v", heroLinks, wantHrefs)
		}

		checkPage(t, p)
		p.snap("desktop", "#showcase-window")
		assertNoBrowserIssues(t, p, origin)
	})

	t.Run("mobile-375x812", func(t *testing.T) {
		vp := viewport{name: "showcase-375x812", width: 375, height: 812, scale: 2, mobile: true}
		p := newTab(t, vp)
		p.do("open /showcase on mobile", chromedp.Navigate(origin+"/showcase"))
		p.wait("mobile showcase cards loaded", `document.fonts.status === "loaded" &&
			document.querySelectorAll("#showcase-list .showcase-card").length === 3`, 10*time.Second)

		var mobile struct {
			Overflow     float64  `json:"overflow"`
			PastRight    []string `json:"pastRight"`
			GridCols     string   `json:"gridCols"`
			Card0Bottom  float64  `json:"card0Bottom"`
			Card1Top     float64  `json:"card1Top"`
			ButtonsValid bool     `json:"buttonsValid"`
		}
		raw := eval[string](p, "mobile gallery geometry", `JSON.stringify((() => {
			const W = window.innerWidth;
			const past = [];
			for (const e of document.querySelectorAll("body *")) {
				const r = e.getBoundingClientRect();
				if (r.width > 0 && r.right > W + 1) {
					past.push(e.tagName.toLowerCase() + "." + (e.className || "") + " right=" + Math.round(r.right));
				}
			}
			const grid = document.querySelector(".showcase-grid");
			const gridCards = [...document.querySelectorAll(".showcase-grid .showcase-card")];
			const g0 = gridCards[0].getBoundingClientRect();
			const g1 = gridCards[1].getBoundingClientRect();
			const btns = [...document.querySelectorAll(".showcase-actions a.button")]; // two for each build, one for Box Fighters
			const buttonsValid = btns.length === 7 && btns.every((b) => {
				const r = b.getBoundingClientRect();
				return r.width > 40 && r.height >= 36 && r.left >= 0 && r.right <= W + 1;
			});
			return {
				overflow: document.documentElement.scrollWidth - W,
				pastRight: past.slice(0, 8),
				gridCols: getComputedStyle(grid).gridTemplateColumns,
				card0Bottom: g0.bottom,
				card1Top: g1.top,
				buttonsValid: buttonsValid,
			};
		})())`)
		if err := json.Unmarshal([]byte(raw), &mobile); err != nil {
			t.Fatal(err)
		}
		if mobile.Overflow > 0 {
			t.Errorf("mobile horizontal overflow: %.0f px", mobile.Overflow)
		}
		if len(mobile.PastRight) > 0 {
			t.Errorf("elements past right edge at 375 px: %q", mobile.PastRight)
		}
		if strings.Contains(strings.TrimSpace(mobile.GridCols), " ") {
			t.Errorf("mobile .showcase-grid has more than 1 column: %q", mobile.GridCols)
		}
		if mobile.Card1Top < mobile.Card0Bottom-1 {
			t.Errorf("mobile cards did not stack vertically: card 0 bottom %.1f, card 1 top %.1f", mobile.Card0Bottom, mobile.Card1Top)
		}
		if !mobile.ButtonsValid {
			t.Error("mobile action buttons are missing, too small, or clipped past the viewport")
		}

		checkPage(t, p)
		p.snap("mobile", "")
		assertNoBrowserIssues(t, p, origin)
	})
}

func assertNoBrowserIssues(t *testing.T, p *tab, origin string) {
	t.Helper()
	for _, v := range eval[[]string](p, "CSP violations", `window.__csp || []`) {
		t.Errorf("CSP violation: %s", v)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, u := range p.urls {
		if !strings.HasPrefix(u, origin) && !strings.HasPrefix(u, "data:") {
			t.Errorf("request to another site: %s", u)
		}
	}
	for _, pr := range p.problems {
		t.Error(pr)
	}
}
