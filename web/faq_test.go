package web

import (
	"bytes"
	"fmt"
	"html"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"
	"testing"

	"golang.org/x/image/webp"

	"github.com/past5/communitytokens.org/internal/recommend"
)

func attrIs(name, value string) func(*node) bool {
	return func(n *node) bool { return n.attr[name] == value }
}

// faqQuestions are the questions of the FAQ in the order of the page, and the page itself.
func faqQuestions(t *testing.T) (*node, []*node) {
	t.Helper()
	page := parsePage(t, "faq.html", read(t, "faq.html"))
	return page, page.find(func(n *node) bool { return n.tag == "article" && n.is("q") })
}

// question is the one with this id.
func question(t *testing.T, id string) *node {
	t.Helper()
	page, _ := faqQuestions(t)
	found := page.find(byID(id))
	if len(found) != 1 {
		t.Fatalf("faq.html has %d elements with the id %s", len(found), id)
	}
	return found[0]
}

// asRead is the text of n as somebody reads it, without what stands there for a screen reader alone.
func asRead(n *node) string { return squash(n.textContent()) }

// TestFAQQuestions: every question has its name, a picture that says what it explains, a short answer, a way on, a
// link of its own to copy and the longer answer, all of it in the page before any script runs. The list at the end
// has each of them once, in the order of its book, and the page says how many there are.
func TestFAQQuestions(t *testing.T) {
	page, all := faqQuestions(t)
	if len(all) != 29 {
		t.Errorf("the FAQ has %d questions, want 29", len(all))
	}
	names := map[string]string{}
	for _, q := range all {
		id := q.attr["id"]
		h := q.find(byTag("h3"))
		if len(h) != 1 || asRead(h[0]) == "" || q.attr["aria-labelledby"] != h[0].attr["id"] {
			t.Errorf("#%s has no heading that names it", id)
			continue
		}
		names[id] = asRead(h[0])
		pic := q.find(byTag("img"))
		if len(pic) != 1 || pic[0].attr["src"] != "/img/faq/"+id+".webp" || pic[0].attr["width"] != "160" || pic[0].attr["height"] != "90" || len(pic[0].attr["alt"]) < 20 {
			t.Errorf("#%s has no picture with a size and a description", id)
		}
		short := q.find(byClass("short"))
		if len(short) != 1 || len(asRead(short[0])) < 20 {
			t.Errorf("#%s has no short answer", id)
		}
		if more := q.find(byTag("details")); len(more) != 1 || len(more[0].find(byClass("more"))) != 1 {
			t.Errorf("#%s has no longer answer", id)
		}
		ways := q.find(func(n *node) bool { return n.tag == "a" && n.is("btn") })
		if len(ways) < 2 || !ways[len(ways)-1].is("hash") || ways[len(ways)-1].attr["href"] != "#"+id || !strings.Contains(asRead(ways[len(ways)-1]), names[id]) {
			t.Errorf("#%s has no way on, or no link of its own that names it", id)
		}
		if len(strings.Fields(q.attr["data-words"])) < 4 {
			t.Errorf("#%s has %q for whoever looks for it in other words", id, q.attr["data-words"])
		}
	}
	if len(names) != len(all) {
		t.Errorf("%d ids for %d questions", len(names), len(all))
	}
	inBooks := map[string][]string{}
	for _, b := range page.find(byClass("book")) {
		for _, q := range b.find(func(n *node) bool { return n.tag == "article" }) {
			title := asRead(b.find(byTag("h2"))[0])
			inBooks[title] = append(inBooks[title], q.attr["id"])
		}
	}
	list := page.find(byID("all"))[0]
	heads, lists := list.find(byTag("h3")), list.find(byClass("asks"))
	if len(heads) != len(inBooks) || len(lists) != len(inBooks) {
		t.Fatalf("the list has %d parts, and there are %d books", len(heads), len(inBooks))
	}
	for i, h := range heads {
		var got []string
		for _, a := range lists[i].find(byTag("a")) {
			got = append(got, strings.TrimPrefix(a.attr["href"], "#"))
		}
		if want := inBooks[asRead(h)]; !slices.Equal(got, want) {
			t.Errorf("the list has %q under %q, and the book %q", got, asRead(h), want)
		}
	}
	for _, asks := range page.find(byClass("asks")) { // the list of each book too
		for _, a := range asks.find(byTag("a")) {
			if id := strings.TrimPrefix(a.attr["href"], "#"); names[id] != asRead(a) {
				t.Errorf("a list has %q for #%s, which asks %q", asRead(a), id, names[id])
			}
		}
	}
	counts := regexp.MustCompile(`(?i)\ball (\d+) questions`).FindAllStringSubmatch(visible(read(t, "faq.html")), -1)
	if len(counts) != 2 {
		t.Errorf("the page says %d times how many questions it has, want 2", len(counts))
	}
	for _, m := range counts {
		if m[1] != fmt.Sprint(len(all)) {
			t.Errorf("the page says %q and has %d", m[0], len(all))
		}
	}
}

