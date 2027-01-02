package browser

// What a review of the messenger found out of reach or without an answer: the Options over a full window, a low
// screen, rooms on a phone, a wrong key, a message before the start, computers that do not chat, and a gateway that is
// away. Only with CT_BROWSER=1:
//
//	CT_BROWSER=1 go test -count=1 -run 'TestMessengerReach' ./test/browser/

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/chromedp"
	"github.com/past5/communitytokens.org/internal/agent"
	"github.com/past5/communitytokens.org/internal/gateway"
)

// runOneBox enrolls one computer on s and runs it until the test ends.
func runOneBox(t *testing.T, s *chatSite) {
	t.Helper()
	env := chatEnroll(t, s, startChatEngine(t).url, &chatBuffer{})
	ctx, stop := context.WithCancel(context.Background())
	ran := make(chan struct{})
	go func() {
		defer close(ran)
		if err := agent.Run(ctx, env); err != nil {
			t.Errorf("run: %v", err)
		}
	}()
	t.Cleanup(func() {
		stop()
		<-ran
	})
}

// startKeyed opens the messenger of s and presses the start.
func (p *chatTab) startKeyed(s *chatSite) {
	p.t.Helper()
	p.open(s.origin + "/messenger")
	p.wait("the messenger", chatConnected, 15*time.Second)
	p.click("#quick-start-btn")
	p.wait("a key", `document.querySelector("#quick-start").hidden`, 10*time.Second)
}

func (p *chatTab) height(sel string) float64 {
	p.t.Helper()
	return chatRun(p, "the height of "+sel, chromedp.Evaluate[float64](`document.querySelector("`+sel+`").getBoundingClientRect().height`))
}

const jsFocusID = `document.activeElement.id`

// TestMessengerReachFullWindow: the Options answer while the Chat window fills the screen, whichever way they opened.
func TestMessengerReachFullWindow(t *testing.T) {
	skipWithoutBrowser(t)
	s, p := startAnsweringSite(t, chatViewport{name: "reach-full", width: 1366, height: 768, scale: 1})
	p.startKeyed(s)
	p.click("#chat > .titlebar .tb-max")
	p.wait("the full window", `document.querySelector("#chat").classList.contains("is-max")`, 5*time.Second)
	for _, way := range []string{"/persona", "the badge"} {
		if way == "/persona" {
			p.send("/persona", false)
		} else {
			p.click("#identity-badge")
		}
		p.wait("the Options by "+way, `document.querySelector("#options-panel").matches(":modal")`, 5*time.Second)
		if !p.check("whether it answers", `document.querySelector("#options-panel").closest("[inert]") === null`) {
			t.Fatalf("the Options, opened by %s over the full window, take no press", way)
		}
		if way == "/persona" {
			p.typeInto("#assistant-name", "Moss")
		}
		p.click("#options-ok")
		p.wait("the Options away", `!document.querySelector("#options-panel").open`, 5*time.Second)
	}
	p.finish()
}

