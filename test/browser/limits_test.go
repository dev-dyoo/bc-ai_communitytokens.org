// The messenger's answer limits in headless Chrome, against an in-process gateway, agent and stub
// engine: an answer that stops at the token limit gets a line that names the limit and a
// Continue button; Continue sends its own turn, and the button goes once it is used or another
// message is sent. A conversation that nears the model's context gets a warning, once. Only with
// CT_BROWSER=1:
//
//	CT_BROWSER=1 go test -v -count=1 -run 'ChatCutOff|ChatContext' ./test/browser/
package browser

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chromedp/chromedp"

	"github.com/past5/communitytokens.org/internal/gateway"
)

// cutContinue is the turn the Continue button sends.
const cutContinue = "Continue from where you stopped."

// cutLine is the line under an answer that stopped at a limit of n tokens, n as the page writes it.
func cutLine(n string) string { return "This answer stopped at the " + n + "-token limit." }

// jsCutOffs is the visible conversation's cut-off lines, each "<sentence>|<button>", where button
// is enabled, disabled or none.
const jsCutOffs = `[...` + jsConvo + `.querySelectorAll(".cutoff")].map(e => { const b = e.querySelector("button");
	return e.querySelector("span").textContent + "|" + (b ? (b.disabled ? "disabled" : "enabled") : "none"); })`

func (p *chatTab) cutOffs() []string {
	p.t.Helper()
	return chatRun(p, "cut-off lines", chromedp.Evaluate[[]string](jsCutOffs))
}

// waitCutOffs waits up to 5 s for the visible conversation's cut-off lines to read want, and ends
// the walk with what they read when they do not.
func (p *chatTab) waitCutOffs(what string, want ...string) {
	p.t.Helper()
	b, _ := json.Marshal(want)
	if !p.waitOr(what, `JSON.stringify(`+jsCutOffs+`) === `+js(string(b)), 5*time.Second) {
		p.t.Fatalf("%s: the cut-off lines read %q, want %q", what, p.cutOffs(), want)
	}
}

// reopen loads u as a new page: by way of about:blank, since the messenger takes the key out of
// its address and a link that differs from it only after # would not load the page again.
func (p *chatTab) reopen(u string) {
	p.t.Helper()
	p.open("about:blank")
	p.open(u)
	p.wait("connected after a reload", `document.querySelector("#status").textContent === "Connected to the Vancouver Community Gateway"`, 10*time.Second)
}

// siteStrip takes max_tokens out of the site's /api/site while it is on, so the site's messenger
// does not learn the answer cap.
type siteStrip struct {
	mu sync.Mutex
	on bool
}

func (s *siteStrip) set(on bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.on = on
}

func (s *siteStrip) wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		on := s.on
		s.mu.Unlock()
		if !on || r.URL.Path != "/api/site" {
			next.ServeHTTP(w, r)
			return
		}
		rec := httptest.NewRecorder()
		next.ServeHTTP(rec, r)
		var v map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &v)
		delete(v, "max_tokens")
		for k, vs := range rec.Header() {
			w.Header()[k] = vs
		}
		w.Header().Del("Content-Length")
		w.WriteHeader(rec.Code)
		_ = json.NewEncoder(w).Encode(v)
	})
}

// waitStatusCap waits up to 5 s for the box host's /_/status to give max_tokens n.
func waitStatusCap(t *testing.T, s *chatSite, n float64) {
	t.Helper()
	got := 0.0
	for deadline := time.Now().Add(5 * time.Second); ; pause(t.Context(), 100*time.Millisecond) {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, s.server+"/_/status", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Host = chatBox + "." + chatDomain
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		var v struct {
			MaxTokens float64 `json:"max_tokens"`
		}
		err = json.NewDecoder(resp.Body).Decode(&v)
		_ = resp.Body.Close()
		if got = v.MaxTokens; err == nil && got == n {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("/_/status gives max_tokens %v after 5 s, want %v", got, n)
		}
	}
}

func TestChatCutOff(t *testing.T) {
	if os.Getenv("CT_BROWSER") != "1" {
		t.Skip("set CT_BROWSER=1 to run the browser test: it starts headless Chrome")
	}
	for _, vp := range []chatViewport{
		{name: "cutoff-1920x1080", width: 1920, height: 1080, scale: 1},
		{name: "cutoff-390x844", width: 390, height: 844, scale: 2, mobile: true},
	} {
		t.Run(vp.name, func(t *testing.T) { cutOffWalk(t, vp) })
	}
}

