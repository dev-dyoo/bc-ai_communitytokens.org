package web

import (
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// addPage is /showcase as a gateway sends it that takes entries, or that names the one that does.
func addPage(add Add) string { return string(ShowcasePage(Shelf{Add: add})) }

const hubShowcase = "https://communitytokens.org/showcase"

// addSection is the window for makers on such a page.
func addSection(t *testing.T, add Add) *node {
	t.Helper()
	found := parsePage(t, "showcase.html", addPage(add)).find(func(n *node) bool { return n.attr["id"] == "add" })
	if len(found) != 1 {
		t.Fatalf("the page has %d windows for makers, want 1", len(found))
	}
	return found[0]
}

func words(n *node) string { return strings.Join(strings.Fields(n.textContent()), " ") }

// TestAddForm: three steps ask for what the gateway takes. Each field has a label, and the hint and the
// fault it points to are in the page. A browser that sent the form by itself would put none of the
// fields into the address, since they have no name; the key least of all.
func TestAddForm(t *testing.T) {
	add := addSection(t, Add{Takes: true})
	ids, labels := map[string]bool{}, map[string]string{}
	for _, n := range add.find(func(n *node) bool { return n.tag != "" }) {
		if id := n.attr["id"]; id != "" {
			if ids[id] {
				t.Errorf("two elements have the id %s", id)
			}
			ids[id] = true
		}
		if n.tag == "label" {
			labels[n.attr["for"]] = words(n)
		}
	}
	var steps []string
	for _, l := range add.find(byTag("legend")) {
		steps = append(steps, words(l))
	}
	if want := []string{"Step 1 of 3: Start here", "Step 2 of 3: What will people see?", "Step 3 of 3: Your key"}; !slices.Equal(steps, want) {
		t.Errorf("the steps are %q, want %q", steps, want)
	}
	var fields []string
	for _, n := range add.find(func(n *node) bool { return n.tag == "input" || n.tag == "textarea" }) {
		id := n.attr["id"]
		if id == "help-text" { // the message to the community team, which is no part of the form
			continue
		}
		fields = append(fields, id)
		if labels[id] == "" {
			t.Errorf("%s has no label", id)
		}
		for _, d := range strings.Fields(n.attr["aria-describedby"]) {
			if !ids[d] {
				t.Errorf("%s points to %s, which the page lacks", id, d)
			}
		}
		if name := n.attr["name"]; name != "" && n.attr["type"] != "radio" {
			t.Errorf("%s has the name %q: a browser could send it in an address", id, name)
		}
		if strings.Contains(id, "key") && (n.attr["type"] != "password" || n.attr["autocomplete"] != "off") {
			t.Errorf("%s is no password field that browsers leave alone", id)
		}
		if n.attr["maxlength"] != "" {
			t.Errorf("%s cuts off what somebody pastes, without a word", id)
		}
	}
	if want := []string{"add-game", "add-app", "add-book", "add-blog", "add-music", "add-film", "add-art", "add-interactive", "add-other", "add-link", "add-name", "add-slug", "add-line", "add-picture",
		"add-by", "add-created", "add-made", "add-trailer", "add-shop", "add-pool", "add-paid", "add-key", "add-notice", "add-accept", "yours-key"}; !slices.Equal(fields, want) {
		t.Errorf("the fields are %q, want %q", fields, want)
	}
	for _, group := range add.find(func(n *node) bool { return n.attr["role"] == "radiogroup" }) {
		called := add.find(func(n *node) bool { return n.attr["id"] == group.attr["aria-labelledby"] })
		if len(called) != 1 || words(called[0]) != "What did you make?" || called[0].is("visually-hidden") {
			t.Errorf("the choice of a category has no question over it: %v", group.attr)
		}
	}
	if side := add.find(byClass("add-side")); len(side) != 1 || side[0].attr["aria-hidden"] != "true" {
		t.Error("the box that repeats what is typed is read out too")
	}
}

// TestAddSaysBefore: the form says before sending what is public, what the backups keep and what the key
// is for. Without scripts it says that it needs them, and the page names its script and its style in no
// place that a browser with scripts loads from.
func TestAddSaysBefore(t *testing.T) {
	page := addPage(Add{Takes: true})
	last := addSection(t, Add{Takes: true}).find(func(n *node) bool { return n.tag == "fieldset" && n.attr["data-step"] == "3" })
	if len(last) != 1 {
		t.Fatal("the form has no third step")
	}
	for _, want := range []string{"becomes public when we approve it, with the name of who made it", "Our backups keep a copy for up to 407 days", "If you lose it, message us",
		"It is mine to show, and it follows the Community Rules", "This page forgets it when you leave"} {
		if !strings.Contains(words(last[0]), want) {
			t.Errorf("the last step lacks %q", want)
		}
	}
	quiet := regexp.MustCompile(`(?s)<noscript>.*?</noscript>`)
	alone := strings.Join(quiet.FindAllString(page, -1), "")
	if !strings.Contains(alone, "The form needs JavaScript.") || !strings.Contains(alone, `<link rel="stylesheet" href="/showcase-add.css">`) {
		t.Error("without scripts the page does not say that the form needs them")
	}
	if rest := quiet.ReplaceAllString(page, ""); strings.Contains(rest, "/showcase-add.") {
		t.Error("the page loads the form's style or script with the first screen")
	}
	js := read(t, "showcase.js")
	for _, want := range []string{`"/showcase-add.css"`, `"/showcase-add.js"`} {
		if !strings.Contains(js, want) {
			t.Errorf("showcase.js does not load %s", want)
		}
	}
}

// TestAddHub: a gateway that takes no entries has a link to the one that does in place of the form.
func TestAddHub(t *testing.T) {
	add := addSection(t, Add{Hub: hubShowcase})
	if n := len(add.find(func(n *node) bool { return n.tag == "form" || n.tag == "input" })); n != 0 {
		t.Errorf("a gateway that takes no entries shows %d parts of a form", n)
	}
	links := add.find(byTag("a"))
	if len(links) != 1 || links[0].attr["href"] != hubShowcase+"#add" {
		t.Errorf("the window has %d links and leads somewhere else than the hub's form", len(links))
	}
}

// TestAddKeepsToTheRules: both ways the window can look hold to the rules that the site's pages do: one
// more window with its three buttons, no inline script, style or handler, no address elsewhere but the
// hub's, and the house's prose.
func TestAddKeepsToTheRules(t *testing.T) {
	for name, add := range map[string]Add{"the form": {Takes: true}, "the link": {Hub: hubShowcase}} {
		page := addPage(add)
		section := addSection(t, add)
		parts := section.elements()
		if !section.is("window") || len(parts) != 2 || !parts[0].is("titlebar") || !parts[1].is("window-body") {
			t.Errorf("%s: the window is not a title bar and a body", name)
			continue
		}
		var buttons []string
		for _, b := range parts[0].find(byTag("button")) {
			buttons = append(buttons, b.attr["class"]+" "+b.attr["aria-label"])
		}
		if want := []string{"tb-min Minimize Setup Wizard", "tb-max Maximize Setup Wizard", "tb-close Close Setup Wizard"}; !slices.Equal(buttons, want) {
			t.Errorf("%s: the buttons are %q, want %q", name, buttons, want)
		}
		if m := regexp.MustCompile(`(?i)<style|\sstyle\s*=|\son[a-z]+\s*=|javascript:`).FindString(page); m != "" {
			t.Errorf("%s: the page has %q", name, m)
		}
		tags := string(PreviewTags("/showcase", "")) // the page's own address and picture, which the browser never loads
		for _, m := range regexp.MustCompile(`https?://[^"\s<]*`).FindAllString(page, -1) {
			if !links[m] && !strings.Contains(tags, `"`+m+`"`) && m != "https://" && m != "https://example.org/name" && m != hubShowcase+"#add" { // how an address starts, and one as an example
				t.Errorf("%s: the page names %q", name, m)
			}
		}
		for _, fault := range append(fileFaults(page), readerFaults(visible(page))...) {
			t.Errorf("%s: the page has %s", name, fault)
		}
		if m := regexp.MustCompile(`(>|[.!?:] )\s*(No|Nothing|Never)\b[^<\n]*`).FindString(page); m != "" {
			t.Errorf("%s: a sentence opens with %q", name, m)
		}
	}
}

// TestAddPictures: what the window alone draws is compiled in and served.
func TestAddPictures(t *testing.T) {
	refs := regexp.MustCompile(`"(/img/[^" ]+)"`).FindAllStringSubmatch(addPage(Add{Takes: true})+served(t, "/showcase-add.css"), -1)
	if len(refs) < 10 {
		t.Fatalf("the test sees %d pictures", len(refs))
	}
	for _, m := range refs {
		rec := httptest.NewRecorder()
		Handler().ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), "GET", m[1], nil))
		if rec.Code != 200 {
			t.Errorf("%s is named but answers %d", m[1], rec.Code)
		}
	}
}

// TestAddScript: the form's script keeps the key in memory and sends it in the Authorization header.
// Whatever a maker typed reaches the page as text.
func TestAddScript(t *testing.T) {
	js := read(t, "showcase-add.js")
	if got := ourStorage(js); len(got) != 0 {
		t.Errorf("the script names the browser's storage: %q", got)
	}
	if n := strings.Count(js, `Authorization: "Bearer " + key`); n != 1 {
		t.Errorf("the key goes out in %d places, want 1", n)
	}
	for _, bad := range []string{"console.", "history.", "location.href", "searchParams", "sendBeacon", ".title ="} {
		if strings.Contains(js, bad) {
			t.Errorf("the script uses %q", bad)
		}
	}
}