// TestMessengerReachLowScreen: on a phone held sideways and on a laptop with zoom the assistants, the box, the model, the
// key and the taskbar stay in reach. The taskbar goes away for a phone's keyboard alone.
func TestMessengerReachLowScreen(t *testing.T) {
	skipWithoutBrowser(t)
	for _, vp := range []chatViewport{
		{name: "reach-1093x500", width: 1093, height: 500, scale: 1},
		{name: "reach-1440x480", width: 1440, height: 480, scale: 1},
		{name: "reach-683x384", width: 683, height: 384, scale: 2}, // 1366x768 at 200 %
		{name: "reach-844x390", width: 844, height: 390, scale: 2, mobile: true},
		{name: "reach-667x375", width: 667, height: 375, scale: 2, mobile: true},
		{name: "reach-915x412", width: 915, height: 412, scale: 2, mobile: true},
	} {
		t.Run(vp.name, func(t *testing.T) {
			s, p := startAnsweringSite(t, vp)
			p.startKeyed(s)
			p.snap("low", "")
			p.reach("with a key", ".task .start", `.task a[href="#toolbar"]`, `.task a[href="#options-panel"]`, `.task a[href="#about"]`,
				"#clear", "#message", "#send", `.contact[data-preset="creative"]`, `.contact[data-preset="coding"]`, `.contact[data-preset="group"]`)
			if h := p.height("#transcript"); h < 80 {
				t.Errorf("the conversation is %.0f px high", h)
			}
			if t.Failed() {
				return // a press on what is out of reach waits for minutes
			}
			p.click(`.task a[href="#toolbar"]`)
			p.wait("the sheet", `document.querySelector("#toolbar").checkVisibility()`, 5*time.Second)
			p.snap("low-sheet", "")
			p.reach("on the sheet", "#box-pick", "#model-pick", "#key-forget", "#toolbar-close")
			p.click("#toolbar-close")
			p.click(`.contact[data-preset="coding"]`)
			if got := p.text("#chat-name"); got != "Coding Assistant" {
				t.Errorf("a press on an assistant gives %q", got)
			}
			p.finish()
		})
	}
	t.Run("a phone's keyboard", func(t *testing.T) {
		s, p := startAnsweringSite(t, chatViewport{name: "reach-keys", width: 390, height: 420, scale: 2, mobile: true})
		p.startKeyed(s)
		p.snap("keyboard", "")
		p.reach("while one types", "#message", "#send")
		if p.check("the taskbar", `document.querySelector(".task").checkVisibility()`) {
			t.Error("the taskbar takes room from the conversation while the keyboard is open")
		}
		if h := p.height("#transcript"); h < 110 {
			t.Errorf("the conversation is %.0f px high", h)
		}
		p.finish()
	})
}

// TestMessengerReachRoom: in an open room on a phone the field, Send and the room's own buttons are in reach, while the
// keyboard is open too, and the conversation keeps room. Before that the ways into a room are in reach.
func TestMessengerReachRoom(t *testing.T) {
	skipWithoutBrowser(t)
	for _, size := range []struct {
		w, h int64
		talk float64
	}{{360, 640, 110}, {390, 664, 110}, {390, 574, 60}, {390, 540, 60}, {412, 520, 40}, {360, 512, 40}} {
		vp := chatViewport{name: fmt.Sprintf("reach-room-%dx%d", size.w, size.h), width: size.w, height: size.h, scale: 2, mobile: true}
		t.Run(vp.name, func(t *testing.T) {
			s, p := startAnsweringSite(t, vp)
			p.startKeyed(s)
			p.click(`.contact[data-preset="group"]`)
			p.wait("the room bar", `document.querySelector("#room-bar").checkVisibility()`, 5*time.Second)
			p.snap("room-before", "")
			p.reach("before a room", "#room-handle", "#room-new", "#room-code-in", "#room-join", ".task .start")
			p.click("#room-new")
			p.wait("the room", `document.querySelector("#room-code-badge").textContent !== "" && document.querySelector("#room-meta").textContent.startsWith("Connected live")`, 10*time.Second)
			p.snap("room", "")
			p.reach("in a room", "#message", "#send", "#advanced-toggle", "#room-handle", "#room-copy", "#room-leave", ".task .start")
			if h := p.height("#transcript"); h < size.talk {
				t.Errorf("the conversation is %.0f px high, want %.0f", h, size.talk)
			}
			if t.Failed() {
				return
			}
			p.send("hello room", true)
			p.wait("my line", `document.querySelector(".convo:not([hidden]) .line.you") !== null`, 10*time.Second)
			p.click("#room-leave")
			p.wait("the way out", `!document.querySelector("#room-join-controls").hidden`, 5*time.Second)
			p.finish()
		})
	}
}

