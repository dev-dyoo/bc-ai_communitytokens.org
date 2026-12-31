// Package web is the communitytokens.org landing page, dashboard, badges page, leaderboard and donation page,
// embedded in the gateway: the frame that every page is to stand in (frame.go, frame.html, frame.css, frame.js;
// ADR 0082), what each page has in it, their scripts and style sheets, the pixel art, the icon library in img/icons with its manifest icons.json, the 88×31
// badges in img/badges that tools/cmd/badges composes, the partner logos in img/partners (ADR 0027),
// the pictures that a shared link shows in img/preview (preview.go, ADR 0080),
// the pictures of our own games and apps in img/showcase, which entries.json lists (entries.go), with
// the shop that they stand in and the reception desk of /sysop (sysop.go, ADR 0089), the figures of the computers in img/figures (ADR 0083),
// the premiere of a creation, a cinema (premiere_page.go, ADR 0101),
// the page for a wrong address (lost.go, ADR 0092) with its shop in img/alley,
// the questions that everybody asks (faq.go, ADR 0095) with a picture for each in img/faq,
// the site as an old-style text menu (bbs.go, ADR 0105),
// and the self-hosted fonts with their licences. window-buttons.js, which wires every window's
// title-bar buttons, presence.js, which says that a box's owner is here, and visits.js, which counts a
// visit (visits.go), are served here and by the messenger (Chat).
package web

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"io/fs"
	"net/http"
	"path"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// files are served as they are, each at its own path. Every page has a line of its own here, with its script and
// its sheet, so work on two pages meets in no line. A page in the frame (frame.go) leaves its .html out: it is a
// template, and the site serves the written page alone.
//
//go:embed common.js presence.js visits.js frame.js window-buttons.js frame.css style.css fonts/*.ttf fonts/*.txt
//go:embed img/*.png img/*.webp img/*.svg img/donate/*.png img/donate/*.webp img/partners/*.png img/partners/*.webp img/preview/*.png img/icons/* img/badges/*.png img/badges/art/*.png img/badges/art/*.webp img/figures/*.webp img/showcase/*.webp img/showcase/*.png img/showcase/*.svg

// The landing page and its map.
//go:embed invite-link.js invite-request.js app.js home.js home-heroes.js home.css home-heroes.css network-map.js network-map.css

// The Showcase, the form for makers and the page of one entry.
//go:embed showcase.js showcase-lights.js showcase-city.js showcase-add.js showcase-help.js letter.js entry.js showcase.css showcase-add.css showcase-help.css entry.css

// The dashboard.
//go:embed dashboard.js dashboard.css img/tower/*.webp

// The badges, and the glass cases that they lie in, which other pages may put up too.
//go:embed badges.js badges.css cases.js cases.css img/cases/*.webp

// The leaderboard.
//go:embed leaderboard.js leaderboard.css img/arcade/*.webp img/arcade/confetti.svg

// The heroes.
//go:embed hero.js hero.css rooms.js own-box.js img/tower/wires.webp

// BrowserNode.exe.
//go:embed browser-node.js browser-node-engine.js browser-node-worker.js browser-node.css img/papers/attic.webp img/papers/panes-narrow.webp vendor/web-llm.js vendor/LICENSE-web-llm.txt vendor/LICENSE-loglevel.txt vendor/NOTICE-tvm.txt

// Support.
//go:embed donate.js donate.css img/papers/planters.webp

// The reception desk. It writes its letter with letter.js, as the form for makers does.
//go:embed sysop.js sysop.css

// BBS.EXE.
//go:embed bbs.js bbs.css img/bbs/*.webp img/bbs/*.svg

// The questions that everybody asks.
//go:embed faq.js faq.css img/faq/*.webp img/faq/*.svg

// Security.
//go:embed security.js security.css img/papers/stone.webp img/papers/bars.webp img/papers/lantern.webp

// The premiere of a creation.
//go:embed premiere.js premiere.css

// What a wrong address gets (lost.go).
//go:embed lost.css img/alley/shop.webp img/alley/boards.webp img/alley/tubes.webp

var files embed.FS

var heroBoxPathRE = regexp.MustCompile(`^/hero/([a-z0-9]([a-z0-9-]*[a-z0-9])?)$`)

func isHeroBoxPath(p string) bool {
	m := heroBoxPathRE.FindStringSubmatch(p)
	return len(m) >= 2 && len(m[1]) >= 3 && len(m[1]) <= 32
}

// badgeCache lets a browser keep a badge image for a week. Producers embed the badges on their
// own sites, so each view need not reach the gateway; the URLs carry no version, so a corrected
// badge reaches every page within the week.
const badgeCache = "public, max-age=604800"

// dayCache lets a browser keep our fonts and pictures for a day. A page has dozens of them, and asking for each
// again on every load would triple the requests; a picture that is drawn anew reaches everybody within the day.
const dayCache = "public, max-age=86400"

