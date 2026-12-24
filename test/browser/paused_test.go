// How the pages show a box that is connected and takes no new work (#229), in headless Chrome. Only
// with CT_BROWSER=1:
//
//	CT_BROWSER=1 go test -v -count=1 -run Paused ./test/browser/
package browser

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/input"
	"github.com/chromedp/chromedp"
)

// backAt is how a page words the time a box is back, in the reader's own zone, which is the test's:
// with the date when that is another day.
func backAt(at time.Time) string {
	at = at.Local()
	if at.Format(time.DateOnly) == time.Now().Format(time.DateOnly) {
		return "back at " + at.Format("15:04")
	}
	return "back on " + at.Format(time.DateOnly) + " at " + at.Format("15:04")
}

// TestPausedOnPages: the dashboard's card and the hero pages say Paused and when the box is back, and
// the hero page offers no chat with it.
func TestPausedOnPages(t *testing.T) {
	if os.Getenv("CT_BROWSER") != "1" {
		t.Skip("set CT_BROWSER=1 to run the browser test: it starts headless Chrome")
	}
	soon, later := time.Now().Add(time.Hour), time.Now().Add(50*time.Hour)
	f := startFakeAPI(t)
	f.set([]standIn{{"box-serving", "Vancouver"}, {"box-soon", "Burnaby"}, {"box-later", "Surrey"}, {"box-unsaid", "Richmond"}}, nil)
	f.mu.Lock()
	f.cardSet = map[string]map[string]any{
		"box-soon":   {"status": "paused", "next_change": soon.UTC().Format(time.RFC3339)},
		"box-later":  {"status": "paused", "next_change": later.UTC().Format(time.RFC3339)},
		"box-unsaid": {"status": "paused", "next_change": nil},
	}
	f.mu.Unlock()
	back := map[string]string{"box-soon": "B" + backAt(soon)[1:], "box-later": "B" + backAt(later)[1:], "box-unsaid": ""}
	for _, vp := range []viewport{
		{name: "paused-1512x860", width: 1512, height: 860, scale: 1},
		{name: "paused-390x844", width: 390, height: 844, scale: 2, mobile: true},
	} {
		t.Run(vp.name, func(t *testing.T) {
			p := newTab(t, vp)
			p.name = "pages"
			p.do("open the dashboard", chromedp.Navigate(f.origin()+"/dashboard"))
			p.wait("the cards", `document.fonts.status === "loaded" && document.querySelectorAll("#cards .card").length === 4`, 10*time.Second)
			field := func(box, name string) string {
				return eval[string](p, box+"'s "+name, `document.querySelector('#box-`+box+` [data-f="`+name+`"]').textContent`)
			}
			if got := field("box-serving", "status"); got != "Online" {
				t.Errorf("the serving card says %q, want Online", got)
			}
			for box, b := range back {
				if b != "" {
					b += "."
				}
				if s, seen := field(box, "status"), field(box, "seen"); s != "Paused" || seen != b {
					t.Errorf("%s: the card says %q and %q, want Paused and %q", box, s, seen, b)
				}
				if got := eval[string](p, box+"'s state", `document.querySelector("#box-`+box+`").dataset.status`); got != "paused" {
					t.Errorf("%s: data-status %q, want paused", box, got)
				}
			}
			checkPage(t, p)
			checkFits(t, p)
			checkTextSizes(t, p)
			p.snap("card", "#box-box-later")

			p.do("open the hero directory", chromedp.Navigate(f.origin()+"/hero"))
			p.wait("the directory", `document.querySelectorAll(".hero-dir-item").length === 4`, 10*time.Second)
			if got := eval[string](p, "the pills", `[...document.querySelectorAll(".hero-dir-item .hero-pill")].map((e) => e.textContent).join(" ")`); got != "ONLINE PAUSED PAUSED PAUSED" {
				t.Errorf("the directory's pills say %q", got)
			}
			for box, b := range back {
				p.do("open "+box+"'s hero page", chromedp.Navigate(f.origin()+"/hero/"+box))
				p.wait(box+"'s hero page", `!document.querySelector("#hero-profile").hidden && document.querySelector("#hero-name").textContent === "`+box+`"`, 10*time.Second)
				if got := p.text("#hero-status"); got != "PAUSED" {
					t.Errorf("%s: the hero page says %q, want PAUSED", box, got)
				}
				if meta := p.text("#hero-meta"); b != "" && !strings.Contains(meta, b) || b == "" && strings.Contains(meta, "Back") {
					t.Errorf("%s: the hero page's line is %q, want %q in it", box, meta, b)
				}
				if !eval[bool](p, "the chat link hidden", `document.querySelector("#hero-chat-link").hidden`) {
					t.Errorf("%s: the hero page offers a chat with a paused box", box)
				}
			}
			if !eval[bool](p, "the hero page fits", `document.documentElement.scrollWidth <= innerWidth`) {
				t.Error("the hero page scrolls sideways")
			}
			p.snap("hero", "#hero-profile")
			p.finish(&site{port: f.port})
		})
	}
}

// statusSet answers a box host's status with fields of its own over the gateway's.
type statusSet struct {
	mu     sync.Mutex
	fields map[string]any
}

func (s *statusSet) put(fields map[string]any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.fields = fields
}

