package web

import (
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"
)

// TestSecurityName: the site has one FAQ, at /faq. The page at /security is called Security & Privacy, leads there from its
// first words, and no page calls it an FAQ. Its window keeps its name.
func TestSecurityName(t *testing.T) {
	page := squash(read(t, "security.html"))
	for _, want := range []string{
		"<title>Security &amp; Privacy · Community Tokens</title>", ">SecurityFAQ.exe</h2>",
		`<p class="opening">Looking for everything else? <a href="/faq">Read the questions and answers.</a></p>`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("security.html lacks %q", want)
		}
	}
	for _, name := range pages {
		if m := regexp.MustCompile(`(?i)(privacy|security) FAQ`).FindString(visible(read(t, name))); m != "" {
			t.Errorf("%s names the %q", name, m)
		}
	}
}

// TestSecurityRoute: /security serves the plain-language Security and Privacy page, and only
// at that address.
func TestSecurityRoute(t *testing.T) {
	h := Handler()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/security", nil))
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "text/html; charset=utf-8" || rec.Header().Get("ETag") == "" {
		t.Fatalf("/security: %d %q", rec.Code, rec.Header().Get("Content-Type"))
	}
	if !strings.Contains(rec.Body.String(), "Security &amp; Privacy") && !strings.Contains(rec.Body.String(), "Security and Privacy") {
		t.Error("/security does not serve the Security and Privacy page")
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodHead, "/security", nil))
	if rec.Code != http.StatusOK {
		t.Errorf("HEAD /security: %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/security", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST /security: %d", rec.Code)
	}
	for _, p := range []string{"/security.html", "/security/", "/security.js/"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, p, nil))
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s: %d", p, rec.Code)
		}
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/security.js", nil))
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "text/javascript; charset=utf-8" {
		t.Errorf("/security.js: %d %q", rec.Code, rec.Header().Get("Content-Type"))
	}
}

