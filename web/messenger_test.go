package web

import (
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"path"
	"regexp"
	"strings"
	"testing"
)

func readChat(t *testing.T, name string) string {
	t.Helper()
	b, err := fs.ReadFile(chatFiles, "chat/"+name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestChatHandler: the messenger page at / (a box host) and /messenger (the site), its files at
// /_/<name> with their types and ETags; nothing else.
func TestChatHandler(t *testing.T) {
	h := Chat()
	for p, ct := range map[string]string{
		"/":                             "text/html; charset=utf-8",
		"/messenger":                    "text/html; charset=utf-8",
		"/_/messenger.js":               "text/javascript; charset=utf-8",
		"/_/window-buttons.js":          "text/javascript; charset=utf-8",
		"/_/messenger.css":              "text/css; charset=utf-8",
		"/_/img/bunny-128.png":          "image/png",
		"/_/img/bear-128.png":           "image/png",
		"/_/img/critter-128.png":        "image/png",
		"/_/img/wizard-128.png":         "image/png",
		"/_/img/logo-128.png":           "image/png",
		"/_/img/logo-32.png":            "image/png",
		"/_/fonts/PixelifySans.ttf":     "font/ttf",
		"/_/fonts/OFL-PixelifySans.txt": "text/plain; charset=utf-8",
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), "GET", p, nil))
		if rec.Code != 200 || rec.Header().Get("Content-Type") != ct || rec.Body.Len() == 0 {
			t.Errorf("%s: %d %q, %d bytes", p, rec.Code, rec.Header().Get("Content-Type"), rec.Body.Len())
			continue
		}
		etag := rec.Header().Get("ETag")
		if etag == "" || rec.Header().Get("Cache-Control") == "" {
			t.Errorf("%s: ETag %q, Cache-Control %q", p, etag, rec.Header().Get("Cache-Control"))
			continue
		}
		r := httptest.NewRequestWithContext(t.Context(), "GET", p, nil)
		r.Header.Set("If-None-Match", etag)
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		if rec.Code != http.StatusNotModified {
			t.Errorf("%s with its ETag: %d", p, rec.Code)
		}
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), "HEAD", p, nil))
		if rec.Code != 200 {
			t.Errorf("HEAD %s: %d", p, rec.Code)
		}
	}
	for _, p := range []string{"/messenger.html", "/_/messenger.html", "/_/", "/_", "/_/status", "/_/img/", "/_/img",
		"/_/fonts/", "/index.html", "/app.js", "/chat/messenger.js", "/_/chat/messenger.js", "/_/../web.go", "/messenger/",
		"/_/messenger.js/", "/dashboard"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), "GET", p, nil))
		if rec.Code != 404 {
			t.Errorf("%s: %d", p, rec.Code)
		}
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), "POST", "/", nil))
	if rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") != "GET, HEAD" {
		t.Errorf("POST /: %d, Allow %q", rec.Code, rec.Header().Get("Allow"))
	}
}

