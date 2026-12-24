package web

import (
	"encoding/xml"
	"errors"
	"io"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// node is an element or a text of a parsed page: enough of a DOM to check the window chrome.
type node struct {
	tag    string // "" for text
	attr   map[string]string
	text   string
	kids   []*node
	parent *node
}

// parsePage parses a page as HTML with encoding/xml in its lenient mode: void elements close
// themselves, an attribute may have no value, and HTML's entities are known.
func parsePage(t *testing.T, name, s string) *node {
	t.Helper()
	d := xml.NewDecoder(strings.NewReader(s))
	d.Strict = false
	d.AutoClose = append(append([]string{}, xml.HTMLAutoClose...), "source", "wbr", "track", "embed")
	d.Entity = xml.HTMLEntity
	root := &node{tag: "#document", attr: map[string]string{}}
	cur := root
	for {
		tok, err := d.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		switch tk := tok.(type) {
		case xml.StartElement:
			n := &node{tag: strings.ToLower(tk.Name.Local), attr: map[string]string{}, parent: cur}
			for _, a := range tk.Attr {
				n.attr[strings.ToLower(a.Name.Local)] = a.Value
			}
			cur.kids = append(cur.kids, n)
			cur = n
		case xml.EndElement:
			if cur.parent != nil {
				cur = cur.parent
			}
		case xml.CharData:
			cur.kids = append(cur.kids, &node{text: string(tk), parent: cur})
		}
	}
	return root
}

func (n *node) is(class string) bool { return slices.Contains(strings.Fields(n.attr["class"]), class) }

// find is every element under n, in page order, that match accepts.
func (n *node) find(match func(*node) bool) []*node {
	var out []*node
	for _, k := range n.kids {
		if k.tag == "" {
			continue
		}
		if match(k) {
			out = append(out, k)
		}
		out = append(out, k.find(match)...)
	}
	return out
}

func (n *node) elements() []*node {
	var out []*node
	for _, k := range n.kids {
		if k.tag != "" {
			out = append(out, k)
		}
	}
	return out
}

func (n *node) textContent() string {
	if n.tag == "" {
		return n.text
	}
	var b strings.Builder
	for _, k := range n.kids {
		b.WriteString(k.textContent())
	}
	return b.String()
}

// TestWindowButtons: every window on the three pages (an element of class window with a title
// bar) is its title bar and its body, and has exactly three buttons in its title bar, Minimize,
// Maximize and Close, in that order: each a <button type="button"> named by an aria-label with
// the window's own title, drawn by the stylesheet (no text of its own), in reach of the keyboard
// and of assistive technology. Each page loads the shared script that wires them, deferred.
func TestWindowButtons(t *testing.T) {
	for _, pg := range []struct {
		name, html, script string
		windows            int
	}{
		{"index.html", read(t, "index.html"), "/window-buttons.js", 7},
		{"dashboard.html", read(t, "dashboard.html"), "/window-buttons.js", 13},
		{"donate.html", read(t, "donate.html"), "/window-buttons.js", 4},
		{"leaderboard.html", read(t, "leaderboard.html"), "/window-buttons.js", 4},
		{"showcase.html", read(t, "showcase.html"), "/window-buttons.js", 2},
		{"hero.html", read(t, "hero.html"), "/window-buttons.js", 7},
		{"browser-node.html", read(t, "browser-node.html"), "/window-buttons.js", 3},
		{"security.html", read(t, "security.html"), "/window-buttons.js", 3},
		{"chat/messenger.html", readChat(t, "messenger.html"), "/_/window-buttons.js", 1},
	} {
		root := parsePage(t, pg.name, pg.html)
		windows := root.find(func(n *node) bool {
			return n.is("window") && slices.ContainsFunc(n.elements(), func(k *node) bool { return k.is("titlebar") })
		})
		if len(windows) != pg.windows {
			t.Errorf("%s has %d windows with a title bar, want %d", pg.name, len(windows), pg.windows)
		}
		for _, w := range windows {
			parts := w.elements()
			if len(parts) != 2 || !parts[0].is("titlebar") || !parts[1].is("window-body") {
				var got []string
				for _, p := range parts {
					got = append(got, p.tag+"."+p.attr["class"])
				}
				t.Errorf("%s: a window holds %q, want its title bar and its body", pg.name, got)
				continue
			}
			bar := parts[0]
			titles := bar.find(func(n *node) bool { return n.tag == "h1" || n.tag == "h2" || n.is("title") })
			if len(titles) != 1 {
				t.Errorf("%s: a title bar has %d titles", pg.name, len(titles))
				continue
			}
			name := strings.Join(strings.Fields(titles[0].textContent()), " ")
			buttons := bar.find(func(n *node) bool { return n.tag == "button" })
			if len(buttons) != 3 {
				t.Errorf("%s: %s has %d buttons in its title bar, want 3", pg.name, name, len(buttons))
				continue
			}
			for i, kind := range []struct{ class, label string }{{"tb-min", "Minimize"}, {"tb-max", "Maximize"}, {"tb-close", "Close"}} {
				b := buttons[i]
				if b.attr["type"] != "button" || !b.is(kind.class) || b.attr["aria-label"] != kind.label+" "+name {
					t.Errorf("%s: %s's button %d is type %q, class %q, label %q; want type button, class %s, label %q",
						pg.name, name, i+1, b.attr["type"], b.attr["class"], b.attr["aria-label"], kind.class, kind.label+" "+name)
				}
				if strings.TrimSpace(b.textContent()) != "" || len(b.elements()) != 1 || b.elements()[0].tag != "span" {
					t.Errorf("%s: %s's %s button holds %q: want one empty span, its drawn face", pg.name, name, kind.label, b.textContent())
				}
				for _, a := range []string{"tabindex", "disabled", "hidden", "aria-hidden"} {
					if _, ok := b.attr[a]; ok {
						t.Errorf("%s: %s's %s button has %s", pg.name, name, kind.label, a)
					}
				}
				for up := b.parent; up != w; up = up.parent {
					if _, ok := up.attr["aria-hidden"]; ok {
						t.Errorf("%s: %s's %s button is inside aria-hidden %s.%s", pg.name, name, kind.label, up.tag, up.attr["class"])
					}
				}
			}
		}
		// The shared script, deferred, after the page's own.
		scripts := regexp.MustCompile(`(?is)<script\b[^>]*>`).FindAllString(pg.html, -1)
		if len(scripts) == 0 || scripts[len(scripts)-1] != `<script src="`+pg.script+`" defer>` {
			t.Errorf("%s loads %q, want %s deferred last", pg.name, scripts, pg.script)
		}
	}
}

// TestParsePage: the parser closes void elements and keeps attributes without values.
func TestParsePage(t *testing.T) {
	root := parsePage(t, "sample", `<!doctype html><div class="a b"><img src="x.png"><source srcset="y"><input required>`+
		`<p>One &amp; two &gt; <span>three</span></p></div>`)
	divs := root.find(func(n *node) bool { return n.tag == "div" })
	if len(divs) != 1 || !divs[0].is("b") || len(divs[0].elements()) != 4 {
		t.Fatalf("parsed %d divs, the first with %d elements", len(divs), len(divs[0].elements()))
	}
	if got := divs[0].elements()[3].textContent(); got != "One & two > three" {
		t.Errorf("text %q", got)
	}
	if _, ok := divs[0].elements()[2].attr["required"]; !ok {
		t.Error("an attribute without a value is lost")
	}
}
