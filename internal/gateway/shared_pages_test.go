package gateway

import (
	"bytes"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/past5/communitytokens.org/internal/store"
)

// slowReader is a caller who takes the first piece of an answer and waits with the rest until go on closes.
type slowReader struct {
	*httptest.ResponseRecorder
	began, goOn chan struct{}
	started     bool
}

func (s *slowReader) Write(p []byte) (int, error) {
	if !s.started {
		s.started = true
		close(s.began)
		<-s.goOn
	}
	return s.ResponseRecorder.Write(p)
}

// TestShowcasePageIsHeldOnce (ADR 0102): a showcase page may be 25 MiB, and everybody who reads one at the same time
// reads the same copy. A page that is published again is a new one at once.
func TestShowcasePageIsHeldOnce(t *testing.T) {
	t.Parallel()
	e := newGatewayEnv(t, nil)
	at := time.Now()
	publish := func(id, html string) {
		at = at.Add(time.Second)
		if err := e.st.UpsertShowcase(t.Context(), store.Showcase{ID: id, OwnerID: "key:k1", Title: "A page", NodesJSON: "[]", UpdatedAt: at, HTML: html}); err != nil {
			t.Fatal(err)
		}
	}
	const size = 1 << 20
	e.gw.held.most = 5 * size
	first, second := strings.Repeat("a", size), strings.Repeat("b", size)
	publish("big-page", first)
	goOn := make(chan struct{})
	read := func(id, how, addr string) (*slowReader, chan struct{}) {
		s, done := &slowReader{ResponseRecorder: httptest.NewRecorder(), began: make(chan struct{}), goOn: goOn}, make(chan struct{})
		go func() {
			defer close(done)
			e.gw.ServeHTTP(s, atHost(t, "GET", "communitytokens.org", "/api/showcase/"+id+"/"+how, addr))
		}()
		return s, done
	}
	type reader struct {
		*slowReader
		done chan struct{}
		html string
	}
	var readers []reader
	open := func(id, how, addr, html string) {
		s, done := read(id, how, addr)
		select {
		case <-s.began:
		case <-done:
			t.Fatalf("%s of %s: %d %.80s", how, id, s.Code, s.Body)
		}
		readers = append(readers, reader{s, done, html})
	}
	for n := range 40 {
		open("big-page", []string{"preview", "download"}[n%2], fmt.Sprintf("203.0.113.%d", n+1), first)
	}
	if e.gw.held.total != size {
		t.Errorf("40 readers of one page hold %d bytes, want %d", e.gw.held.total, size)
	}
	publish("big-page", second)
	open("big-page", "preview", "203.0.113.1", second)
	if e.gw.held.total != 2*size {
		t.Errorf("with the page before they hold %d bytes, want %d", e.gw.held.total, 2*size)
	}

	// One address with page after page meets its share, and somebody else has one still.
	publish("third-page", first)
	publish("fourth-page", first)
	open("third-page", "preview", "203.0.113.1", first)
	e.serve(atHost(t, "GET", "communitytokens.org", "/api/showcase/fourth-page/preview", "203.0.113.1")).
		wantError(t, http.StatusTooManyRequests, "too many large requests")
	open("fourth-page", "preview", "198.51.100.1", first)

	close(goOn)
	for n, r := range readers {
		<-r.done
		if r.Code != http.StatusOK || r.Body.String() != r.html {
			t.Errorf("reader %d: %d, %d bytes of %.3s, want %d of %.3s", n, r.Code, r.Body.Len(), r.Body, len(r.html), r.html)
		}
	}
	if e.gw.held.total != 0 || len(e.gw.pages.by) != 0 {
		t.Errorf("with everybody gone %d bytes and %d pages are held", e.gw.held.total, len(e.gw.pages.by))
	}
	e.serve(atHost(t, "GET", "communitytokens.org", "/api/showcase/no-page/preview", "203.0.113.1")).want(t, http.StatusNotFound)
}

// TestShowcasePagePrice (ADR 0102): reading a page from the database costs a call for each MiB, so nobody keeps the
// disk busy by asking for a large one and leaving.
func TestShowcasePagePrice(t *testing.T) {
	t.Parallel()
	e := newGatewayEnv(t, newFakeClock())
	e.mustAdmin("ip-rate", "60")
	if err := e.st.UpsertShowcase(t.Context(), store.Showcase{ID: "big-page", OwnerID: "key:k1", Title: "A page", NodesJSON: "[]", UpdatedAt: time.Now(), HTML: strings.Repeat("x", 4<<20)}); err != nil {
		t.Fatal(err)
	}
	passed := 0
	for range 20 {
		if e.serve(atHost(t, "GET", "communitytokens.org", "/api/showcase/big-page/preview", "203.0.113.1")).status == http.StatusOK {
			passed++
		}
	}
	if passed != 12 { // a call and 4 more for each
		t.Errorf("%d readings of 4 MiB passed on 60 calls, want 12", passed)
	}
	if e.gw.held.total != 0 {
		t.Errorf("%d bytes are held", e.gw.held.total)
	}
}

// TestReadersWhoStop (ADR 0102): whoever asks for a program or a page and takes nothing of it loses the connection
// after a while, so nobody holds places for free.
func TestReadersWhoStop(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	const size = 24 << 20 // more than the buffers of two sockets
	if err := os.WriteFile(filepath.Join(dir, "ct-agent-linux-arm64"), bytes.Repeat([]byte("x"), size), 0o600); err != nil {
		t.Fatal(err)
	}
	serve := func(tune func(*Gateway)) *gwEnv {
		e := newGatewayEnv(t, nil, func(g *Gateway) { g.DLDir = dir }, tune)
		if err := e.st.UpsertShowcase(t.Context(), store.Showcase{ID: "big-page", OwnerID: "key:k1", Title: "A page", NodesJSON: "[]", UpdatedAt: time.Now(), HTML: strings.Repeat("x", size)}); err != nil {
			t.Fatal(err)
		}
		return e
	}
	e := serve(func(g *Gateway) { g.pieceWait = 200 * time.Millisecond })
	// Whoever reads has the usual wait: a busy computer can hold up a reader for more than 200 ms.
	usual := serve(func(*Gateway) {})
	open := func() int {
		e.gw.open.mu.Lock()
		defer e.gw.open.mu.Unlock()
		return e.gw.open.total
	}
	for _, path := range []string{"/dl/ct-agent-linux-arm64", "/api/showcase/big-page/download"} {
		var d net.Dialer
		conn, err := d.DialContext(t.Context(), "tcp", e.srv.Listener.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = conn.Close() })
		if tc, ok := conn.(*net.TCPConn); ok {
			_ = tc.SetReadBuffer(4 << 10)
		}
		if _, err := fmt.Fprintf(conn, "GET %s HTTP/1.1\r\nHost: communitytokens.org\r\n\r\n", path); err != nil {
			t.Fatal(err)
		}
		waitFor(t, path+" to begin", func() bool { return open() == 1 })
		waitFor(t, path+" to end", func() bool { return open() == 0 })
		// Whoever reads gets all of it, on a connection that serves the next request too.
		for range 2 {
			if got := usual.do("GET", path, nil).want(t, http.StatusOK); len(got.body) != size {
				t.Errorf("%s: %d bytes, want %d", path, len(got.body), size)
			}
		}
	}
}
