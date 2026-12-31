package gateway

import (
	"context"
	"io"
	"net/http"
	"sync"
	"time"

	"github.com/past5/communitytokens.org/internal/store"
)

// pieceWait is how long a caller may take for one piece of a file or a page, 64 KiB at most: at 550 bytes a second
// the slowest line passes, and whoever takes nothing gives the place back.
const pieceWait = 2 * time.Minute

// steadyWriter gives each piece of an answer its time. The server takes the deadline off once the request is answered.
type steadyWriter struct {
	http.ResponseWriter
	conn *http.ResponseController
	wait time.Duration
}

func (g *Gateway) steady(w http.ResponseWriter) *steadyWriter {
	return &steadyWriter{w, http.NewResponseController(w), g.pieceWait}
}

func (w *steadyWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *steadyWriter) Write(p []byte) (int, error) {
	_ = w.conn.SetWriteDeadline(time.Now().Add(w.wait)) // an error means a connection that is gone, or a test's recorder
	return w.ResponseWriter.Write(p)
}

// sharedPages holds each showcase page that somebody reads, once for all of its readers: a page may be 25 MiB
// (ADR 0064). What they hold counts with the bodies, for the network that asked first, and reading it from the database
// costs that network a call for each MiB.
type sharedPages struct {
	mu sync.Mutex
	by map[pageVersion]*sharedPage
}

type pageVersion struct {
	id        string
	updatedAt int64
}

type sharedPage struct {
	read    func() (store.Showcase, error) // from the database, once
	network string
	size    int64
	readers int
}

// openPage returns the showcase page id for r, and what to call when it is sent. The error is errHeldFull when there
// is no room for it, or no call left to read it.
func (g *Gateway) openPage(ctx context.Context, r *http.Request, id string) (store.Showcase, func(), error) {
	if !validShowcaseSlug(id) {
		return store.Showcase{}, nil, store.ErrNoRows
	}
	at, size, err := g.st.ShowcaseVersion(ctx, id)
	if err != nil {
		return store.Showcase{}, nil, err
	}
	v, s := pageVersion{id, at}, &g.pages
	s.mu.Lock()
	p := s.by[v]
	if p == nil {
		p = &sharedPage{network: g.clientNetwork(r), size: size, read: sync.OnceValues(func() (store.Showcase, error) { return g.st.GetShowcase(ctx, id) })}
		err := g.held.take(p.network, size)
		if err == nil && g.flood.spend(p.network, g.now(), g.ipRateNow(ctx), float64(size)/(1<<20)) > 0 {
			g.held.give(p.network, size)
			err = errHeldFull
		}
		if err != nil {
			s.mu.Unlock()
			return store.Showcase{}, nil, err
		}
		if s.by == nil {
			s.by = map[pageVersion]*sharedPage{}
		}
		s.by[v] = p
	}
	p.readers++
	s.mu.Unlock()
	done := func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if p.readers--; p.readers == 0 {
			delete(s.by, v)
			g.held.give(p.network, p.size)
		}
	}
	sc, err := p.read()
	if err != nil {
		done()
		return store.Showcase{}, nil, err
	}
	return sc, done, nil
}

// sendPage writes html piece by piece, so that no second copy of a large page is made.
func sendPage(w io.Writer, html string) {
	for len(html) > 0 {
		n := min(len(html), 64<<10)
		if _, err := io.WriteString(w, html[:n]); err != nil {
			return
		}
		html = html[n:]
	}
}
