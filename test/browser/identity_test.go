// End-to-end headless Chrome test of transparent Wizard Lizard assets (#383) and Assistant
// Personalization & Identity Anchors (Stages 1-3: decoupled display name, opt-in localStorage
// persistence, and system prompt identity anchor framing) in Public AI Messenger.
//
//	CT_BROWSER=1 go test -v -count=1 -run TestChatIdentityPersonalizationAndWizard ./test/browser/
package browser

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/past5/communitytokens.org/internal/agent"
)

func TestChatIdentityPersonalizationAndWizard(t *testing.T) {
	if os.Getenv("CT_BROWSER") != "1" {
		t.Skip("set CT_BROWSER=1 to run the browser test: it starts headless Chrome")
	}
	s := startChatSite(t)

	var lastBody atomic.Value
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/models", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"object":"list","data":[{"id":"qwen-identity","object":"model"}]}`)
	})
	mux.HandleFunc("POST /v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		body := string(b)
		lastBody.Store(body)

		reply := "Good evening, April. I am Harrison, your conversational partner today."
		if !strings.Contains(body, "IDENTITY ANCHOR: HARRISON v1.0") {
			reply = "Default research assistant response."
		}
		if strings.Contains(body, `"stream":true`) {
			w.Header().Set("Content-Type", "text/event-stream")
			chunk, _ := json.Marshal(map[string]any{
				"choices": []map[string]any{{"index": 0, "delta": map[string]any{"content": reply}}},
			})
			_, _ = w.Write([]byte("data: "))
			_, _ = w.Write(chunk)
			_, _ = w.Write([]byte("\n\n"))
			_, _ = io.WriteString(w, "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":40,\"completion_tokens\":16}}\n\n")
			_, _ = io.WriteString(w, "data: [DONE]\n\n")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		resp, _ := json.Marshal(map[string]any{
			"choices": []map[string]any{{"index": 0, "message": map[string]any{"role": "assistant", "content": reply}}},
		})
		_, _ = w.Write(resp)
	})
	eng := httptest.NewServer(mux)
	t.Cleanup(eng.Close)

	env := chatEnrollNamed(t, s, "box-id", "Identity Box", eng.URL, "qwen-identity")
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := agent.Run(ctx, env); err != nil {
			t.Errorf("run box-id: %v", err)
		}
	}()
	t.Cleanup(func() {
		stop()
		<-done
	})

	for deadline := time.Now().Add(10 * time.Second); ; pause(t.Context(), 100*time.Millisecond) {
		req, rerr := http.NewRequestWithContext(t.Context(), http.MethodGet, s.server+"/api/boxes", nil)
		if rerr == nil {
			resp, err := http.DefaultClient.Do(req)
			if err == nil {
				b, _ := io.ReadAll(resp.Body)
				_ = resp.Body.Close()
				if strings.Contains(string(b), `"box-id"`) && strings.Contains(string(b), `"status":"online"`) {
					break
				}
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for box-id online")
		}
	}

	var k struct {
		Key string `json:"key"`
	}
	chatPost(t, s, "/api/keys", map[string]any{"accept": true, "label": "identity-e2e"}, nil, &k)

	vp := chatViewport{name: "identity-1280x900", width: 1280, height: 900, scale: 1}
	p := newChatTab(t, vp)

	// 1. Fresh landing page shows transparent 280x280 Wizard Lizard mascot.
	p.open(s.origin + "/")
	p.wait("landing wizard mascot loaded with transparency", `(() => {
		const img = document.querySelector('img[src="/img/wizard.png"]');
		if (!img || !img.complete || img.naturalWidth !== 280 || img.naturalHeight !== 280) return false;
		const c = document.createElement("canvas");
		c.width = img.naturalWidth;
		c.height = img.naturalHeight;
		const g = c.getContext("2d", { willReadFrequently: true });
		g.drawImage(img, 0, 0);
		return g.getImageData(0, 0, 1, 1).data[3] === 0 && g.getImageData(279, 0, 1, 1).data[3] === 0;
	})()`, 10*time.Second)

	// 2. Fresh Messenger visit: zero localStorage keys, Research Assistant uses transparent 128x128 Wizard Lizard.
	p.open(s.origin + "/messenger#k=" + k.Key)
	p.wait("box-id online", `document.querySelector("#load").textContent.includes("1 online box")`, 10*time.Second)
	if !p.check("fresh visit leaves localStorage empty", `localStorage.length === 0 && sessionStorage.length === 0 && document.cookie === ""`) {
		t.Fatal("fresh Messenger visit wrote unexpected browser storage")
	}
	p.wait("research assistant wizard-128 icon transparent", `(() => {
		const img = document.querySelector('img[src="/_/img/wizard-128.png"]');
		if (!img || !img.complete || img.naturalWidth !== 128 || img.naturalHeight !== 128) return false;
		const c = document.createElement("canvas");
		c.width = 128;
		c.height = 128;
		const g = c.getContext("2d", { willReadFrequently: true });
		g.drawImage(img, 0, 0);
		return g.getImageData(0, 0, 1, 1).data[3] === 0 && g.getImageData(127, 0, 1, 1).data[3] === 0;
	})()`, 10*time.Second)

	// 3. Stage 1 + Stage 3: Load Harrison v1.0 example without Remember checked -> decoupled UI & zero storage.
	p.click("#options-toggle")
	p.wait("options panel open", `!document.querySelector("#options-panel").hidden`, 5*time.Second)
	p.eval("select Harrison template", `(() => {
		const sel = document.querySelector("#identity-template");
		sel.value = "harrison";
		sel.dispatchEvent(new Event("change", { bubbles: true }));
		return sel.value;
	})()`)
	p.click("#identity-load-example")
	p.wait("Harrison loaded and header updated", `(() => {
		return document.querySelector("#assistant-name").value === "Harrison" &&
			document.querySelector("#user-name").value === "April" &&
			document.querySelector("#tts-voice").value === "bm_george" &&
			document.querySelector("#identity-anchor").value.includes("IDENTITY ANCHOR: HARRISON v1.0") &&
			document.querySelector("#chat-name").textContent === "Harrison";
	})()`, 5*time.Second)
	if !p.check("zero storage while Remember unchecked", `localStorage.length === 0`) {
		t.Fatal("localStorage was written while Remember was unchecked")
	}

	// Verify voice stage separates Harrison display name from George · Kokoro voice engine.
	p.click("#chat-mode-voice")
	p.wait("voice stage shows decoupled display name and underlying voice", `(() => {
		const stage = document.querySelector("#voice-stage");
		const eng = document.querySelector("#voice-stage-engine");
		const sub = document.querySelector("#voice-stage-sub");
		return !stage.hidden &&
			eng.textContent === "Underlying voice: George · Kokoro" &&
			sub.textContent.includes("with Harrison.");
	})()`, 5*time.Second)
	p.click("#chat-mode-text")
	p.wait("returned to text mode", `document.querySelector("#voice-stage").hidden`, 5*time.Second)

	// Send a message and confirm the Identity Anchor reaches the model and transcript names Harrison.
	p.send("Who are you, and who am I?", true)
	p.wait("Harrison reply rendered", `(() => {
		const convo = document.querySelector(".convo:not([hidden])").textContent;
		return convo.includes("Harrison") && convo.includes("Good evening, April.");
	})()`, 10*time.Second)
	gotBody, _ := lastBody.Load().(string)
	for _, want := range []string{
		"--- IDENTITY ANCHOR ---",
		"Your conversational persona name is Harrison.",
		"The human speaking with you is April.",
		"Layer separation: George (Kokoro) is your speech synthesis voice",
		"IDENTITY ANCHOR: HARRISON v1.0",
	} {
		if !strings.Contains(gotBody, want) {
			t.Errorf("engine payload missing %q:\n%s", want, gotBody)
		}
	}

	// 4. Stage 2: Opt-in Remember persists ONLY ct.messenger.identity.v1 across reload, and Reset clears it.
	p.click("#identity-remember")
	p.click("#identity-apply")
	p.wait("identity saved in localStorage", `(() => {
		if (localStorage.length !== 1) return false;
		const raw = localStorage.getItem("ct.messenger.identity.v1");
		return !!raw && raw.includes('"assistantName":"Harrison"') && raw.includes('"voice":"bm_george"');
	})()`, 5*time.Second)

	// Navigate away and back to trigger a true fresh page load of Messenger.
	p.open(s.origin + "/")
	p.open(s.origin + "/messenger#k=" + k.Key)
	p.wait("Harrison restored after reload", `(() => {
		return document.querySelector("#chat-name").textContent === "Harrison" &&
			document.querySelector("#assistant-name").value === "Harrison" &&
			document.querySelector("#user-name").value === "April" &&
			document.querySelector("#identity-remember").checked === true;
	})()`, 10*time.Second)

	p.click("#options-toggle")
	p.wait("options panel open after reload", `!document.querySelector("#options-panel").hidden`, 5*time.Second)
	p.click("#identity-reset")
	p.wait("reset cleared storage and restored contact name", `(() => {
		return localStorage.length === 0 &&
			document.querySelector("#assistant-name").value === "" &&
			document.querySelector("#chat-name").textContent === "Creative Assistant";
	})()`, 5*time.Second)

	// 5. Verify Welcoming Companion example loads cleanly and Win95 dialog UX (#388):
	//    Apply & Close closes Options, #identity-badge re-opens on Identity tab, Cancel reverts unsaved
	//    edits, Escape and [x] close Options, and developer key paste has a working Back button.
	// Load example applies the example's voice (bm_george) and updates the Cancel baseline so closing
	// with Cancel afterwards keeps bm_george rather than reverting to a prior voice.
	p.eval("switch voice to bf_emma then Load example", `(() => {
		const voice = document.querySelector("#tts-voice");
		voice.value = "bf_emma";
		voice.dispatchEvent(new Event("change", { bubbles: true }));
		const sel = document.querySelector("#identity-template");
		sel.value = "welcome";
		sel.dispatchEvent(new Event("change", { bubbles: true }));
		return sel.value;
	})()`)
	p.click("#identity-load-example")
	p.wait("Welcoming Companion loaded with bm_george", `(() => {
		return document.querySelector("#assistant-name").value === "Public AI Assistant" &&
			document.querySelector("#tts-voice").value === "bm_george" &&
			document.querySelector("#identity-anchor").value.includes("WELCOMING COMPANION v1.0") &&
			localStorage.length === 0;
	})()`, 5*time.Second)
	p.click("#options-cancel")
	p.wait("Cancel after Load example keeps bm_george", `document.querySelector("#options-panel").hidden && document.querySelector("#tts-voice").value === "bm_george"`, 5*time.Second)
	p.click("#options-toggle")
	p.wait("options reopened for Apply & Close", `!document.querySelector("#options-panel").hidden`, 5*time.Second)

	// Apply & Close applies changes and closes #options-panel immediately.
	p.click("#identity-apply-close")
	p.wait("options panel closed after Apply & Close", `document.querySelector("#options-panel").hidden && !document.querySelector("#identity-badge").hidden`, 5*time.Second)

	// Clicking the chat-header #identity-badge re-opens Options directly on the Identity tab with tabpanel aria-labelledby wired.
	p.click("#identity-badge")
	p.wait("options opened on Identity tab via badge", `(() => {
		const panel = document.querySelector("#options-panel");
		const tab = document.querySelector('.options-tab[data-opt-tab="identity"]');
		const body = document.querySelector('#options-body[role="tabpanel"]');
		return !panel.hidden && tab && tab.getAttribute("aria-selected") === "true" &&
			body && body.getAttribute("aria-labelledby") === "opt-tab-identity";
	})()`, 5*time.Second)

	// Unsaved name + voice change + Cancel reverts both field value and voice selection and closes Options.
	p.eval("type unsaved name and switch voice", `(() => {
		document.querySelector("#assistant-name").value = "Unsaved Draft";
		const voice = document.querySelector("#tts-voice");
		voice.value = "bf_emma";
		voice.dispatchEvent(new Event("change", { bubbles: true }));
		return "typed";
	})()`)
	p.click("#options-cancel")
	p.wait("Cancel closed panel and reverted unsaved name and voice", `document.querySelector("#options-panel").hidden && document.querySelector("#assistant-name").value === "Public AI Assistant" && document.querySelector("#tts-voice").value === "bm_george"`, 5*time.Second)

	// Re-open, edit name, click OK -> applies & closes.
	p.click("#identity-badge")
	p.wait("options re-opened for OK test", `!document.querySelector("#options-panel").hidden`, 5*time.Second)
	p.eval("type confirmed name", `(() => {
		document.querySelector("#assistant-name").value = "Cedar Guide";
		return "typed";
	})()`)
	p.click("#options-ok")
	p.wait("OK applied name and closed panel", `document.querySelector("#options-panel").hidden && document.querySelector("#chat-name").textContent === "Cedar Guide"`, 5*time.Second)

	// Re-open and close with titlebar [x].
	p.click("#options-toggle")
	p.wait("options opened for close button", `!document.querySelector("#options-panel").hidden`, 5*time.Second)
	p.click("#options-close")
	p.wait("titlebar close button dismissed Options", `document.querySelector("#options-panel").hidden`, 5*time.Second)

	// Re-open Options, open slash-command list in #message, press Escape once -> closes ONLY #cmd-list; second Escape closes Options.
	p.click("#options-toggle")
	p.wait("options opened for Escape test", `!document.querySelector("#options-panel").hidden`, 5*time.Second)
	p.eval("open cmd-list while Options open and press Escape on #message", `(() => {
		const msg = document.querySelector("#message");
		msg.value = "/";
		msg.dispatchEvent(new Event("input", { bubbles: true }));
		return document.querySelector("#cmd-list").hidden ? "closed" : "open";
	})()`)
	p.wait("cmd-list open alongside Options", `!document.querySelector("#cmd-list").hidden && !document.querySelector("#options-panel").hidden`, 5*time.Second)
	p.eval("first Escape on #message closes cmd-list only", `(() => {
		document.querySelector("#message").dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true, cancelable: true }));
		return "esc1";
	})()`)
	p.wait("first Escape closed cmd-list and kept Options open", `document.querySelector("#cmd-list").hidden && !document.querySelector("#options-panel").hidden`, 5*time.Second)
	p.eval("second Escape closes Options", `(() => {
		document.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true, cancelable: true }));
		return "esc2";
	})()`)
	p.wait("Escape dismissed Options", `document.querySelector("#options-panel").hidden`, 5*time.Second)

	checkChatPage(t, p)
}
