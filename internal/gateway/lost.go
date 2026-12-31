package gateway

import (
	"cmp"
	"context"
	"mime"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/past5/communitytokens.org/web"
)

// An address of the site that leads nowhere (ADR 0092). Somebody with a browser gets a page with ways on, and
// everything else the line of plain text that it always got: programs, files, and whoever takes no page.

const pageType = "text/html"

// lostState keeps the page ready, without the count of visits and with it, since robots ask for thousands of
// wrong addresses.
type lostState struct {
	mu      sync.Mutex
	ready   [2]*readyPage
	written atomic.Int32 // how often the page was written, for tests
}

type readyPage struct{ plain, packed []byte }

// notFound answers a request for an address of the site that leads nowhere, always with the status 404.
func (g *Gateway) notFound(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Vary", "Accept, Accept-Encoding")
	if g.Site == nil || r.Method != http.MethodGet && r.Method != http.MethodHead || forPrograms(r.URL.Path) || !wantsPage(r) {
		http.NotFound(w, r)
		return
	}
	var p readyPage
	if near := g.nearest(r); near != nil {
		p.plain = web.WithVisits(r, web.LostPage(g.baseURL(), near))
		if web.TakesGzip(r) {
			p.packed, _ = packed(p.plain)
		}
	} else {
		p = g.lostReady(r)
	}
	body := p.plain
	if p.packed != nil && web.TakesGzip(r) {
		body = p.packed
		h.Set("Content-Encoding", "gzip")
	}
	h.Set("Content-Type", pageType+"; charset=utf-8")
	h.Set("Content-Length", strconv.Itoa(len(body)))
	h.Set("X-Robots-Tag", "noindex")
	h.Set("Cache-Control", "no-cache") // a page may stand here tomorrow
	w.WriteHeader(http.StatusNotFound)
	if r.Method == http.MethodGet {
		_, _ = w.Write(body) //nolint:gosec // G705: html/template wrote and escaped the page (web/lost.go)
	}
}

// lostReady is the page without a hint. It is written and packed when somebody first asks for it.
func (g *Gateway) lostReady(r *http.Request) readyPage {
	i := 0
	if g.analyticsIDNow(context.WithoutCancel(r.Context())) != "" {
		i = 1
	}
	s := &g.lost
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ready[i] == nil {
		p := readyPage{plain: web.LostPage(g.baseURL(), nil)}
		if i == 1 {
			p.plain = web.WithVisits(web.Counting(r), p.plain)
		}
		p.packed, _ = packed(p.plain)
		s.ready[i] = &p
		s.written.Add(1)
	}
	return *s.ready[i]
}

// ending is that of a page or a file. The full stop of a sentence, which a pasted link can bring along, is none.
func ending(p string) string {
	if ext := strings.ToLower(path.Ext(p)); len(ext) > 1 && (ext[1] >= 'a' && ext[1] <= 'z' || ext[1] >= '0' && ext[1] <= '9') {
		return ext
	}
	return ""
}

// forPrograms tells whether a path is a file's or a program's: what has an ending other than a page's, a hidden
// folder, and the addresses that programs call.
func forPrograms(p string) bool {
	for _, own := range []string{"/mcp/", "/_/", "/internal/"} {
		if strings.HasPrefix(p+"/", own) {
			return true
		}
	}
	if ext := ending(p); ext != "" && ext != ".html" && ext != ".htm" {
		return true
	}
	return aliasDirect(p+"/") || strings.Contains(p, "/.")
}

// wantsPage tells whether r names a page among what it takes, and likes nothing in JSON better, as every
// browser does for an address that somebody opens.
func wantsPage(r *http.Request) bool {
	var page, data float64
	for part := range strings.SplitSeq(strings.Join(r.Header.Values("Accept"), ","), ",") {
		kind, params, err := mime.ParseMediaType(part)
		if err != nil {
			continue
		}
		q := 1.0
		if v, ok := params["q"]; ok {
			if q, err = strconv.ParseFloat(v, 64); err != nil {
				continue
			}
		}
		switch kind {
		case pageType, "application/xhtml+xml":
			page = max(page, q)
		case "application/json":
			data = max(data, q)
		}
	}
	return page > 0 && page >= data
}

// ---- The nearest place ----

const maxWord = 40 // no page, game or computer has a longer name

var notInNames = regexp.MustCompile(`[^a-z0-9]+`)

// cleaned is a name in the letters that addresses have.
func cleaned(name string) string {
	return strings.Trim(notInNames.ReplaceAllString(strings.ToLower(name), "-"), "-")
}