// TestChatFilesUsed: every embedded messenger file is used by the page, its script or its
// stylesheet, and every file they name is embedded.
func TestChatFilesUsed(t *testing.T) {
	html, js, css := readChat(t, "messenger.html"), readChat(t, "messenger.js"), readChat(t, "messenger.css")
	all := html + js + css
	err := fs.WalkDir(chatFiles, "chat", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel := strings.TrimPrefix(name, "chat/")
		if rel == "messenger.html" {
			return nil
		}
		if !strings.Contains(all, "/_/"+rel) {
			t.Errorf("%s is embedded and never used", name)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range regexp.MustCompile(`/_/[A-Za-z0-9./-]+`).FindAllString(all, -1) {
		if m == "/_/status" || m == "/_/site" { // the gateway's answers on a box host
			continue
		}
		if m == "/_/window-buttons.js" { // the site's own window script, served here too
			if _, err := fs.Stat(files, "window-buttons.js"); err != nil {
				t.Errorf("%s is named and not embedded", m)
			}
			continue
		}
		if _, err := fs.Stat(chatFiles, "chat/"+strings.TrimPrefix(m, "/_/")); err != nil {
			t.Errorf("%s is named and not embedded", m)
		}
	}
}

// TestChatKeepsToCSP: the page runs under script-src 'self' and style-src 'self' with no form
// submission: no inline script, style or handler, one script from /_/, no form; values go in as
// text; nothing is kept in storage or written to the console; nothing loads from another site.
func TestChatKeepsToCSP(t *testing.T) {
	html, js, css := readChat(t, "messenger.html"), readChat(t, "messenger.js"), readChat(t, "messenger.css")
	for _, re := range []string{`<style`, `\sstyle\s*=`, `\son[a-z]+\s*=`, `javascript:`, `<form\b`, `<iframe\b`, `<base\b`} {
		if m := regexp.MustCompile(`(?i)` + re).FindString(html); m != "" {
			t.Errorf("messenger.html has %q", m)
		}
	}
	if regexp.MustCompile(`(?is)<script\b[^>]*>\s*[^<\s]`).MatchString(html) {
		t.Error("messenger.html has an inline script")
	}
	// The only addresses on another site are the licence's links, which load nothing.
	for _, m := range regexp.MustCompile(`https?://[^"'\s<>]+`).FindAllString(html, -1) {
		if m != "https://www.gnu.org/licenses/agpl-3.0.en.html" &&
			m != "https://creativecommons.org/licenses/by-nc-nd/4.0/" &&
			m != "https://github.com/economyofwisdom/communitytokens.org" {
			t.Errorf("messenger.html names %q", m)
		}
	}
	for _, m := range regexp.MustCompile(`(?i)<(?:img|script|link)\b[^>]*>`).FindAllString(html, -1) {
		if strings.Contains(m, "rel=\"license\"") {
			continue
		}
		if src := regexp.MustCompile(`(?:src|href)="([^"]*)"`).FindStringSubmatch(m); src == nil || !strings.HasPrefix(src[1], "/_/") {
			t.Errorf("%s loads from outside /_/", m)
		}
	}
	scripts := regexp.MustCompile(`(?is)<script\b[^>]*>`).FindAllString(html, -1)
	if len(scripts) != 2 || scripts[0] != `<script src="/_/messenger.js">` || scripts[1] != `<script src="/_/window-buttons.js" defer>` {
		t.Errorf("scripts %q, want /_/messenger.js, neither deferred nor async, then /_/window-buttons.js deferred", scripts)
	}
	js += read(t, "window-buttons.js") // it runs on the box host too
	head, _, ok := strings.Cut(html, "</head>")
	if !ok || !strings.Contains(head, `src="/_/messenger.js"`) {
		t.Error("the script is not in the head, so it would run after the body is drawn")
	}
	for _, bad := range []string{"innerHTML", "outerHTML", "insertAdjacentHTML", "document.write", "eval(", "new Function",
		"setAttribute(\"style\"", "setAttribute('style'", ".style.", "cssText", "sessionStorage",
		"indexedDB", "document.cookie", "console.", "http://", "https://", "setTimeout(\"", "location.href =", "location.assign",
		"window.open", "postMessage", "sendBeacon", "caches."} {
		if strings.Contains(js, bad) {
			t.Errorf("messenger.js uses %q", bad)
		}
	}
	// ADR 0041 & ADR 0051: localStorage is allowed only in messenger.js inside two isolated
	// helpers: the 24-hour session key helper (SESSION_STORAGE_KEY) and the opt-in assistant
	// personalization helper (IDENTITY_STORAGE_KEY). Every other chat file keeps zero localStorage
	// access.
	for name, content := range map[string]string{
		"messenger.html":    html,
		"messenger.css":     css,
		"window-buttons.js": read(t, "window-buttons.js"),
	} {
		if strings.Contains(content, "localStorage") {
			t.Errorf("%s uses localStorage; only messenger.js's scoped helpers may access it", name)
		}
	}
	messengerJS := readChat(t, "messenger.js")
	noComments := regexp.MustCompile(`(?m)^\s*//.*$|\s// .*$`).ReplaceAllString(messengerJS, "")
	var lsLines []string
	for _, line := range strings.Split(noComments, "\n") {
		if strings.Contains(line, "localStorage") {
			lsLines = append(lsLines, strings.TrimSpace(line))
		}
	}
	wantLS := []string{
		`window.localStorage.getItem(SESSION_STORAGE_KEY)`,
		`window.localStorage.setItem(SESSION_STORAGE_KEY,`,
		`window.localStorage.removeItem(SESSION_STORAGE_KEY)`,
		`window.localStorage.getItem(IDENTITY_STORAGE_KEY)`,
		`window.localStorage.setItem(IDENTITY_STORAGE_KEY,`,
		`window.localStorage.removeItem(IDENTITY_STORAGE_KEY)`,
	}
	if len(lsLines) != len(wantLS) {
		t.Errorf("messenger.js has %d localStorage lines (%q), want %d scoped helper calls", len(lsLines), lsLines, len(wantLS))
	} else {
		for _, want := range wantLS {
			found := false
			for _, line := range lsLines {
				if strings.Contains(line, want) {
					found = true
					break
				}
			}
			if !found {
				t.Errorf("messenger.js localStorage lines %q lack %q", lsLines, want)
			}
		}
	}
	for _, m := range regexp.MustCompile(`url\(([^)]*)\)`).FindAllStringSubmatch(css, -1) {
		if u := strings.Trim(m[1], `"' `); !strings.HasPrefix(u, "/_/fonts/") && !strings.HasPrefix(u, "/_/img/") {
			t.Errorf("messenger.css loads %q", u)
		}
	}
	for _, bad := range []string{"@import", "http://", "https://", "box-shadow", "gradient("} {
		if strings.Contains(css, bad) {
			t.Errorf("messenger.css has %q", bad)
		}
	}
}

// TestChatKey: the key comes from #k=, which the script strips with history.replaceState as soon
// as it runs (in the head, before the body is drawn) and keeps in a variable; otherwise a
// password field with autocomplete off takes it.
func TestChatKey(t *testing.T) {
	html, js := readChat(t, "messenger.html"), readChat(t, "messenger.js")
	top, _, ok := strings.Cut(js, `document.addEventListener("DOMContentLoaded"`)
	if !ok {
		t.Fatal("messenger.js does not wait for DOMContentLoaded")
	}
	for _, want := range []string{`location.hash`, `"#k="`, `history.replaceState(`} {
		if !strings.Contains(top, want) {
			t.Errorf("messenger.js reads the key after the page is drawn: %q is not before DOMContentLoaded", want)
		}
	}
	field := regexp.MustCompile(`<input\b[^>]*\bid="key"[^>]*>`).FindString(html)
	for _, want := range []string{`type="password"`, `autocomplete="off"`} {
		if !strings.Contains(field, want) {
			t.Errorf("key field %q lacks %s", field, want)
		}
	}
	if !strings.Contains(html, `id="get-key"`) || !strings.Contains(js, `"/#get-an-api-key"`) {
		t.Error("no link to get a key on the site")
	}
	if !strings.Contains(js, `rest.startsWith("gateway.")`) {
		t.Error("siteOrigin() does not strip optional gateway. subdomain for <box>.gateway.<domain> hosts")
	}
}

// TestChatReadTimeout: every poll (the box's status, the chosen card, the list of boxes, the
// site's settings) goes through getJSON, which aborts a read that has not finished in
// READ_TIMEOUT, so a dead connection shows as a failed check (ruling (e)). The answer's own fetch
// is not cut short: Stop ends it.
func TestChatReadTimeout(t *testing.T) {
	js := readChat(t, "messenger.js")
	body := regexp.MustCompile(`(?s)\n    async function getJSON\(url\) \{\n.*?\n    \}\n`).FindString(js)
	if body == "" {
		t.Fatal("messenger.js has no getJSON")
	}
	for _, want := range []string{"new AbortController()", "setTimeout(() => ctl.abort(), READ_TIMEOUT)", "signal: ctl.signal", "clearTimeout("} {
		if !strings.Contains(body, want) {
			t.Errorf("getJSON lacks %q", want)
		}
	}
	if !strings.Contains(js, "const READ_TIMEOUT = 5000;") {
		t.Error("messenger.js has no 5 s READ_TIMEOUT")
	}
	if n := strings.Count(js, "fetch("); n != 2 {
		t.Errorf("messenger.js calls fetch %d times, want 2: getJSON and the answer", n)
	}
}

// TestChatBidiIsolation: a display name and a location are the producer's free text (the gateway
// only trims them), so they can hold right-to-left letters or bidi controls. The messenger shows
// each one, and the box name and model beside it, isolated: a <bdi> through setParts, or
// first-strong isolate characters in an option's text (ruling (f)).
func TestChatBidiIsolation(t *testing.T) {
	js := readChat(t, "messenger.js")
	for _, want := range []string{`function isolated(`, `"\u2068" + `, ` + "\u2069"`, `function setParts(`, `document.createElement("bdi")`,
		`BOX_RE.test(c.name)`} {
		if !strings.Contains(js, want) {
			t.Errorf("messenger.js lacks %q", want)
		}
	}
	for _, m := range regexp.MustCompile(`[^\n]*\.(display_name|location)\b[^\n]*`).FindAllString(js, -1) {
		switch {
		case strings.Contains(m, "location.") || strings.Contains(m, "location:") || strings.Contains(m, "// bidi:"):
		case regexp.MustCompile(`^\s*(setBox\(\{ name: b\.name, )?display_name: (String\(card\.display_name \|\| ""\)|b\.display_name),`).MatchString(m),
			regexp.MustCompile(`^\s*if \(c\.location\) \{$`).MatchString(m):
			// the box's fields, copied as data, and a test of whether there is a location
		case strings.Contains(m, "isolated(") || strings.Contains(m, "{ iso: "):
		default:
			t.Errorf("a display name or location is shown unisolated: %s", strings.TrimSpace(m))
		}
	}
}

// TestChatAutoLabel (#408, ADR 0058): the pool's model menu names "auto" for what the router weighs, a
// box's speed, the calls it answers and its model's size: "best available", with the count of online
// boxes.
func TestChatAutoLabel(t *testing.T) {
	js := readChat(t, "messenger.js")
	if !strings.Contains(js, `return "auto (best available · " + n + (n === 1 ? " box" : " boxes") + ")";`) {
		t.Error(`messenger.js does not label auto "best available" with the count of boxes`)
	}
	if strings.Contains(js, "fastest available") {
		t.Error(`messenger.js still says "fastest available"`)
	}
}

// TestChatCopy: the window, the four contacts with their exact system messages and avatars, the
// footer and operator line; none of the left-out marks; the house rules on every file.
func TestChatCopy(t *testing.T) {
	html, js, css := readChat(t, "messenger.html"), readChat(t, "messenger.js"), readChat(t, "messenger.css")
	text := regexp.MustCompile(`\s+`).ReplaceAllString(html, " ")
	for _, want := range []string{
		"<title>Public AI Messenger</title>", `lang="en-CA"`, ">Public AI Messenger<",
		"Public AI. By the People. For the People.",
		"Community Tokens, an initiative under the Economy of Wisdom Foundation",
		"© 2026 Economy of Wisdom Foundation",
		`Code under <a rel="license" href="https://www.gnu.org/licenses/agpl-3.0.en.html">AGPL-3.0</a> · Artwork under <a href="https://creativecommons.org/licenses/by-nc-nd/4.0/">CC BY-NC-ND 4.0</a> · <a href="https://github.com/economyofwisdom/communitytokens.org" target="_blank" rel="noopener noreferrer">Contribute on GitHub</a>`,
		`<link rel="license" href="https://www.gnu.org/licenses/agpl-3.0.en.html">`,
		"Do not send personal or confidential information.",
		"Clear conversation", ">Send<", ">Stop<",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("messenger.html lacks %q", want)
		}
	}
	for _, c := range []struct{ name, avatar, system string }{
		{"Creative Assistant", "bunny-128.png",
			"You are a creative assistant: help with ideas, design and storytelling. Keep answers short and friendly."},
		{"Engineering Assistant", "bear-128.png",
			"You are an engineering assistant: help with systems, infrastructure and scale. Be precise and brief."},
		{"Coding Assistant", "critter-128.png",
			"You are a coding assistant: help write, debug and explain code. Prefer short, working examples."},
		{"Research Assistant", "wizard-128.png",
			"You are a research assistant: help explore questions and summarize what is known, and say when you are unsure."},
	} {
		if !strings.Contains(js, `"`+c.system+`"`) {
			t.Errorf("messenger.js lacks the %s system message %q", c.name, c.system)
		}
		if !regexp.MustCompile(`<button[^>]*class="contact"[^>]*>\s*<img src="/_/img/` + regexp.QuoteMeta(c.avatar) +
			`"[^>]*>\s*<span class="contact-name">` + c.name + `</span>`).MatchString(html) {
			t.Errorf("messenger.html has no %s contact with %s", c.name, c.avatar)
		}
	}
	for _, want := range []string{`"Connected to the "`, `" is offline"`, `" prompt and "`, `" completion tokens"`,
		`", first token in "`, `"Thinking."`, `" Clear the conversation to start again."`,
		// An answer cut at the token limit, and the turn its Continue button sends.
		`"This answer stopped at the "`, `"-token limit."`, `"This answer stopped at the token limit."`, `"Continue"`,
		`"Continue from where you stopped."`,
		// A conversation near the model's context.
		`"This conversation is near the model's "`, `"-token context. The model may drop the oldest messages from what it reads. ` +
			`Start a new conversation to keep every message in view."`} {
		if !strings.Contains(js, want) {
			t.Errorf("messenger.js lacks %s", want)
		}
	}
	// The Donate line, in the landing page's words, hidden until the site gives a payment link. The
	// link opens a new tab, so the key and the conversation in this one stay (ruling (g)).
	donate := regexp.MustCompile(`<p\b[^>]*\bdata-donate-line\b[^>]*>.*?</p>`).FindString(text)
	if donate != `<p data-donate-line hidden><a data-donate target="_blank" rel="noopener noreferrer">Donate</a> · `+
		`The Economy of Wisdom Foundation is a not-for-profit society, so it does not issue tax receipts.</p>` {
		t.Errorf("donate line %q", donate)
	}
	if i := strings.Index(text, `<footer class="foot">`); i < 0 || !strings.Contains(text[i:], "data-donate-line") {
		t.Error("the donate line is not in the footer")
	}
	for _, want := range []string{`"/api/site"`, `"/_/site"`, `DONATE_RE.test(`} {
		if !strings.Contains(js, want) {
			t.Errorf("messenger.js lacks %s", want)
		}
	}
	leftOut := regexp.MustCompile(`(?i)\b(churchill|icq|msn|windows|microsoft|wallet|coins?|earn|earned|immutable|` +
		`recycle bin|start menu|xp|invaders?)\b`)
	if m := leftOut.FindAllString(html+js+css+read(t, "window-buttons.js"), -1); m != nil { // the window script runs here too
		t.Errorf("the messenger has %q", m)
	}
	filler := regexp.MustCompile(`(?i)\b(just|really|basically|actually|simply)\b`)
	for name, s := range map[string]string{"messenger.html": html, "messenger.js": js, "messenger.css": css} {
		if strings.ContainsRune(s, '—') {
			t.Errorf("%s has an em dash", name)
		}
		if m := filler.FindAllString(s, -1); m != nil {
			t.Errorf("%s has filler words %q", name, m)
		}
	}
}

// TestChatFont: Pixelify Sans and its licence are the files at google/fonts commit
// 0bedc6c6c759146230b4ccf176ae6e2054dd5ea2, ofl/pixelifysans/PixelifySans[wght].ttf and OFL.txt
// (git blobs 2d7eb388ee499fbcf3e992723ec409c095640104 and 6aa5bfbae9e8654b83e5fff942b9540830403022), unchanged.
func TestChatFont(t *testing.T) {
	for name, want := range map[string]string{
		"fonts/PixelifySans.ttf":     "9ba86cd010a4de309d263ceff8e8044092c9db7efda869620cb9ff1c4389e8a5",
		"fonts/OFL-PixelifySans.txt": "b66ba46f511a851ab09998b5a5a9fdbb102545a3864cb993095e1745996873a7",
	} {
		sum := sha256.Sum256([]byte(readChat(t, name)))
		if got := hex.EncodeToString(sum[:]); got != want {
			t.Errorf("%s: sha256 %s, want %s", name, got, want)
		}
	}
	if !strings.Contains(readChat(t, "fonts/OFL-PixelifySans.txt"), "SIL OPEN FONT LICENSE Version 1.1") {
		t.Error("the licence is not the OFL")
	}
	if path.Ext("PixelifySans.ttf") != ".ttf" || chatTypes[".ttf"] != "font/ttf" {
		t.Error("the font's type")
	}
}

// TestChatMediaSupport verifies the messenger wires up /image, /speak, a Speak button on answers,
// and microphone/file transcription using blob: object URLs under the strict CSP.
func TestChatMediaSupport(t *testing.T) {
	html, js, css := readChat(t, "messenger.html"), readChat(t, "messenger.js"), readChat(t, "messenger.css")
	for _, want := range []string{
		`id="mic"`, `id="audio-pick"`, `id="audio-file"`, `type="file"`, `accept="audio/*"`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("messenger.html lacks %q", want)
		}
	}
	for _, want := range []string{
		`name: "image"`, `name: "speak"`,
		`"/images/generations"`, `"/audio/speech"`, `"/audio/transcriptions"`,
		`URL.createObjectURL(`, `URL.revokeObjectURL(`,
		`answer-actions`, `"Speak"`, `MediaRecorder`, `new FormData()`,
	} {
		if !strings.Contains(js, want) {
			t.Errorf("messenger.js lacks %q", want)
		}
	}
	for _, want := range []string{
		`.media-gallery`, `.media-img`, `.media-audio`, `.answer-actions`, `#mic[aria-pressed="true"]`,
	} {
		if !strings.Contains(css, want) {
			t.Errorf("messenger.css lacks %q", want)
		}
	}
}