// TestMessengerReachKeyWords: a wrong key is answered where it was typed, Done without a key leads back to the start, a
// link with a broken key says what to do, and a key that somebody forgets leaves the focus on the start.
func TestMessengerReachKeyWords(t *testing.T) {
	skipWithoutBrowser(t)
	for _, vp := range []chatViewport{
		{name: "reach-key-360", width: 360, height: 640, scale: 2, mobile: true},
		{name: "reach-key-1366", width: 1366, height: 768, scale: 1},
	} {
		t.Run(vp.name, func(t *testing.T) {
			s, p := startAnsweringSite(t, vp)
			p.open(s.origin + "/messenger")
			p.wait("the messenger", chatConnected, 15*time.Second)
			p.click("#quick-start-paste")
			p.typeInto("#key", "ctk_wrong")
			p.click("#key-use")
			p.wait("the answer", `document.querySelector("#key-note").textContent.startsWith("A key starts with ctk_")`, 5*time.Second)
			p.snap("wrong-key", "")
			p.reach("after a wrong key", "#key-note", "#key", "#key-use")
			if vp.mobile {
				p.click("#toolbar-close")
			} else {
				p.click("#key-cancel")
			}
			p.wait("the start again", `document.querySelector("#quick-start-btn").checkVisibility() && document.querySelector("#key-note").textContent === ""`, 5*time.Second)
			if got := p.eval("the focus", jsFocusID); got != "quick-start-btn" {
				t.Errorf("back at the start the focus is on %q", got)
			}
			p.reach("back at the start", "#quick-start-btn", "#quick-start-paste")

			p.open("about:blank")
			p.open(s.origin + "/messenger#k=ctk_broken")
			p.wait("the word on the link", `document.querySelector("#key-note").textContent === "The link held no usable key. Press Accept & Start Chatting, or paste another key."`, 15*time.Second)
			p.reach("after a broken link", "#quick-start-btn", "#quick-start-paste", "#key-note")

			var k struct {
				Key string `json:"key"`
			}
			chatPost(t, s, "/api/keys", map[string]any{"accept": true, "label": "reach"}, nil, &k)
			p.open("about:blank")
			p.open(s.origin + "/messenger#k=" + k.Key)
			p.wait("the messenger", chatConnected, 15*time.Second)
			if vp.mobile {
				p.click(`.task a[href="#toolbar"]`)
			}
			p.click("#key-forget")
			p.wait("the start", `document.querySelector("#quick-start-btn").checkVisibility()`, 5*time.Second)
			if got := p.eval("the focus", jsFocusID); got != "quick-start-btn" {
				t.Errorf("after Forget key the focus is on %q", got)
			}
			p.reach("after Forget key", "#quick-start-btn")
			p.finish()
		})
	}
}

// TestMessengerReachBeforeStart: whoever writes before the start is led to its card, and the words stay in the field. The Enter that sent them
// accepts nothing.
func TestMessengerReachBeforeStart(t *testing.T) {
	skipWithoutBrowser(t)
	s, p := startAnsweringSite(t, chatViewport{name: "reach-early", width: 1366, height: 768, scale: 1})
	p.open(s.origin + "/messenger")
	p.wait("the messenger", chatConnected, 15*time.Second)
	p.send("Hello there", false)
	p.wait("what comes first", `document.querySelector("#key-note").textContent === "Press Accept & Start Chatting first."`, 5*time.Second)
	if got := p.eval("the focus and the words", jsFocusID+` + " | " + document.querySelector("#message").value`); got != "quick-start | Hello there" {
		t.Errorf("the focus and the words: %q", got)
	}
	p.snap("early", "")
	p.reach("after a message before the start", "#quick-start-btn")
	p.click("#quick-start-btn")
	p.wait("a key", `document.querySelector("#quick-start").hidden && document.querySelector("#key-note").textContent === ""`, 10*time.Second)
	p.click("#send")
	p.waitAnswered(1, 15*time.Second)

	p.open(s.boxOrigin + "/")
	p.wait("the box's own page", chatConnected, 15*time.Second)
	p.send("Hello there", false)
	p.wait("what comes first here", `document.querySelector("#key-note").textContent === "Paste an API key first."`, 5*time.Second)
	p.reach("on a box's address", "#key", "#key-note")
	if got := p.eval("the focus", jsFocusID); got != "key" {
		t.Errorf("on a box's address the focus is on %q", got)
	}
	p.finish()
}

