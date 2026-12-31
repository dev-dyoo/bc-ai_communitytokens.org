package gateway

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"image/color"
	"io"
	"log"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/past5/communitytokens.org/internal/store"
)

const (
	entriesPath   = "/api/showcase/entries"
	entriesMine   = "/api/showcase/mine"
	entryTestAddr = "203.0.113.7"
)

// entryEnv is a gateway that takes entries, with makers' keys.
type entryEnv struct{ *gwEnv }

// newEntryEnv keeps the pictures as they are sent, since making a cover takes a while under the race
// detector.
func newEntryEnv(t *testing.T) entryEnv {
	t.Helper()
	return newCoverEnv(t, func(raw []byte, _ bool) ([]byte, string, error) { return raw, "image/png", nil })
}

func newCoverEnv(t *testing.T, cover coverMaker) entryEnv {
	t.Helper()
	return entryEnv{newGatewayEnv(t, newFakeClock(), func(g *Gateway) { g.ShowcaseEntries, g.cover = true, cover })}
}

// maker adds an ordinary key with the id key_NAME and returns it.
func (e entryEnv) maker(name string) string {
	e.t.Helper()
	if err := e.st.InsertKey(e.t.Context(), store.Key{ID: "key_" + name, Hash: hashSecret("ctk_" + name), Label: name, CreatedAt: e.clock.Now()}); err != nil {
		e.t.Fatal(err)
	}
	return "ctk_" + name
}

// entryBody is a whole entry as a maker's page sends it, with the changes in edit.
func entryBody(t *testing.T, edit map[string]any) map[string]any {
	t.Helper()
	b := map[string]any{"kind": "game", "title": "Moss Garden", "line": "Grow moss on a wet stone.", "address": "https://moss.example.org/play",
		"by": "Ada", "made": "One evening.\n\nTwo mornings.", "pool": true, "paid": true, "accept": true,
		"cover": base64.StdEncoding.EncodeToString(coverPNG(t, coverQuarters(96, 128)))}
	maps.Copy(b, edit)
	return b
}

// as sends a request with a maker's key, from a network address of the test's choice.
func (e entryEnv) as(key, addr, method, path string, body any) apiResp {
	e.t.Helper()
	return e.do(method, path, body, "Authorization", "Bearer "+key, "X-Forwarded-For", addr)
}

// send posts an entry and returns it as its maker sees it.
func (e entryEnv) send(key string, edit map[string]any) entryJSON {
	e.t.Helper()
	var out entryJSON
	e.as(key, entryTestAddr, "POST", entriesPath, entryBody(e.t, edit)).want(e.t, http.StatusCreated).decode(e.t, &out)
	return out
}

func (e entryEnv) decide(revision, state, reason string, pool bool) {
	e.t.Helper()
	if _, err := e.st.DecideShowcaseEntry(e.t.Context(), revision, state, reason, pool, e.clock.Now()); err != nil {
		e.t.Fatalf("%s %s: %v", state, revision, err)
	}
}

// entryJSON holds the fields of both answers, the public list's and the maker's own.
type entryJSON struct {
	Revision, Name, State, Reason, Kind, Title, Line, Address, By, Made, Cover string
	Trailer, Shop, Premiere                                                    string
	CreatedWith                                                                string `json:"created_with"`
	Pool, Paid                                                                 bool
	ClaimsPool                                                                 bool       `json:"claims_pool"`
	SentAt                                                                     *time.Time `json:"sent_at"`
	DecidedAt                                                                  *time.Time `json:"decided_at"`
	ApprovedAt                                                                 *time.Time `json:"approved_at"`
}

func (e entryEnv) live() []entryJSON {
	e.t.Helper()
	var out []entryJSON
	e.do("GET", entriesPath, nil).want(e.t, http.StatusOK).decode(e.t, &out)
	return out
}

func (e entryEnv) mine(key string) []entryJSON {
	e.t.Helper()
	var out []entryJSON
	e.as(key, entryTestAddr, "GET", entriesMine, nil).want(e.t, http.StatusOK).decode(e.t, &out)
	return out
}

// entryLine writes entries as "name title state", one after the other.
func entryLine(es []entryJSON) string {
	var out []string
	for _, e := range es {
		out = append(out, strings.TrimSpace(e.Name+" "+e.Title+" "+e.State))
	}
	return strings.Join(out, ", ")
}

func wantEntries(t *testing.T, what string, es []entryJSON, want string) {
	t.Helper()
	if got := entryLine(es); got != want {
		t.Errorf("%s: %q, want %q", what, got, want)
	}
}

// TestEntriesWithoutTheFlag: a gateway that was not told to take entries refuses them with the hub's
// address and lists none, whatever its database holds.
func TestEntriesWithoutTheFlag(t *testing.T) {
	t.Parallel()
	e := entryEnv{newGatewayEnv(t, newFakeClock())}
	key := e.maker("ada")
	row := store.ShowcaseEntry{Revision: "rev_old", Name: "moss-garden", KeyID: "key_ada", Kind: "game", Title: "Moss Garden",
		Cover: []byte("picture"), CoverType: "image/png", SentAt: e.clock.Now()}
	if err := e.st.SendShowcaseEntry(t.Context(), row, store.DefaultEntryLimits); err != nil {
		t.Fatal(err)
	}
	e.decide("rev_old", store.EntryLive, "", false)

	const hub = "https://communitytokens.org/showcase"
	e.as(key, entryTestAddr, "POST", entriesPath, entryBody(t, nil)).wantError(t, http.StatusNotFound, hub)
	e.as(key, entryTestAddr, "PUT", entriesPath+"/moss-garden", entryBody(t, nil)).wantError(t, http.StatusNotFound, hub)
	e.as(key, entryTestAddr, "DELETE", entriesPath+"/moss-garden", nil).wantError(t, http.StatusNotFound, hub)
	for _, path := range []string{entriesPath, entriesMine} {
		if got := e.as(key, entryTestAddr, "GET", path, nil).want(t, http.StatusOK); strings.TrimSpace(string(got.body)) != "[]" {
			t.Errorf("GET %s: %s, want an empty list", path, got.body)
		}
	}
	e.do("GET", entriesPath+"/moss-garden/cover?v=rev_old", nil).want(t, http.StatusNotFound)
	if _, err := e.st.LiveShowcaseEntry(t.Context(), "moss-garden"); err != nil {
		t.Errorf("the entry in the database after the refusals: %v", err)
	}
}

