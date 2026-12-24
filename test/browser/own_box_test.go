// YourBox.exe on the hero profile in headless Chrome, against a running gateway: a box's owner key
// opens PerformanceRanking.exe and HardwareProfiler.exe. Only with CT_BROWSER=1:
//
//	CT_BROWSER=1 go test -v -count=1 -run OwnBox ./test/browser/
package browser

import (
	"net/http"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"

	"github.com/past5/communitytokens.org/internal/proto"
	"github.com/past5/communitytokens.org/internal/store"
)

// performed writes n calls to name at at: chats whose first word took ms, or, with ms 0, failures.
func performed(t *testing.T, s *site, name, model string, at time.Time, n, ms int) {
	t.Helper()
	for i := range n {
		queue, streamed, failed := 0, true, ms == 0
		u := store.Usage{ID: strings.Join([]string{name, model, strconv.Itoa(ms), strconv.FormatInt(at.Unix(), 10), strconv.Itoa(i)}, "-"),
			TS: at, Box: name, KeyID: "k" + strconv.Itoa(i%3), Model: model, Status: 200, DurationMS: ms, BoxFault: &failed}
		if failed {
			u.Status = 502
		} else {
			first := ms + i
			u.Hops = store.Hops{QueueMS: &queue, FirstContentMS: &first, Streamed: &streamed}
		}
		if err := s.st.InsertUsage(t.Context(), u); err != nil {
			t.Fatal(err)
		}
	}
}