// retold changes words of the gateway's answers about computers, for a computer that this test does not run.
func retold(from, to string) func(http.Handler) http.Handler {
	return func(h http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/_/status" && r.URL.Path != "/api/boxes" && !strings.HasPrefix(r.URL.Path, "/api/boxes/") {
				h.ServeHTTP(w, r)
				return
			}
			r.Header.Del("Accept-Encoding") // a packed answer does not hold the words that this looks for
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, r)
			for k, v := range rec.Header() {
				if k != "Content-Length" && k != "Etag" {
					w.Header()[k] = v
				}
			}
			w.WriteHeader(rec.Code)
			_, _ = w.Write(bytes.ReplaceAll(rec.Body.Bytes(), []byte(from), []byte(to)))
		})
	}
}

// TestMessengerReachPromises: a computer that takes vouched keys alone, or does not chat, says so on its own address and
// ahead of the start, and the pages promise a chat only where one answers.
func TestMessengerReachPromises(t *testing.T) {
	skipWithoutBrowser(t)
	phone := chatViewport{name: "reach-promise", width: 360, height: 640, scale: 2, mobile: true}
	t.Run("vouched", func(t *testing.T) {
		s := startChatSiteWith(t, retold(`"vouched_only":false`, `"vouched_only":true`))
		runOneBox(t, s)
		p := newChatTab(t, phone)
		p.open(s.boxOrigin + "/")
		p.wait("its own words", chatConnected+` && document.querySelector("#box-start .quick-start-notice").textContent.includes("vouched key")`, 15*time.Second)
		p.snap("vouched", "")
		if got := p.eval("the way out", `document.querySelector("#box-start-free").getAttribute("href")`); got != s.origin+"/messenger" {
			t.Errorf("the free chat leads to %s, to a computer that refuses it", got)
		}
		p.open(s.origin + "/messenger?box=" + chatBox)
		p.wait("the pool in its place", chatConnected+` && document.querySelector("#key-note").textContent === "`+chatBox+` takes vouched keys only. The Community Pool answers in its place."`, 15*time.Second)
		p.reach("ahead of the start", "#key-note", "#quick-start-btn")
		if got := p.eval("the choice", `document.querySelector("#box-pick").value`); got != "__pool__" {
			t.Errorf("the messenger chose %q", got)
		}
		p.finish()
	})
	t.Run("no chat", func(t *testing.T) {
		s := startChatSiteWith(t, retold(`"capabilities":["chat"]`, `"capabilities":["transcriptions"]`))
		runOneBox(t, s)
		p := newChatTab(t, phone)
		p.open(s.boxOrigin + "/")
		p.wait("its own words", chatConnected+` && document.querySelector("#box-start .quick-start-notice").textContent.includes("audio transcription")`, 15*time.Second)
		p.open(s.origin + "/messenger?box=" + chatBox)
		p.wait("its line on the card", chatConnected+` && document.querySelector("#quick-start-where").textContent.includes("does not chat")`, 15*time.Second)
		p.snap("no-chat", "")
		p.reach("ahead of the start", "#quick-start-where", "#quick-start-btn")
		p.finish()
	})
}

