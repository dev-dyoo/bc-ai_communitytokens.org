package gateway

import (
	"maps"
	"strings"
	"testing"
)

// TestShowcasePolicyAllowsOnlyEmbeddedMedia pins each rule a published page runs under (ADR 0064):
// pictures, video and sound load from data: URLs inside the page alone. Scripts, connections, fonts,
// forms and every other source stay off, and the sandbox grants nothing back.
func TestShowcasePolicyAllowsOnlyEmbeddedMedia(t *testing.T) {
	got := map[string]string{}
	for d := range strings.SplitSeq(showcasePreviewCSP, ";") {
		name, value, _ := strings.Cut(strings.TrimSpace(d), " ")
		if _, twice := got[name]; twice {
			t.Errorf("%s is given twice: browsers read the first alone", name)
		}
		got[name] = value
	}
	want := map[string]string{
		"sandbox": "", "default-src": "'none'", "img-src": "data:", "media-src": "data:", "style-src": "'unsafe-inline'",
		"font-src": "'none'", "script-src": "'none'", "connect-src": "'none'", "base-uri": "'none'", "form-action": "'none'",
		"frame-ancestors": "'self'",
	}
	if !maps.Equal(got, want) {
		t.Errorf("showcase policy\n got %v\nwant %v", got, want)
	}
}