// wordOf is the last part of a path as a name, "" when it is none.
func wordOf(p string) string {
	word := path.Base(p)
	if len(word) > 2*maxWord {
		return ""
	}
	if ext := ending(word); ext == ".html" || ext == ".htm" {
		word = word[:len(word)-len(ext)]
	}
	if word = cleaned(word); len(word) > maxWord {
		return ""
	}
	return word
}

// otherWords are what people call a page that has another name.
var otherWords = map[string]string{"chat": "/messenger", "ask": "/messenger", "game": "/showcase", "games": "/showcase", "app": "/showcase", "apps": "/showcase",
	"join": "/#share-your-computer", "privacy": "/security", "faqs": "/faq", "board": "/bbs", "boards": "/bbs", "bulletin-board": "/bbs", "contact": "/sysop", "help": "/sysop"}

// nearest is the page, the game or the computer that the address of r may have meant, nil when none is near.
// Under /showcase and /hero the names there come first. A computer that the front page leaves out is no hint.
func (g *Gateway) nearest(r *http.Request) *web.Near {
	word := wordOf(r.URL.Path)
	if len(word) < 3 {
		return nil
	}
	ctx := context.WithoutCancel(r.Context()) // store calls run to the end (Gateway.st)
	var best *web.Near
	far := 0
	try := func(n web.Near, names ...string) {
		for _, name := range names {
			if d, ok := nearness(word, name); ok && (best == nil || d < far) {
				best, far = &n, d
			}
		}
	}
	games := func() {
		for _, e := range web.Entries() {
			try(web.Near{Kind: web.NearGame, Name: e.Title, Address: "/showcase/" + e.Name}, e.Name)
		}
		live, _ := g.entriesToShow(r) // it says in the log what is wrong
		for _, e := range live {
			try(web.Near{Kind: web.NearGame, Name: e.Title, Address: "/showcase/" + e.Name}, e.Name)
		}
	}
	computers := func(ctx context.Context) {
		boxes, _ := g.boxesShown(ctx) // it says in the log what is wrong
		for _, b := range boxes {
			try(web.Near{Kind: web.NearComputer, Name: b.name, Address: "/hero/" + b.name}, b.name)
		}
	}
	switch {
	case strings.HasPrefix(r.URL.Path, "/showcase/"):
		games()
	case strings.HasPrefix(r.URL.Path, "/hero/"):
		computers(ctx)
	}
	if best != nil {
		return best
	}
	for _, p := range web.Places() {
		if otherWords[word] == p.Address {
			return &p
		}
		u, err := url.Parse(p.Address)
		if err != nil {
			continue
		}
		try(p, cleaned(p.Name), cleaned(cmp.Or(u.Fragment, u.Path)))
	}
	games()
	computers(ctx)
	return best
}

// partial is the distance of a name that word is a part of, or the other way round: farther than any slip of
// the keys.
const partial = 4

// nearness is how many slips of the keys lie between word and name: a letter too many, one missing, another one, or
// two that changed places. It says false for more than a name of that length forgives.
func nearness(word, name string) (int, bool) {
	short, long := len(word), len(name)
	if short > long {
		short, long = long, short
	}
	if short == 0 {
		return 0, false
	}
	allowed := 0
	switch {
	case short >= 12:
		allowed = 3
	case short >= 8:
		allowed = 2
	case short >= 4:
		allowed = 1
	}
	if long-short <= allowed {
		if d := slips(word, name); d <= allowed {
			return d, true
		}
	}
	inside := func(part, whole string) bool {
		return len(part) >= 4 && strings.Contains("-"+whole+"-", "-"+part+"-") || len(part) >= 5 && strings.HasPrefix(whole, part)
	}
	return partial, inside(word, name) || inside(name, word)
}

// slips counts them.
func slips(a, b string) int {
	before, last, row := make([]int, len(b)+1), make([]int, len(b)+1), make([]int, len(b)+1)
	for j := range last {
		last[j] = j
	}
	for i := 1; i <= len(a); i++ {
		row[0] = i
		for j := 1; j <= len(b); j++ {
			other := 1
			if a[i-1] == b[j-1] {
				other = 0
			}
			row[j] = min(last[j]+1, row[j-1]+1, last[j-1]+other)
			if i > 1 && j > 1 && a[i-1] == b[j-2] && a[i-2] == b[j-1] {
				row[j] = min(row[j], before[j-2]+1)
			}
		}
		before, last, row = last, row, before
	}
	return last[len(b)]
}