// TestMessengerReachCard: the card of the start names the computer that somebody chose, and says when none is there.
func TestMessengerReachCard(t *testing.T) {
	skipWithoutBrowser(t)
	phone := chatViewport{name: "reach-card", width: 360, height: 640, scale: 2, mobile: true}
	t.Run("chosen", func(t *testing.T) {
		s, p := startAnsweringSite(t, phone)
		p.open(s.origin + "/messenger?box=SevsLaptop") // a name as people write it
		p.wait("the name on the card", chatConnected+` && document.querySelector("#quick-start-where").textContent === "You chat with Studio laptop · `+chatModel+`"`, 15*time.Second)
		p.snap("card", "")
		p.reach("ahead of the start", "#quick-start-where", "#quick-start-btn")
		// A name that no box can have is left out, and a long one stays inside its note.
		p.open(s.origin + "/messenger?box=" + strings.Repeat("a", 900))
		p.wait("the messenger", chatConnected, 15*time.Second)
		if got := p.text("#key-note"); got != "" {
			t.Errorf("a name of 900 letters gives %.60q", got)
		}
		p.open(s.origin + "/messenger?box=" + strings.Repeat("w", 32))
		p.wait("the note", chatConnected+` && document.querySelector("#key-note").textContent.endsWith(" is not online now. The Community Pool answers in its place.")`, 15*time.Second)
		if !p.check("the note keeps its words", `document.querySelector("#key-note").scrollWidth <= document.querySelector("#key-note").clientWidth`) {
			t.Error("a long name spills out of its note")
		}
		p.finish()
	})
	t.Run("nobody", func(t *testing.T) {
		s := startChatSite(t)
		p := newChatTab(t, phone)
		p.open(s.origin + "/messenger")
		p.wait("the word on the card", `document.querySelector("#quick-start-where").textContent === "Waiting for a computer to come online."`, 15*time.Second)
		p.reach("ahead of the start", "#quick-start-where", "#quick-start-btn")
		p.click("#quick-start-btn")
		p.wait("a key", `document.querySelector("#quick-start").hidden`, 10*time.Second)
		p.send("Hello there", true)
		p.wait("why nothing goes out", `document.querySelector("#key-note").textContent === "Waiting for a computer to come online."`, 5*time.Second)
		p.finish()
	})
}

// TestMessengerReachFiles: what became of a file is said in the Options window while that is open.
func TestMessengerReachFiles(t *testing.T) {
	skipWithoutBrowser(t)
	s, p := startAnsweringSite(t, chatViewport{name: "reach-files", width: 360, height: 640, scale: 2, mobile: true})
	p.startKeyed(s)
	broken := filepath.Join(t.TempDir(), "broken.json")
	if err := os.WriteFile(broken, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	p.click(`.task a[href="#options-panel"]`)
	p.wait("the Options", `document.querySelector("#options-panel").matches(":modal")`, 5*time.Second)
	p.do("load a broken file", chromedp.SetUploadFiles(chromedp.CSS("#load-chat-file"), []string{broken}))
	p.wait("the word on it", `document.querySelector("#options-status").textContent === "Could not read broken.json. Pick a file that this page saved."`, 5*time.Second)
	p.snap("broken-file", "")
	p.reach("with a broken file", "#options-status", "#options-ok")
	p.click("#options-ok")
	p.click(`.task a[href="#options-panel"]`)
	p.wait("the Options again", `document.querySelector("#options-panel").matches(":modal")`, 5*time.Second)
	if got := p.text("#options-status"); got != "" {
		t.Errorf("the Options open again with %q", got)
	}
	p.finish()
}

// TestMessengerReachAway: while the gateway does not answer, the page says so, and it says when it is back.
func TestMessengerReachAway(t *testing.T) {
	skipWithoutBrowser(t)
	var away atomic.Bool
	s := startChatSiteWith(t, func(h http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if away.Load() && r.Header.Get("Upgrade") == "" && strings.HasPrefix(r.URL.Path, "/api/") {
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			h.ServeHTTP(w, r)
		})
	})
	runOneBox(t, s)
	p := newChatTab(t, chatViewport{name: "reach-away", width: 1366, height: 768, scale: 1})
	for _, path := range []string{"/api/boxes", "/api/browser-nodes", "/api/site", "/api/stats"} {
		p.expect(path, http.StatusBadGateway)
	}
	p.startKeyed(s)
	away.Store(true)
	p.wait("that the gateway is away", `document.querySelector("#status").textContent === "The gateway does not answer. Trying again." && document.querySelector("#load").textContent === ""`, 15*time.Second)
	away.Store(false)
	p.wait("that it is back", chatConnected, 15*time.Second)
	p.finish()
}

