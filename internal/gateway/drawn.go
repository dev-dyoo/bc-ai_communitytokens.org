package gateway

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"github.com/past5/communitytokens.org/internal/preview"
	"github.com/past5/communitytokens.org/internal/store"
	"github.com/past5/communitytokens.org/web"
)

// The pictures of shared links that stand for one box or for one maker's entry (ADR 0081). The gateway
// draws each when it is first asked for. Its version is a hash of what is drawn, and stands in the
// address that the page names: WhatsApp and LinkedIn keep a picture by its address, so a new name or
// badge has to give a new one.

// maxDrawn is how many bytes of finished pictures the gateway keeps: over a hundred Hero Profiles, or
// some forty makers' boxes.
const maxDrawn = 10 << 20

// maxWaiting is how many different pictures may wait for the press. The server draws that many within
// coverWait, so a crowd of requests leaves a turn for a maker who sends a cover.
const maxWaiting = 8

// drawnCache lets a site keep a picture for a day at the address that names its version. The address
// changes with the picture, and a box that leaves the network is gone from there a day later.
const drawnCache = "public, max-age=86400"

// drawnShelf keeps the last pictures, by their version.
type drawnShelf struct {
	press   *coverPress        // the gateway's one press when nil; tests bring their own
	flights singleflight.Group // requests for one picture share one drawing
	mu      sync.Mutex         // guards what follows
	of      map[string][]byte
	order   []string // the versions, the oldest first
	bytes   int      // of the pictures in of
	waiting int      // drawings that wait for the press or have it
	made    int
}

var errDrawnBusy = errors.New("the press is busy")

func (d *drawnShelf) held(key string) ([]byte, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	pic, ok := d.of[key]
	return pic, ok
}

// get returns the picture with the version key, and draws it when the shelf lacks it. It draws one at a
// time, on the press of the covers: a drawing takes up to 20 MiB, and the server has 2 GiB for everything.
func (d *drawnShelf) get(key string, draw func() ([]byte, error)) ([]byte, error) {
	if pic, ok := d.held(key); ok {
		return pic, nil
	}
	got, err, _ := d.flights.Do(key, func() (any, error) { return d.draw(key, draw) })
	pic, _ := got.([]byte)
	return pic, err
}

// draw makes the picture that get lacks and puts it on the shelf.
func (d *drawnShelf) draw(key string, draw func() ([]byte, error)) ([]byte, error) {
	if pic, ok := d.held(key); ok { // drawn since get looked
		return pic, nil
	}
	if !d.queue() {
		return nil, errDrawnBusy
	}
	defer d.unqueue()
	press := d.press
	if press == nil {
		press = coverDesk
	}
	if !press.take() {
		return nil, errDrawnBusy
	}
	defer press.leave()
	pic, err := draw()
	if err != nil {
		return nil, err
	}
	d.keep(key, pic)
	return pic, nil
}

// queue takes one of the places for drawings that wait, and reports whether one was free. Whoever took
// it gives it back with unqueue.
func (d *drawnShelf) queue() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.waiting >= maxWaiting {
		return false
	}
	d.waiting++
	return true
}

func (d *drawnShelf) unqueue() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.waiting--
}

// keep puts a picture on the shelf, and takes the oldest ones off it until all of them fit.
func (d *drawnShelf) keep(key string, pic []byte) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.of == nil {
		d.of = map[string][]byte{}
	}
	d.of[key] = pic
	d.order = append(d.order, key)
	d.bytes += len(pic)
	d.made++
	for d.bytes > maxDrawn {
		d.bytes -= len(d.of[d.order[0]])
		delete(d.of, d.order[0])
		d.order = append(d.order[:0], d.order[1:]...)
	}
}

// drawnKey is the version of a picture that shows what: a hash of it and of how pictures are drawn.
func drawnKey(what ...any) string {
	raw, _ := json.Marshal(append(what, preview.Look)) // words, yes or no and lists of words
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:8])
}

// serveDrawn answers with the picture of the version key. An address with another version, one that a
// site kept, gets the picture as it is now, and has to ask again each time.
func (g *Gateway) serveDrawn(w http.ResponseWriter, r *http.Request, key string, draw func() ([]byte, error)) {
	h := w.Header()
	etag := `"` + key + `"`
	cache := "no-cache"
	if r.URL.Query().Get("v") == key {
		cache = drawnCache
	}
	if r.Header.Get("If-None-Match") == etag { // no need to draw it again
		h.Set("ETag", etag)
		h.Set("Cache-Control", cache)
		w.WriteHeader(http.StatusNotModified)
		return
	}
	pic, err := g.drawn.get(key, draw)
	if err != nil {
		h.Set("Cache-Control", "no-store")
		if errors.Is(err, errDrawnBusy) {
			h.Set("Retry-After", "5")
			http.Error(w, "the gateway is busy with other pictures: try again in a moment", http.StatusServiceUnavailable)
			return
		}
		g.hub.logf("preview: a picture cannot be drawn: %v", err)
		http.Error(w, "this picture cannot be drawn now", http.StatusInternalServerError)
		return
	}
	h.Set("Content-Type", "image/png")
	h.Set("ETag", etag)
	h.Set("Cache-Control", cache)
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(pic))
}