// TestFAQLinks: each link of the FAQ leads somewhere: to an address on the site, and where it names a part, to a part that is
// there.
func TestFAQLinks(t *testing.T) {
	page, _ := faqQuestions(t)
	ids := func(name, html string) []string {
		var out []string
		for _, n := range parsePage(t, name, html).find(func(n *node) bool { return n.attr["id"] != "" }) {
			out = append(out, n.attr["id"])
		}
		return out
	}
	parts := map[string][]string{"/messenger": nil, "/showcase": ids("showcase.html", addPage(Add{Takes: true}))}
	for _, p := range sitePages {
		if p.path != "/showcase" {
			parts[p.path] = ids(p.file, read(t, p.file))
		}
	}
	for _, r := range parsePage(t, "sysop.html", read(t, "sysop.html")).find(attrIs("name", "topic")) {
		parts["/sysop"] = append(parts["/sysop"], r.attr["value"]) // sysop.js reads the topic from the address
	}
	seen := 0
	for _, a := range page.find(byTag("main"))[0].find(byTag("a")) {
		href := a.attr["href"]
		where, part, named := strings.Cut(href, "#")
		if strings.HasPrefix(href, "mailto:") || strings.HasPrefix(href, "https://") {
			continue // TestNoThirdPartyRequests and TestRoleAddresses know them
		}
		seen++
		if where == "" {
			where = "/faq"
		}
		if have, ok := parts[where]; !ok || named && !slices.Contains(have, part) {
			t.Errorf("%q leads to %s, which is not there", asRead(a), href)
		}
	}
	if seen < 100 {
		t.Errorf("the test saw %d links", seen)
	}
}

// TestWaysToTheFAQ: the foot of every page in the frame leads to the questions, beside the human team, and the reception desk has a
// button to them.
func TestWaysToTheFAQ(t *testing.T) {
	for file, html := range allPages(t) {
		foot := regexp.MustCompile(`(?s)<footer.*?</footer>`).FindString(squash(html))
		if want := `<a href="/sysop">Message the Sysop</a>, our human team · <a href="/faq">Questions and answers</a>`; framed(file) && !strings.Contains(foot, want) {
			t.Errorf("the foot of %s lacks %s", file, want)
		}
	}
	if desk := squash(read(t, "sysop.html")); !strings.Contains(desk, ` <a class="btn" href="/faq">Read the FAQ</a></li>`) {
		t.Error("the reception desk has no button to the FAQ")
	}
}

// TestFAQStructured: a search engine finds the questions and their answers as schema.org's FAQPage, on the words
// that people read.
func TestFAQStructured(t *testing.T) {
	page, all := faqQuestions(t)
	if n := len(page.find(attrIs("itemtype", "https://schema.org/FAQPage"))); n != 1 {
		t.Fatalf("the page is %d FAQPages", n)
	}
	for _, q := range all {
		name, answer := q.find(attrIs("itemprop", "name")), q.find(attrIs("itemprop", "acceptedAnswer"))
		if q.attr["itemprop"] != "mainEntity" || q.attr["itemtype"] != "https://schema.org/Question" || len(name) != 1 || name[0].tag != "h3" || len(answer) != 1 {
			t.Errorf("#%s is no question with a name and one answer", q.attr["id"])
			continue
		}
		if text := answer[0].find(attrIs("itemprop", "text")); answer[0].attr["itemtype"] != "https://schema.org/Answer" || len(text) != 1 || asRead(text[0]) == "" {
			t.Errorf("the answer of #%s has no text", q.attr["id"])
		}
	}
}

