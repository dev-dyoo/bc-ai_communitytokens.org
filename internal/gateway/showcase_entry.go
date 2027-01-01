package gateway

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/past5/communitytokens.org/internal/preview"
	"github.com/past5/communitytokens.org/internal/store"
	"github.com/past5/communitytokens.org/web"
)

// showcaseShelves serves /showcase: our own games and apps, and behind them the live entries that makers
// sent, as they stand at each request, so one that was taken down is gone at the next. When the store
// cannot be read, ours stay on the shelf.
func (g *Gateway) showcaseShelves(w http.ResponseWriter, r *http.Request) {
	if g.Site == nil {
		http.NotFound(w, r)
		return
	}
	live, err := g.entriesToShow(r)
	s := g.shelf(live)
	s.Uncounted = err != nil
	s.Page, _ = strconv.Atoi(r.URL.Query().Get("page")) // whatever is no number is the first page
	serveWritten(w, r, web.ShowcasePage(s))
}

// home serves the landing page, which has a shelf of its own: ours, and the newest boxes of makers. The
// store gives those on community computers first, a place that this shelf does not give.
func (g *Gateway) home(w http.ResponseWriter, r *http.Request) {
	if g.Site == nil {
		http.NotFound(w, r)
		return
	}
	live, err := g.entriesToShow(r)
	live = slices.Clone(live) // the store keeps its list for the next request
	slices.SortStableFunc(live, func(a, b store.ShowcaseEntry) int { return b.DecidedAt.Compare(a.DecidedAt) })
	s := g.shelf(live)
	s.Uncounted = err != nil
	s.Requests, s.NewYear = g.takesInviteRequests(), newYearAt(g.now())
	if b, last, ok := joinBadge(g.now()); ok {
		s.Joining = &web.Joining{ID: b.ID, Label: b.Label, LastDay: last, Founding: b.ID == genesisBadge}
	}
	serveWritten(w, r, web.HomePage(s))
}

// newYearAt is the year to greet at now: the first seven days of January have one, in Vancouver, and the other
// days 0.
func newYearAt(now time.Time) int {
	if day := now.In(vancouver); day.YearDay() <= 7 {
		return day.Year()
	}
	return 0
}

// entriesToShow are the live entries of makers for a page of the site, none where this gateway takes no
// entries. It logs an error that keeps it from reading them, and returns it for a page that counts them.
func (g *Gateway) entriesToShow(r *http.Request) ([]store.ShowcaseEntry, error) {
	if !g.ShowcaseEntries {
		return nil, nil
	}
	live, err := g.liveEntries(context.WithoutCancel(r.Context()))
	if err != nil {
		g.hub.logf("showcase: the entries of makers cannot be read, so the shelf shows ours alone: %v", err)
	}
	return live, err
}

// shelf is what a page of the site is written from, with the entries of makers in live.
func (g *Gateway) shelf(live []store.ShowcaseEntry) web.Shelf {
	s := web.Shelf{Site: g.baseURL(), Add: g.showcaseAdd()}
	now := g.now()
	for _, e := range frontsFirst(live, now) {
		m := makerEntry(e)
		m.Front = e.Front.At(now)
		m.Big = m.Front && e.Front.Big
		m.Premiere = m.Front && m.Premiere // the sign is for the time in front, and the address for longer
		s.Makers = append(s.Makers, m)
	}
	return s
}

// liveEntries reads the shelf of the makers' entries. The small covers of those that went away since go
// with them, also when an admin command in another process took them down.
func (g *Gateway) liveEntries(ctx context.Context) ([]store.ShowcaseEntry, error) {
	live, err := g.st.LiveShowcaseEntries(ctx)
	if err == nil {
		g.smallCovers.keep(live)
	}
	return live, err
}

// showcaseAdd is what the form for makers has to know. A gateway that takes no entries names the hub's
// showcase, and the hub itself has no other to name.
func (g *Gateway) showcaseAdd() web.Add {
	if g.ShowcaseEntries || g.proxy.Domain == hubDomain {
		return web.Add{Takes: g.ShowcaseEntries}
	}
	return web.Add{Hub: "https://" + hubDomain + "/showcase"}
}

