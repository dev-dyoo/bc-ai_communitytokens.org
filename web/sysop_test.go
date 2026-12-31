package web

import (
	"html"
	"io/fs"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// withoutScripts is a page as a visitor without scripts gets it: what stands in a noscript element is shown.
func withoutScripts(page string) string {
	return visible(strings.NewReplacer("<noscript>", "", "</noscript>", "").Replace(page))
}

// TestSysopPage: /sysop says who one reaches, gives six topics to choose from, and offers the message in the
// visitor's own mail program or as a copy. It says what it does with what one types, and promises no time.
func TestSysopPage(t *testing.T) {
	page := squash(read(t, "sysop.html"))
	for _, want := range []string{
		"<title>Message the Sysop · Community Tokens</title>",
		`<h1 id="sysop-title">Message the Sysop</h1>`,
		`<p class="who">Contact our human team</p>`,
		`<h2 id="message-title">New message</h2>`,
		`<p class="to"><b>To:</b> our sysop team</p>`, `<legend>How can we help?</legend>`,
		`<textarea id="letter-text"`, `<label for="letter-text">Your message</label>`, `We welcome your thoughts, observations and suggestions.`,
		`>Open in email app</a>`, `>Copy the message</button>`, `>Copy the address</button>`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("sysop.html lacks %q", want)
		}
	}
	at := -1
	for _, topic := range []string{"Technical support", "Join our compute network", "Showcase your creation", "Website feedback", "Partnership opportunities", "General inquiries"} {
		i := strings.Index(page, `<span>`+topic+`</span></label>`)
		if i <= at {
			t.Errorf("the topic %q is missing or out of order", topic)
		}
		at = i
	}
	if n := strings.Count(page, `type="radio" name="topic"`); n != 6 {
		t.Errorf("%d topics, want 6", n)
	}
	words := visible(read(t, "sysop.html"))
	for _, want := range []string{
		"This page sends none of your words and keeps none.", "They go to your own email, and leave when you press Send there.", "You need no key.", "We never ask for your key.",
		"Sysop is short for system operator. In the early days of bulletin board systems, sysops kept the boards running and answered messages from the community. Today, our sysops are the human team behind Public AI.",
		"Connect with AI assistants powered by computers our community shares.", "Help grow our shared AI network with funding or computing power.",
		"Learn about privacy and our Community Rules, share feedback privately, or",
	} {
		if !strings.Contains(words, want) {
			t.Errorf("sysop.html reads without %q", want)
		}
	}
	for _, want := range []string{
		`<h2>Chat with AI</h2>`, `<a class="btn" href="/messenger">Open the messenger</a>`,
		`<h2>Support Public AI</h2>`, `<a class="btn" href="/donate">Ways to contribute</a>`,
		`<h2>Community safety &amp; trust</h2>`, `<a class="btn" href="/security">Learn more<span class="visually-hidden"> about safety, privacy and the Community Rules</span></a>`,
		// Whoever found a hole gets to the way of telling us with one press.
		`share feedback privately, or <a href="/security#report">report a security problem</a>.</p>`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("sysop.html lacks %q", want)
		}
	}
	if rule := regexp.MustCompile(`(?s)<h4 id="report">.*?</li>`).FindString(read(t, "security.html")); !strings.Contains(rule, SecurityInbox) {
		t.Error("/security#report does not say where a security problem goes")
	}
	for _, bad := range []string{`(?i)sends nothing` /* it loads files, and a steward may count visits (ADR 0087) */, `(?i)\bwithin \d`, `(?i)\b\d+ (hours|minutes|days)\b`, `(?i)online now`, `(?i)reply (soon|quickly)`, `(?i)\b24/7\b`, `(?i)team of \w+`, `\bSev\b`} {
		if m := regexp.MustCompile(bad).FindString(words); m != "" {
			t.Errorf("sysop.html promises or names %q", m)
		}
	}
}

// TestInbox: the address of the human team is one constant, and so is the one for the Showcase, which the
// form's help carries. The files of the templates name no address of their own. Without scripts the address
// stands on the page with a mail link.
func TestInbox(t *testing.T) {
	if !regexp.MustCompile(`^[a-z0-9.+-]+@[a-z0-9-]+(\.[a-z0-9-]+)+$`).MatchString(Inbox) {
		t.Fatalf("Inbox is %q, which is no address that a mail link can carry as it stands", Inbox)
	}
	for _, name := range []string{"index.html", "entry.html", "faq.html", "faq.js", "sysop.html", "sysop.js", "letter.js", "showcase-help.js", "showcase-add.html"} {
		b, err := os.ReadFile(name) //nolint:gosec // G304: the names stand in the line above
		if err != nil {
			t.Fatal(err)
		}
		if m := regexp.MustCompile(`[\w.+-]+@[\w-]+\.(?:com|org)\b`).FindString(string(b)); m != "" {
			t.Errorf("%s names %q, where a constant of web/sysop.go belongs", name, m)
		}
	}
	page := html.UnescapeString(squash(read(t, "sysop.html")))
	if !strings.Contains(page, `href="mailto:`+Inbox+`?subject=Message%20to%20the%20Sysop"`) {
		t.Error("sysop.html has no mail link that works without scripts")
	}
	if got := withoutScripts(read(t, "sysop.html")); !strings.Contains(got, Inbox) {
		t.Error("sysop.html does not show the address as text")
	}
	if !strings.Contains(html.UnescapeString(helpBlock(t, addPage(Add{Takes: true}))), `data-to="showcase@communitytokens.org"`) {
		t.Error("the form's help does not know the address")
	}
}

