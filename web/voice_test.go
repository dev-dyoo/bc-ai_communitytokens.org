package web

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The voice of the site (docs/voice.md, ADR 0096): the words that a visitor meets are those of one person who
// helps another. This file holds the word list of that page on the pages and in the scripts.

// cold are the words that the site leaves to programs and to its own code, each with what a page says instead.
// docs/voice.md has the same list, and TestVoicePage compares the two.
var cold = []struct{ words, say string }{
	{`producers?`, "the owner of a computer, a volunteer"},
	{`compute providers?`, "the owner of a computer, a volunteer"},
	{`consumers?`, "whoever asks, other people"},
	{`faults?`, "feedback, something that did not work"},
	{`weakness(?:es)?|weak spots?`, "a security problem"},
	{`invalid`, "what does not fit, and what does"},
	{`failed`, "what happened, and the next step"},
	{`rejected|aborted|denied|forbidden|malformed`, "what happened, and the next step"},
	{`server refused`, "that did not go through"},
	{`re-?enroll\w*|enrollment codes?`, "bring a computer back, a command that works once"},
	{`how to give|to give now|give money`, "contribute"},
	{`mails?`, "a message, or an email"},
}

// coldAllowed are the places where one of these words stays, each for its reason.
var coldAllowed = map[string][]string{
	"security.html": {"Every user and compute provider is responsible"}, // the Community Rules, word for word
	// The owner's own figures and the ledger count the calls that failed, and say so.
	"own-box.js":   {"failed", "Failed calls"},
	"dashboard.js": {" failed"},
	"bbs.js":       {"PRIVATE MAIL"}, // what a caller of an old board may type
	// Read by the AI model, or by the program that fetches one.
	"chat/messenger.js":      {"selected voice or compute provider", "Invalid expression."},
	"browser-node.js":        {"Failed to fetch "},
	"browser-node-worker.js": {"Failed to fetch "},
}

// shownAttributes are the attributes whose words somebody reads or hears.
var shownAttributes = regexp.MustCompile(`\b(?:alt|title|aria-label|placeholder|content|data-hint|data-need|data-full)="([^"]*)"`)

// saidIn is what a script may write on a page: its texts that begin like a sentence, or go on with one.
func saidIn(js string) string {
	var out []string
	for line := range strings.Lines(js) {
		if strings.HasPrefix(strings.TrimSpace(line), "//") {
			continue
		}
		for _, m := range regexp.MustCompile(`"((?:[^"\\]|\\.)*)"`).FindAllStringSubmatch(line, -1) {
			if regexp.MustCompile(`^[A-Z ]`).MatchString(m[1]) {
				out = append(out, m[1])
			}
		}
	}
	return strings.Join(out, " | ")
}

// everythingShown is each page and each script of a visitor's with the words that it shows. The steward's desk is a
// tool for one person and stands outside.
func everythingShown(t *testing.T) map[string]string {
	t.Helper()
	pages := allPages(t)
	pages["chat/messenger.html"] = readChat(t, "messenger.html")
	pages["the form"] = addPage(Add{Takes: true})
	pages["the request for an invite"] = string(HomePage(Shelf{Requests: true}))
	out := map[string]string{}
	for name, page := range pages {
		page = regexp.MustCompile(`(?is)<script\b.*?</script>|<!--.*?-->`).ReplaceAllString(page, " ")
		var parts []string
		for _, m := range shownAttributes.FindAllStringSubmatch(page, -1) {
			parts = append(parts, m[1])
		}
		parts = append(parts, regexp.MustCompile(`(?s)<[^>]*>`).ReplaceAllString(page, " "))
		out[name] = squash(strings.Join(parts, " | "))
	}
	for _, name := range ourScripts {
		if name == "desk.js" {
			continue
		}
		b, err := os.ReadFile(name) //nolint:gosec // G304: the names stand in ourScripts
		if err != nil {
			t.Fatal(err)
		}
		out[name] = saidIn(string(b))
	}
	return out
}