func cutOffWalk(t *testing.T, vp chatViewport) {
	strip := &siteStrip{}
	s := startChatSiteWith(t, strip.wrap)
	eng, p, key := chatBoxHostWith(t, vp, s, nil)
	line4096 := cutLine("4,096")

	// 1. An answer that ends with finish_reason "length" gets the line, under its token line, with
	// the cap the box host's status gives: 4096 until an admin sets another.
	const story = "Tell me a long story."
	const opening = "Once upon a time, a laptop shared its model."
	eng.answerWith(story, chatCanned{chunks: []string{"Once upon a time, ", "a laptop shared its model."}, finish: "length",
		prompt: 50, completion: 4096})
	p.send(story, false)
	p.waitAnswered(1, 15*time.Second)
	p.waitCutOffs("the cut-off line", line4096+"|enabled")
	if got := p.eval("the lines' order", `(() => { const last = `+jsConvo+`.lastElementChild, prev = last.previousElementSibling;
		return last.className + " | " + prev.className + " | " + prev.textContent; })()`); !strings.HasPrefix(got,
		"cutoff | meta | 50 prompt and 4,096 completion tokens") {
		t.Errorf("the cut-off line is not the last line, under the token line: %q", got)
	}
	checkChatPage(t, p)
	p.snap("cut-off", "")
	p.snap("cut-off-transcript", "#transcript")

	// 2. Continue sends "Continue from where you stopped." as the person's next turn, shown like
	// any other, with the conversation so far; its button goes and the line stays.
	const more = "It answered every neighbour on the street."
	eng.answer(cutContinue, false, more)
	p.click(".convo:not([hidden]) .cutoff button")
	p.waitAnswered(2, 15*time.Second)
	lines := p.lines()
	if n := len(lines); n != 4 || !strings.HasPrefix(lines[2], "You (") || !strings.HasSuffix(lines[2], "): "+cutContinue) ||
		!strings.HasSuffix(lines[3], "): "+more) {
		t.Errorf("after Continue the lines read %q", lines)
	}
	p.waitCutOffs("Continue used", line4096+"|none")
	reqs := eng.requests()
	var turns []string
	for _, m := range reqs[len(reqs)-1].Messages {
		turns = append(turns, m.Role+": "+m.Content)
	}
	if want := []string{"system: " + chatPresets["Creative Assistant"], "user: " + story, "assistant: " + opening,
		"user: " + cutContinue}; !slices.Equal(turns, want) {
		t.Errorf("Continue sent %q, want %q", turns, want)
	}

	// 3. Completion tokens equal to the cap, without a finish_reason, get the line too. Another
	// message takes the button away as it is sent, before its answer comes.
	const count = "Count the stars."
	eng.answerWith(count, chatCanned{chunks: []string{"One, two, three."}, completion: 4096})
	p.send(count, true)
	p.waitAnswered(3, 15*time.Second)
	p.waitCutOffs("completion tokens at the cap", line4096+"|none", line4096+"|enabled")
	const thanks = "Thanks, that is enough."
	eng.answer(thanks, true, "You are ", "welcome.")
	p.send(thanks, false)
	p.waitCutOffs("another message sent", line4096+"|none", line4096+"|none")
	eng.step <- struct{}{}
	p.waitAnswered(4, 15*time.Second)
	p.waitCutOffs("an answer that ended by itself", line4096+"|none", line4096+"|none")

	// 4. An answer cut inside a code block ends drawn as code, with the line under it.
	const program = "Write the whole program."
	eng.answerWith(program, chatCanned{chunks: []string{"Here is the program:\n\n```python\nfor star in sky:\n", "    print(star)\n"},
		finish: "length", completion: 4096})
	p.send(program, false)
	p.waitAnswered(5, 15*time.Second)
	p.tree("an answer cut inside a code block", `p["Here is the program:"],pre.code[code["for star in sky:\n    print(star)"]]`, 5*time.Second)
	p.waitCutOffs("cut inside a code block", line4096+"|none", line4096+"|none", line4096+"|enabled")
	checkChatPage(t, p)
	p.snap("cut-off-code", "")

	// 5. While another contact's answer streams, the page sends nothing else, so Continue waits
	// with its button disabled until that answer ends.
	p.click(`.contact[data-preset="coding"]`)
	const slowly = "Explain it slowly."
	eng.answer(slowly, true, "First, ", "second.")
	p.send(slowly, false)
	p.wait("the coding answer streaming", jsConvo+`.textContent.includes("First,")`, 10*time.Second)
	p.click(`.contact[data-preset="creative"]`)
	p.waitCutOffs("another contact's answer streaming", line4096+"|none", line4096+"|none", line4096+"|disabled")
	eng.step <- struct{}{}
	p.waitCutOffs("another contact's answer ended", line4096+"|none", line4096+"|none", line4096+"|enabled")

	// 6. The gateway gives a call that thinks more tokens than the cap, so an answer cut past the cap
	// names the tokens it used.
	const ponder = "Think about it at length."
	eng.answerWith(ponder, chatCanned{chunks: []string{"The laptop thought, and began."}, finish: "length", completion: 16384})
	p.send(ponder, false)
	p.waitAnswered(6, 15*time.Second)
	p.waitCutOffs("an answer cut past the cap", line4096+"|none", line4096+"|none", line4096+"|none", cutLine("16,384")+"|enabled")

	// 7. admin max-tokens changes the number the line names: the box host reads it from its status.
	if err := gateway.Admin(t.Context(), s.st, []string{"max-tokens", "2048"}, io.Discard); err != nil {
		t.Fatal(err)
	}
	waitStatusCap(t, s, 2048)
	p.reopen(s.boxOrigin + "/#k=" + key)
	const epic = "Tell me an epic."
	eng.answerWith(epic, chatCanned{chunks: []string{"Sing of the laptop."}, finish: "length", completion: 2048})
	p.send(epic, false)
	p.waitAnswered(1, 15*time.Second)
	p.waitCutOffs("a cap of 2048 on the box host", cutLine("2,048")+"|enabled")

	// 8. The site's messenger reads the cap from /api/site.
	p.reopen(s.origin + "/messenger#k=" + key)
	p.checkDonate("on the site") // the site's settings have answered, the cap with them
	p.send(epic, false)
	p.waitAnswered(1, 15*time.Second)
	p.waitCutOffs("a cap of 2048 on the site", cutLine("2,048")+"|enabled")
	checkChatPage(t, p)
	p.snap("cut-off-site", "")

	// 9. A page that has not learned the cap names no number.
	strip.set(true)
	p.reopen(s.origin + "/messenger#k=" + key)
	p.checkDonate("on the site, without the cap")
	p.send(epic, false)
	p.waitAnswered(1, 15*time.Second)
	p.waitCutOffs("no cap known", "This answer stopped at the token limit.|enabled")

	p.done()
}