// TestRoleAddresses: each page names the address of its own subject and no other of ours (ADR 0091).
func TestRoleAddresses(t *testing.T) {
	ours := regexp.MustCompile(`[\w.+-]+@(?:communitytokens|economyofwisdom)\.\w+`)
	want := map[string][]string{
		"index.html":    {"compute@communitytokens.org"},
		"faq.html":      {"security@communitytokens.org", "showcase@communitytokens.org"},
		"donate.html":   {"compute@communitytokens.org", "donations@communitytokens.org"},
		"entry.html":    {"showcase@communitytokens.org"},
		"security.html": {"security@communitytokens.org", "sysop@communitytokens.org"},
		"sysop.html":    {"sysop@communitytokens.org"},
	}
	check := func(name, page string, want []string) {
		t.Helper()
		got := ours.FindAllString(html.UnescapeString(page), -1)
		slices.Sort(got)
		if got = slices.Compact(got); !slices.Equal(got, want) {
			t.Errorf("%s names %q, want %q", name, got, want)
		}
	}
	for _, page := range pages {
		check(page, read(t, page), want[page])
	}
	check("the form for makers", addPage(Add{Takes: true}), []string{"showcase@communitytokens.org"})
	if got := visible(read(t, "security.html")); !strings.Contains(got, "through GitHub Security Advisories or security@communitytokens.org") {
		t.Error("security.html does not say where a report of a vulnerability goes")
	}
}

