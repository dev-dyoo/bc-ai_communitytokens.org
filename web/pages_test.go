package web

import (
	"io/fs"
	"path"
	"slices"
	"strings"
	"testing"
)

// sitePage is what the tests know of a page. A page that moves into the frame (ADR 0082) changes here alone:
// its scripts and the count of its windows.
type sitePage struct {
	file    string // its file in web/, by which read finds it, as a file or as the written page
	path    string
	scripts string // what it loads, in order; "!" marks one that runs at once, and "*" a module
	early   string // what it asks the API for ahead of them, for the figures of its first screen
	windows int    // the windows with a title bar, as they stand in the page
}

// sitePages holds each page of the site in lines of its own, so work on two pages meets in no line.
var sitePages = []sitePage{
	{
		file:    "index.html",
		path:    "/",
		scripts: "invite-link.js! common.js presence.js frame.js network-map.js home-heroes.js app.js home.js letter.js invite-request.js window-buttons.js",
		early:   "/api/stats /api/boxes",
		windows: 3,
	},
	{
		file:    "showcase.html",
		path:    "/showcase",
		scripts: "common.js presence.js frame.js showcase.js showcase-lights.js showcase-city.js window-buttons.js",
		windows: 1,
	},
	{ // the page of Box Fighters stands for those of all entries
		file:    "entry.html",
		path:    "/showcase/box-fighters",
		scripts: "common.js presence.js frame.js entry.js window-buttons.js",
		windows: 1,
	},
	{
		file:    "dashboard.html",
		path:    "/dashboard",
		scripts: "common.js! network-map.js! dashboard.js! presence.js frame.js window-buttons.js",
		early:   "/api/stats /api/boxes",
		windows: 9,
	},
	{
		file:    "badges.html",
		path:    "/badges",
		scripts: "common.js presence.js frame.js cases.js badges.js window-buttons.js",
		windows: 6,
	},
	{
		file:    "leaderboard.html",
		path:    "/leaderboard",
		scripts: "common.js presence.js frame.js leaderboard.js window-buttons.js",
		windows: 4,
	},
	{
		file:    "hero.html",
		path:    "/hero",
		scripts: "common.js presence.js frame.js cases.js rooms.js hero.js own-box.js window-buttons.js",
		early:   "/api/boxes /api/heroes",
		windows: 9,
	},
	{
		file:    "browser-node.html",
		path:    "/browser-node",
		scripts: "common.js presence.js frame.js browser-node.js* window-buttons.js",
		windows: 1,
	},
	{
		file:    "donate.html",
		path:    "/donate",
		scripts: "common.js presence.js frame.js donate.js window-buttons.js",
		windows: 4,
	},
	{
		file:    "security.html",
		path:    "/security",
		scripts: "common.js presence.js frame.js security.js window-buttons.js",
		windows: 2,
	},
	{
		file:    "faq.html",
		path:    "/faq",
		scripts: "common.js presence.js frame.js faq.js window-buttons.js",
		windows: 5,
	},
	{
		file:    "bbs.html",
		path:    "/bbs",
		scripts: "common.js presence.js frame.js bbs.js window-buttons.js",
		early:   "/api/stats /api/boxes",
		windows: 1,
	},
	{
		file:    "sysop.html",
		path:    "/sysop",
		scripts: "common.js presence.js frame.js letter.js sysop.js window-buttons.js",
		windows: 1,
	},
	{ // the premiere of Box Fighters stands for those of all entries
		file:    "premiere.html",
		path:    "/showcase/box-fighters/premiere",
		scripts: "premiere.js! common.js presence.js frame.js window-buttons.js",
	},
	{ // what the gateway writes for a wrong address, under the status 404
		file:    "lost.html",
		path:    lostPath,
		scripts: "common.js presence.js frame.js window-buttons.js",
		windows: 1,
	},
}

// pages are the files of all pages.
var pages = func() []string {
	var out []string
	for _, p := range sitePages {
		out = append(out, p.file)
	}
	return out
}()