// TestChatQueueAndRetryUX verifies the messenger shows live wait/queue status with an elapsed
// timer and offers a Try again button on 429/503 contention errors.
func TestChatQueueAndRetryUX(t *testing.T) {
	js, css := readChat(t, "messenger.js"), readChat(t, "messenger.css")
	for _, want := range []string{
		`function startWaiting(`, `setInterval(`, `clearInterval(`,
		`"Waiting in line on "`, `function addRetry(`, `"Try again"`, `"retry-bar"`,
	} {
		if !strings.Contains(js, want) {
			t.Errorf("messenger.js lacks %q", want)
		}
	}
	if !strings.Contains(css, `.retry-bar`) {
		t.Error("messenger.css lacks .retry-bar")
	}
}

// TestChatImageProgress verifies the messenger requests streamed image progress and renders a
// CSP-safe native <progress> bar while handling SSE progress and completion events.
func TestChatImageProgress(t *testing.T) {
	js, css := readChat(t, "messenger.js"), readChat(t, "messenger.css")
	for _, want := range []string{
		`el("progress", "media-progress")`, `aria-label`, `"Image generation progress"`,
		`setProgress`, `image_generation.completed`, `total_steps`, `estimatedProgress`,
	} {
		if !strings.Contains(js, want) {
			t.Errorf("messenger.js lacks %q", want)
		}
	}
	for _, want := range []string{
		`.progress-wrap`, `.media-progress`,
		`.media-progress::-webkit-progress-value`, `.media-progress::-moz-progress-bar`,
	} {
		if !strings.Contains(css, want) {
			t.Errorf("messenger.css lacks %q", want)
		}
	}
	if strings.Contains(css, "max-width: 60rem;") {
		t.Error("messenger.css must not constrain .convo to 60rem (leaves empty left white space)")
	}
}