// TestFAQWords: the answers that Sev decided stand there word for word, a token is what the foot of every page says
// it is, and the page names nobody and no computer of a member.
func TestFAQWords(t *testing.T) {
	short := func(id string) string { return asRead(question(t, id).find(byClass("short"))[0]) }
	if got, want := short("children"), "Sit with them. The site does not ask how old somebody is and has no filter for children, and AI can say things that are wrong or unfit."; got != want {
		t.Errorf("on children the page says %q, want %q", got, want)
	}
	if got, want := short("coin"), "If somebody offers to sell you Community Tokens, it does not come from us."; !strings.Contains(got, want) {
		t.Errorf("on a cryptocurrency the page says %q, want %q in it", got, want)
	}
	m := regexp.MustCompile(`\{\{define "token"\}\}<p>A token is (.*?)</p>`).FindStringSubmatch(frameSource)
	if m == nil {
		t.Fatal("the foot says nowhere what a token is")
	}
	if got := asRead(question(t, "words")); !strings.Contains(got, m[1]) {
		t.Errorf("among the words the page lacks %q", m[1])
	}
	if got := short("coin"); !strings.Contains(got, "a small piece of text, often part of a word, that an AI model reads or writes.") {
		t.Errorf("on a cryptocurrency a token is otherwise than in the foot: %q", got)
	}
	// The same page stands on three gateways, and none of their servers is known by the city it is named after:
	// Vancouver's runs in ca-central-1.
	if got, want := asRead(question(t, "who")), "We run three ourselves, named after Vancouver, Frankfurt and Singapore."; !strings.Contains(got, want) {
		t.Errorf("on who runs it the page says %q, want %q in it", got, want)
	}
	if got, want := asRead(question(t, "can-mine")), "a Mac with 8 GB stood ready on our network to turn speech into text"; !strings.Contains(got, want) {
		t.Errorf("on small computers the page says %q, want %q in it", got, want)
	}
	text := visible(read(t, "faq.html"))
	for _, re := range []*regexp.Regexp{boxNames, regexp.MustCompile(`\b(Sev|April)\b`), regexp.MustCompile(`, not `)} {
		if m := re.FindString(text); m != "" {
			t.Errorf("the page has %q", m)
		}
	}
}

// TestFAQQuotes: where the page tells somebody to look for words in quotation marks, those words stand on the page, in the
// answer or in the program that it speaks of. Whoever renames a button there changes the answer with it.
func TestFAQQuotes(t *testing.T) {
	where := map[string]string{} // the words, and the file that has them
	for _, f := range []struct {
		file  string
		words []string
	}{
		{"web/chat/messenger.html", []string{"Accept & Start Chatting", "Remember this 24-hour session on this device", "Box"}},
		{"web/chat/messenger.js", []string{"Served by", "Waiting for a box to come online"}},
		{"web/index.html", []string{"Community Tokens served", "Share your computer", "Begin, 4 steps", "This name is taken", "Windows"}},
		{"web/showcase-parts.html", []string{"Costs money"}},
		{"web/showcase-add.html", []string{"Sent one already?"}},
		{"web/entry.html", []string{"Report it by email"}},
		{"web/app.js", []string{"This code has expired"}},
		{"web/common.js", []string{"This gateway does not know this invite code"}},
		{"internal/gateway/proxy.go", []string{"rate limit"}},
	} {
		for _, words := range f.words {
			where[words] = f.file
		}
	}
	page, _ := faqQuestions(t)
	seen := map[string]bool{}
	for _, q := range page.find(byClass("q")) {
		for _, part := range slices.Concat(q.find(byClass("short")), q.find(func(n *node) bool { return n.tag == "p" || n.tag == "li" })) {
			for _, m := range regexp.MustCompile(`"([^"{}\\]+)"`).FindAllStringSubmatch(asRead(part), -1) {
				seen[m[1]] = true
			}
		}
	}
	delete(seen, "embed") // a part of a model's name
	for words := range seen {
		file, ok := where[words]
		if !ok {
			t.Errorf("the FAQ quotes %q, and this test does not know from where", words)
			continue
		}
		b, err := fs.ReadFile(os.DirFS(".."), file)
		if err != nil {
			t.Error(err)
		} else if !strings.Contains(html.UnescapeString(squash(strings.ReplaceAll(string(b), "<br>", ""))), words) {
			t.Errorf("the FAQ quotes %q, which %s does not have", words, file)
		}
	}
	for words := range where {
		if !seen[words] {
			t.Errorf("the FAQ no longer quotes %q", words)
		}
	}
}