// done fails the test with the tab's CSP violations and the problems it recorded.
func (p *chatTab) done() {
	p.t.Helper()
	p.collectCSP()
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.csp) > 0 {
		p.t.Errorf("CSP violations: %q", p.csp)
	}
	for _, pr := range p.problems {
		p.t.Error(pr)
	}
}

// nearLine is the warning under an answer once a conversation nears a context of n tokens, n as
// the page writes it.
func nearLine(n string) string {
	return "This conversation is near the model's " + n + "-token context. The model may drop the oldest messages from what it " +
		"reads. Start a new conversation to keep every message in view."
}

// jsNear is the visible conversation's context warnings.
const jsNear = `[...` + jsConvo + `.querySelectorAll(".near")].map(e => e.textContent)`

func (p *chatTab) nears() []string {
	p.t.Helper()
	return chatRun(p, "context warnings", chromedp.Evaluate[[]string](jsNear))
}

// waitNears waits up to 5 s for the visible conversation's context warnings to read want, and ends
// the walk with what they read when they do not.
func (p *chatTab) waitNears(what string, want ...string) {
	p.t.Helper()
	b, _ := json.Marshal(want)
	if !p.waitOr(what, `JSON.stringify(`+jsNear+`) === `+js(string(b)), 5*time.Second) {
		p.t.Fatalf("%s: the context warnings read %q, want %q", what, p.nears(), want)
	}
}

// jsLastTwo is the classes of the visible conversation's last two lines, "<the one before> |
// <the last>".
const jsLastTwo = `(() => { const last = ` + jsConvo + `.lastElementChild;
	return last.previousElementSibling.className + " | " + last.className; })()`