// hero is what the preview of a box's Hero Profile shows. It says false for a box that is unknown,
// released or disabled, and for a test box, which the pages show nowhere.
func (g *Gateway) hero(ctx context.Context, name string) (preview.Hero, bool, error) {
	b, err := g.st.GetBox(ctx, name)
	if errors.Is(err, store.ErrNoRows) || err == nil && (b.Disabled || isTest(b.Name)) {
		return preview.Hero{}, false, nil
	}
	if err != nil {
		return preview.Hero{}, false, err
	}
	agg, err := g.cardAgg(ctx, b.Name)
	if err != nil {
		return preview.Hero{}, false, err
	}
	h := preview.Hero{Box: b.Name, Name: b.DisplayName, Place: b.Location}
	for _, held := range badgeViews(b.Name, agg.awards) {
		h.Badges = append(h.Badges, held.ID)
	}
	return h, true, nil
}

func heroKey(h preview.Hero) string { return drawnKey("hero", h) }

// heroPage serves /hero/<box>: the page of every Hero Profile, whose head says whose this one is. A box
// that has no preview of its own has the page as it is, which tells the visitor what it finds.
func (g *Gateway) heroPage(w http.ResponseWriter, r *http.Request) {
	if g.Site == nil {
		http.NotFound(w, r)
		return
	}
	h, ok, err := g.hero(context.WithoutCancel(r.Context()), r.PathValue("box"))
	if err != nil {
		g.hub.logf("preview: a box cannot be read, so its page has the preview of every profile: %v", err)
	}
	if err != nil || !ok {
		general, _ := web.PreviewOf("/hero")
		g.Site.ServeHTTP(w, web.Nowhere(web.As(r, g.baseURL(), general), g.notFound)) // a name that no box has stays out of the page
		return
	}
	serveWritten(w, r, web.HeroPage(heroHead(h), g.baseURL()))
}

// heroHead is what a shared link to a box's Hero Profile says.
func heroHead(h preview.Hero) web.Preview {
	name := h.Name
	if name == "" {
		name = h.Box
	}
	p := web.Preview{
		Path: "/hero/" + h.Box, Title: name + " · Hero Profile", Picture: "/hero/" + h.Box + "/preview.png?v=" + heroKey(h),
		Line: "See its badges and what it did for the community. Somebody shares this computer",
		Alt:  "A smiling computer in a mask and a red cape on a roof at night, beside a neon sign: " + name + ", hero of the community network",
	}
	if h.Place != "" {
		p.Line += " in " + h.Place
	}
	p.Line += "."
	return p
}

// heroPreview serves the picture of a box's Hero Profile.
func (g *Gateway) heroPreview(w http.ResponseWriter, r *http.Request) {
	h, ok, err := g.hero(context.WithoutCancel(r.Context()), r.PathValue("box"))
	switch {
	case err != nil:
		g.hub.logf("preview: a box cannot be read: %v", err)
		http.Error(w, "this picture cannot be drawn now", http.StatusInternalServerError)
	case !ok || g.Site == nil:
		http.NotFound(w, r)
	default:
		g.serveDrawn(w, r, heroKey(h), h.PNG)
	}
}

// makerStrip is what the strip on that picture says of the entry's category.
func makerStrip(e store.ShowcaseEntry) string {
	return web.KindOf(e.Kind).Strip + " community computers"
}

// hasPages reports whether that picture shows a book.
func hasPages(e store.ShowcaseEntry) bool { return web.KindOf(e.Kind).Object == "book" }

// inFrame reports whether it shows a picture in a frame.
func inFrame(e store.ShowcaseEntry) bool { return web.KindOf(e.Kind).Object == "frame" }

// makerKey is the version of the picture of a maker's entry. A version of the entry never changes, and
// the steward may give it the strip or another look later.
func makerKey(e store.ShowcaseEntry) string {
	return drawnKey("maker", entryVersion(e), e.Pool, makerStrip(e), hasPages(e), inFrame(e))
}

func makerPreviewPath(e store.ShowcaseEntry) string {
	return "/showcase/" + e.Name + "/preview.png?v=" + makerKey(e)
}

// liveToDraw reads the live entry that a picture is about. It answers and says false where there is none.
func (g *Gateway) liveToDraw(w http.ResponseWriter, r *http.Request) (store.ShowcaseEntry, bool) {
	if g.Site == nil || !g.ShowcaseEntries {
		http.NotFound(w, r)
		return store.ShowcaseEntry{}, false
	}
	e, err := g.st.LiveShowcaseEntry(context.WithoutCancel(r.Context()), r.PathValue("name"))
	switch {
	case errors.Is(err, store.ErrNoRows):
		http.NotFound(w, r)
	case err != nil:
		g.hub.logf("preview: an entry cannot be read: %v", err)
		http.Error(w, "this picture cannot be drawn now", http.StatusInternalServerError)
	}
	return e, err == nil
}

// shownCover is the front of a live entry's box: the maker's picture as the steward dressed it.
func shownCover(e store.ShowcaseEntry) []byte {
	if e.Look.ID != "" {
		return e.Look.Cover
	}
	return e.Cover
}

// makerPreview serves the picture of a live entry that a maker sent. Our own games have theirs in
// web/img/showcase.
func (g *Gateway) makerPreview(w http.ResponseWriter, r *http.Request) {
	e, ok := g.liveToDraw(w, r)
	if !ok {
		return
	}
	box := preview.Box{Entry: e.Name, Title: e.Title, Line: e.Line, Cover: shownCover(e), Pool: e.Pool, Strip: makerStrip(e), Pages: hasPages(e), Framed: inFrame(e)}
	box.Side, box.Ink = makerEntry(e).BoxColours()
	g.serveDrawn(w, r, makerKey(e), box.PNG)
}