// TestChatComputeAttribution verifies generated images and audio render a dynamic community
// compute attribution caption using bidi-isolated provider and model names.
func TestChatComputeAttribution(t *testing.T) {
	js, css := readChat(t, "messenger.js"), readChat(t, "messenger.css")
	for _, want := range []string{
		`function mediaCredit(`, `"figcaption"`, `"media-credit"`,
		`"Powered by Community Compute · "`, `"Provider: "`, `" · Model: "`, `" · Time: "`,
		`media-credit-inline`,
	} {
		if !strings.Contains(js, want) {
			t.Errorf("messenger.js lacks %q", want)
		}
	}
	for _, want := range []string{`.media-credit`, `.media-credit-head`, `.media-credit-detail`, `.media-actions`} {
		if !strings.Contains(css, want) {
			t.Errorf("messenger.css lacks %q", want)
		}
	}
}

// TestChatCapabilityRouting verifies the messenger renders capability badges, prefers chat-capable
// boxes for chat contacts, and routes media requests to compatible online boxes.
func TestChatCapabilityRouting(t *testing.T) {
	html, js, css := readChat(t, "messenger.html"), readChat(t, "messenger.js"), readChat(t, "messenger.css")
	if !strings.Contains(html, `id="chat-caps"`) {
		t.Error("messenger.html lacks chat-caps")
	}
	for _, want := range []string{
		`CAP_LABELS`, `function boxSupports(`, `function resolveTarget(`, `function showCaps(`,
		`cap-badge`, `unsupportedMessage`,
	} {
		if !strings.Contains(js, want) {
			t.Errorf("messenger.js lacks %q", want)
		}
	}
	for _, want := range []string{`.cap-badges`, `.cap-badge`} {
		if !strings.Contains(css, want) {
			t.Errorf("messenger.css lacks %q", want)
		}
	}
}

// TestChatVideoSupport verifies the messenger wires /video for both synchronous video/* responses
// and async job polling (/v1/videos/{id} -> /v1/videos/{id}/content), styled with .media-video.
func TestChatVideoSupport(t *testing.T) {
	js, css := readChat(t, "messenger.js"), readChat(t, "messenger.css")
	for _, want := range []string{
		`videos: "Videos"`, `name: "video"`, `usage: "/video <prompt>"`, `async function runVideo(`,
		`"/videos"`, `"/content"`, `el("video", "media-video")`,
	} {
		if !strings.Contains(js, want) {
			t.Errorf("messenger.js lacks %q", want)
		}
	}
	if !strings.Contains(css, `.media-video`) {
		t.Error("messenger.css lacks .media-video")
	}
}

// TestChatGroupRoomsAndUX verifies co-creative group rooms, full-screen maximized layout,
// Enter-to-send composer, and inline microphone icon button.
func TestChatGroupRoomsAndUX(t *testing.T) {
	html, js, css := readChat(t, "messenger.html"), readChat(t, "messenger.js"), readChat(t, "messenger.css")
	for _, want := range []string{`id="room-bar"`, `id="ask-ai"`, `class="mic-icon"`, `title="Send message (Enter)"`, `Co-Create Room`} {
		if !strings.Contains(html, want) {
			t.Errorf("messenger.html lacks %q", want)
		}
	}
	for _, want := range []string{`/api/rooms`, `new EventSource(`, `async function askRoomAI(`, `async function sendRoomInput(`} {
		if !strings.Contains(js, want) {
			t.Errorf("messenger.js lacks %q", want)
		}
	}
	for _, want := range []string{`.room-bar`, `.btn-mic`, `width: 100%;`} {
		if !strings.Contains(css, want) {
			t.Errorf("messenger.css lacks %q", want)
		}
	}
}