// TestEntryFromSentToTakenDown follows an entry: sent and unseen, approved and on the shelf, changed
// with the old version still up, and taken down.
func TestEntryFromSentToTakenDown(t *testing.T) {
	t.Parallel()
	e := newCoverEnv(t, newCoverPress().normal) // a press of its own: on a busy computer a turn at the shared one may take too long
	key := e.maker("ada")
	if got := e.do("GET", entriesPath, nil).want(t, http.StatusOK); strings.TrimSpace(string(got.body)) != "[]" {
		t.Errorf("an empty shelf reads %s", got.body)
	}
	first := e.send(key, nil)
	if first.Name != "moss-garden" || first.State != "waiting" || first.Revision == "" || !first.ClaimsPool || first.Pool || !first.Paid ||
		first.Made != "One evening.\n\nTwo mornings." || first.SentAt == nil || first.DecidedAt != nil || first.Cover != "" {
		t.Errorf("sent: %+v", first)
	}
	wantEntries(t, "the shelf while it waits", e.live(), "")
	coverAt := func(revision string) string { return entriesPath + "/moss-garden/cover?v=" + revision }
	e.do("GET", coverAt(first.Revision), nil).want(t, http.StatusNotFound)
	wantEntries(t, "the maker's list", e.mine(key), "moss-garden Moss Garden waiting")

	e.clock.Advance(time.Hour)
	e.decide(first.Revision, store.EntryLive, "", true)
	shelf := e.live()
	wantEntries(t, "the shelf", shelf, "moss-garden Moss Garden")
	if s := shelf[0]; s.Kind != "game" || s.Line != "Grow moss on a wet stone." || s.Address != "https://moss.example.org/play" || s.By != "Ada" ||
		!s.Pool || !s.Paid || s.ApprovedAt == nil || !s.ApprovedAt.Equal(e.clock.Now()) || s.Cover != coverAt(first.Revision) {
		t.Errorf("on the shelf: %+v", s)
	}
	if m := e.mine(key)[0]; m.State != "live" || m.Cover != shelf[0].Cover || m.DecidedAt == nil {
		t.Errorf("the maker's own: %+v", m)
	}

	pic := e.do("GET", shelf[0].Cover, nil).want(t, http.StatusOK)
	for name, want := range map[string]string{"Content-Type": "image/png", "X-Content-Type-Options": "nosniff",
		"Cache-Control": "public, max-age=31536000, immutable", "Content-Length": fmt.Sprint(len(pic.body))} {
		if got := pic.hdr.Get(name); got != want {
			t.Errorf("the cover's %s is %q, want %q", name, got, want)
		}
	}
	openCover(t, pic.body, "image/png")
	if head := e.do("HEAD", shelf[0].Cover, nil).want(t, http.StatusOK); head.hdr.Get("Content-Type") != "image/png" || len(head.body) != 0 {
		t.Errorf("HEAD of the cover: %v", head.hdr)
	}
	for _, path := range []string{entriesPath + "/moss-garden/cover", coverAt("rev_other"), entriesPath + "/other/cover?v=" + first.Revision} {
		if got := e.do("GET", path, nil).want(t, http.StatusNotFound); got.hdr.Get("Cache-Control") != "no-store" {
			t.Errorf("GET %s may be kept: %q", path, got.hdr.Get("Cache-Control"))
		}
	}

	var second entryJSON
	e.as(key, entryTestAddr, "PUT", entriesPath+"/moss-garden", entryBody(t, map[string]any{"title": "Moss Garden Two"})).
		want(t, http.StatusOK).decode(t, &second)
	if second.Name != "moss-garden" || second.State != "waiting" || second.Revision == first.Revision {
		t.Errorf("changed: %+v", second)
	}
	wantEntries(t, "the shelf while the change waits", e.live(), "moss-garden Moss Garden")
	wantEntries(t, "the maker's list with a change", e.mine(key), "moss-garden Moss Garden Two waiting, moss-garden Moss Garden live")
	e.do("GET", coverAt(second.Revision), nil).want(t, http.StatusNotFound)
	e.decide(second.Revision, store.EntryLive, "", false)
	wantEntries(t, "the shelf after the change", e.live(), "moss-garden Moss Garden Two")
	e.do("GET", coverAt(first.Revision), nil).want(t, http.StatusNotFound)
	e.do("GET", coverAt(second.Revision), nil).want(t, http.StatusOK)

	if got := e.as(key, entryTestAddr, "DELETE", entriesPath+"/moss-garden", nil).want(t, http.StatusNoContent); len(got.body) != 0 {
		t.Errorf("DELETE answers %q", got.body)
	}
	wantEntries(t, "the shelf after the removal", e.live(), "")
	e.do("GET", coverAt(second.Revision), nil).want(t, http.StatusNotFound)
	wantEntries(t, "the maker's list after the removal", e.mine(key), "moss-garden Moss Garden Two removed")
	e.as(key, entryTestAddr, "DELETE", entriesPath+"/moss-garden", nil).wantError(t, http.StatusNotFound, "no entry")
}