// TestNoPersonalAddress: the site's own files hold no address at economyofwisdom.com, where the team's
// personal mail lives.
func TestNoPersonalAddress(t *testing.T) {
	seen := 0
	err := fs.WalkDir(os.DirFS("."), ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || strings.HasSuffix(name, "_test.go") {
			return err
		}
		switch path.Ext(name) {
		case ".html", ".js", ".css", ".json", ".go", ".svg", ".txt", ".md":
		default:
			return nil
		}
		b, err := os.ReadFile(name) //nolint:gosec // G304: the names come from walking this folder
		if err != nil {
			return err
		}
		seen++
		if strings.Contains(strings.ToLower(string(b)), "@economyofwisdom.com") {
			t.Errorf("%s holds a personal address", name)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if seen < 20 {
		t.Errorf("only %d files were read", seen)
	}
}

// helpBlock is the block of the form for makers that offers help.
func helpBlock(t *testing.T, page string) string {
	t.Helper()
	m := regexp.MustCompile(`(?s)<aside class="help" id="add-help".*?</aside>`).FindString(page)
	if m == "" {
		t.Fatal("the form for makers has no help")
	}
	return m
}

// TestAddHelp: the form for makers offers the community team, in the words of the brief, and leads to /sysop
// in a tab of its own until its script arrives, so what is typed stays.
func TestAddHelp(t *testing.T) {
	block := squash(helpBlock(t, addPage(Add{Takes: true})))
	for _, want := range []string{
		"Need help showcasing your creation?",
		"Our community team can help you add your book, game, application or creative project.",
		"Contact the Showcase Team", `<label for="help-text">Your message</label>`,
		`href="/sysop#showcasing" target="_blank" rel="noopener"`,
	} {
		if !strings.Contains(block, want) {
			t.Errorf("the help in the form lacks %q", want)
		}
	}
	// It reads the form by a short list of names, on which no key stands.
	js := read(t, "showcase-help.js")
	for _, bad := range []string{"add-key", "yours-key", "password", "FormData", "form.elements", "localStorage", "fetch("} {
		if strings.Contains(js, bad) {
			t.Errorf("showcase-help.js has %q", bad)
		}
	}
	if strings.Contains(addPage(Add{Hub: "https://communitytokens.org/showcase"}), `id="add-help"`) {
		t.Error("a gateway without a form offers help with it")
	}
}

// TestMenusTellHelpFromSupport: every page's menu calls the way to give "Support Public AI" and has
// "Message the Sysop" beside it, whose second line stands in the link's title where the menu has one line.
func TestMenusTellHelpFromSupport(t *testing.T) {
	here := func(page, own string) string {
		if page == own {
			return ` aria-current="page"`
		}
		return ""
	}
	for _, page := range append([]string{"browser-node.html"}, pages...) {
		got := squash(read(t, page))
		want := `<li class="aid"><a href="/donate"` + here(page, "donate.html") + `>Support Public AI</a><a href="/sysop"` + here(page, "sysop.html") +
			` title="Contact our human team">Message the Sysop<small aria-hidden="true">Contact our human team</small></a></li>`
		most := 1
		if page == "premiere.html" { // the curtain opens under a short head, which has the Showcase and Skip alone
			most = 0
		}
		if n := strings.Count(got, want); n != most {
			t.Errorf("%s has %d menus with %s", page, n, want)
		}
		if strings.Contains(got, ">Support</a>") {
			t.Errorf("%s still has a menu that says Support alone", page)
		}
		if strings.Contains(got, `id="menu"`) {
			menu := got[strings.Index(got, `id="menu"`):]
			for _, line := range []string{ // with a picture, or as words alone in the short menu
				`<a href="/sysop"` + here(page, "sysop.html") + `>(<img src="/img/showcase/icon-letter.svg"[^>]*>)?<span>Message the Sysop<small>Contact our human team</small></span></a></li>`,
				`<a href="/donate"` + here(page, "donate.html") + `>(<img src="/img/icons/seedling-24.png"[^>]*>)?Support Public AI</a></li>`,
			} {
				if !regexp.MustCompile(line).MatchString(menu) {
					t.Errorf("%s: the Start menu lacks %s", page, line)
				}
			}
		}
	}
}

// TestWaysToAHuman: every page's foot leads to the sysop, and so do the pages where people look for help:
// support, security, and the messenger, which itself stays the AI's.
func TestWaysToAHuman(t *testing.T) {
	for _, page := range append([]string{"browser-node.html"}, pages...) {
		foot := regexp.MustCompile(`(?s)<footer.*?</footer>`).FindString(read(t, page))
		if !strings.Contains(foot, `<a href="/sysop">Message the Sysop</a>, our human team`) {
			t.Errorf("%s: the foot does not lead to the sysop and say who that is", page)
		}
	}
	for page, want := range map[string]string{
		"donate.html":   `Looking for help? <a href="/sysop">Message the Sysop</a> to reach our human team.`,
		"security.html": `Is your question missing here? <a href="/sysop">Message the Sysop</a> to ask our human team.`,
	} {
		if !strings.Contains(squash(read(t, page)), want) {
			t.Errorf("%s lacks %q", page, want)
		}
	}
	// Whoever is in the middle of joining keeps the steps in this tab: they hold a command that works once.
	home := parsePage(t, "index.html", read(t, "index.html"))
	steps := home.find(func(n *node) bool { return n.is("steps") })
	if want := `Need help joining? Message the Sysop to reach our human team. This page stays open.`; len(steps) == 0 || !strings.Contains(squash(steps[0].textContent()), want) {
		t.Errorf("the steps for joining lack %q", want)
	} else if a := steps[0].find(func(n *node) bool { return n.tag == "a" && n.attr["href"] == "/sysop#joining" }); len(a) != 1 || a[0].attr["target"] != "_blank" || a[0].attr["rel"] != "noopener" {
		t.Error("the help in the steps for joining opens no tab of its own")
	}
	chat := squash(readChat(t, "messenger.html"))
	if want := `<p class="human"><span>AI answers here. To reach a person: </span><a href="/sysop" data-human target="_blank" rel="noopener noreferrer">Message the Sysop</a></p>`; !strings.Contains(chat, want) {
		t.Errorf("messenger.html lacks %q", want)
	}
	if want := `ui.human.href = siteOrigin() + "/sysop";`; !strings.Contains(readChat(t, "messenger.js"), want) { // a box's own address has no such page
		t.Errorf("messenger.js lacks %q", want)
	}
}

// TestLetterLeavesSecretsOut: the script that writes a message knows the prefixes of every secret of ours
// (ADR 0005) and a code in an invite link.
func TestLetterLeavesSecretsOut(t *testing.T) {
	js := read(t, "letter.js")
	m := regexp.MustCompile(`const SECRET = /(.+)/gi;`).FindStringSubmatch(js)
	if m == nil {
		t.Fatal("letter.js names no pattern for secrets")
	}
	re := regexp.MustCompile(`(?i)` + m[1])
	for _, s := range []string{"ctk_abcdefgh234567", "ctt_abc", "cts_abc", "cti_abc", "CTK_ABC", "ctk%5Fabc", "https://example.org/?ref=moss#invite=abc-def",
		"MOSS_ctk_abcdefgh234567abcdefgh", "keyctk_abcdefgh234567abcdefgh", "https://example.org/?to=%23invite%3Dcti_abcdefgh234567abcdefgh",
		"sh -s -- " + strings.Repeat("a2b7", 13) /* the code in the command for joining, which has no prefix */} {
		if !re.MatchString(s) {
			t.Errorf("letter.js would send %q", s)
		}
	}
	for _, s := range []string{"ctx_size", "act_now", "products_list", "contacts_page", strings.Repeat("a", 60), "https://example.org/invite", "I need an invite."} {
		if got := re.FindString(s); got != "" {
			t.Errorf("letter.js would cut %q out of %q", got, s)
		}
	}
}