// chatFunc is the body of the messenger function named name, at the page script's indent.
func chatFunc(t *testing.T, js, name string) string {
	t.Helper()
	body := regexp.MustCompile(`(?s)\n    (async )?function ` + name + `\([^)]*\) \{\n.*?\n    \}\n`).FindString(js)
	if body == "" {
		t.Fatalf("messenger.js has no function %s", name)
	}
	return body
}

// TestChatRoomsTakeAKey pins the room code in messenger.js (ADR 0032). Opening a room and posting
// in one send the page's key in Authorization, and with no key the room bar says to get one, in
// the key field's words and with its link. A refusal shows the gateway's own words, and a 401
// forgets the key. A human or AI line's label and a member end in the tag, with the typed name
// isolated, and once the page has posted, its own lines are known by its tag. An AI post names a
// box only when the answer named one. The join note says what the gateway holds and for how long,
// and the hint shows a code of the new shape. TestChatRooms in test/browser walks the same steps
// in Chrome.
func TestChatRoomsTakeAKey(t *testing.T) {
	js := readChat(t, "messenger.js")
	getJSON := chatFunc(t, js, "getJSON")
	if !strings.Contains(getJSON, `init.headers.Authorization = "Bearer " + bearer;`) {
		t.Error("getJSON cannot send a bearer key")
	}
	roomPost := chatFunc(t, js, "roomPost")
	if !strings.Contains(roomPost, "return getJSON(url, body, key);") {
		t.Errorf("roomPost does not send the page's key: %s", roomPost)
	}
	for _, name := range []string{"createNewRoom", "postToRoom"} {
		body := chatFunc(t, js, name)
		if !strings.Contains(body, `await roomPost("/api/rooms`) || strings.Contains(body, "getJSON(") {
			t.Errorf("%s does not open or post through roomPost", name)
		}
	}
	needsKey := chatFunc(t, js, "roomNeedsKey")
	for _, want := range []string{`"Paste an API key first."`, `"Get a key"`, `ui.getKey.href`, `ui.roomMeta.replaceChildren(`} {
		if !strings.Contains(needsKey, want) {
			t.Errorf("roomNeedsKey lacks %s", want)
		}
	}
	for _, name := range []string{"createNewRoom", "postToRoom", "sendRoomInput"} {
		if !strings.Contains(chatFunc(t, js, name), "if (roomNeedsKey()) {") {
			t.Errorf("%s goes ahead with no key", name)
		}
	}

	refusal := chatFunc(t, js, "roomRefusal")
	for _, want := range []string{"if (r.status === 401) {\n        forgetKey(\"The gateway refused this key. Paste another one.\");",
		`return (r.data && r.data.error && r.data.error.message) || fallback;`} {
		if !strings.Contains(refusal, want) {
			t.Errorf("roomRefusal lacks %s", want)
		}
	}
	for name, want := range map[string]string{
		"createNewRoom": `updateRoomUI(roomRefusal(r, "Could not create a room right now."));`,
		"postToRoom":    `note(groupPreset, "system", roomRefusal(r, "Could not send to room."));`,
	} {
		if !strings.Contains(chatFunc(t, js, name), want) {
			t.Errorf("%s does not show the gateway's refusal: want %s", name, want)
		}
	}

	appendMsg := chatFunc(t, js, "appendRoomMessage")
	for _, want := range []string{`ROOM_TAG_RE.test(m.tag) ? " #" + m.tag : ""`, `const member = m.author + tag;`,
		`state.room.members.push(member);`, `isolated(m.author || "Guest") + tag`,
		`(m.box && m.model ? m.box + " · " + isolated(m.model) : isolated(m.author || "AI")) + tag`,
		`m.kind === "human" && (state.room.myTag` + "\n        ? m.tag === state.room.myTag"} {
		if !strings.Contains(appendMsg, want) {
			t.Errorf("appendRoomMessage lacks %s", want)
		}
	}
	if !strings.Contains(chatFunc(t, js, "postToRoom"), "state.room.myTag = r.data.tag;") {
		t.Error("postToRoom does not keep the tag the gateway gave this page's post")
	}
	for _, name := range []string{"joinRoom", "leaveRoom"} {
		if !strings.Contains(chatFunc(t, js, name), `state.room.myTag = "";`) {
			t.Errorf("%s keeps the last room's tag", name)
		}
	}
	if !strings.Contains(chatFunc(t, js, "memberText"), `return i > 0 ? isolated(m.slice(0, i)) + m.slice(i) : isolated(m);`) {
		t.Error("memberText does not isolate the typed name")
	}
	if !strings.Contains(chatFunc(t, js, "updateRoomUI"), `"Participants: " + rm.members.map(memberText).join(", ")`) {
		t.Error("the member list does not go through memberText")
	}
	if !strings.Contains(js, "const ROOM_TAG_RE = /^[a-z2-7]{5}$/;") {
		t.Error("messenger.js has no ROOM_TAG_RE")
	}

	ask := chatFunc(t, js, "askRoomAI")
	if strings.Contains(ask, "servedBox || boxLabelName(box)") || !strings.Contains(ask, "if (servedBox) {\n          post.box = servedBox;") {
		t.Error("askRoomAI names a box it does not know")
	}

	join := chatFunc(t, js, "joinRoom")
	if !strings.Contains(join, `". Messages stay in the gateway's memory until the room is idle for 45 minutes, and anyone with the room code can read them.`) {
		t.Error("the join note does not say what the gateway holds")
	}
	hint := regexp.MustCompile(`for example ([a-z]+-[23456789abcdefghjkmnpqrstuvwxyz]{8})\)`).FindStringSubmatch(join)
	if hint == nil {
		t.Error("the room hint's example code is not a word, a hyphen and 8 code characters")
	}
}

// TestChatRoomLiveText: the room bar tells a stream the gateway refused, which an EventSource
// never opens again, from one that dropped and reconnects. The browser hides why a stream was
// refused, so the page reads the room once and words its advice by that answer.
// TestChatRoomStreamRefused in test/browser walks it in Chrome.
func TestChatRoomLiveText(t *testing.T) {
	js := readChat(t, "messenger.js")
	for name, want := range map[string][]string{
		"roomLiveText": {
			`readyState === EventSource\.CLOSED\) \{\s+return state\.room\.stopped \|\| "Live updates stopped\."`,
			`readyState === EventSource\.CONNECTING \? "Reconnecting\.\.\." : "Connected live"`,
		},
		"roomStoppedText": {
			`status === 404\) \{\s+return "This room has closed\. Copy what you want to keep: leaving clears it from this page\."`,
			`status === 429\) \{\s+return "Live updates stopped\. Leave the room, wait a minute, then join again\."`,
			`status === 200\) \{\s+return "Live updates stopped\. Too many people may be watching from this address\. Leave the room and join again later\."`,
			`return "Live updates stopped, and this room may have closed\. Copy what you want to keep: leaving clears it from this page\."`,
		},
		"joinRoom": {
			`addEventListener\("error", \(\) => roomStreamError\(es, snap\.code\)\);`,
			`state\.room\.es\.close\(\);[^\n]*\n\s+\}\n\s+const es = new EventSource`,
		},
		"roomStreamError": {`updateRoomUI\(roomLiveText\(\)\);`},
		"postToRoom":      {`updateRoomUI\(roomLiveText\(\)\);`},
	} {
		body := chatFunc(t, js, name)
		for _, re := range want {
			if !regexp.MustCompile(re).MatchString(body) {
				t.Errorf("%s does not match %s", name, re)
			}
		}
	}
}