// TestEntryKeys: an ordinary key alone sends, changes, removes and lists. Any other is refused with
// the reason.
func TestEntryKeys(t *testing.T) {
	t.Parallel()
	e := newEntryEnv(t)
	e.send(e.maker("ada"), nil)
	e.maker("off")
	if _, err := e.st.DisableKey(t.Context(), "key_off"); err != nil {
		t.Fatal(err)
	}
	later, before := e.clock.Now().Add(sessionKeyTTL), e.clock.Now()
	for _, k := range []store.Key{{ID: "k-chat", Hash: hashSecret("ctk_chat"), ExpiresAt: &later}, {ID: "k-late", Hash: hashSecret("ctk_late"), ExpiresAt: &before},
		{ID: "k-box", Hash: hashSecret("ctk_box"), OwnerBox: "sevslaptop"}} {
		k.Label, k.CreatedAt = k.ID, before
		if err := e.st.InsertKey(t.Context(), k); err != nil {
			t.Fatal(err)
		}
	}
	for _, route := range []struct {
		method, path string
		body         any
	}{{"POST", entriesPath, entryBody(t, nil)}, {"PUT", entriesPath + "/moss-garden", entryBody(t, nil)}, {"DELETE", entriesPath + "/moss-garden", nil}, {"GET", entriesMine, nil}} {
		for _, c := range []struct {
			name, auth string
			status     int
			want       string
		}{
			{"no key", "", http.StatusUnauthorized, "invalid key"},
			{"an unknown key", "Bearer ctk_unknown", http.StatusUnauthorized, "invalid key"},
			{"a disabled key", "Bearer ctk_off", http.StatusUnauthorized, "invalid key"},
			{"a messenger's key", "Bearer ctk_chat", http.StatusForbidden, "expires"},
			{"an expired key", "Bearer ctk_late", http.StatusUnauthorized, errMsgSessionEnded},
			{"a box's owner key", "Bearer ctk_box", http.StatusForbidden, "owner key"},
			{"a node's token", "Bearer " + newSecret(prefixNodeToken), http.StatusUnauthorized, "token"},
			{"a box's token", "Bearer " + newSecret(prefixToken), http.StatusUnauthorized, "token"},
		} {
			got := e.do(route.method, route.path, route.body, "Authorization", c.auth)
			if msg := errMessage(t, string(got.body)); got.status != c.status || !strings.Contains(msg, c.want) {
				t.Errorf("%s %s with %s: %d %q, want %d naming %q", route.method, route.path, c.name, got.status, msg, c.status, c.want)
			}
		}
	}
	wantEntries(t, "the maker's list after the refusals", e.mine("ctk_ada"), "moss-garden Moss Garden waiting")
}

// bodyAfter calls first when the gateway starts to read the body.
type bodyAfter struct {
	first func()
	*bytes.Reader
}

func (b *bodyAfter) Read(p []byte) (int, error) {
	if b.first != nil {
		b.first()
		b.first = nil
	}
	return b.Reader.Read(p)
}

// TestEntryKeyLostWhileSending: a body may take minutes, and a key that is disabled meanwhile sends
// no entry.
func TestEntryKeyLostWhileSending(t *testing.T) {
	t.Parallel()
	e := newEntryEnv(t)
	key := e.maker("ada")
	body := &bodyAfter{Reader: bytes.NewReader([]byte(asJSON(t, entryBody(t, nil)))), first: func() {
		if _, err := e.st.DisableKey(t.Context(), "key_ada"); err != nil {
			t.Error(err)
		}
	}}
	r := httptest.NewRequestWithContext(t.Context(), "POST", entriesPath, body)
	r.Host = "communitytokens.org"
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer "+key)
	e.serve(r).wantError(t, http.StatusUnauthorized, "invalid key")
	if q, err := e.st.ShowcaseQueue(t.Context()); err != nil || len(q) != 0 {
		t.Errorf("the queue holds %d, %v", len(q), err)
	}
}

// TestEntryWhileItsCoverIsMade: a cover takes seconds, and the steward may act meanwhile. A new name
// that crosses an approval leaves the approved entry on the shelf, and a key that was disabled sends
// no entry.
func TestEntryWhileItsCoverIsMade(t *testing.T) {
	t.Parallel()
	var meanwhile func()
	e := newCoverEnv(t, func(raw []byte, _ bool) ([]byte, string, error) {
		if meanwhile != nil {
			meanwhile()
		}
		return raw, "image/png", nil
	})
	key := e.maker("ada")
	sent := e.send(key, nil)
	meanwhile = func() { e.decide(sent.Revision, store.EntryLive, "", true) }
	e.as(key, entryTestAddr, "PUT", entriesPath+"/moss-garden", entryBody(t, map[string]any{"name": "stone-garden"})).
		wantError(t, http.StatusConflict, "keeps its name")
	wantEntries(t, "the shelf after a rename that crossed the approval", e.live(), "moss-garden Moss Garden")
	wantEntries(t, "the maker's list", e.mine(key), "moss-garden Moss Garden live")

	meanwhile = func() {
		if _, err := e.st.DisableKey(t.Context(), "key_ada"); err != nil {
			t.Error(err)
		}
	}
	e.as(key, entryTestAddr, "POST", entriesPath, entryBody(t, map[string]any{"name": "fern-garden"})).wantError(t, http.StatusUnauthorized, "invalid key")
	if q, err := e.st.ShowcaseQueue(t.Context()); err != nil || len(q) != 0 {
		t.Errorf("the queue holds %d, %v", len(q), err)
	}
}