// TestSecurityPageCopy verifies /security answers all five core questions accurately against the
// verified codebase behaviour, follows house prose rules, and is linked from index.html and its
// #share-your-computer section.
func TestSecurityPageCopy(t *testing.T) {
	page := read(t, "security.html")
	text := visible(page)

	for _, want := range []string{
		"Can strangers access my files or computer if I share compute?",
		"What happens if someone sends an inappropriate or abusive prompt?",
		"Are my prompts logged or stored?",
		"How much power, bandwidth, or GPU does it use, and can I stop anytime?",
		"Who runs CommunityTokens.org?",
		// Q1: outbound-only, loopback, --allow-tools off by default, tools inside the engine
		"zero listening ports",
		"127.0.0.1",
		"--allow-tools",
		// Q2: local model boundaries, --vouched-only, Ctrl-C, --slots, disable-box, the NSFC tool checks
		"--vouched-only",
		"Ctrl-C",
		"--slots",
		"disable-box",
		"NSFC",
		// Q3: exact prompt-handling wording, ledger fields, Showcase, Co-Create rooms, /browser-node CSP & Cache Storage
		"The gateway reads each call to check limits and pass it on. It keeps counts and timings, and stores no prompt or answer text. The owner of the computer that answers can read your prompt.",
		// Q3: models that run on another computer (ADR 0103)
		"From version 0.1.38 on, ct-agent leaves out Ollama's cloud models, which run on another computer.",
		"Other model programs may pass a call on to another computer with no mark that we can see.",
		"6-character",
		"Showcase",
		"45 minutes",
		"room code",
		"/browser-node",
		"huggingface.co",
		"hf.co",
		"raw.githubusercontent.com",
		"Cache Storage",
		// Q3: what an entry for the showcase keeps, who sees it and for how long (ADR 0078)
		"What makers send",
		"the id of your key",
		"the network address that you sent it from while it waits",
		"its picture goes within 30 minutes and its text 30 days later",
		"The steward can take an answer back in that time.",
		"When you change it or take it down yourself, its picture goes at once.",
		"An email tells the steward what you typed, but for how you made it and what you created it with. It goes through Amazon's email service.",
		"everyone can see the words, the picture, the name of who made it and what they created it with",
		"The steward may also open it with a premiere: one more page with the same words and picture, at an address to share.",
		"when you leave the page, also one that it made for you",
		"the buttons open the maker's own site and the two others that you may add, each in a new tab",
		"One that we send back to you stays, with its picture, until you change it or take it down, or we decline it.",
		"The entry's name, its state and the times of sending and deciding stay with the id of your key",
		"up to 407 days",
		// Q3: what the front page shows of a shared computer (ADR 0083)
		"The front page shows every shared computer",
		"its name and place as you typed them, the kind of computer, whether it is online, and what it did here",
		"Those that have answered a call take turns as hero of the day.",
		"Search engines get a list of the Hero Profiles.", // ADR 0092
		"To have yours left off, write to sysop@communitytokens.org",
		// Q3: the address that a key was made from (docs/architecture/6-security-privacy-and-limits.md)
		"notes the network address that asked for it, so that one place cannot make too many",
		"Once the key is an hour old, the address is wiped when the next key is made.",
		// Q5: Foundation, AGPL-3.0, CC BY-NC-ND 4.0, the gateways that run today, and where the gateway stands (#493)
		"Economy of Wisdom Foundation",
		"AGPL-3.0",
		"CC BY-NC-ND 4.0",
		"Where the gateways run",
		"runs on a server in Canada",
		"reached by its DNS name",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("security.html visible text lacks %q", want)
		}
	}
	// It tells what runs today, in words for people: no number of an issue or a decision, and no plan.
	if m := regexp.MustCompile(`#[0-9]+|\bADR\b|(?i)\bplanned\b`).FindString(text); m != "" {
		t.Errorf("security.html says %q, which tells a visitor nothing of what runs today", m)
	}
	// Each question has a short answer, and the whole one folded under it.
	for _, part := range regexp.MustCompile(`(?s)<article id="([^"]+)".*?</article>`).FindAllStringSubmatch(page, -1) {
		short := regexp.MustCompile(`<p class="short">([^<]+)</p>`).FindStringSubmatch(part[0])
		if short == nil || len(strings.Fields(short[1])) > 45 || !strings.Contains(part[0], `<details class="fold more">`) {
			t.Errorf("%s has no short answer over its whole one", part[1])
		}
	}

	// Linked from index.html nav and inside #share-your-computer.
	index := squash(read(t, "index.html"))
	if !strings.Contains(index, `<li><a href="/security">Security</a></li>`) {
		t.Error("index.html nav lacks a link to /security")
	}
	shareSec := regexp.MustCompile(`(?s)<section class="door" id="share-your-computer".*?</section>`).FindString(index)
	if !strings.Contains(index, `<li><a href="/faq">FAQ</a></li> <li><a href="/security">Security</a></li>`) {
		t.Error("index.html nav lacks a link to /faq before the one to /security")
	}
	if want := `<p>New to this? Read <a href="/faq#share">the questions that everybody asks</a>. Questions about safety? Read <a href="/security">Security &amp; Privacy</a>.</p>`; !strings.Contains(shareSec, want) {
		t.Errorf("index.html #share-your-computer lacks %q", want)
	}
	if !strings.Contains(shareSec, `href="/security"`) {
		t.Error("index.html #share-your-computer lacks a link to /security")
	}
	keySec := regexp.MustCompile(`(?s)<section class="door" id="get-an-api-key".*?</section>`).FindString(index)
	if !strings.Contains(keySec, `href="/security#community-rules"`) {
		t.Error("index.html #get-an-api-key lacks a link to /security#community-rules")
	}
	messenger := readChat(t, "messenger.html")
	if !strings.Contains(messenger, `href="/security#community-rules"`) {
		t.Error("messenger.html quick-start lacks a link to /security#community-rules")
	}
	for _, want := range []string{
		"Community Rules &amp; Acceptable Use",
		"prior written authorization",
		"Your activity is your responsibility",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("security.html Community Rules lacks %q", want)
		}
	}
}