// TestChatCouncilSupport verifies /council fans out across online chat boxes via callBox and
// synthesizes a consensus answer without adding extra fetch sites.
func TestChatCouncilSupport(t *testing.T) {
	js := readChat(t, "messenger.js")
	for _, want := range []string{
		`name: "council"`, `usage: "/council <prompt>"`, `async function runCouncil(`,
		`await askPanel(panel, ctl.signal, `, `await askPanel(reviewers, ctl.signal, `, `Council Consensus (via `,
	} {
		if !strings.Contains(js, want) {
			t.Errorf("messenger.js lacks %q", want)
		}
	}
}

// TestChatPanelDeadlines pins how long quorum, peer review and hands-free speech wait (ADR 0055).
// The browser tests in test/browser/voice_test.go shorten these waits by their values.
func TestChatPanelDeadlines(t *testing.T) {
	js := readChat(t, "messenger.js")
	for _, want := range []string{
		`const PANEL_SIZE = 5;`, `const PANEL_ENOUGH = 2;`, `const PANEL_GRACE_MS = 8000;`,
		`const PANEL_ORDER_WAIT_MS = 2000;`, `const PANEL_WAIT_MS = 45000;`, `const PANEL_LAST_WAIT_MS = 150000;`,
		`const SYNTHESIS_WAIT_MS = 45000;`, `const SYNTHESIS_TRIES = 3;`, `const VOICE_SPEECH_WAIT_MS = 60000;`,
		`const VOICE_CHAT_WAIT_MS = 120000;`, `const VOICE_HEAR_WAIT_MS = 120000;`, `const VOICE_IMAGE_WAIT_MS = 300000;`,
	} {
		if !strings.Contains(js, want) {
			t.Errorf("messenger.js lacks %q", want)
		}
	}
}

// TestChatUnifiedPoolMultimodalAndMobile verifies #185: unified Community Pool (/v1) mode with
// per-turn Hero Box provenance, multimodal vision photo attachments (file picker, paste and drop),
// cross-box context preservation, quick reply actions (Copy, Regenerate, Speak), and mobile-first
// horizontal contact tabs.
func TestChatUnifiedPoolMultimodalAndMobile(t *testing.T) {
	html, js, css := readChat(t, "messenger.html"), readChat(t, "messenger.js"), readChat(t, "messenger.css")
	for _, want := range []string{
		`id="attach-strip"`, `id="image-pick"`, `id="image-file"`, `accept="image/*"`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("messenger.html lacks %q", want)
		}
	}
	for _, want := range []string{
		`const POOL_ID = "__pool__"`,
		`function buildPoolBox(`,
		`function buildHistoryMessages(`,
		`async function prepareImageAttachment(`,
		`"X-CT-Box"`, `"X-CT-Model"`, `obj.communitytokens`,
		`"Served by "`, `"Context carried from "`,
		`"image_url"`, `"Copy"`, `"Regenerate"`,
		`"paste"`, `"drop"`,
	} {
		if !strings.Contains(js, want) {
			t.Errorf("messenger.js lacks %q", want)
		}
	}
	for _, want := range []string{
		`.attach-strip`, `.attach-chip`, `.attach-gallery`, `.attach-thumb`,
		`.turn-provenance`, `.handoff`, `overflow-x: auto`,
	} {
		if !strings.Contains(css, want) {
			t.Errorf("messenger.css lacks %q", want)
		}
	}
}

// TestChatNaturalMultimodalAndAppShell verifies #190: ChatGPT-style one-tap Image/Video buttons,
// LLM-directed natural-language image/video routing (plus direct-intent rescue), single-row
// toolbar with collapsible Options, chat-dominant layout with compact footer, and fixed 100dvh
// mobile app shell.
func TestChatNaturalMultimodalAndAppShell(t *testing.T) {
	html, js, css := readChat(t, "messenger.html"), readChat(t, "messenger.js"), readChat(t, "messenger.css")
	for _, want := range []string{
		`id="mode-image"`, `id="mode-video"`, `id="options-toggle"`, `id="options-panel"`,
		`class="foot-details"`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("messenger.html lacks %q", want)
		}
	}
	for _, want := range []string{
		`composeMode`, `function poolHasCap(`, `function parseMediaDirective(`,
		`function detectDirectMediaIntent(`, `[[GENERATE_IMAGE:`, `[[GENERATE_VIDEO:`,
		`function setComposeMode(`,
	} {
		if !strings.Contains(js, want) {
			t.Errorf("messenger.js lacks %q", want)
		}
	}
	for _, want := range []string{
		`.btn-mode[aria-pressed="true"]`, `.options-panel`, `.foot-details`,
		`overflow: hidden;`, `grid-template-rows: auto minmax(0, 1fr);`,
	} {
		if !strings.Contains(css, want) {
			t.Errorf("messenger.css lacks %q", want)
		}
	}
}

// TestChatUnifiedComposerAndVoiceUX verifies the ChatGPT-style unified prompt box (Send inside
// the prompt box transforming into Stop with an accidental-click guard), non-overflowing header
// capability chips, live voice recording bar with Cancel + optional auto-send, and unanchored
// casual/voice media intent routing.
func TestChatUnifiedComposerAndVoiceUX(t *testing.T) {
	html, js, css := readChat(t, "messenger.html"), readChat(t, "messenger.js"), readChat(t, "messenger.css")
	for _, want := range []string{
		`class="compose-input compose-box"`, `class="compose-bar"`, `class="compose-actions"`,
		`id="rec-bar"`, `id="rec-status"`, `id="rec-cancel"`, `id="voice-auto-send"`,
		`id="stop" class="btn btn-stop compose-submit" type="button" disabled hidden`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("messenger.html lacks %q", want)
		}
	}
	for _, want := range []string{
		`recBar`, `recStatus`, `recCancel`, `voiceAutoSend`,
		`armStopGuard`, `clearStopGuard`, `cancelRecording`,
		`Do not claim to be text-only`,
	} {
		if !strings.Contains(js, want) {
			t.Errorf("messenger.js lacks %q", want)
		}
	}
	for _, want := range []string{
		`.compose-box`, `.compose-bar`, `.compose-actions`, `.rec-bar`, `.rec-dot`,
		`.cap-badges`, `overflow-x: auto`,
	} {
		if !strings.Contains(css, want) {
			t.Errorf("messenger.css lacks %q", want)
		}
	}
}