// TestEntryBodyStalls: a body that stops half way is given up after a while, and its connection
// closed, so unfinished sends cannot pile up in memory.
func TestEntryBodyStalls(t *testing.T) {
	t.Parallel()
	e := entryEnv{newGatewayEnv(t, newFakeClock(), func(g *Gateway) { g.ShowcaseEntries, g.entryBodyTime = true, 50*time.Millisecond })}
	key := e.maker("ada")
	var d net.Dialer
	conn, err := d.DialContext(t.Context(), "tcp", e.srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if err := conn.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := fmt.Fprintf(conn, "POST %s HTTP/1.1\r\nHost: communitytokens.org\r\nAuthorization: Bearer %s\r\nContent-Type: application/json\r\n"+
		"Content-Length: 3000000\r\n\r\n{\"cover\":\"%s", entriesPath, key, strings.Repeat("A", 1<<16)); err != nil {
		t.Fatal(err)
	}
	answer, err := io.ReadAll(conn) // to the end, so the gateway closed the connection
	if err != nil || !bytes.HasPrefix(answer, []byte("HTTP/1.1 408 ")) || !bytes.Contains(answer, []byte("too long to arrive")) {
		t.Errorf("a stalled body: %q, %v; want 408 and the end of the connection", answer, err)
	}
}

// TestEntrySendsAtOnce: a key, a network address and the gateway each take a few sends at a time, and
// the next is refused before its body is read. A send that ends makes room.
func TestEntrySendsAtOnce(t *testing.T) {
	t.Parallel()
	e := newEntryEnv(t)
	request := func(key, addr string, body io.Reader) *http.Request {
		r := httptest.NewRequestWithContext(t.Context(), "POST", entriesPath, body)
		r.Host, r.RemoteAddr = "communitytokens.org", addr+":1024"
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+key)
		return r
	}
	// hold starts a send whose body the gateway has begun to read, and returns what ends it.
	hold := func(key, addr string) (end func()) {
		body, maker := io.Pipe()
		done := make(chan apiResp, 1)
		go func() {
			answer := e.serve(request(key, addr, body))
			_ = body.Close() // so that the write below fails when nobody reads it
			done <- answer
		}()
		if _, err := maker.Write([]byte("{")); err != nil { // returns once it is read
			t.Fatalf("a send from %s: %v, %s", addr, err, (<-done).body)
		}
		return func() {
			_ = maker.Close()
			(<-done).want(t, http.StatusBadRequest)
		}
	}
	refused := func(what, key, addr string, status int, want string) {
		t.Helper()
		unread := &bodyAfter{Reader: bytes.NewReader([]byte("{}")), first: func() { t.Errorf("%s: the body was read", what) }}
		got := e.serve(request(key, addr, unread))
		got.wantError(t, status, want)
		if got.hdr.Get("Retry-After") == "" {
			t.Errorf("%s: no Retry-After", what)
		}
	}
	addr := func(n int) string { return fmt.Sprintf("198.51.100.%d", n) }
	var keys []string
	for i := range maxEntrySends/maxEntrySendsKey + 1 {
		keys = append(keys, e.maker(fmt.Sprintf("maker-%d", i)))
	}

	var ends []func()
	for i := range maxEntrySendsKey {
		ends = append(ends, hold(keys[0], addr(i)))
	}
	refused("one more from a key", keys[0], addr(200), http.StatusTooManyRequests, "at a time")
	ends[0]()
	ends[0] = hold(keys[0], addr(0))
	for _, end := range ends {
		end()
	}

	ends = nil
	for i := range maxEntrySendsAddress {
		ends = append(ends, hold(keys[i], addr(1)))
	}
	refused("one more from an address", keys[maxEntrySendsAddress], addr(1), http.StatusTooManyRequests, "at a time")
	for _, end := range ends {
		end()
	}

	ends = nil
	e.clock.Advance(time.Minute)
	for i := range maxEntrySends {
		ends = append(ends, hold(keys[i/maxEntrySendsKey], addr(i)))
	}
	refused("one more in all", keys[len(keys)-1], addr(200), http.StatusServiceUnavailable, "busy")
	for _, end := range ends {
		end()
	}
	e.send(keys[len(keys)-1], nil)
}

// TestEntryOnTheGatewaysOwnDomain: a gateway on another domain than the hub's takes no address under
// its own.
func TestEntryOnTheGatewaysOwnDomain(t *testing.T) {
	t.Parallel()
	e := entryEnv{newGatewayEnv(t, newFakeClock(), func(g *Gateway) { g.ShowcaseEntries, g.proxy.Domain = true, "ct.example.net" })}
	key := e.maker("ada")
	e.as(key, entryTestAddr, "POST", entriesPath, entryBody(t, map[string]any{"address": "https://moss.ct.example.net/"})).
		wantError(t, http.StatusBadRequest, "your own site")
}