// tags are the script tags that p has.
func (p sitePage) tags() []string {
	var out []string
	for name := range strings.FieldsSeq(p.scripts) {
		tag := `<script src="/` + strings.TrimRight(name, "!*") + `" defer>`
		if p.early != "" && !strings.HasSuffix(name, "!") {
			tag = strings.Replace(tag, ">", ` fetchpriority="high">`, 1)
		}
		switch name[len(name)-1] {
		case '!':
			tag = strings.Replace(tag, " defer", "", 1)
		case '*':
			tag = strings.Replace(tag, "<script", `<script type="module"`, 1)
		}
		out = append(out, tag)
	}
	return out
}

// framed tells whether the page in file stands in the frame, so its .html is a template.
func framed(file string) bool {
	_, err := fs.Stat(files, file)
	return err != nil
}

// read is a file of the site as it is compiled in. For a page that is a template it is the page as the site
// serves it.
func read(t *testing.T, name string) string {
	t.Helper()
	b, err := fs.ReadFile(files, name)
	if err == nil {
		return string(b)
	}
	i := slices.IndexFunc(sitePages, func(p sitePage) bool { return p.file == name })
	switch {
	case i < 0:
		t.Fatal(err)
	case name == "entry.html":
		return boxFightersPage(t)
	case name == "premiere.html":
		return boxFightersPremiere(t)
	case name == "lost.html":
		return string(LostPage(firstSite, nil))
	}
	return served(t, sitePages[i].path)
}

// pagePaths are the addresses of all pages that Handler serves, taken from the site itself: the files, the
// pages in the frame, and the two that the gateway writes.
func pagePaths() []string {
	paths := []string{"/", "/showcase"}
	names, _ := fs.Glob(files, "*.html")
	for _, name := range names {
		paths = append(paths, pagePath(name))
	}
	for _, p := range standingPages {
		paths = append(paths, p.Path)
	}
	slices.Sort(paths)
	return paths
}

// allPages are the pages of the site as it serves them, by their files. A page that the tests do not know
// fails the test, so none leaves a check in silence.
func allPages(t *testing.T) map[string]string {
	t.Helper()
	all := map[string]string{}
	for _, p := range sitePages {
		all[p.file] = read(t, p.file)
	}
	for _, path := range pagePaths() {
		if !slices.ContainsFunc(sitePages, func(p sitePage) bool { return p.path == path }) {
			t.Errorf("sitePages lacks %s", path)
		}
	}
	return all
}

// lookSheets are the sheets that may draw shadows and gradients (ADR 0077, ADR 0082): the frame's and those
// of every page that stands in it.
func lookSheets() []string {
	names, _ := fs.Glob(files, "*.css")
	return slices.DeleteFunc(names, func(name string) bool { return name == "style.css" || name == "network-map.css" })
}

// siteScripts are the scripts of the site that its pages load.
func siteScripts() []string {
	var out []string
	for _, p := range sitePages {
		for name := range strings.FieldsSeq(p.scripts) {
			if name = strings.TrimRight(name, "!*"); !slices.Contains(out, name) {
				out = append(out, name)
			}
		}
	}
	return append(out, "showcase-add.js", "showcase-help.js") // showcase.js loads them when somebody comes near the form
}

// TestSitePages: the tests know every page of the site, and each table entry is a page.
func TestSitePages(t *testing.T) {
	if n := len(allPages(t)); n != len(pagePaths())+3 { // and the page of an entry, its premiere, and the one for a wrong address
		t.Errorf("sitePages has %d pages, and the site %d", n, len(pagePaths())+3)
	}
	for _, p := range sitePages {
		if p.file != "index.html" && p.file != "entry.html" && p.file != "premiere.html" && p.file != "lost.html" && pagePath(p.file) != p.path {
			t.Errorf("%s stands at %s", p.file, p.path)
		}
		if path.Ext(p.file) != ".html" {
			t.Errorf("%s is no page", p.file)
		}
	}
	for _, name := range []string{"frame.css", "home.css", "entry.css"} {
		if !slices.Contains(lookSheets(), name) {
			t.Errorf("lookSheets lacks %s", name)
		}
	}
}