// TestFAQOnAPC: the joining steps have a command for a PC, behind a tab that says Windows, and the answers on joining send
// people there.
func TestFAQOnAPC(t *testing.T) {
	if tab := `data-show="windows" id="on-windows">Windows</button>`; !strings.Contains(squash(read(t, "index.html")), tab) {
		t.Errorf("the joining steps lack %s, and the FAQ sends people to it", tab)
	}
	for id, want := range map[string]string{
		"join":    `Paste it into Terminal on that computer, or into PowerShell on Windows.`,
		"trouble": `On a PC, press "Windows" above the command, and paste all of it into PowerShell.`,
	} {
		if got := asRead(question(t, id)); !strings.Contains(got, want) {
			t.Errorf("#%s lacks %q", id, want)
		} else if strings.Contains(got, "does not run") || strings.Contains(got, "other steps") {
			t.Errorf("#%s says that the page has no command for a PC", id)
		}
	}
}

// TestFAQMemory: the sizes that the page gives for a model are those of the catalogue. Whoever changes the catalogue
// changes the answer with it.
func TestFAQMemory(t *testing.T) {
	c, err := recommend.DefaultCatalog()
	if err != nil {
		t.Fatal(err)
	}
	size := func(name string) (int, int) {
		t.Helper()
		for _, m := range c.Models {
			if strings.HasPrefix(m.Name, name+" ") {
				return m.MinMemoryGB, m.RecommendedMemoryGB
			}
		}
		t.Fatalf("the catalogue has no %s", name)
		return 0, 0
	}
	small, better := size("Qwen 3.5 4B")
	middle, _ := size("Qwen 3.5 9B")
	large, _ := size("Gemma 4 26B")
	for id, want := range map[string]string{
		"can-mine": fmt.Sprintf("needs about %d GB of graphics memory, and %d GB is better", small, better),
		"model":    fmt.Sprintf("about %d GB of graphics memory for Qwen 3.5 4B, %d GB for Qwen 3.5 9B, and %d GB for Gemma 4 26B", small, middle, large),
	} {
		if got := asRead(question(t, id)); !strings.Contains(got, want) {
			t.Errorf("#%s lacks %q", id, want)
		}
	}
}

// TestFAQBrowserModel: the model of BrowserNode that the answer speaks of is the first on its list, chosen there
// when the page opens, and the answer has its download. The list has a smaller one further down.
func TestFAQBrowserModel(t *testing.T) {
	first := parsePage(t, "browser-node.html", read(t, "browser-node.html")).find(byClass("models"))[0].find(byTag("label"))[0]
	if _, ok := first.find(attrIs("name", "bn-model"))[0].attr["checked"]; !ok {
		t.Errorf("BrowserNode opens with another model than the first, %q", asRead(first))
	}
	load := strings.TrimPrefix(asRead(first.find(byClass("first"))[0]), "~")
	want := "The first model on the list runs on a phone too, and downloads about " + load + " the first time."
	if got := asRead(question(t, "no-install")); !strings.Contains(got, want) {
		t.Errorf("#no-install lacks %q", want)
	}
}

// TestFAQLimits: the page gives no limit of its own, since each gateway sets its own. The gateway writes its two
// figures into the answer as it sends the page, so they reach whoever has no script, and a search engine. Without
// them the sentence stays hidden, and common.js fills it with what /api/site says.
func TestFAQLimits(t *testing.T) {
	line := func(q *node) (string, bool) {
		t.Helper()
		found := q.find(attrIs("itemprop", "text"))[0].find(func(n *node) bool { _, ok := n.attr["data-rate-line"]; return ok })
		if len(found) != 1 {
			t.Fatalf("the answer has %d sentences with the limits", len(found))
		}
		_, hidden := found[0].attr["hidden"]
		return asRead(found[0]), hidden
	}
	q := question(t, "limits")
	if got, hidden := line(q); !hidden || got != "On this gateway that is calls a minute and a day." {
		t.Errorf("without the gateway's figures the line reads %q, hidden %v", got, hidden)
	}
	if m := regexp.MustCompile(`\d[\d,]* (calls|a (minute|day))`).FindString(asRead(q)); m != "" {
		t.Errorf("the page states a limit of its own: %q", m)
	}
	if got := asRead(q.find(attrIs("itemprop", "text"))[0]); !strings.HasPrefix(got, "Each key has a limit per minute and per day.") {
		t.Errorf("without the gateway's figures the answer is %q", got)
	}

	get := func(r *http.Request) (string, string) {
		t.Helper()
		rec := httptest.NewRecorder()
		Handler().ServeHTTP(rec, r)
		if rec.Code != http.StatusOK {
			t.Fatalf("/faq: %d", rec.Code)
		}
		return rec.Body.String(), rec.Header().Get("ETag")
	}
	r := httptest.NewRequestWithContext(t.Context(), "GET", "/faq", nil)
	_, before := get(r)
	page, after := get(Allowing(r, "120", "2,000"))
	if got, hidden := line(parsePage(t, "faq.html", page).find(byID("limits"))[0]); hidden || got != "On this gateway that is 120 calls a minute and 2,000 a day." {
		t.Errorf("with the gateway's figures the line reads %q, hidden %v", got, hidden)
	}
	if before == after {
		t.Error("the page keeps its ETag when the limits change")
	}
}

