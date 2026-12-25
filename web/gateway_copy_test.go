package web

import (
	"io/fs"
	"regexp"
	"strings"
	"testing"
)

// TestPagesNameTheirOwnGateway: every gateway serves these same pages (ADR 0062), so none of them
// says it is the Vancouver gateway or the hub, and none gives the hub's address as its own. The
// address stands in the markup only where a script puts the page's own host in its place. Box
// Fighters is one app for all of them, at one address (ADR 0066).
func TestPagesNameTheirOwnGateway(t *testing.T) {
	comment := regexp.MustCompile(`(?m)^\s*//.*$|(?s)<!--.*?-->`)
	allowed := regexp.MustCompile(`https://fighters\.app\.communitytokens\.org/|>fighters\.app\.communitytokens\.org<|github\.com/economyofwisdom/communitytokens\.org|data-site-host>communitytokens\.org<|=== "communitytokens\.org"`)
	read := func(fsys fs.FS, name string) string {
		b, err := fs.ReadFile(fsys, name)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	pages := map[string]string{"chat/messenger.html": read(chatFiles, "chat/messenger.html"), "chat/messenger.js": read(chatFiles, "chat/messenger.js")}
	entries, err := fs.ReadDir(files, ".")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".html") || strings.HasSuffix(e.Name(), ".js") {
			pages[e.Name()] = read(files, e.Name())
		}
	}
	if len(pages) < 10 {
		t.Fatalf("found %d pages and scripts", len(pages))
	}
	for name, text := range pages {
		text = allowed.ReplaceAllString(comment.ReplaceAllString(text, ""), "")
		for _, bad := range []string{"Vancouver Community", "For example Vancouver", "THIS HUB", "communitytokens.org"} {
			if i := strings.Index(text, bad); i >= 0 {
				t.Errorf("%s says %q: %s", name, bad, text[max(0, i-60):min(len(text), i+60)])
			}
		}
	}
	for _, c := range []struct{ script, text string }{
		{"app.js", `querySelectorAll("[data-site-host]")`},
		{"dashboard.js", `querySelectorAll("[data-site-host]")`},
		{"app.js", `"/install.sh | " + server + "sh -s -- --update"`},
	} {
		if !strings.Contains(pages[c.script], c.text) {
			t.Errorf("%s lacks %s", c.script, c.text)
		}
	}
}
