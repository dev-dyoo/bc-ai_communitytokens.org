// Package web is the communitytokens.org landing page, dashboard, badges page, leaderboard and donation page,
// embedded in the gateway: index.html, dashboard.html, badges.html, leaderboard.html, donate.html, their scripts and
// stylesheet, the pixel art, the icon library in img/icons with its manifest icons.json, the 88×31
// badges in img/badges that tools/cmd/badges composes, the partner logos in img/partners (ADR 0027),
// and the self-hosted fonts with their licences. window-buttons.js, which wires every window's
// title-bar buttons, is served here and by the messenger (Chat).
package web

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"io/fs"
	"net/http"
	"path"
	"regexp"
	"strings"
	"time"
)

//go:embed index.html dashboard.html badges.html donate.html leaderboard.html showcase.html hero.html browser-node.html security.html common.js app.js dashboard.js badges.js donate.js leaderboard.js showcase.js hero.js network-map.js own-box.js browser-node.js browser-node-worker.js security.js vendor/web-llm.js vendor/LICENSE-web-llm.txt window-buttons.js style.css fonts/*.ttf fonts/*.txt img/*.png img/*.webp img/*.svg img/donate/*.png img/donate/*.webp img/partners/*.png img/partners/*.webp img/icons/* img/badges/*.png img/badges/art/*.png img/badges/art/*.webp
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
	body  []byte
	ctype string
	etag  string
	cache string
}

// newFile is a file to serve, with its ETag and revalidated on every load.
func newFile(body []byte, ctype string) file {
	sum := sha256.Sum256(body)
	return file{body: body, ctype: ctype, etag: `"` + hex.EncodeToString(sum[:16]) + `"`, cache: "no-cache"}
}

// Handler serves the landing page at /, the dashboard at /dashboard, the badges page at /badges, the leaderboard at /leaderboard,
// the donation page at /donate, and each other embedded file at its own path; every other path is 404.
// Each file carries an ETag, so a reload revalidates without downloading again.
func Handler() http.Handler {
	byPath := map[string]file{}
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
		case strings.HasPrefix(name, "fonts/"):
			f.cache = "public, max-age=86400"
		case strings.HasPrefix(name, "vendor/"):
			f.cache = badgeCache
		case strings.HasPrefix(name, "img/badges/") && !strings.HasPrefix(name, "img/badges/art/"):
			f.cache = badgeCache
		}
		switch name {
		case "index.html":
			name = ""
		case "dashboard.html":
			name = "dashboard"
		case "badges.html":
			name = "badges"
		case "leaderboard.html":
			name = "leaderboard"
		case "donate.html":
			name = "donate"
		case "showcase.html":
			name = "showcase"
		case "hero.html":
			name = "hero"
		case "browser-node.html":
			name = "browser-node"
		case "security.html":
			name = "security"
		}
		byPath["/"+name] = f
		return nil
	})
	if err != nil {
		panic(err) // the files are compiled in; a failure here is a build error
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f, ok := byPath[r.URL.Path]
		if !ok && isHeroBoxPath(r.URL.Path) {
			f, ok = byPath["/hero"]
		}
		if !ok {
			http.NotFound(w, r)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		h := w.Header()
		h.Set("Content-Type", f.ctype)
		h.Set("ETag", f.etag)
		h.Set("Cache-Control", f.cache)
		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(f.body))
	})
}
