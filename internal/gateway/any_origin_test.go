package gateway

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestSharedAPIAnswersAnyOrigin (#430, ADR 0065): a web app on any site may call the pool's /v1, and
// read the headers that credit the box. It brings a key in a header; no cookie or other credential
// of the browser is let through. A box's own address, and the /api/* routes that write, keep to the
// gateway's own site.
func TestSharedAPIAnswersAnyOrigin(t *testing.T) {
	e := newGatewayEnv(t, nil)
	e.enroll("sevslaptop", unifiedCard("host", []string{"qwen3:8b"}, []string{"chat"}), "")
	from := func(method, host, path string) apiResp {
		r := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader("{}"))
		r.Host = host
		r.Header.Set("Origin", "https://app.example.org")
		r.Header.Set("Content-Type", "application/json")
		if method == http.MethodOptions {
			r.Header.Set("Access-Control-Request-Method", "POST")
			r.Header.Set("Access-Control-Request-Headers", "authorization,content-type")
		}
		return e.serve(r)
	}
	const apex, pool = "communitytokens.org", "gateway.communitytokens.org"

	for _, host := range []string{pool, apex} {
		for _, path := range []string{"/v1/models", "/v1/chat/completions", "/v1/images/generations", "/v1/audio/speech", "/v1/audio/transcriptions", "/v1/videos"} {
			pre := from(http.MethodOptions, host, path)
			if pre.status != http.StatusNoContent || pre.hdr.Get("Access-Control-Allow-Origin") != "*" ||
				!strings.Contains(pre.hdr.Get("Access-Control-Allow-Headers"), "Authorization") {
				t.Errorf("preflight %s%s: %d %v", host, path, pre.status, pre.hdr)
			}
			if got := pre.hdr.Get("Access-Control-Allow-Credentials"); got != "" {
				t.Errorf("preflight %s%s lets credentials through: %q", host, path, got)
			}
		}
		// A refusal has to be readable as well, so that an app can say what is wrong.
		got := from(http.MethodPost, host, "/v1/chat/completions")
		if got.status != http.StatusUnauthorized || got.hdr.Get("Access-Control-Allow-Origin") != "*" ||
			got.hdr.Get("Access-Control-Expose-Headers") != "X-CT-Box, X-CT-Model, X-CT-Node-Kind, Retry-After" {
			t.Errorf("call without a key to %s: %d %v", host, got.status, got.hdr)
		}
	}

	if got := from(http.MethodOptions, "sevslaptop."+apex, "/v1/chat/completions").hdr.Get("Access-Control-Allow-Origin"); got != "https://"+apex {
		t.Errorf("a box's own address answers %q", got)
	}
	for _, route := range []struct{ method, path string }{
		{http.MethodPost, "/api/enroll/start"}, {http.MethodPost, "/api/enroll/redeem"}, {http.MethodPost, "/api/enroll/confirm"},
		{http.MethodPost, "/api/keys"}, {http.MethodPost, "/api/recommend"}, {http.MethodPatch, "/api/boxes/sevslaptop"},
		{http.MethodPost, "/api/banter"}, {http.MethodPost, "/api/showcase"}, {http.MethodPost, "/api/rooms"},
		{http.MethodPost, "/api/rooms/BEAR-1/messages"}, {http.MethodPost, "/api/browser-nodes/session"},
		{http.MethodPost, "/api/vouches"}, {http.MethodPost, "/api/vouches/revoke"}, {http.MethodPost, "/api/constellation/enroll"},
		{http.MethodPost, "/api/constellation/heartbeat"}, {http.MethodPost, "/api/constellation/leave"},
	} {
		got := from(route.method, apex, route.path)
		if got.status == http.StatusMethodNotAllowed || strings.Contains(string(got.body), `"message":"not found"`) {
			t.Errorf("%s %s: %d %s, so this test reaches no route", route.method, route.path, got.status, got.body)
		}
		for _, h := range []http.Header{got.hdr, from(http.MethodOptions, apex, route.path).hdr} {
			if h.Get("Access-Control-Allow-Origin") != "" || h.Get("Access-Control-Allow-Headers") != "" {
				t.Errorf("%s %s answers another site: %v", route.method, route.path, h)
			}
		}
	}
}