func TestChatContext(t *testing.T) {
	if os.Getenv("CT_BROWSER") != "1" {
		t.Skip("set CT_BROWSER=1 to run the browser test: it starts headless Chrome")
	}
	for _, vp := range []chatViewport{
		{name: "context-1920x1080", width: 1920, height: 1080, scale: 1},
		{name: "context-390x844", width: 390, height: 844, scale: 2, mobile: true},
	} {
		t.Run(vp.name, func(t *testing.T) { contextWalk(t, vp) })
	}
}

func contextWalk(t *testing.T, vp chatViewport) {
	// A model served with a 32,768-token context, as the agent asks Ollama for Qwen4: the card
	// gives 32768, "served". 80% of it is 26,214.4 tokens.
	s := startChatSite(t)
	eng, p, key := chatBoxHostWith(t, vp, s, func(e *chatEngine) { e.numCtx = 32768 })
	served := nearLine("32,768")
	counts := func(msg string, prompt, completion int) {
		eng.answerWith(msg, chatCanned{chunks: []string{"Noted."}, prompt: prompt, completion: completion})
	}

	// 1. Prompt and completion tokens below 80% of the context: no warning.
	counts("First question.", 20000, 6214)
	p.send("First question.", false)
	p.waitAnswered(1, 15*time.Second)
	if n := p.nears(); len(n) != 0 {
		t.Errorf("26,214 tokens of 32,768 warned: %q", n)
	}

	// 2. At 80%, the warning, under the answer's token line, with the context from the card.
	counts("Second question.", 26000, 215)
	p.send("Second question.", false)
	p.waitAnswered(2, 15*time.Second)
	p.waitNears("26,215 tokens of 32,768", served)
	if got := p.eval("the lines' order", jsLastTwo); got != "meta | near" {
		t.Errorf("the warning is not the last line, under the token line: %q", got)
	}
	checkChatPage(t, p)
	p.snap("near-context", "")

	// 3. Further on, the conversation gets no second warning.
	counts("Third question.", 30000, 500)
	p.send("Third question.", false)
	p.waitAnswered(3, 15*time.Second)
	if n := p.nears(); len(n) != 1 {
		t.Errorf("the warning showed %d times in one conversation: %q", len(n), n)
	}

	// 4. A new conversation starts again. An answer without a usage report warns of nothing.
	p.click("#clear")
	eng.answerWith("Fourth question.", chatCanned{chunks: []string{"Noted."}, noUsage: true})
	p.send("Fourth question.", false)
	p.wait("the answer without counts", jsMetas+`.some(t => t.startsWith("Token counts not reported")) && !document.querySelector("#send").disabled`,
		15*time.Second)
	if n := p.nears(); len(n) != 0 {
		t.Errorf("an answer without a usage report warned: %q", n)
	}

	// 5. The new conversation near the context gets its own warning.
	counts("Fifth question.", 32000, 100)
	p.send("Fifth question.", false)
	p.waitAnswered(1, 15*time.Second)
	p.waitNears("a new conversation near the context", served)

	// 6. The site's messenger reads the context from the box's card.
	p.reopen(s.origin + "/messenger#k=" + key)
	counts("Sixth question.", 27000, 100)
	p.send("Sixth question.", false)
	p.waitAnswered(1, 15*time.Second)
	p.waitNears("on the site", served)
	checkChatPage(t, p)
	p.snap("near-context-site", "")
	p.done()

	// A model whose served context Ollama does not report: the card gives the model's maximum,
	// 1048576, "model maximum", and the page uses it the same way. 80% of it is 838,860.8 tokens.
	s2 := startChatSite(t)
	eng2, p2, _ := chatBoxHostWith(t, chatViewport{name: vp.name + "-maximum", width: vp.width, height: vp.height,
		scale: vp.scale, mobile: vp.mobile}, s2, nil)
	eng2.answerWith("Long question.", chatCanned{chunks: []string{"Noted."}, prompt: 838000, completion: 860})
	p2.send("Long question.", false)
	p2.waitAnswered(1, 15*time.Second)
	if n := p2.nears(); len(n) != 0 {
		t.Errorf("838,860 tokens of 1,048,576 warned: %q", n)
	}
	eng2.answerWith("Longer question.", chatCanned{chunks: []string{"Noted."}, prompt: 838000, completion: 861})
	p2.send("Longer question.", false)
	p2.waitAnswered(2, 15*time.Second)
	p2.waitNears("838,861 tokens of 1,048,576", nearLine("1,048,576"))
	p2.snap("near-model-maximum", "")
	p2.done()
}