// TestFAQOwnGateway: the address for a program is written with the page's own host, on all three gateways.
func TestFAQOwnGateway(t *testing.T) {
	html := read(t, "faq.html")
	if n := strings.Count(html, "https://gateway.<span data-site-host>communitytokens.org</span>/v1"); n != 2 {
		t.Errorf("the address for a program stands there %d times, want 2", n)
	}
	if js := read(t, "faq.js"); !strings.Contains(js, `querySelectorAll("[data-site-host]")`) {
		t.Error("faq.js does not write the page's own host")
	}
}

// TestFAQPictures: a picture is a strip of frames of 160 by 90, as many as its class says, and all of them together
// are light.
func TestFAQPictures(t *testing.T) {
	page, _ := faqQuestions(t)
	total := 0
	for _, f := range page.find(byTag("figure")) {
		img := f.find(byTag("img"))[0]
		b, err := fs.ReadFile(files, strings.TrimPrefix(img.attr["src"], "/"))
		if err != nil {
			t.Error(err)
			continue
		}
		size, err := webp.DecodeConfig(bytes.NewReader(b))
		if err != nil {
			t.Errorf("%s: %v", img.attr["src"], err)
			continue
		}
		if total += len(b); !f.is(fmt.Sprintf("of-%d", size.Width/160)) || size.Width%160 != 0 || size.Height != 90 {
			t.Errorf("%s is %d by %d, on a page that has it as %q", path.Base(img.attr["src"]), size.Width, size.Height, f.attr["class"])
		}
	}
	if total > 90_000 {
		t.Errorf("the pictures weigh %d bytes", total)
	}
}

// TestFAQBoards: the FAQ says that there are no boards yet, what BBS.EXE is, and how to read the menu in a terminal.
func TestFAQBoards(t *testing.T) {
	q := question(t, "boards")
	if got, want := asRead(q.find(byTag("h3"))[0]), "Where are the boards?"; got != want {
		t.Errorf("the question is %q, want %q", got, want)
	}
	if got, want := asRead(q.find(byClass("short"))[0]), "We have no bulletin boards yet. BBS.EXE shows our site as an old-style text menu, and each line opens one of our pages."; got != want {
		t.Errorf("the answer is %q, want %q", got, want)
	}
	if got := asRead(q); !strings.Contains(got, "type curl -L communitytokens.org"+bbsTextPath+" On Windows, type curl.exe in place of curl.") {
		t.Errorf("the longer answer has no way to the text: %q", got)
	}
	if a := q.find(byTag("a")); a[0].attr["href"] != "/bbs" || asRead(a[0]) != "Open BBS.EXE" {
		t.Errorf("its button is %q and leads to %s", asRead(a[0]), a[0].attr["href"])
	}
}

// TestFAQOnCloudModels (ADR 0103): whoever asks how to share a computer reads which models stay out, and how to switch
// Ollama's cloud models off.
func TestFAQOnCloudModels(t *testing.T) {
	text := asRead(question(t, "join"))
	for _, want := range []string{
		"Your box shares models that run on your computer. Ollama's cloud models run on another one, so our program leaves them out and tells you.",
		"To switch them off in Ollama as well, set OLLAMA_NO_CLOUD=1 and restart Ollama.",
		"Ollama's own FAQ shows how on a Mac, on Linux and on Windows.",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("#join lacks %q", want)
		}
	}
}