// TestChatQuorumPeerReviewAndNativeTools verifies #201: multimodal quorum (/quorum + natural
// language), one-click and natural-language peer review (Verify), safe client-side OpenAI tool
// calling on allow_tools boxes, and visible Hero Box chain provenance.
func TestChatQuorumPeerReviewAndNativeTools(t *testing.T) {
	js, css := readChat(t, "messenger.js"), readChat(t, "messenger.css")
	for _, want := range []string{
		`allowTools`, `function buildClientTools(`, `function evalMathExpr(`,
		`function runLocalTool(`, `function detectDirectWorkflowIntent(`,
		`function runPeerReview(`, `function extractMessageText(`, `function workflowMaxTokens(`,
		`[[QUORUM:`, `[[PEER_REVIEW:`,
		`name: "quorum"`, `name: "verify"`, `"Verify"`,
		`ask_community_quorum`, `peer_review_last_answer`, `inspect_community_pool`,
		`quorum-drawer`, `peer-review-card`, `chain-pill`,
	} {
		if !strings.Contains(js, want) {
			t.Errorf("messenger.js lacks %q", want)
		}
	}
	for _, bad := range []string{`max_tokens: 350`, `max_tokens: 450`} {
		if strings.Contains(js, bad) {
			t.Errorf("messenger.js must not hardcode low %q that starves thinking models", bad)
		}
	}
	for _, want := range []string{
		`.quorum-drawer`, `.peer-review-card`, `.peer-verdict`, `.chain-pill`,
	} {
		if !strings.Contains(css, want) {
			t.Errorf("messenger.css lacks %q", want)
		}
	}
}

// TestChatPortableConversationsAndPersonas verifies #28 (save/load conversations & Markdown export)
// and #29 (portable persona export/import with reconstructed-context seam and Harrison guardrails).
func TestChatPortableConversationsAndPersonas(t *testing.T) {
	html, js, css := readChat(t, "messenger.html"), readChat(t, "messenger.js"), readChat(t, "messenger.css")
	for _, want := range []string{
		`id="save-chat"`, `id="export-md"`, `id="load-chat"`, `id="load-chat-file"`,
		`id="export-persona"`, `id="import-persona"`, `id="import-persona-file"`,
		`id="persona-editor"`, `id="persona-name"`, `id="persona-system"`, `id="persona-summary"`,
		`id="persona-generate"`, `id="persona-continue"`, `id="persona-download"`,
		`id="persona-guardrails"`, `id="persona-seam"`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("messenger.html lacks %q", want)
		}
	}
	for _, want := range []string{
		`"communitytokens.conversation"`, `"communitytokens.persona"`,
		`"reconstructed_context"`, `RECONSTRUCTED CONTEXT`,
		`MAX_CHAT_FILE_BYTES`, `MAX_PERSONA_FILE_BYTES`,
		`function buildConversationPayload(`, `function buildMarkdownTranscript(`,
		`function loadConversationData(`, `function openPersonaEditor(`,
		`function generatePersonaSummary(`, `function importPersonaData(`,
		`name: "save"`, `name: "export"`, `name: "load"`, `name: "persona"`,
	} {
		if !strings.Contains(js, want) {
			t.Errorf("messenger.js lacks %q", want)
		}
	}
	for _, want := range []string{
		`.options-files`, `.persona-editor`, `.persona-seam`, `.persona-card`,
	} {
		if !strings.Contains(css, want) {
			t.Errorf("messenger.css lacks %q", want)
		}
	}
}

// TestChatSessionEndedRecovery verifies #255: messenger.js detects a 401 session-ended answer,
// forgets the expired key, and offers a one-tap button to mint a fresh 24-hour session key via
// POST /api/keys without adding extra fetch sites.
func TestChatSessionEndedRecovery(t *testing.T) {
	js := readChat(t, "messenger.js")
	for _, want := range []string{
		`function isSessionEnded(`,
		`"session ended"`,
		`async function mintSessionKey(`,
		`getJSON("/api/keys", { accept: true, session: true })`,
		`function forgetSessionEnded(`,
		`"Start new session"`,
	} {
		if !strings.Contains(js, want) {
			t.Errorf("messenger.js lacks %q", want)
		}
	}
}

// TestChatQuickStartOnboarding verifies #247: /messenger greets a visitor without a key with a
// mobile-friendly Start Public AI Chat card, explicit privacy notice acceptance, one-tap session
// key minting in page memory, and a secondary developer key paste toggle.
func TestChatQuickStartOnboarding(t *testing.T) {
	html, js, css := readChat(t, "messenger.html"), readChat(t, "messenger.js"), readChat(t, "messenger.css")
	for _, want := range []string{
		`id="quick-start"`,
		`id="quick-start-title"`,
		`Start Public AI Chat`,
		`id="quick-start-btn"`,
		`Accept &amp; Start Chatting`,
		`id="quick-start-status"`,
		`id="quick-start-paste"`,
		`Have a developer API key? Paste it`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("messenger.html lacks %q", want)
		}
	}
	for _, want := range []string{
		`quickStart: $("quick-start")`,
		`quickStartBtn: $("quick-start-btn")`,
		`quickStartPaste: $("quick-start-paste")`,
		`show-key-paste`,
		`"Session active"`,
	} {
		if !strings.Contains(js, want) {
			t.Errorf("messenger.js lacks %q", want)
		}
	}
	for _, want := range []string{`.quick-start`, `.quick-start-btn`, `.show-key-paste`} {
		if !strings.Contains(css, want) {
			t.Errorf("messenger.css lacks %q", want)
		}
	}
}