// TestCommunityRules: the Community Rules stay five rules, name each subject issue #173 lists and
// what they cover, and the README links to them.
func TestCommunityRules(t *testing.T) {
	rules := regexp.MustCompile(`(?s)<article id="community-rules".*?</article>`).FindString(read(t, "security.html"))
	if rules == "" {
		t.Fatal("security.html lacks the Community Rules")
	}
	if n := strings.Count(rules, `<li class="answer rule"><h4`); n != 5 || !strings.Contains(rules, "five plain rules") {
		t.Errorf("the Community Rules hold %d rules, want five and the words that say so", n)
	}
	// The principles stand ahead of the rules, in the words of the two members who wrote them.
	before, _, _ := strings.Cut(rules, "five plain rules")
	last := -1
	for _, want := range []string{"People before prestige.", "Contribution before competition.", "Collaboration before confrontation.",
		"Accessibility before jargon.", "Community before clout.", "says what comes first, and the rest can follow from it.", "Let contribution be valued more than performance."} {
		at := strings.Index(before, want)
		if at <= last {
			t.Errorf("%q does not stand in its place ahead of the rules", want)
		}
		last = at
	}
	// Owners cannot pause or remove what is somebody else's, so the rule names the stewards alone.
	if strings.Contains(rules, "active compute providers") || !strings.Contains(rules, `<a href="/sysop">message the Sysop</a>`) {
		t.Error("the rule on moderation gives owners a power they lack, or leaves out how to object")
	}
	text := strings.ToLower(visible(rules))
	for _, c := range []struct{ subject, want string }{
		{"child sexual abuse material", "child sexual abuse material"},
		{"other exploitation", "exploitation of people"},
		{"scanning third parties", "scanning"},
		{"attacking third parties", "breaking into other people's computers, sites or networks"},
		{"denial of service", "denial of service"},
		{"scraping abuse", "abusive scraping"},
		{"collecting passwords", "other people's passwords"},
		{"collecting keys", "keys or sign-in details"},
		{"publishing private details", "publishing someone's private details"},
		{"calls to models", "models"},
		{"shared browser tabs", "browser tabs"},
		{"community tools", "community tools"},
		{"Execution Nodes", "execution nodes"},
	} {
		if !strings.Contains(text, c.want) {
			t.Errorf("the Community Rules do not name %s: want %q", c.subject, c.want)
		}
	}

	readme, err := os.ReadFile("../README.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(readme), "https://communitytokens.org/security#community-rules") {
		t.Error("README.md lacks a link to the Community Rules")
	}
}

// TestSecurityPageOnVisits: the page says who counts the visits, what Google hears, what stays here and how
// to be left out (ADR 0087).
func TestSecurityPageOnVisits(t *testing.T) {
	text := visible(read(t, "security.html"))
	for _, want := range []string{
		"Counting visits", "Google Analytics", "the page's public address and title", "whether an invite link brought you",
		"your network address, browser, system, language and screen size", "your country and city",
		"Your keys, invites, questions, answers and whatever you type stay out of it",
		"leaves no cookie", "cookies that it holds from Google's own sites", "2 or 14 months", "in the United States and elsewhere",
		"Global Privacy Control or Do Not Track", "googletagmanager.com", "This gateway does so now.",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("security.html lacks %q", want)
		}
	}
	// Google's terms ask for this link, and the page says so of itself on a gateway that counts.
	html := read(t, "security.html")
	for _, want := range []string{`href="https://policies.google.com/technologies/partner-sites" target="_blank" rel="noopener noreferrer"`,
		`<span id="visits-now" hidden>This gateway does so now.</span>`} {
		if !strings.Contains(html, want) {
			t.Errorf("security.html lacks %s", want)
		}
	}
}

// TestNoPromiseOfPromptChecks: the pages promise only what is built. The gateway checks the
// arguments of community tool calls and judges no prompt text, so the security page says that, and
// no page or script promises checks on prompts (ADR 0074).
func TestNoPromiseOfPromptChecks(t *testing.T) {
	text := visible(read(t, "security.html"))
	for _, want := range []string{
		"The gateway does not judge the text of prompts",
		"checks run on calls to community tools",
		"they hold no list of subjects",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("security.html lacks %q", want)
		}
	}
	promise := regexp.MustCompile(`(?i)#173\b|checks (across|on|of) (general |all |your )?prompts|(screens?|filters?|moderates?) (general |all |your )?prompts`)
	texts := allPages(t)
	for _, dir := range []fs.FS{files, chatFiles} {
		err := fs.WalkDir(dir, ".", func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || strings.HasPrefix(p, "vendor/") || !strings.HasSuffix(p, ".html") && !strings.HasSuffix(p, ".js") {
				return err
			}
			b, err := fs.ReadFile(dir, p)
			texts[p] = string(b)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	for name, text := range texts {
		if m := promise.FindString(text); m != "" {
			t.Errorf("%s promises checks on prompt text: %q", name, m)
		}
	}
	if len(texts) < 2*len(pages) {
		t.Errorf("read %d pages and scripts for %d pages", len(texts), len(pages))
	}
}
