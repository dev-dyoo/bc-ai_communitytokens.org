package browser

// A web app on another site calls the pool in headless Chrome (ADR 0065): its page streams a chat
// through gateway.<domain>/v1 with model "auto" and reads which box answered. The same page cannot
// make a key.
//
//	CT_BROWSER=1 go test -v -count=1 -run TestOtherSiteCallsThePool ./test/browser/

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/chromedp"

	"github.com/past5/communitytokens.org/internal/agent"
)

const otherSitePage = `<!doctype html><html><body><script>
window.ask = async (pool, key) => {
	const r = await fetch(pool + "/v1/chat/completions", { method: "POST",
		headers: { Authorization: "Bearer " + key, "Content-Type": "application/json" },
		body: JSON.stringify({ model: "auto", stream: true, messages: [{ role: "user", content: "a poem" }] }) });
	let text = "", reads = 0;
	const body = r.body.pipeThrough(new TextDecoderStream()).getReader();
	for (;;) { const { done, value } = await body.read(); if (done) break; text += value; reads++; }
	return { status: r.status, box: r.headers.get("X-CT-Box"), model: r.headers.get("X-CT-Model"), text, reads };
};
window.mint = async (site) => {
	try { const r = await fetch(site + "/api/keys", { method: "POST", headers: { "Content-Type": "application/json" }, body: '{"accept":true}' }); return "answered " + r.status; }
	catch (e) { return "refused"; }
};
</script></body></html>`

func TestOtherSiteCallsThePool(t *testing.T) {
	if os.Getenv("CT_BROWSER") != "1" {
		t.Skip("set CT_BROWSER=1 to run the browser test: it starts headless Chrome")
	}
	s := startChatSite(t)
	env := chatEnrollNamed(t, s, chatBox, "Studio laptop", stubEngine(t), "qwen2.5:0.5b")
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := agent.Run(ctx, env); err != nil {
			t.Errorf("run: %v", err)
		}
	}()
	t.Cleanup(func() { stop(); <-done })
	var k struct {
		Key string `json:"key"`
	}
	chatPost(t, s, "/api/keys", map[string]any{"accept": true}, nil, &k)

	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, otherSitePage)
	}))
	t.Cleanup(app.Close)
	p := newTab(t, viewport{name: "other-site", width: 800, height: 600, scale: 1})
	p.do("open the other site", chromedp.Navigate(app.URL))

	pool := fmt.Sprintf("http://gateway.%s:%d", chatDomain, s.port)
	eval[bool](p, "ask until the box is online", fmt.Sprintf(`(() => { window.answer = null; window.failed = "";
		const go = () => ask(%s, %s).then((a) => { if (a.status === 200) window.answer = a; else { window.failed = JSON.stringify(a); setTimeout(go, 300); } },
			(e) => { window.failed = String(e); setTimeout(go, 300); });
		go(); return true; })()`, jsString(pool), jsString(k.Key)))
	for deadline := time.Now().Add(15 * time.Second); !eval[bool](p, "answered", `window.answer !== null`); pause(t.Context(), 100*time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("no answer in 15 s; the page last saw: %s", eval[string](p, "failure", `window.failed`))
		}
	}
	if got := eval[string](p, "the box", `window.answer.box + " " + window.answer.model`); got != chatBox+" qwen2.5:0.5b" {
		t.Errorf("the page reads that %q answered", got)
	}
	if text := eval[string](p, "the text", `window.answer.text`); !strings.Contains(text, "[DONE]") || !strings.Contains(text, "screens") {
		t.Errorf("the stream: %q", text)
	}

	eval[bool](p, "try to make a key", `(() => { window.minted = ""; mint(`+jsString(s.origin)+`).then((m) => { window.minted = m; }); return true; })()`)
	p.wait("the key request ends", `window.minted !== ""`, 10*time.Second)
	if got := eval[string](p, "the key request", `window.minted`); got != "refused" {
		t.Errorf("a page on another site asked for a key: %s", got)
	}
}