// makerEntry is a maker's live entry as the pages show it.
func makerEntry(e store.ShowcaseEntry) web.Entry {
	out := web.Entry{Guest: true, Name: e.Name, Kind: e.Kind, Title: e.Title, Line: e.Line, Address: e.Address, By: e.By,
		Verb: web.KindOf(e.Kind).Verb, Pool: e.Pool, Paid: e.Paid, Trailer: e.Trailer, Shop: e.Shop, Cover: entryCoverPath(e), Dressed: e.Look.Side,
		Premiere: !e.Premiere.IsZero()}
	if e.Made != "" {
		out.Made = strings.Split(e.Made, "\n\n")
	}
	return out
}

// showcaseEntry serves the page of one of our games or apps, or of a live entry that a maker sent. The
// gateway writes its head, so a link to it shows the title and the picture wherever it is shared, under
// this gateway's own address.
func (g *Gateway) showcaseEntry(w http.ResponseWriter, r *http.Request) {
	if g.Site == nil {
		http.NotFound(w, r)
		return
	}
	if e, ok := web.EntryNamed(r.PathValue("name")); ok {
		serveWritten(w, r, web.EntryPage(e.Head(g.baseURL())))
		return
	}
	live, ok := g.liveForPage(w, r)
	if !ok {
		return
	}
	e := makerEntry(live)
	serveWritten(w, r, web.EntryPage(web.EntryHead{Guest: true, Kind: e.Kind, Verb: e.Verb, Title: e.Title, Line: e.Line, URL: g.baseURL() + "/showcase/" + e.Name,
		Image: g.baseURL() + makerPreviewPath(live), ImageW: preview.W, ImageH: preview.H, Body: web.EntryBody(e)}))
}

// liveForPage reads the live entry that a page is about. Where there is none, or this gateway takes no entries, it
// answers with the page that tells the visitor so, and says false.
func (g *Gateway) liveForPage(w http.ResponseWriter, r *http.Request) (store.ShowcaseEntry, bool) {
	if !g.ShowcaseEntries {
		g.notFound(w, r)
		return store.ShowcaseEntry{}, false
	}
	e, err := g.st.LiveShowcaseEntry(context.WithoutCancel(r.Context()), r.PathValue("name"))
	switch {
	case errors.Is(err, store.ErrNoRows):
		g.notFound(w, r)
	case err != nil:
		g.hub.logf("showcase: an entry cannot be read: %v", err)
		http.Error(w, "this page cannot be read now: try again in a moment", http.StatusInternalServerError)
	}
	return e, err == nil
}

// gzips keeps gzip's writers from one page to the next, since each takes most of a megabyte.
var gzips = sync.Pool{New: func() any { return gzip.NewWriter(nil) }}

// packed is page under gzip.
func packed(page []byte) ([]byte, error) {
	var b bytes.Buffer
	z, _ := gzips.Get().(*gzip.Writer)
	defer gzips.Put(z)
	z.Reset(&b)
	_, err := z.Write(page)
	if err = errors.Join(err, z.Close()); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// serveWritten serves a page that the gateway wrote for this request, with an ETag as every other page of
// the site has. A full shelf is 100 KB of much the same markup, so a browser that takes gzip gets a tenth
// of that. A request for a part of the page gets plain bytes, since a piece of a packed page may not open:
// Slack and Facebook read the tags of a preview from the first part alone. On a gateway that counts visits
// the page counts its own (visits.go).
func serveWritten(w http.ResponseWriter, r *http.Request, page []byte) {
	page = web.WithVisits(r, page)
	sum := sha256.Sum256(page)
	h := w.Header()
	h.Set("Vary", "Accept-Encoding")
	h.Set("ETag", `W/"`+hex.EncodeToString(sum[:16])+`"`) // weak: the page is the same one, packed or not
	if web.TakesGzip(r) && r.Header.Get("Range") == "" {
		if small, err := packed(page); err == nil {
			page = small
			h.Set("Content-Encoding", "gzip")
		}
	}
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-cache")
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(page))
}