// TestEntryRefusals: what is wrong with a request, its words or its picture comes back in words for
// the maker, and the queue stays empty.
func TestEntryRefusals(t *testing.T) {
	t.Parallel()
	e := newCoverEnv(t, newCoverPress().normal)
	key := e.maker("ada")
	b64 := base64.StdEncoding.EncodeToString
	drawing, photo := coverPNG(t, coverQuarters(96, 48)), coverJPEG(t, coverQuarters(96, 48))
	send := func(body any) apiResp {
		e.clock.Advance(time.Minute) // the tries of the minute before are forgotten
		return e.as(key, entryTestAddr, "POST", entriesPath, body)
	}
	for _, c := range []struct {
		name   string
		edit   map[string]any
		status int
		want   string
	}{
		{"no tick", map[string]any{"accept": false}, 400, "Community Rules"},
		{"another kind", map[string]any{"kind": "hologram"}, 400, "kind"},
		{"no title", map[string]any{"title": " \u202e "}, 400, "title is required"},
		{"a long title", map[string]any{"title": strings.Repeat("W", 61)}, 400, "60 characters"},
		{"our name", map[string]any{"title": "C\u043emmunity Tokens"}, 400, "claim"},
		{"a long line", map[string]any{"line": strings.Repeat("w", 141)}, 400, "140 characters"},
		{"http", map[string]any{"address": "http://moss.example.org/"}, 400, "https://"},
		{"a login", map[string]any{"address": "https://ada@moss.example.org/"}, 400, "login"},
		{"our site", map[string]any{"address": "https://moss.app.communitytokens.org/"}, 400, "your own site"},
		{"a route's name", map[string]any{"name": "mine"}, 400, "reserved"},
		{"no picture", map[string]any{"cover": ""}, 400, "cover is required"},
		{"text for a picture", map[string]any{"cover": "a picture!"}, 400, "base64"},
		{"a page", map[string]any{"cover": b64([]byte("<!doctype html>"))}, 400, "PNG or a JPEG"},
		{"a PNG cut short", map[string]any{"cover": b64(drawing[:len(drawing)/2])}, 400, "cut short"},
		{"a JPEG cut short", map[string]any{"cover": b64(photo[:len(photo)/2])}, 400, "cut short"},
		{"a picture huge once decoded", map[string]any{"cover": b64(coverPNGHead(1<<20, 1<<20, 8, 2, 0))}, 400, "24 megapixels"},
		{"a picture over 2 MiB", map[string]any{"cover": b64(append(drawing, make([]byte, 2<<20)...))}, 413, "2 MiB"},
		{"a request over 3 MiB", map[string]any{"cover": strings.Repeat("A", 3<<20)}, 413, "the picture may be at most 2 MiB"},
		{"a title that is a number", map[string]any{"title": 7}, 400, "JSON"},
	} {
		got := send(entryBody(t, c.edit))
		if msg := errMessage(t, string(got.body)); got.status != c.status || !strings.Contains(msg, c.want) {
			t.Errorf("%s: %d %q, want %d naming %q", c.name, got.status, msg, c.status, c.want)
		}
	}
	if got := e.do("POST", entriesPath, entryBody(t, nil), "Authorization", "Bearer "+key, "Content-Type", "text/plain"); got.status != http.StatusUnsupportedMediaType {
		t.Errorf("a text/plain body: %d %s", got.status, got.body)
	}
	wantEntries(t, "the maker's list", e.mine(key), "")
}

// TestEntryPictures: the shelf shows a photo the right way up, and each picture as the type it is.
func TestEntryPictures(t *testing.T) {
	t.Parallel()
	e := newCoverEnv(t, newCoverPress().normal)
	key := e.maker("ada")
	noise := coverNoise(720, 960, false)
	for _, c := range []struct {
		name, ctype string
		raw         []byte
		corner      *color.RGBA // the colour near the top left
	}{
		{"turned-photo", "image/jpeg", coverExif(coverJPEG(t, coverQuarters(960, 720)), binary.BigEndian, 0x0112, 3, 6), &coverWhite}, // a quarter turn to the right
		{"plain-drawing", "image/png", coverPNG(t, coverQuarters(720, 960)), &coverRed},
		{"heavy-drawing", "image/jpeg", coverPNG(t, noise), nil}, // too heavy as a PNG
	} {
		e.clock.Advance(time.Hour)
		sent := e.send(key, map[string]any{"name": c.name, "cover": base64.StdEncoding.EncodeToString(c.raw)})
		e.decide(sent.Revision, store.EntryLive, "", false)
		got := e.do("GET", e.live()[0].Cover, nil).want(t, http.StatusOK)
		if ctype := got.hdr.Get("Content-Type"); ctype != c.ctype || http.DetectContentType(got.body) != ctype {
			t.Errorf("%s is served as %q and is %q, want %q", c.name, ctype, http.DetectContentType(got.body), c.ctype)
			continue
		}
		if m := openCover(t, got.body, c.ctype); c.corner != nil {
			wantPixel(t, m, 40, 40, *c.corner, 12)
		}
	}
}

// TestEntryWhileBusy: a gateway that is busy with other pictures says so, with a time to try again.
func TestEntryWhileBusy(t *testing.T) {
	t.Parallel()
	held := newCoverPress()
	held.wait = time.Millisecond
	held.slot <- struct{}{}
	e := newCoverEnv(t, held.normal)
	got := e.as(e.maker("ada"), entryTestAddr, "POST", entriesPath, entryBody(t, nil))
	got.wantError(t, http.StatusServiceUnavailable, "busy")
	if got.hdr.Get("Retry-After") != "5" {
		t.Errorf("Retry-After %q, want 5", got.hdr.Get("Retry-After"))
	}
}

