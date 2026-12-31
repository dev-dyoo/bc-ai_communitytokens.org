package gateway

import (
	"net/http"

	"github.com/past5/communitytokens.org/internal/preview"
	"github.com/past5/communitytokens.org/internal/store"
	"github.com/past5/communitytokens.org/web"
)

// The premiere of a maker's entry (ADR 0101): a page of its own with a picture of its own for shared links. The
// steward's press makes it (desk_acts.go), and its address works as long as the entry is live.

// premierePath is the address of an entry's premiere on the site.
func premierePath(name string) string { return "/showcase/" + name + "/premiere" }

// premiereKey is the version of its picture. Every word on the picture is of the entry's version, but for those
// that come before the maker's name.
func premiereKey(e store.ShowcaseEntry) string {
	return drawnKey("premiere", entryVersion(e), web.KindOf(e.Kind).Billed())
}

// premiereOf is what the page of an entry's premiere shows on the gateway at site.
func premiereOf(e store.ShowcaseEntry, site string) web.Premiere {
	return web.Premiere{Name: e.Name, Title: e.Title, Line: e.Line, MadeBy: e.By, CreatedWith: e.CreatedWith, Kind: web.KindOf(e.Kind),
		Address: e.Address, Paid: e.Paid, Cover: entryCoverPath(e), CoverW: coverW, CoverH: coverH,
		Page: "/showcase/" + e.Name, Self: site + premierePath(e.Name), Card: site + premierePath(e.Name) + ".png?v=" + premiereKey(e)}
}

// premiere serves the page. A live entry without a premiere sends the visitor on to its own page, since a link may
// be older than the end of the premiere. The browser asks again each time, as the steward may start one later.
func (g *Gateway) premiere(w http.ResponseWriter, r *http.Request) {
	if g.Site == nil {
		http.NotFound(w, r)
		return
	}
	e, ok := g.liveForPage(w, r)
	if !ok {
		return
	}
	if e.Premiere.IsZero() {
		w.Header().Set("Cache-Control", "no-cache")
		http.Redirect(w, r, "/showcase/"+e.Name, http.StatusFound)
		return
	}
	serveWritten(w, r, web.PremierePage(premiereOf(e, g.baseURL())))
}

// premierePreview serves the picture that a shared link to a premiere shows.
func (g *Gateway) premierePreview(w http.ResponseWriter, r *http.Request) {
	e, ok := g.liveToDraw(w, r)
	if !ok {
		return
	}
	if e.Premiere.IsZero() {
		http.NotFound(w, r)
		return
	}
	g.serveDrawn(w, r, premiereKey(e), preview.Premiere{Entry: e.Name, Title: e.Title, Called: web.KindOf(e.Kind).Billed(), By: e.By, Cover: shownCover(e)}.PNG)
}
