package gateway

import (
	"net/http"
	"strings"
	"testing"
)

// TestLiveAppFrame: the two pages with the Box Fighters card may show that one address in a frame,
// and every other page keeps the site's own policy (ADR 0066).
func TestLiveAppFrame(t *testing.T) {
	e := newGatewayEnv(t, nil, func(g *Gateway) {
		g.Site = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("page")) })
	})
	want := wantCSP("https://*.communitytokens.org") + wantLiveAppFrame
	for _, path := range []string{"/", "/showcase"} {
		if got := e.do("GET", path, nil).want(t, 200).hdr.Get("Content-Security-Policy"); got != want {
			t.Errorf("%s: policy %q, want %q", path, got, want)
		}
	}
	for _, path := range []string{"/messenger", "/dashboard", "/security", "/hero", "/api/boxes", "/browser-node"} {
		if got := e.do("GET", path, nil).hdr.Get("Content-Security-Policy"); got == "" || strings.Contains(got, "frame-src") {
			t.Errorf("%s: policy %q, want one without a frame-src", path, got)
		}
	}
}
