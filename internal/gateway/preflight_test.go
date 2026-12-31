package gateway

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestPreflightMaxAge (#288, ADR 0109): a browser may keep the answer to its question before a call to a box or to the
// pool for ten minutes, so a chat asks once in that time. Who may call stays as ADR 0065 has it. Any other
// path of the apex answers OPTIONS without Access-Control-Max-Age.
func TestPreflightMaxAge(t *testing.T) {
	t.Parallel()
	e := newGatewayEnv(t, nil)
	e.enroll("sevslaptop", testCard("sevs-mbp"), "")
	ask := func(method, host, path string) http.Header {
		r := httptest.NewRequestWithContext(t.Context(), method, path, nil)
		r.Host = host
		r.Header.Set("Origin", "https://communitytokens.org")
		r.Header.Set("Access-Control-Request-Method", "POST")
		r.Header.Set("Access-Control-Request-Headers", "authorization,content-type")
		return e.serve(r).hdr
	}
	const chat = "/v1/chat/completions"
	for _, tc := range []struct{ host, origin string }{
		{"sevslaptop.communitytokens.org", "https://communitytokens.org"},
		{"sevslaptop.gateway.communitytokens.org", "https://communitytokens.org"},
		{"communitytokens.org", "*"},
		{"gateway.communitytokens.org", "*"},
	} {
		h := ask(http.MethodOptions, tc.host, chat)
		if got := h.Get("Access-Control-Max-Age"); got != "600" {
			t.Errorf("%s: Access-Control-Max-Age %q, want 600", tc.host, got)
		}
		if got := h.Get("Access-Control-Allow-Origin"); got != tc.origin {
			t.Errorf("%s: Access-Control-Allow-Origin %q, want %q", tc.host, got, tc.origin)
		}
		if got := ask(http.MethodPost, tc.host, chat).Get("Access-Control-Max-Age"); got != "" {
			t.Errorf("%s: the answer to a call has Access-Control-Max-Age %q, which only a preflight's needs", tc.host, got)
		}
	}
	for _, path := range []string{"/api/keys", "/api/boxes", "/"} {
		if got := ask(http.MethodOptions, "communitytokens.org", path).Get("Access-Control-Max-Age"); got != "" {
			t.Errorf("OPTIONS %s has Access-Control-Max-Age %q", path, got)
		}
	}
}