func (s *statusSet) wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		fields := s.fields
		s.mu.Unlock()
		if fields == nil || r.URL.Path != "/_/status" {
			next.ServeHTTP(w, r)
			return
		}
		rec := httptest.NewRecorder()
		next.ServeHTTP(rec, r)
		var body map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		maps.Copy(body, fields)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(body)
	})
}

// TestPausedChat: the messenger on a paused box says so and when it is back, and sends nothing; what
// was typed stays in the message box. It sends once the box serves again.
func TestPausedChat(t *testing.T) {
	if os.Getenv("CT_BROWSER") != "1" {
		t.Skip("set CT_BROWSER=1 to run the browser test: it starts headless Chrome")
	}
	h := &statusSet{}
	s := startChatSiteWith(t, h.wrap)
	eng, p := chatBoxHost(t, chatViewport{name: "paused-390x844", width: 390, height: 844, scale: 2, mobile: true}, s)
	const (
		plain = `.textContent.replace(/[\u2066-\u2069]/g, "")` // without the marks that isolate a box's name
		send  = `document.querySelector("#send").disabled`
	)
	back := time.Now().Add(50 * time.Hour)
	h.put(map[string]any{"status": "paused", "next_change": back.UTC().Format(time.RFC3339)})
	line := chatBox + " is paused, " + backAt(back)
	p.wait("the paused line and no send", `document.querySelector("#status")`+plain+` === "`+line+`" && `+send+` &&
		document.querySelector("#load").textContent === "" && document.querySelector("#contacts").dataset.status === "paused"`, 10*time.Second)
	before := len(eng.requests())
	p.typeInto("#message", "hello there")
	p.do("press Enter", enterKey())
	p.wait("the refusal in the chat", `[...document.querySelectorAll(".convo:not([hidden]) .system")].some((e) => e`+plain+`.includes("`+line+`"))`, 5*time.Second)
	if got := p.eval("the message box", `document.querySelector("#message").value`); got != "hello there" {
		t.Errorf("the message box holds %q, want what was typed", got)
	}
	if n := len(eng.requests()) - before; n != 0 {
		t.Errorf("%d calls reached the engine while the box was paused", n)
	}
	p.snap("chat", "")
	h.put(map[string]any{"status": "paused", "next_change": nil})
	p.wait("paused with no time", `document.querySelector("#status")`+plain+` === "`+chatBox+` is paused"`, 10*time.Second)
	h.put(nil)
	p.wait("the box serving, with send offered", `document.querySelector("#status").dataset.state === "online" && !`+send, 10*time.Second)
	p.do("press Enter again", enterKey())
	p.waitAnswered(1, 10*time.Second)
}

// enterKey presses Enter as a keyboard does: one event that carries its character, which a page's
// preventDefault holds back. chromedp.KeyEvent sends the character on its own, so it lands in the
// message box whatever the page does.
func enterKey() chromedp.Action[chromedp.Void] {
	return chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
		k := input.DispatchKeyEventParams{Type: input.DispatchKeyEventTypeKeyDown, Key: "Enter", Code: "Enter", WindowsVirtualKeyCode: 13, Text: "\r"}
		if _, err := cdp.Call(ctx, tg, input.DispatchKeyEvent, k); err != nil {
			return err
		}
		k.Type, k.Text = input.DispatchKeyEventTypeKeyUp, ""
		_, err := cdp.Call(ctx, tg, input.DispatchKeyEvent, k)
		return err
	})
}

// TestPausedChosenBox: on the site's messenger a chosen box that pauses says so and takes no
// message, and choosing the pool offers Send again.
func TestPausedChosenBox(t *testing.T) {
	if os.Getenv("CT_BROWSER") != "1" {
		t.Skip("set CT_BROWSER=1 to run the browser test: it starts headless Chrome")
	}
	f := startFakeAPI(t)
	f.set([]standIn{{"box-serving", "Vancouver"}, {"box-soon", "Burnaby"}}, nil)
	p := newTab(t, viewport{name: "paused-chosen", width: 1280, height: 900, scale: 1})
	choose := func(name string) {
		p.do("choose "+name, chromedp.Evaluate[chromedp.Void](`(() => {
			const s = document.querySelector("#box-pick"); s.value = "`+name+`"; s.dispatchEvent(new Event("change")); })()`))
	}
	const send = `document.querySelector("#send").disabled`
	p.do("open the messenger", chromedp.Navigate(f.origin()+"/messenger"))
	p.wait("the boxes", `document.querySelectorAll("#box-pick option").length === 3 && !`+send, 10*time.Second)
	choose("box-soon")
	p.wait("the chosen box", `document.querySelector("#contacts").dataset.status === "online" && document.querySelector("#box-pick").value === "box-soon" && !`+send, 5*time.Second)
	f.mu.Lock()
	f.cardSet = map[string]map[string]any{"box-soon": {"status": "paused", "next_change": nil}}
	f.mu.Unlock()
	p.wait("the chosen box paused", `document.querySelector("#status").textContent.includes("is paused") && `+send, 15*time.Second)
	choose("__pool__")
	p.wait("the pool, with Send offered", `document.querySelector("#status").dataset.state === "online" && !`+send, 5*time.Second)
}
