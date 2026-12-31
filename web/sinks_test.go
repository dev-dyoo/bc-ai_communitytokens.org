package web

import (
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// htmlSinks are the ways a script can turn a string into markup or code. The pages build every
// node with createElement and put text in with textContent, so none of them appears in web/.
//
// The check reads .js files line by line, by name. It misses a sink reached by a name built at
// run time (el["inner" + "HTML"]), an event handler set as an attribute (setAttribute("onclick",
// ...)), setTimeout or setInterval given a string, a sink written across two lines, script in an
// .html file, and an href or src set from an answer's text. What covers those: the
// Content-Security-Policy with script-src 'self' and no 'unsafe-inline' or 'unsafe-eval' on both
// pages (boxPageCSP, internal/gateway/messenger.go:23, and Gateway.csp, internal/gateway/api.go:219),
// which blocks inline handlers, string timers and eval; the browser test's allowlist of the
// answer's elements and attributes (test/browser/markdown_test.go), which an a or img from an
// answer fails; TestChatKeepsToCSP's checks of messenger.html and messenger.js; and ourScripts
// below, which keeps a script from joining web/ unread.
var htmlSinks = regexp.MustCompile(`\binnerHTML\b|\bouterHTML\b|\binsertAdjacentHTML\b|\bDOMParser\b|` +
	`\bdocument\s*\.\s*write(ln)?\b|\bcreateContextualFragment\b|\bsetHTMLUnsafe\b|\bparseHTMLUnsafe\b|\bsrcdoc\b|` +
	`\beval\s*\(|\bnew\s+Function\b|\bimportScripts\b|\bimport\s*\(`)

// ourScripts are web/'s first-party scripts.
var ourScripts = []string{"app.js", "badges.js", "bbs.js", "browser-node-engine.js", "browser-node-worker.js", "browser-node.js", "cases.js", "chat/messenger.js", "common.js", "dashboard.js", "desk.js", "donate.js", "entry.js", "faq.js", "frame.js", "hero.js", "home-heroes.js", "home.js", "invite-link.js", "invite-request.js", "leaderboard.js", "letter.js", "network-map.js", "own-box.js", "premiere.js", "presence.js", "rooms.js", "security.js", "showcase-add.js", "showcase-city.js", "showcase-help.js", "showcase-lights.js", "showcase.js", "sysop.js", "visits-frame.js", "visits.js", "window-buttons.js"}

// pinnedVendorScripts are self-hosted third-party browser runtimes allowed only on /browser-node,
// pinned by exact SHA-256 so nothing unauthorized can be added or altered. web-llm.js names no npm
// version or upstream commit: its modelVersion, v0_2_87, is the prebuilt model libraries' own.
var pinnedVendorScripts = map[string]string{
	"vendor/web-llm.js": "2655840c7eb90cd8b310a3e3394a91fae30d20012fd8274e9291d688e88325b5",
}

// TestNoHTMLSinks: no first-party script in web/ names an HTML or code sink, and any vendored
// runtime under web/vendor/ matches its pinned SHA-256.
func TestNoHTMLSinks(t *testing.T) {
	var found []string
	var foundVendor []string
	dir := os.DirFS(".")
	err := fs.WalkDir(dir, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(name, ".js") {
			return err
		}
		b, err := fs.ReadFile(dir, name)
		if err != nil {
			return err
		}
		if len(b) == 0 {
			t.Errorf("%s is empty", name)
		}
		if wantSum, ok := pinnedVendorScripts[name]; ok {
			foundVendor = append(foundVendor, name)
			sum := sha256.Sum256(b)
			if got := hex.EncodeToString(sum[:]); got != wantSum {
				t.Errorf("%s SHA-256 = %s, want pinned %s", name, got, wantSum)
			}
			return nil
		}
		found = append(found, name)
		for i, line := range strings.Split(string(b), "\n") {
			if m := htmlSinks.FindString(line); m != "" {
				t.Errorf("%s:%d uses %q: build nodes with createElement and put text in with textContent", name, i+1, m)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(found)
	if !slices.Equal(found, ourScripts) {
		t.Errorf("web/ holds the scripts %q, want %q: a new script is added to ourScripts once it is checked", found, ourScripts)
	}
	if len(foundVendor) != len(pinnedVendorScripts) {
		t.Errorf("web/ holds vendor scripts %q, want all %d pinned entries", foundVendor, len(pinnedVendorScripts))
	}
}

// TestSinkPattern: the check catches each sink in the ways a script would write it, and passes the
// words in prose and the DOM calls the pages use.
func TestSinkPattern(t *testing.T) {
	for _, s := range []string{`el.innerHTML = s`, `el.outerHTML=s`, `el.insertAdjacentHTML("beforeend", s)`,
		`new DOMParser().parseFromString(s, "text/html")`, `document.write(s)`, `document . writeln(s)`,
		`range.createContextualFragment(s)`, `el.setHTMLUnsafe(s)`, `Document.parseHTMLUnsafe(s)`, `frame.srcdoc = s`,
		`eval(s)`, `new Function(s)`, `importScripts(u)`, `import(u)`} {
		if !htmlSinks.MatchString(s) {
			t.Errorf("the check misses %q", s)
		}
	}
	for _, s := range []string{`el.textContent = s`, `document.createElement("p")`, `target.replaceChildren(...nodes)`,
		`el.append(s)`, `// innerHTMLish`, `writeText(s)`, `evaluate(s)`} {
		if htmlSinks.MatchString(s) {
			t.Errorf("the check flags %q", s)
		}
	}
}