// TestOwnBoxWindows (#404): the owner key opens both windows, with the rank, the figures, a line for
// each model and the pool's turns, and the hardware with what suits it and the attribution lines.
// Another box's key opens nothing. The windows take the focus, close to the taskbar and come back
// as the site's others do; closing both, Forget key and leaving the page each clear the key and the
// figures. A box short of the line shows its figures and what it lacks. It fits a phone.
func TestOwnBoxWindows(t *testing.T) {
	if os.Getenv("CT_BROWSER") != "1" {
		t.Skip("set CT_BROWSER=1 to run the browser test: it starts headless Chrome")
	}
	s := startSite(t)
	card := proto.Card{Hostname: "h", Engine: proto.EngineInfo{Name: "Ollama"}, Models: []proto.Model{{Name: "qwen3.5:4b"}},
		Hardware: proto.Hardware{Chip: "Apple M4 Max", MemoryGB: 48, GPU: "Apple M4 Max", GPUCores: 40, OS: "macOS 15.7.4", Arch: "arm64"}}
	keys := map[string]string{}
	for _, name := range []string{"sev", "apr", "bob", "young"} {
		card.Hostname = "host-" + name
		keys[name] = enrollCardOverHTTP(t, s, name, "", card)
	}
	now := time.Now()
	performed(t, s, "sev", "qwen3.5:4b", now, 180, 850)
	performed(t, s, "sev", "qwen3.5:35b-a3b-instruct", now, 12, 4200)
	performed(t, s, "sev", "qwen3.5:35b-a3b-instruct", now, 8, 0)
	performed(t, s, "apr", "qwen3.5:4b", now, 100, 500)
	performed(t, s, "bob", "qwen3.5:4b", now, 90, 500)
	performed(t, s, "bob", "qwen3.5:4b", now, 10, 0)
	performed(t, s, "young", "qwen3.5:4b", now, 62, 1200)

	const shut = `["#own-perf-window", "#own-hw-window"].every((q) => document.querySelector(q).hidden)`
	const cleared = shut + ` && document.querySelector("#own-key").value === "" && !document.querySelector("#own-perf").firstChild && !document.querySelector("#own-hw").firstChild`
	const opened = `["#own-perf-window", "#own-hw-window"].every((q) => !document.querySelector(q).hidden)`
	for _, vp := range []viewport{
		{name: "ownbox-1440x900", width: 1440, height: 900, scale: 1},
		{name: "ownbox-390x844", width: 390, height: 844, scale: 2, mobile: true},
	} {
		t.Run(vp.name, func(t *testing.T) {
			p := newTab(t, vp)
			p.expect("/api/boxes/sev/performance", http.StatusForbidden)
			visit := func(name string) {
				p.do("open the hero profile of "+name, chromedp.Navigate(s.origin+"/hero/"+name))
				p.wait("YourBox.exe", `!document.querySelector("#own-window").hidden`, 10*time.Second)
			}
			// enter types the key and presses Enter, as a keyboard user does.
			enter := func(key string) { p.typeInto("#own-key", key+kb.Enter) }
			has := func(sel string, want ...string) {
				t.Helper()
				got := strings.Join(strings.Fields(p.text(sel)), " ")
				for _, w := range want {
					if !strings.Contains(got, w) {
						t.Errorf("%s lacks %q: %s", sel, w, got)
					}
				}
			}
			visit("sev")
			if !eval[bool](p, "shut at first", cleared) {
				t.Error("a window or a key is there before anyone entered one")
			}
			enter(keys["apr"])
			p.wait("the refusal", `document.querySelector("#own-result").textContent === "That key does not open this box. Enter the owner key of sev."`, 5*time.Second)
			if !eval[bool](p, "shut after a refusal", shut) {
				t.Error("another box's key opened a window")
			}
			p.click("#own-forget")
			enter(keys["sev"])
			p.wait("both windows", opened, 10*time.Second)
			if got := eval[string](p, "the focus", `document.activeElement.id`); got != "own-perf-title" {
				t.Errorf("the focus is on %q, want PerformanceRanking.exe's title", got)
			}
			// 192 of 200 answered; 180 of 192 first words within 3 s.
			has("#own-perf", "Apple M4 Max", "40 cores", "48 GB", "2nd of 3", "Reliability96.0%96.0%", "Calls answered192192", "180 of 192 (93.7%)",
				"Last: 8 of 20 calls failed through the box", "Normal turns", "0.94 s")
			has("#own-hw", "Usable for models", "estimated from the memory", "Ollama (Metal)", "ollama pull", "Fits with room to spare",
				"Source: Artificial Analysis (https://artificialanalysis.ai)", "do not represent the views or endorsement of Artificial Analysis",
				"reads the hardware each time it starts")
			for _, other := range []string{"apr", "bob"} {
				if strings.Contains(p.text("main"), other) {
					t.Errorf("the page names %s", other)
				}
			}
			checkCode(t, p)
			if w := eval[int64](p, "layout width", `window.innerWidth`); w != vp.width {
				t.Errorf("the page lays out %d px wide on a %d px screen: something is too wide", w, vp.width)
			}
			p.snap("ranking", "#own-perf-window")
			p.snap("profiler", "#own-hw-window")
			p.snap("key", "#own-window")

			// Close goes to the taskbar and back; closing the second clears both.
			p.click("#own-perf-window .tb-close")
			p.click(".taskbar button")
			p.wait("the window back with its figures", opened+` && document.querySelector("#own-perf").textContent.includes("2nd of 3")`, 5*time.Second)
			p.click("#own-perf-window .tb-close")
			p.click("#own-hw-window .tb-close")
			p.wait("closing both clears the page", cleared, 5*time.Second)
			if got := eval[string](p, "the focus and the taskbar", `document.activeElement.id + " " + document.querySelectorAll(".taskbar button").length`); got != "own-key 0" {
				t.Errorf("after closing both: focus and taskbar buttons %q, want own-key 0", got)
			}

			enter(keys["sev"])
			p.wait("both windows again", opened, 10*time.Second)
			p.click("#own-forget")
			p.wait("Forget key clears the page", cleared, 5*time.Second)
			enter(keys["sev"])
			p.wait("both windows a third time", opened, 10*time.Second)
			if !eval[bool](p, "leaving clears the page", `(window.dispatchEvent(new PageTransitionEvent("pagehide")), `+cleared+`)`) {
				t.Error("leaving the page keeps the key or the figures")
			}

			visit("young")
			enter(keys["young"])
			p.wait("the young box's windows", opened, 10*time.Second)
			has("#own-perf", "To rank, the box needs 38 more counted calls.", "Calls answered6262", "100.0%", "62 of 62 (100.0%)")
			p.snap("below-the-line", "#own-perf-window")
			if got := eval[int](p, "stored keys", `localStorage.length + sessionStorage.length`); got != 0 {
				t.Errorf("the page stored %d entries", got)
			}
			p.finish(s)
		})
	}
}
