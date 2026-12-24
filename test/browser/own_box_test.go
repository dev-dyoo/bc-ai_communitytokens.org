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

// performed writes n calls to name at at: chats of 300 tokens whose first word took ms and whose last
// came 3 s later, or, with ms 0, failures.
func performed(t *testing.T, s *site, name, model string, at time.Time, n, ms int) {
	t.Helper()
	for i := range n {
		queue, streamed, failed := 0, true, ms == 0
		u := store.Usage{ID: strings.Join([]string{name, model, strconv.Itoa(ms), strconv.FormatInt(at.Unix(), 10), strconv.Itoa(i)}, "-"),
			TS: at, Box: name, KeyID: "k" + strconv.Itoa(i%3), Model: model, Status: 200, DurationMS: ms, BoxFault: &failed}
		if failed {
			u.Status = 502
		} else {
			first, last, tokens := ms+i, ms+i+3000, 300
			u.CompletionTokens = &tokens
			u.Hops = store.Hops{QueueMS: &queue, FirstContentMS: &first, LastByteMS: &last, Streamed: &streamed}
		}
		if err := s.st.InsertUsage(t.Context(), u); err != nil {
			t.Fatal(err)
		}
	}
}

// TestOwnBoxWindows (#404, #408): the owner key opens both windows, with each model's score, what it
// is made of and its position, the history, and the hardware with what suits it and the attribution
// lines.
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
	for _, name := range []string{"sev", "apr", "bob", "cleo", "dan", "young"} {
		card.Hostname = "host-" + name
		keys[name] = enrollCardOverHTTP(t, s, name, "", card)
	}
	now := time.Now()
	performed(t, s, "sev", "qwen3.5:4b", now, 180, 850)
	performed(t, s, "sev", "qwen3.5:35b-a3b-instruct", now, 12, 4200)
	performed(t, s, "sev", "qwen3.5:35b-a3b-instruct", now, 8, 0)
	performed(t, s, "apr", "qwen3.5:4b", now, 180, 100)
	for _, name := range []string{"bob", "cleo", "dan"} {
		performed(t, s, name, "qwen3.5:4b", now, 20, 9000)
	}
	performed(t, s, "young", "qwen3.5:4b", now, 12, 1200)
	performed(t, s, "young", "qwen3.5:4b", now, 1, 0)
	keys["both"] = enrollCardOverHTTP(t, s, "both", "", proto.Card{Hostname: "host-both", Engine: proto.EngineInfo{Name: "Ollama"},
		Models: []proto.Model{{Name: "qwen3.5:9b"}}, Hardware: card.Hardware, Capabilities: []string{"chat", "speech"}})
	performed(t, s, "both", "qwen3.5:9b", now, 20, 9500)
	for i := range 3 {
		served, spoken := false, 300.0
		if err := s.st.InsertUsage(t.Context(), store.Usage{ID: "speech-" + strconv.Itoa(i), TS: now, Box: "both", KeyID: "k1", Model: "qwen3.5:9b", Status: 200, DurationMS: 2000,
			BoxFault: &served, Work: "speech", MediaKind: store.MediaKindSpeech, MediaUnit: store.MediaUnitCharacter, MediaQty: &spoken}); err != nil {
			t.Fatal(err)
		}
	}
	keys["embed"] = enrollCardOverHTTP(t, s, "embed", "", proto.Card{Hostname: "host-embed", Engine: proto.EngineInfo{Name: "Ollama"},
		Models: []proto.Model{{Name: "nomic-embed-text"}}, Hardware: card.Hardware, Capabilities: []string{"chat"}})
	keys["blank"] = enrollCardOverHTTP(t, s, "blank", "", proto.Card{Hostname: "host-blank", Engine: proto.EngineInfo{Name: "bridge"},
		Models: []proto.Model{{Name: "z-image-turbo"}}, Hardware: card.Hardware})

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
			hasNot := func(sel string, bad ...string) {
				t.Helper()
				got := p.text(sel)
				for _, b := range bad {
					if strings.Contains(got, b) {
						t.Errorf("%s holds %q: %s", sel, b, got)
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
			// 192 of 200 answered; 180 of 192 first words within 3 s. The second model left the card.
			has("#own-perf", "Apple M4 Max", "40 cores", "48 GB", "qwen3.5:4b: chat", "Position2nd of 6for chat", "180 of 180",
				"A standard answer4.0 s300 answer tokens", "Reliability96.0%96.0%", "Calls answered192192", "180 of 192 (93.7%)",
				"Half of first words came within0.94 s", "9 in 10 first words came within", "qwen3.5:35b-a3b-instruct",
				"A new box starts at 45", "With few new calls any score drifts back toward 45",
				"gets the calls the others have no room for", "A failed call counts too, also one that another box took over.")
			hasNot("#own-perf", "every free box keeps", "about", "percentile", "Median", "Pool turns", "NaN", "undefined", "null")
			hasNot("#own-hw", "keep-alive", "refresh catalog.json")
			has("#own-hw", "Usable for models", "estimated from the memory", "Ollama (Metal)", "ollama pull", "Fits with room to spare",
				"Source: Artificial Analysis (https://artificialanalysis.ai)", "do not represent the views or endorsement of Artificial Analysis",
				"reads the hardware each time it starts")
			if got, want := strings.Join(strings.Fields(p.text("#own-top-chat")), " "), "1st apr 2nd sev (your box) 3rd both 4th bob 4th cleo"; got != want {
				t.Errorf("the top boxes read %q, want %q: positions and names alone", got, want)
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
			p.wait("the window back with its figures", opened+` && document.querySelector("#own-perf").textContent.includes("2nd of 6")`, 5*time.Second)
			p.click("#own-perf-window .tb-close")
			p.click("#own-hw-window .tb-close")
			p.wait("closing both clears the page", cleared, 5*time.Second)
			if got := eval[string](p, "the focus and the taskbar", `document.activeElement.id + " " + document.querySelectorAll(".taskbar button").length`); got != "own-key 0" {
				t.Errorf("after closing both: focus and taskbar buttons %q, want own-key 0", got)
			}

			// The same with the key taken out of its field by hand, and with YourBox.exe closed: the page
			// brings that window back, with its message and the focus.
			enter(keys["sev"])
			p.wait("both windows with an empty field", opened, 10*time.Second)
			eval[string](p, "empty the key field", `document.querySelector("#own-key").value = ""`)
			p.click("#own-window .tb-close")
			p.click("#own-perf-window .tb-close")
			p.click("#own-hw-window .tb-close")
			p.wait("closing both clears the page again", cleared, 5*time.Second)
			if got := eval[string](p, "the focus and YourBox.exe", `document.activeElement.id + " " + document.querySelector("#own-window").hidden`); got != "own-key false" {
				t.Errorf("after closing all three: focus and YourBox.exe hidden %q, want own-key false", got)
			}
			has("#own-result", "the key and the figures are gone")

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
			has("#own-perf", "Position–New: 13 of 20 calls. 7 more show its position.", "12 of 13", "Calls answered1212", "12 of 12 (100.0%)")
			p.snap("below-the-line", "#own-perf-window")
			visit("both")
			enter(keys["both"])
			p.wait("the windows of a box with two kinds of work", opened, 10*time.Second)
			has("#own-perf", "qwen3.5:9b: chat", "20 of 20", "qwen3.5:9b: speech", "New: 3 of 20 calls. 17 more show its position.", "3 of 3",
				"A standard answer–300 characters of speech: it shows once 6 calls are timed", "qwen3.5:9b, chat", "qwen3.5:9b, speech")
			p.snap("two-kinds", "#own-perf-window")
			visit("embed")
			enter(keys["embed"])
			p.wait("the windows of an embedding box", opened, 10*time.Second)
			has("#own-perf", "nomic-embed-text", "The pool does not score this kind of model, so it has no position.")
			hasNot("#own-perf", "The score joins", "starts at 45")
			visit("blank")
			enter(keys["blank"])
			p.wait("the blank card's windows", opened, 10*time.Second)
			has("#own-perf", "Outside the pool: the box's card lists no kind of work, and z-image-turbo makes images.", "Update ct-agent", "own address")
			hasNot("#own-perf", "First word", "Top boxes", "apr")
			p.snap("outside", "#own-perf-window")
			eval[bool](p, "an old catalog", `(window.fetch = ((call) => async (url, init) => {
				const res = await call(url, init);
				if (!String(url).endsWith("/recommendations")) { return res; }
				const data = await res.json();
				data.catalog_warning = "Catalog snapshot is 31 days old; refresh catalog.json.";
				data.modalities_without_fit = ["videos"];
				data.modalities[0].top.score = 43.2;
				data.modalities[0].top.score_metric = "Artificial Analysis Intelligence Index";
				return new Response(JSON.stringify(data), { status: 200, headers: { "Content-Type": "application/json" } });
			})(window.fetch.bind(window)), true)`)
			p.click("#own-open")
			p.wait("the page's own words for an old catalog", `document.querySelector("#own-hw").textContent.includes("This model list is more than 30 days old")`, 10*time.Second)
			has("#own-hw", "The catalog has no model that fits this box for: Video.", "Score 43.2, Artificial Analysis Intelligence Index")
			hasNot("#own-hw", "refresh catalog.json")
			if got := eval[int](p, "stored keys", `localStorage.length + sessionStorage.length`); got != 0 {
				t.Errorf("the page stored %d entries", got)
			}
			p.finish(s)
		})
	}
}
