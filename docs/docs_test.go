// Package docs holds tests of the repository's documents: the demo handout and script, the
// ADRs and the designs, read as files. They check what a reader would take as fact.
package docs

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// readDoc reads a file under docs/ by its path from there, such as "demo/script.md".
func readDoc(t *testing.T, name string) string {
	t.Helper()
	b, err := fs.ReadFile(os.DirFS("."), name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestRetiredNames: the house rules keep two names out of the repository's words (ruling (j)).
// The files here are the demo's, the ADRs, the repository settings and the gates design; the demo
// design and the demo plan name one in lines that came before this branch, left for Sev.
func TestRetiredNames(t *testing.T) {
	names := []string{"design/2026-12-10-gates-design.json", "repo-settings.md"}
	for _, pattern := range []string{"demo/*", "adr/*.md"} {
		m, err := filepath.Glob(pattern)
		if err != nil || len(m) == 0 {
			t.Fatalf("no files match %s: %v", pattern, err)
		}
		names = append(names, m...)
	}
	for _, name := range names {
		if filepath.Ext(name) == ".png" || filepath.Ext(name) == ".docx" {
			continue
		}
		if m := regexp.MustCompile(`(?i)` + "sig" + `il\.bot|pol` + `ar` + `grid`).FindString(readDoc(t, name)); m != "" {
			t.Errorf("%s names %q", name, m)
		}
	}
}

// TestScriptFacts: the demo script names no home folder or account (ruling (k)); each beat's
// measured figure is the one the rehearsal table gives for that beat (ruling (l)); the spoken
// queue line says what the gateway does, two at a time and up to 20 waiting (ruling (l)); and
// beat 1 stops the warm-up's ct-agent run before the install command runs, saying the box is
// offline for those seconds (ruling (o)).
func TestScriptFacts(t *testing.T) {
	s := readDoc(t, "demo/script.md")
	for _, name := range []string{"demo/script.md", "demo/test-log.md", "demo/explainer.md"} {
		if m := regexp.MustCompile(`/Users/\S*|\belevelate\b`).FindString(readDoc(t, name)); m != "" {
			t.Errorf("%s names a home folder: %q", name, m)
		}
	}
	beats := regexp.MustCompile(`(?m)^### \d:\d\d to \d:\d\d · `).Split(s, -1)
	if len(beats) != 9 {
		t.Fatalf("script.md has %d beats, want 8", len(beats)-1)
	}
	beats[8], _, _ = strings.Cut(beats[8], "\n## ")
	rows := regexp.MustCompile(`(?m)^\| (\d) [^|]+\| \d+ s \| ([\d.]+ s) \| ([^|]+) \|$`).FindAllStringSubmatch(s, -1)
	if len(rows) != 8 {
		t.Fatalf("the rehearsal table has %d rows, want 8", len(rows))
	}
	for _, r := range rows {
		n, figure, covers := r[1], r[2], r[3]
		if n == "1" || n == "6" { // spans longer than any one figure in the beat, as the row says
			continue
		}
		beat := beats[n[0]-'0']
		if !strings.Contains(beat, figure) {
			t.Errorf("beat %s does not give the table's %s (%s)", n, figure, strings.TrimSpace(covers))
		}
	}
	if strings.Contains(s, "the rest wait in the queue") || !strings.Contains(s, "up to 20 wait in line") {
		t.Error(`the queue line does not say "up to 20 wait in line"`)
	}
	do, _, _ := strings.Cut(beats[1], "\n- **Page.**")
	stop, paste := strings.Index(do, "Ctrl-C"), strings.Index(do, "paste")
	if stop < 0 || paste < 0 || stop > paste || !strings.Contains(do, `"stopped: sevslaptop is offline"`) || !strings.Contains(beats[1], "offline for") {
		t.Errorf("beat 1 does not stop the warm-up run, and say the box is offline for those seconds, before pasting the command:\n%s", do)
	}
}

// TestDocsHouseRules: the demo's documents, the ADRs, the architecture pages, the repository
// settings and the Execution Node and plugin pages keep the house prose rules a test can read:
// Canadian -ize spellings, and no sentence that opens with No, Nothing or Never.
func TestDocsHouseRules(t *testing.T) {
	names := []string{"repo-settings.md", "exec-node.md", "plugins.md"}
	for _, pattern := range []string{"demo/*.md", "adr/*.md", "architecture/*.md"} {
		m, err := filepath.Glob(pattern)
		if err != nil || len(m) == 0 {
			t.Fatalf("no files match %s: %v", pattern, err)
		}
		names = append(names, m...)
	}
	british := regexp.MustCompile(`(?i)\b(serialis|recognis|organis|realis|normalis|summaris|initialis|authoris|minimis|maximis|prioritis|` +
		`optimis|customis|standardis|categoris|finalis|utilis|specialis|visualis|synchronis|apologis|characteris|emphasis(e|ed|es|ing)\b)\w*`)
	opener := regexp.MustCompile(`(?m)(^\s*([-*]|\d+\.|\|)?\s*(\*\*)?|[.!?]\*?\*?\s+)(No|Nothing|Never)\b[^.\n]*`)
	for _, name := range names {
		s := regexp.MustCompile("(?s)```.*?```").ReplaceAllString(readDoc(t, name), "") // terminal output, quoted as printed
		for _, m := range british.FindAllString(s, -1) {
			t.Errorf("%s spells %q", name, m)
		}
		for _, m := range opener.FindAllString(s, -1) {
			t.Errorf("%s: a sentence opens with No, Nothing or Never: %q", name, strings.TrimSpace(m))
		}
	}
}

// TestKeyLimitFriction: the test log's friction 3 gives the cause the code has. The key limit
// counts every key from an address without a box made in the last hour, disabled or not
// (store.InsertKeyLimited), so disabling a released owner key frees nothing (ruling (l)).
func TestKeyLimitFriction(t *testing.T) {
	s := readDoc(t, "demo/test-log.md")
	m := regexp.MustCompile(`(?m)^3\. .*$`).FindString(s)
	if m == "" {
		t.Fatal("test-log.md has no friction 3")
	}
	if !strings.Contains(m, "disabled keys included") {
		t.Errorf("friction 3 does not say disabled keys count: %s", m)
	}
	if regexp.MustCompile(`(?i)fix would have .release-name. disable`).MatchString(m) {
		t.Errorf("friction 3 offers disabling the key as a fix: %s", m)
	}
}

// TestExplainerKeyAndLedger: the handout says where a key link stays and what the ledger counts.
// The browser records a keyed address (#k=) in its history before the page strips it (ledger
// ruling 7e keeps the hand-off), and calls the gateway refuses before a box have no ledger row
// (ruling (a)).
func TestExplainerKeyAndLedger(t *testing.T) {
	for _, name := range []string{"demo/explainer.md", "demo/diagram.py"} {
		s := readDoc(t, name)
		for _, bad := range []string{`(?i)\bevery call\b`, `(?i)\bper call\b`, `(?i)\beach call is one row\b`, `(?i)memory only`} {
			if m := regexp.MustCompile(bad).FindString(s); m != "" {
				t.Errorf("%s says %q", name, m)
			}
		}
	}
	if want := "On a shared computer, use a private window or a fresh browser profile."; !regexp.MustCompile(regexp.QuoteMeta(want)).
		MatchString(readDoc(t, "demo/explainer.md")) {
		t.Errorf("demo/explainer.md lacks %q", want)
	}
}

// TestOpenSourceCommunityFiles verifies the dual-licence files (AGPL-3.0 for code, CC BY-NC-ND 4.0
// for artwork) and community health files stay intact (ADR 0015).
func TestOpenSourceCommunityFiles(t *testing.T) {
	readRoot := func(rel string) string {
		t.Helper()
		b, err := fs.ReadFile(os.DirFS(".."), rel)
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		return string(b)
	}
	checks := []struct {
		file, want string
	}{
		{"LICENSE", "GNU AFFERO GENERAL PUBLIC LICENSE"},
		{"LICENSE-ARTWORK", "Attribution-NonCommercial-NoDerivatives 4.0 International"},
		{"LICENSE-ARTWORK", "web/img/badges/"},
		// ADR 0027: partner logos sit outside the artwork licence, in each place that names its scope.
		{"LICENSE-ARTWORK", "and tools/art/, outside web/img/partners/"},
		{"LICENSE-ARTWORK", "Partner logos under web/img/partners/ belong to their owners."},
		{"README.md", "Partner logos:** the logos under `web/img/partners/` belong to their owners"},
		{"CONTRIBUTING.md", "Partner logos under `web/img/partners/` belong to their owners"},
		// Artificial Analysis's figures in the catalog stay theirs, outside the code licence.
		{"README.md", "into `internal/recommend/catalog.json` remain theirs and sit outside the AGPL-3.0 licence"},
		{"README.md", "https://communitytokens.org/donate"},
		{"README.md", "AGPL-3.0"},
		{"README.md", "LICENSE-ARTWORK"},
		{"CONTRIBUTING.md", "CODE_OF_CONDUCT.md"},
		{"CONTRIBUTING.md", "SECURITY.md"},
		{"CONTRIBUTING.md", "AGPL-3.0"},
		{"CODE_OF_CONDUCT.md", "Contributor Covenant"},
		{"SECURITY.md", "sev@economyofwisdom.com"},
		{".github/FUNDING.yml", "https://communitytokens.org/donate"},
	}
	for _, c := range checks {
		if !strings.Contains(readRoot(c.file), c.want) {
			t.Errorf("%s lacks %q", c.file, c.want)
		}
	}
}