// TestEntryOddText: text comes back as it was typed, HTML included, without the characters that turn
// or hide it. A title in two alphabets passes, and the queue marks it.
func TestEntryOddText(t *testing.T) {
	t.Parallel()
	e := newEntryEnv(t)
	key := e.maker("ada")
	const markup = `<script>alert("1")</script> & 'co'`
	wide := strings.Repeat("\uff37", 60)
	for _, c := range []struct{ name, typed, want string }{
		{"markup", markup, markup},
		{"turned", "\u202eMoss\u202c Garden\u200b", "Moss Garden"},
		{"two-alphabets", "M\u043ess Garden", "M\u043ess Garden"},
		{"wide-letters", wide, wide},
	} {
		e.clock.Advance(time.Hour)
		sent := e.send(key, map[string]any{"name": c.name, "title": c.typed, "line": c.typed, "by": c.typed, "made": c.typed})
		e.decide(sent.Revision, store.EntryLive, "", false)
		raw := e.do("GET", entriesPath, nil).want(t, http.StatusOK)
		if raw.hdr.Get("Content-Type") != "application/json" || bytes.Contains(raw.body, []byte("<script")) {
			t.Errorf("%s: the answer is %q and holds markup a browser could read: %s", c.name, raw.hdr.Get("Content-Type"), raw.body)
		}
		if got := e.live()[0]; got.Name != c.name || got.Title != c.want || got.Line != c.want || got.By != c.want {
			t.Errorf("%s on the shelf: %+v, want %q", c.name, got, c.want)
		}
		if got := e.mine(key)[0]; got.Title != c.want || got.Made != c.want {
			t.Errorf("%s in the maker's list: %+v, want %q", c.name, got, c.want)
		}
	}
}

// TestEntryNames: a name belongs to its first key, one name holds one entry, and the maker may change
// the name until the entry is approved.
func TestEntryNames(t *testing.T) {
	t.Parallel()
	e := newEntryEnv(t)
	ada, bo := e.maker("ada"), e.maker("bo")
	first := e.send(ada, nil)
	post := func(key string, edit map[string]any) apiResp {
		e.clock.Advance(time.Minute)
		return e.as(key, entryTestAddr, "POST", entriesPath, entryBody(t, edit))
	}
	put := func(key, name string, edit map[string]any) apiResp {
		e.clock.Advance(time.Minute)
		return e.as(key, entryTestAddr, "PUT", entriesPath+"/"+name, entryBody(t, edit))
	}

	post(ada, nil).wantError(t, http.StatusConflict, "you have an entry")
	post(bo, nil).wantError(t, http.StatusConflict, "taken")
	put(bo, "moss-garden", nil).wantError(t, http.StatusNotFound, "no entry")
	e.as(bo, entryTestAddr, "DELETE", entriesPath+"/moss-garden", nil).wantError(t, http.StatusNotFound, "no entry")
	put(ada, "fern-garden", nil).wantError(t, http.StatusNotFound, "no entry")
	wantEntries(t, "ada's list", e.mine(ada), "moss-garden Moss Garden waiting")
	if got := e.mine(ada)[0].Revision; got != first.Revision {
		t.Errorf("a refusal changed the version that waits: %s, want %s", got, first.Revision)
	}

	put(ada, "moss-garden", map[string]any{"name": "stone-garden"}).want(t, http.StatusOK)
	wantEntries(t, "ada's list after a new name", e.mine(ada), "stone-garden Moss Garden waiting, moss-garden Moss Garden removed")
	e.send(bo, map[string]any{"name": "bo-garden"})
	put(ada, "stone-garden", map[string]any{"name": "bo-garden"}).wantError(t, http.StatusConflict, "taken")
	wantEntries(t, "ada's list after a taken name", e.mine(ada), "stone-garden Moss Garden waiting, moss-garden Moss Garden removed")

	e.decide(e.mine(ada)[0].Revision, store.EntryLive, "", false)
	put(ada, "stone-garden", map[string]any{"name": "rock-garden"}).wantError(t, http.StatusConflict, "keeps its name")
	put(ada, "stone-garden", map[string]any{"title": "Rock Garden"}).want(t, http.StatusOK)
	wantEntries(t, "the shelf", e.live(), "stone-garden Moss Garden")

	e.as(ada, entryTestAddr, "DELETE", entriesPath+"/stone-garden", nil).want(t, http.StatusNoContent)
	post(bo, map[string]any{"name": "stone-garden"}).wantError(t, http.StatusConflict, "taken")
	post(ada, map[string]any{"name": "stone-garden"}).want(t, http.StatusCreated)
}

// TestEntryOldRevisionStaysUnapproved (the plan's review focus, 3): a version sent while the steward
// looks at the one before it takes no approval that was meant for the old one.
func TestEntryOldRevisionStaysUnapproved(t *testing.T) {
	t.Parallel()
	e := newEntryEnv(t)
	key := e.maker("ada")
	seen := e.send(key, nil)
	var sent entryJSON
	e.as(key, entryTestAddr, "PUT", entriesPath+"/moss-garden", entryBody(t, map[string]any{"address": "https://other.example.org/"})).
		want(t, http.StatusOK).decode(t, &sent)
	waits, err := e.st.DecideShowcaseEntry(t.Context(), seen.Revision, store.EntryLive, "", false, e.clock.Now())
	if !errors.Is(err, store.ErrStale) || waits.Revision != sent.Revision {
		t.Errorf("approving the old version: %v, naming %q; want ErrStale, naming %q", err, waits.Revision, sent.Revision)
	}
	wantEntries(t, "the shelf", e.live(), "")
	wantEntries(t, "the maker's list", e.mine(key), "moss-garden Moss Garden waiting")
}