// TestChatRememberSessionKey verifies #324 (ADR 0041): /messenger remembers 24-hour session keys
// in localStorage behind a default-checked checkbox with a shared-device warning, expires stale
// entries on load, clears storage on 401 and Forget session, and keeps permanent developer keys
// and #k= hand-off keys out of localStorage.
func TestChatRememberSessionKey(t *testing.T) {
	html, js, css := readChat(t, "messenger.html"), readChat(t, "messenger.js"), readChat(t, "messenger.css")
	text := regexp.MustCompile(`\s+`).ReplaceAllString(html, " ")
	for _, want := range []string{
		`id="quick-start-remember"`,
		`Remember this 24-hour session on this device`,
		`id="quick-start-warning"`,
		`Stored in this browser for up to 24 hours. Uncheck on a shared or public computer.`,
		`aria-describedby="quick-start-warning"`,
	} {
		if !strings.Contains(text, want) {
			t.Errorf("messenger.html lacks %q", want)
		}
	}
	rememberInput := regexp.MustCompile(`<input\b[^>]*\bid="quick-start-remember"[^>]*>`).FindString(html)
	if !strings.Contains(rememberInput, `type="checkbox"`) || !regexp.MustCompile(`\bchecked\b`).MatchString(rememberInput) {
		t.Errorf("quick-start-remember input %q must be a checkbox checked by default", rememberInput)
	}
	for _, want := range []string{
		`const SESSION_STORAGE_KEY = "ct.messenger.session.v1";`,
		`function readStoredSession(`,
		`function saveStoredSession(`,
		`function clearStoredSession(`,
		`Date.parse(`,
		`Date.now() >=`,
		`"Forget session"`,
		`quickStartRemember: $("quick-start-remember")`,
	} {
		if !strings.Contains(js, want) {
			t.Errorf("messenger.js lacks %q", want)
		}
	}
	if top, _, ok := strings.Cut(js, `document.addEventListener("DOMContentLoaded"`); !ok || strings.Contains(top, "saveStoredSession(") {
		t.Error("top-level #k= fragment handler must not write keys to localStorage")
	}
	if useKeyBody := chatFunc(t, js, "useKey"); strings.Contains(useKeyBody, "saveStoredSession(") || strings.Contains(useKeyBody, "localStorage") {
		t.Error("useKey must not write manual developer keys to localStorage")
	}
	for _, name := range []string{"forgetKey", "forgetSessionEnded"} {
		if !strings.Contains(chatFunc(t, js, name), "clearStoredSession()") {
			t.Errorf("%s does not clear stored session key", name)
		}
	}
	mintBody := chatFunc(t, js, "mintSessionKey")
	if !strings.Contains(mintBody, "saveStoredSession(") || !strings.Contains(mintBody, "expires_at") {
		t.Error("mintSessionKey does not store session key with expires_at")
	}
	if !strings.Contains(chatFunc(t, js, "forgetSessionEnded"), "quickStartRemember") {
		t.Error("forgetSessionEnded does not wire the remember choice on 401 recovery")
	}
	for _, want := range []string{`.quick-start-remember`, `.quick-start-warning`} {
		if !strings.Contains(css, want) {
			t.Errorf("messenger.css lacks %q", want)
		}
	}
}

// TestChatVoiceAndSimpleMode verifies the messenger defaults to George (bm_george) for Kokoro TTS,
// hides extra media buttons behind Advanced mode, and provides Text and hands-free Voice modes.
func TestChatVoiceAndSimpleMode(t *testing.T) {
	html, js, css := readChat(t, "messenger.html"), readChat(t, "messenger.js"), readChat(t, "messenger.css")
	for _, want := range []string{
		`id="tts-voice"`, `value="bm_george" selected`, `George (British male)`,
		`id="chat-mode-text"`, `id="chat-mode-voice"`,
		`id="advanced-toggle"`, `id="advanced-mode-check"`,
		`id="compose-advanced" class="compose-advanced" hidden`,
		`id="voice-stage" class="voice-stage" role="region" aria-label="Hands-free voice chat" hidden`,
		`id="voice-talk-btn"`, `id="voice-pause-btn"`, `id="voice-to-text-btn"`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("messenger.html lacks %q", want)
		}
	}
	for _, want := range []string{
		`const DEFAULT_TTS_VOICE = "bm_george";`,
		`function selectedVoice(`,
		`function speechPlainText(`,
		`function setAdvancedMode(`,
		`function setInteractionMode(`,
		`function startHandsFreeListening(`,
		`function stopHandsFree(`,
		`voice: selectedVoice(p)`,
	} {
		if !strings.Contains(js, want) {
			t.Errorf("messenger.js lacks %q", want)
		}
	}
	if strings.Contains(js, `voice: "alloy"`) {
		t.Error(`messenger.js should not hardcode voice: "alloy"`)
	}
	for _, want := range []string{
		`.chat-mode-switch`, `.compose-advanced`, `.voice-stage`, `.voice-talk-btn`,
	} {
		if !strings.Contains(css, want) {
			t.Errorf("messenger.css lacks %q", want)
		}
	}
}

// TestChatPersonalizationAndIdentityAnchors verifies decoupled assistant display name, Kokoro
// voice separation, opt-in local preference persistence, and built-in Identity Anchor examples.
func TestChatPersonalizationAndIdentityAnchors(t *testing.T) {
	html, js, css := readChat(t, "messenger.html"), readChat(t, "messenger.js"), readChat(t, "messenger.css")
	for _, want := range []string{
		`id="identity-panel"`, `id="assistant-name"`, `id="user-name"`,
		`id="identity-template"`, `value="harrison"`, `value="welcome"`,
		`id="identity-anchor"`, `id="identity-use-prompt"`, `id="identity-remember"`,
		`id="identity-apply"`, `id="identity-reset"`, `id="identity-status"`,
		`id="voice-stage-engine"`, `src="/_/img/wizard-128.png"`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("messenger.html lacks %q", want)
		}
	}
	for _, want := range []string{
		`const IDENTITY_STORAGE_KEY = "ct.messenger.identity.v1";`,
		`const IDENTITY_TEMPLATES =`,
		`function assistantDisplayName(`,
		`function buildIdentityBlock(`,
		`function readStoredIdentity(`,
		`function saveStoredIdentity(`,
		`function clearStoredIdentity(`,
		`function applyIdentitySettings(`,
		`"Underlying voice: "`,
		`avatar: "/_/img/wizard-128.png"`,
	} {
		if !strings.Contains(js, want) {
			t.Errorf("messenger.js lacks %q", want)
		}
	}
	for _, want := range []string{`.identity-panel`, `.voice-stage-engine`} {
		if !strings.Contains(css, want) {
			t.Errorf("messenger.css lacks %q", want)
		}
	}
}

// TestChatWin95DialogUX verifies #388: Options opens as a classic Win95 dialog with titlebar [x],
// property-sheet tabs, Apply & Close, OK / Cancel footer, Escape dismissal, chat-header identity
// pill, and a Back button on developer key paste.
func TestChatWin95DialogUX(t *testing.T) {
	html, js, css := readChat(t, "messenger.html"), readChat(t, "messenger.js"), readChat(t, "messenger.css")
	for _, want := range []string{
		`id="options-close"`, `id="options-ok"`, `id="options-cancel"`,
		`id="identity-apply-close"`, `id="identity-badge"`, `id="key-cancel"`,
		`role="dialog"`, `role="tablist"`, `role="tabpanel"`, `aria-controls="options-body"`, `data-opt-tab="identity"`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("messenger.html lacks %q", want)
		}
	}
	for _, want := range []string{
		`function openOptions(`, `function closeOptions(`, `function setOptionsTab(`,
		`function cancelKeyPaste(`, `e.key !== "Escape" || e.defaultPrevented`, `optionsOpenVoice`, `ui.identityApplyClose`,
	} {
		if !strings.Contains(js, want) {
			t.Errorf("messenger.js lacks %q", want)
		}
	}
	for _, want := range []string{
		`.options-titlebar`, `.options-close-btn`, `.options-tabs`, `.options-footer`, `.identity-badge`,
	} {
		if !strings.Contains(css, want) {
			t.Errorf("messenger.css lacks %q", want)
		}
	}
}
