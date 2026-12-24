package web

import (
	"strings"
	"testing"
)

// TestGatewayChoiceStartsTheForm: the enrollment form starts with "Choose your gateway" and the line
// that names the gateway it enrolls on, before the invite field. Another gateway is a link to that
// gateway's origin with no referrer, its texts are isolated, and the page sends an invite to its own
// address alone.
func TestGatewayChoiceStartsTheForm(t *testing.T) {
	html, app := read(t, "index.html"), read(t, "app.js")
	last := -1
	for _, want := range []string{`<form id="enroll-form"`, `>Choose your gateway</h3>`, `id="gateway-list"`, `id="enroll-gateway"`, `<input id="invite"`} {
		i := strings.Index(html, want)
		if i <= last {
			t.Errorf("index.html: %q is missing or out of order", want)
		}
		last = i
	}
	for _, want := range []string{`call("GET", "/api/constellation")`, `card.href = origin + "/#share-your-computer";`,
		`card.rel = "noopener noreferrer";`, `part("bdi", "gateway-name"`, `part("bdi", "gateway-place"`, `part("span", "gateway-id", "ID: " + gw.id)`,
		`call("POST", "/api/enroll/start"`} {
		if !strings.Contains(app, want) {
			t.Errorf("app.js lacks %q", want)
		}
	}
}
