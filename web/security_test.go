package web

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

// TestSecurityRoute: /security serves the plain-language Security and Privacy FAQ page, and only
// at that address.
func TestSecurityRoute(t *testing.T) {
	h := Handler()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/security", nil))
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "text/html; charset=utf-8" || rec.Header().Get("ETag") == "" {
		t.Fatalf("/security: %d %q", rec.Code, rec.Header().Get("Content-Type"))
	}
	if !strings.Contains(rec.Body.String(), "Security &amp; Privacy") && !strings.Contains(rec.Body.String(), "Security and Privacy") {
		t.Error("/security does not serve the Security and Privacy FAQ page")
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodHead, "/security", nil))
	if rec.Code != http.StatusOK {
		t.Errorf("HEAD /security: %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/security", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST /security: %d", rec.Code)
	}
	for _, p := range []string{"/security.html", "/security/", "/security.js/"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, p, nil))
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s: %d", p, rec.Code)
		}
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/security.js", nil))
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "text/javascript; charset=utf-8" {
		t.Errorf("/security.js: %d %q", rec.Code, rec.Header().Get("Content-Type"))
	}
}

// TestSecurityPageCopy verifies /security answers all five core questions accurately against the
// verified codebase behaviour, follows house prose rules, and is linked from index.html and its
// #share-your-computer section.
func TestSecurityPageCopy(t *testing.T) {
	page := read(t, "security.html")
	text := visible(page)

	for _, want := range []string{
		"Can strangers access my files or computer if I share compute?",
		"What happens if someone sends an inappropriate or abusive prompt?",
		"Are my prompts logged or stored?",
		"How much power, bandwidth, or GPU does it use, and can I stop anytime?",
		"Who runs CommunityTokens.org?",
		// Q1: outbound-only, loopback, --allow-tools off by default, ADR 0012 caveat
		"zero listening ports",
		"127.0.0.1",
		"--allow-tools",
		"ADR 0012",
		// Q2: local model boundaries, --vouched-only, Ctrl-C, --slots, disable-box, NSFC + #173
		"--vouched-only",
		"Ctrl-C",
		"--slots",
		"disable-box",
		"NSFC",
		"#173",
		// Q3: exact prompt-handling wording, ADR 0029 (Proposed), ledger fields, Showcase, Co-Create rooms, /browser-node CSP & Cache Storage
		"The gateway reads each call to check limits and pass it on. It keeps counts and timings, and stores no prompt or answer text. The producer's computer can read your prompt.",
		"ADR 0029",
		"6-character",
		"Showcase",
		"45 minutes",
		"room code",
		"/browser-node",
		"huggingface.co",
		"hf.co",
		"raw.githubusercontent.com",
		"Cache Storage",
		// Q4: scheduling #229
		"#229",
		// Q5: Foundation, AGPL-3.0, CC BY-NC-ND 4.0, federated gateways #55, #167
		"Economy of Wisdom Foundation",
		"AGPL-3.0",
		"CC BY-NC-ND 4.0",
		"#55",
		"#167",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("security.html visible text lacks %q", want)
		}
	}
	if strings.Contains(text, "ADR 0021") {
		t.Error("security.html references ADR 0021 instead of ADR 0029")
	}

	// Linked from index.html nav and inside #share-your-computer.
	index := squash(read(t, "index.html"))
	if !strings.Contains(index, `<li><a href="/security">Security</a></li>`) {
		t.Error("index.html nav lacks a link to /security")
	}
	shareSec := regexp.MustCompile(`(?s)<section id="share-your-computer".*?</section>`).FindString(index)
	if !strings.Contains(shareSec, `href="/security"`) {
		t.Error("index.html #share-your-computer lacks a link to /security")
	}
	keySec := regexp.MustCompile(`(?s)<section id="get-an-api-key".*?</section>`).FindString(index)
	if !strings.Contains(keySec, `href="/security#community-rules"`) {
		t.Error("index.html #get-an-api-key lacks a link to /security#community-rules")
	}
	messenger := readChat(t, "messenger.html")
	if !strings.Contains(messenger, `href="/security#community-rules"`) {
		t.Error("messenger.html quick-start lacks a link to /security#community-rules")
	}
	for _, want := range []string{
		"Community Rules &amp; Acceptable Use",
		"prior written authorization",
		"Your activity is your responsibility",
		"#381",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("security.html Community Rules lacks %q", want)
		}
	}
}