// TestEntryOutlivesItsKey (the plan's review focus, 4): when the maker's key is disabled, or has
// reached a limit, the answer is plain and the live entry stays until it is removed.
func TestEntryOutlivesItsKey(t *testing.T) {
	t.Parallel()
	e := newEntryEnv(t)
	key := e.maker("ada")
	e.decide(e.send(key, nil).Revision, store.EntryLive, "", false)
	for i := range 3 {
		e.send(key, map[string]any{"name": fmt.Sprintf("garden-%d", i)})
	}
	change := func() apiResp {
		return e.as(key, entryTestAddr, "PUT", entriesPath+"/moss-garden", entryBody(t, nil))
	}
	change().wantError(t, http.StatusTooManyRequests, "3 entries")
	change().wantError(t, http.StatusTooManyRequests, "removes its approved version too")
	wantEntries(t, "the shelf at the limit", e.live(), "moss-garden Moss Garden")

	if _, err := e.st.DisableKey(t.Context(), "key_ada"); err != nil {
		t.Fatal(err)
	}
	change().wantError(t, http.StatusUnauthorized, "invalid key")
	e.as(key, entryTestAddr, "DELETE", entriesPath+"/moss-garden", nil).wantError(t, http.StatusUnauthorized, "invalid key")
	wantEntries(t, "the shelf with the key disabled", e.live(), "moss-garden Moss Garden")
	e.do("GET", e.live()[0].Cover, nil).want(t, http.StatusOK)
	if err := e.st.RemoveShowcaseEntry(t.Context(), "moss-garden", "", e.clock.Now()); err != nil {
		t.Fatal(err)
	}
	wantEntries(t, "the shelf after the steward's removal", e.live(), "")
}

// TestEntryAnswers: the maker sees the state and the reason, and neither list gives a network
// address, a key or, in public, the maker's word about community computers.
func TestEntryAnswers(t *testing.T) {
	t.Parallel()
	e := newEntryEnv(t)
	ada, bo := e.maker("ada"), e.maker("bo")
	e.decide(e.send(ada, map[string]any{"name": "asked"}).Revision, store.EntryAsk, "The link opens an empty page.", false)
	e.clock.Advance(time.Minute)
	e.decide(e.send(ada, map[string]any{"name": "declined"}).Revision, store.EntryDeclined, "It breaks a rule.", false)
	e.clock.Advance(time.Minute)
	e.decide(e.send(ada, map[string]any{"name": "approved"}).Revision, store.EntryLive, "", false)
	e.clock.Advance(time.Minute)
	e.send(ada, map[string]any{"name": "waits"})
	e.send(bo, map[string]any{"name": "of-bo"})

	mine := e.mine(ada)
	wantEntries(t, "ada's list", mine, "waits Moss Garden waiting, approved Moss Garden live, declined Moss Garden declined, asked Moss Garden ask")
	if mine[3].Reason != "The link opens an empty page." || mine[2].Reason != "It breaks a rule." || mine[1].Reason != "" {
		t.Errorf("reasons: %+v", mine)
	}
	if mine[0].Cover != "" || mine[1].Cover == "" || mine[2].Cover != "" {
		t.Errorf("a picture's address is for the live version: %+v", mine)
	}
	if live := e.live(); len(live) != 1 || live[0].Pool {
		t.Errorf("the strip rests on the maker's word: %+v", live)
	}
	for what, r := range map[string]apiResp{"the public list": e.do("GET", entriesPath, nil), "ada's list": e.as(ada, entryTestAddr, "GET", entriesMine, nil)} {
		for _, private := range []string{entryTestAddr, "key_", "ctk_", `"ip"`, "of-bo"} {
			if bytes.Contains(r.body, []byte(private)) {
				t.Errorf("%s holds %q: %s", what, private, r.body)
			}
		}
	}
	public := e.do("GET", entriesPath, nil).body
	for _, private := range []string{"claims_pool", "reason", "asked", "declined", "waits"} {
		if bytes.Contains(public, []byte(private)) {
			t.Errorf("the public list holds %q: %s", private, public)
		}
	}
}