var types = map[string]string{
	".html": "text/html; charset=utf-8",
	".js":   "text/javascript; charset=utf-8",
	".css":  "text/css; charset=utf-8",
	".svg":  "image/svg+xml",
	".ttf":  "font/ttf",
	".png":  "image/png",
	".webp": "image/webp",
	".txt":  "text/plain; charset=utf-8",
	".json": "application/json",
}

type file struct {
	body   []byte
	ctype  string
	etag   string
	cache  string
	packed func() []byte // the body under gzip, nil for a file that goes out as it is
}

// newFile is a file to serve, with its ETag and revalidated on every load.
func newFile(body []byte, ctype string) file {
	sum := sha256.Sum256(body)
	return file{body: body, ctype: ctype, etag: `"` + hex.EncodeToString(sum[:16]) + `"`, cache: "no-cache"}
}

// pack lets a browser that takes gzip have the file packed: a style sheet, a script or a font of ours goes
// out at a quarter to a half of its size. The file is packed once, when somebody first asks for it.
func (f file) pack() file {
	f.etag = "W/" + f.etag // weak: the file is the same one, packed or not
	f.packed = sync.OnceValue(func() []byte {
		var b bytes.Buffer
		z := gzip.NewWriter(&b)
		if _, err := z.Write(f.body); err != nil || z.Close() != nil {
			return nil // a buffer takes every write
		}
		return b.Bytes()
	})
	return f
}

// TakesGzip reports whether the request names gzip among the encodings it takes.
func TakesGzip(r *http.Request) bool {
	for part := range strings.SplitSeq(r.Header.Get("Accept-Encoding"), ",") {
		name, q, _ := strings.Cut(strings.ReplaceAll(part, " ", ""), ";q=")
		if strings.EqualFold(name, "gzip") {
			n, err := strconv.ParseFloat(q, 64)
			return q == "" || err == nil && n > 0
		}
	}
	return false
}

// pagePath is where the site serves the page in an embedded file: badges.html at /badges.
func pagePath(file string) string { return "/" + strings.TrimSuffix(file, ".html") }

// Handler serves the dashboard at /dashboard, the badges page at /badges, the leaderboard at /leaderboard,
// the donation page at /donate, the desk of the sysop at /sysop, and, written from entries.json, the landing page at /, the showcase at
// /showcase and the colours of its boxes at /entries.css, the menu of BBS.EXE as text at /bbs.txt, and each other embedded file at its own path;
// every other path is 404, by the handler that Nowhere gave the request. The gateway answers / and /showcase itself, with the boxes of other makers too.
// Each page carries the tags of its preview, under the address that At or As gave the request. Each file
// carries an ETag, so a reload revalidates without downloading again, and our pages, style sheets, scripts and
// fonts go out packed to a browser that takes gzip.
func Handler() http.Handler {
	byPath, pages := map[string]file{}, map[string]file{}
	err := fs.WalkDir(files, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		body, err := fs.ReadFile(files, name)
		if err != nil {
			return err
		}
		f := newFile(body, types[path.Ext(name)])
		switch {
		case strings.HasPrefix(name, "vendor/"), strings.HasPrefix(name, "img/badges/") && !strings.HasPrefix(name, "img/badges/art/"):
			f.cache = badgeCache
		case strings.HasPrefix(name, "fonts/"), strings.HasPrefix(name, "img/"):
			f.cache = dayCache
		}
		if ext := path.Ext(name); (ext == ".css" || ext == ".js" || ext == ".ttf") && !strings.HasPrefix(name, "vendor/") {
			f = f.pack()
		}
		if path.Ext(name) == ".html" {
			pages[pagePath(name)] = f
			return nil
		}
		byPath["/"+name] = f
		return nil
	})
	if err != nil {
		panic(err) // the files are compiled in; a failure here is a build error
	}
	pages["/"] = newFile(homePage(Shelf{}), types[".html"])
	pages["/showcase"] = newFile(showcasePage(Entries(), Add{}), types[".html"])
	for _, p := range standingPages {
		pages[p.Path] = newFile(p.page(), types[".html"])
	}
	byPath["/entries.css"] = newFile(entrySheet(), types[".css"]).pack()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := r.URL.Path
		if isHeroBoxPath(name) {
			name = "/hero"
		}
		f, ok := byPath[name]
		if name == bbsTextPath { // its addresses are those of the gateway that serves it
			f, ok = newFile(bbsText(siteOf(r)), types[".txt"]), true
		}
		page, isPage := pages[name]
		if !ok && !isPage {
			nowhere(w, r)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if isPage {
			f = withPreview(r, page, name)
		}
		f.serve(w, r)
	})
}

// serve answers r with f, packed for a browser that takes gzip.
func (f file) serve(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Content-Type", f.ctype)
	h.Set("ETag", f.etag)
	h.Set("Cache-Control", f.cache)
	body := f.body
	if f.packed != nil {
		h.Set("Vary", "Accept-Encoding")
		if p := f.packed; TakesGzip(r) && r.Header.Get("Range") == "" && p() != nil { // a piece of a packed file opens for nobody
			h.Set("Content-Encoding", "gzip")
			body = p()
		}
	}
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(body))
}