// TestVoice: no page and no script shows a visitor one of the cold words, but for the named places.
func TestVoice(t *testing.T) {
	all := everythingShown(t)
	if len(all) < 40 {
		t.Fatalf("the test read %d pages and scripts", len(all))
	}
	words := make([]*regexp.Regexp, len(cold))
	for i, c := range cold {
		words[i] = regexp.MustCompile(`(?i)\b(?:` + c.words + `)\b`)
	}
	for name, text := range all {
		for _, allowed := range coldAllowed[name] {
			if !strings.Contains(text, allowed) {
				t.Errorf("%s no longer has %q: take it off the exceptions", name, allowed)
			}
			text = strings.ReplaceAll(text, allowed, "")
		}
		for i, c := range cold {
			for _, at := range words[i].FindAllStringIndex(text, -1) { // the word alone: with the text around it in the pattern, the test takes 30 s
				t.Errorf("%s says %q; say %s (docs/voice.md)", name, text[max(0, at[0]-60):min(len(text), at[1]+40)], c.say)
			}
		}
	}
}

// TestVoicePage: docs/voice.md names every word of the list, so people and coding assistants write by the same one.
func TestVoicePage(t *testing.T) {
	b, err := os.ReadFile("../docs/voice.md")
	if err != nil {
		t.Fatal(err)
	}
	page := strings.ToLower(string(b))
	for _, w := range []string{"producer", "compute provider", "consumer", "fault", "weakness", "weak spot", "invalid", "failed", "rejected", "aborted", "denied", "forbidden",
		"malformed", "the server refused it", "re-enroll", "enrollment code", "give money", "mail"} {
		if !strings.Contains(page, w) {
			t.Errorf("docs/voice.md does not name %q", w)
		}
	}
}

// TestGatewaysShortAnswers: common.js says the gateway's short answers in the words of the site. Each answer
// that it knows is one that the gateway still gives, and what it says instead ends with a full stop.
func TestGatewaysShortAnswers(t *testing.T) {
	list := regexp.MustCompile(`(?s)const SAID = \[(.*?)\n  \];`).FindStringSubmatch(read(t, "common.js"))
	if list == nil {
		t.Fatal("common.js has no list of the gateway's answers")
	}
	entries := regexp.MustCompile(`\["((?:[^"\\]|\\.)+)", "((?:[^"\\]|\\.)+)"\]`).FindAllStringSubmatch(list[1], -1)
	if len(entries) < 15 {
		t.Fatalf("the test read %d answers", len(entries))
	}
	files, err := filepath.Glob("../internal/gateway/*.go")
	if err != nil {
		t.Fatal(err)
	}
	var gateway strings.Builder
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f) //nolint:gosec // G304: the names come from the gateway's own folder
		if err != nil {
			t.Fatal(err)
		}
		gateway.Write(b)
	}
	// A call that a computer could not take ends in the gateway's own short words, and the messenger shows them to
	// whoever asked.
	known := map[string]bool{}
	for _, e := range entries {
		known[e[1]] = true
	}
	ends := []string{"no online box available", "no online browser node available", "browser node is not online",
		"browser node is busy (1 slot)", "browser node is no longer vouched"}
	calls := regexp.MustCompile(`Err\w+\s*= errors\.New\("(box [^"]+)"\)`).FindAllStringSubmatch(gateway.String(), -1)
	if len(calls) < 4 {
		t.Errorf("the test read %d ways for a call to end", len(calls))
	}
	for _, c := range calls {
		ends = append(ends, c[1])
	}
	for _, end := range ends {
		if !known[end] {
			t.Errorf("common.js has no words for a call that ends with %q", end)
		}
	}
	for _, e := range entries {
		if !strings.Contains(gateway.String(), `"`+e[1]) {
			t.Errorf("the gateway answers %q nowhere", e[1])
		}
		if !strings.HasSuffix(e[2], ".") {
			t.Errorf("for %q the page says %q, which has no full stop", e[1], e[2])
		}
	}
}