// TestEntryLimits: each limit of the design holds over HTTP and says which one it is.
func TestEntryLimits(t *testing.T) {
	t.Parallel()
	named := func(n int) map[string]any { return map[string]any{"name": fmt.Sprintf("garden-%d", n)} }
	// fill puts n versions of makers of their own in the store, past every limit but the unique names.
	fill := func(t *testing.T, e entryEnv, n int, live bool) {
		t.Helper()
		all := store.EntryLimits{KeyWaiting: n + 1, KeyDay: n + 1, AddressWaiting: n + 1, Waiting: n + 1, Live: n + 1}
		for i := range n {
			row := store.ShowcaseEntry{Revision: fmt.Sprint("rev_", i), Name: fmt.Sprint("filler-", i), KeyID: "k-filler", Kind: "game", SentAt: e.clock.Now()}
			if err := e.st.SendShowcaseEntry(t.Context(), row, all); err != nil {
				t.Fatal(err)
			}
			if live {
				e.decide(row.Revision, store.EntryLive, "", false)
			}
		}
	}

	t.Run("three wait for a key", func(t *testing.T) {
		t.Parallel()
		e := newEntryEnv(t)
		key := e.maker("ada")
		for i := range 3 {
			e.send(key, named(i))
		}
		e.as(key, "203.0.113.8", "POST", entriesPath, entryBody(t, named(3))).wantError(t, http.StatusTooManyRequests, "3 entries")
		e.as(key, entryTestAddr, "PUT", entriesPath+"/garden-0", entryBody(t, nil)).want(t, http.StatusOK) // a change takes the place of the one before
		e.as(key, entryTestAddr, "PUT", entriesPath+"/garden-1", entryBody(t, named(4))).want(t, http.StatusOK)
		wantEntries(t, "the list after a new name at the limit", e.mine(key), "garden-4 Moss Garden waiting, garden-0 Moss Garden waiting, "+
			"garden-2 Moss Garden waiting, garden-1 Moss Garden removed")
		e.as(key, entryTestAddr, "DELETE", entriesPath+"/garden-4", nil).want(t, http.StatusNoContent)
		e.send(key, named(3))
	})
	t.Run("ten a day from a key", func(t *testing.T) {
		t.Parallel()
		e := newEntryEnv(t)
		key := e.maker("ada")
		e.send(key, named(0))
		change := func() apiResp {
			e.clock.Advance(time.Minute)
			return e.as(key, entryTestAddr, "PUT", entriesPath+"/garden-0", entryBody(t, nil))
		}
		for range 9 {
			change().want(t, http.StatusOK)
		}
		change().wantError(t, http.StatusTooManyRequests, "10 entries")
		e.clock.Advance(24 * time.Hour)
		change().want(t, http.StatusOK)
	})
	t.Run("five wait from an address", func(t *testing.T) {
		t.Parallel()
		e := newEntryEnv(t)
		ada, bo := e.maker("ada"), e.maker("bo")
		for i := range 5 {
			e.send([]string{ada, bo}[i%2], named(i))
		}
		e.as(bo, entryTestAddr, "POST", entriesPath, entryBody(t, named(5))).wantError(t, http.StatusTooManyRequests, "5 entries")
		e.as(bo, "203.0.113.8", "POST", entriesPath, entryBody(t, named(5))).want(t, http.StatusCreated)
	})
	t.Run("a hundred wait in all", func(t *testing.T) {
		t.Parallel()
		e := newEntryEnv(t)
		fill(t, e, 100, false)
		e.as(e.maker("ada"), entryTestAddr, "POST", entriesPath, entryBody(t, nil)).wantError(t, http.StatusServiceUnavailable, "queue is full")
	})
	t.Run("five hundred are live", func(t *testing.T) {
		t.Parallel()
		e := newEntryEnv(t)
		waits := e.send(e.maker("bo"), nil) // sent while there was room
		fill(t, e, 500, true)
		e.as(e.maker("ada"), entryTestAddr, "POST", entriesPath, entryBody(t, named(1))).wantError(t, http.StatusServiceUnavailable, "showcase is full")
		e.wantAdminError("(500): take one down with showcase-remove NAME first", "showcase-approve", waits.Revision)
		if n := len(e.live()); n != 500 {
			t.Errorf("%d on the shelf, want 500", n)
		}
	})
	// A refused entry counts toward no limit above, and its picture may have cost time to open.
	t.Run("ten tries a minute", func(t *testing.T) {
		t.Parallel()
		e := newEntryEnv(t)
		ada, bo := e.maker("ada"), e.maker("bo")
		try := func(key, addr string) apiResp {
			return e.as(key, addr, "POST", entriesPath, entryBody(t, map[string]any{"cover": ""}))
		}
		for range entryTriesPerMinute {
			try(ada, entryTestAddr).wantError(t, http.StatusBadRequest, "cover")
		}
		late := try(ada, "203.0.113.8")
		late.wantError(t, http.StatusTooManyRequests, "minute")
		if late.hdr.Get("Retry-After") != "60" {
			t.Errorf("Retry-After %q, want 60", late.hdr.Get("Retry-After"))
		}
		try(bo, entryTestAddr).wantError(t, http.StatusTooManyRequests, "minute")
		try(bo, "203.0.113.8").wantError(t, http.StatusBadRequest, "cover")
		e.clock.Advance(time.Minute)
		e.send(ada, nil)
	})
}

// TestEntryLog: the log names a version and its state, and none of the words, addresses or keys.
//
// Serial: it reads the log, which the whole process shares.
func TestEntryLog(t *testing.T) {
	var logged lockedLog
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	e := newEntryEnv(t)
	key := e.maker("ada")
	sent := e.send(key, nil)
	e.as(key, entryTestAddr, "DELETE", entriesPath+"/moss-garden", nil).want(t, http.StatusNoContent)
	e.as(key, entryTestAddr, "POST", entriesPath, entryBody(t, map[string]any{"title": ""})).want(t, http.StatusBadRequest)

	got := string(logged.bytes())
	for _, state := range []string{"waiting", "removed"} {
		if !strings.Contains(got, "showcase entry "+sent.Revision+": "+state) {
			t.Errorf("the log lacks %s %s: %s", sent.Revision, state, got)
		}
	}
	for _, private := range []string{"moss", "Moss", "Ada", "ada", "evening", "example.org", entryTestAddr, "ctk_", "key_"} {
		if strings.Contains(got, private) {
			t.Errorf("the log holds %q: %s", private, got)
		}
	}
}

// TestEntryTextIsForgotten: the gateway clears the text of what went away 30 days before, at the start
// and then once a day, and Close stops it.
func TestEntryTextIsForgotten(t *testing.T) {
	t.Parallel()
	if entryTextKept != 30*24*time.Hour {
		t.Errorf("the text stays for %v, want the 30 days of the design", entryTextKept)
	}
	e := newEntryEnv(t)
	key := e.maker("ada")
	e.send(key, nil)
	e.as(key, entryTestAddr, "DELETE", entriesPath+"/moss-garden", nil).want(t, http.StatusNoContent)
	e.clock.Advance(entryTextKept - time.Hour)
	e.gw.StartEntryPrune(t.Context())
	waitFor(t, "the first look", func() bool { return e.clock.dueIn(entryPruneEvery) })
	wantEntries(t, "an hour before the 30 days", e.mine(key), "moss-garden Moss Garden removed")
	e.clock.Advance(entryPruneEvery)
	waitFor(t, "the next look", func() bool { return e.clock.dueIn(entryPruneEvery) })
	wantEntries(t, "after the 30 days", e.mine(key), "moss-garden  removed")
	done := make(chan struct{})
	go func() { e.hub.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Close did not stop it")
	}
}