// TestMessengerReachWithoutScripts: with scripts off the page shows no button that does nothing, and it has its credits.
func TestMessengerReachWithoutScripts(t *testing.T) {
	skipWithoutBrowser(t)
	s, p := startAnsweringSite(t, chatViewport{name: "reach-bare", width: 390, height: 844, scale: 2, mobile: true})
	p.do("scripts off", chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
		_, err := cdp.Call(ctx, tg, emulation.SetScriptExecutionDisabled, emulation.SetScriptExecutionDisabledParams{Value: true})
		return err
	}))
	for _, at := range []string{s.origin + "/messenger", s.boxOrigin + "/"} {
		p.open(at)
		p.snap("bare", "")
		dead := chatRun(p, "what does nothing", chromedp.Evaluate[[]string](`[...document.querySelectorAll("button, .parts a, input, select, textarea")].filter((e) => e.checkVisibility() && !e.matches("[popovertarget]")).map((e) => e.id || e.className)`))
		if len(dead) > 0 {
			t.Errorf("%s: with scripts off %q do nothing", at, dead)
		}
		for _, want := range []string{`a[rel="license"]`, `a[href="https://www.openstreetmap.org/copyright"]`, `a[href="https://creativecommons.org/licenses/by-nc-nd/4.0/"]`} {
			if !p.check(want, `[...document.querySelectorAll('`+want+`')].some((e) => e.checkVisibility())`) {
				t.Errorf("%s: with scripts off the page shows no %s", at, want)
			}
		}
	}
	p.finish()
}

// TestMessengerReachSkipLink: the way past the head leaves the code of a room in the address.
func TestMessengerReachSkipLink(t *testing.T) {
	skipWithoutBrowser(t)
	s, p := startAnsweringSite(t, chatViewport{name: "reach-skip", width: 1366, height: 768, scale: 1})
	p.expect("/api/rooms/cedar-k7m2p9qx", http.StatusNotFound)
	p.open(s.origin + "/messenger#room=cedar-k7m2p9qx")
	p.wait("the messenger", chatConnected, 15*time.Second)
	p.do("press the skip link", chromedp.Evaluate[chromedp.Void](`document.querySelector(".skip").focus(); document.querySelector(".skip").click()`))
	if got := p.eval("the address and the focus", `location.hash + " " + document.activeElement.id`); got != "#room=cedar-k7m2p9qx main" {
		t.Errorf("after the skip link: %q", got)
	}
	p.finish()
}

// TestMessengerReachAdvanced: on a phone the advanced buttons have a row of their own, so the first of them stand whole.
func TestMessengerReachAdvanced(t *testing.T) {
	skipWithoutBrowser(t)
	s, p := startAnsweringSite(t, chatViewport{name: "reach-advanced", width: 360, height: 640, scale: 2, mobile: true})
	p.startKeyed(s)
	p.click("#advanced-toggle")
	p.wait("the advanced buttons", "!document.querySelector('#compose-advanced').hidden", 5*time.Second)
	p.snap("advanced", "")
	p.reach("with the advanced buttons", "#image-pick", "#mode-image", "#send", "#advanced-toggle", "#message", ".task .start")
	p.finish()
}

// TestMessengerReachRequireVouch (#241): while admin require-vouch is on, a visitor with the start's key reads in the chat
// that the gateway takes vouched keys for now, and how to get a vouch.
func TestMessengerReachRequireVouch(t *testing.T) {
	skipWithoutBrowser(t)
	s, p := startAnsweringSite(t, chatViewport{name: "reach-require-vouch", width: 360, height: 640, scale: 2, mobile: true})
	if err := gateway.Admin(t.Context(), s.st, []string{"require-vouch", "on"}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	pause(t.Context(), 2*time.Second) // the gateway reads the switch again
	p.startKeyed(s)
	p.expect("/v1/chat/completions", http.StatusForbidden)
	p.send("Hello there", false)
	p.wait("the refusal", `/: This gateway takes vouched keys and box owners only for now\. Share your key's label, [a-z2-7]{6}, with someone who runs a box and ask them to vouch for it\./.test(document.body.innerText)`, 15*time.Second)
	p.snap("refused", "")
	p.finish()
}
