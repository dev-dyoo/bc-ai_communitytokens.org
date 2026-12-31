package gateway

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/past5/communitytokens.org/internal/proto"
	"github.com/past5/communitytokens.org/internal/store"
	"github.com/past5/communitytokens.org/web"
)

// asSent is a client that shows an answer as it came. Go's own asks for gzip unasked, opens what comes, and takes the
// header away.
func asSent(t *testing.T) *http.Client {
	tr := &http.Transport{DisableCompression: true}
	t.Cleanup(tr.CloseIdleConnections)
	return &http.Client{Transport: tr}
}

func unpacked(t *testing.T, body []byte) []byte {
	t.Helper()
	z, err := gzip.NewReader(bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	plain, err := io.ReadAll(z)
	if err != nil {
		t.Fatal(err)
	}
	return plain
}

// packingEnv is a gateway with its site, its messenger, a download and 12 boxes that have answered calls.
func packingEnv(t *testing.T) *gwEnv {
	t.Helper()
	dl := t.TempDir()
	script := "#!/bin/sh\n" + strings.Repeat("echo 'the same line again'\n", 400)
	for _, name := range []string{"install.sh", "SHA256SUMS"} {
		if err := os.WriteFile(filepath.Join(dl, name), []byte(script), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	fc := newFakeClock()
	e := newGatewayEnv(t, fc, func(g *Gateway) { g.Site, g.Chat, g.DLDir = web.Handler(), web.Chat(), dl })
	for i := range 12 {
		box := fmt.Sprintf("maple-%02d", i)
		e.enrollAt(box, testCard("host-"+box), fc.Now())
		for range 3 {
			e.insertUsage(box, "key-"+box, 200, intp(120+i), intp(900+i))
		}
	}
	return e
}

// TestAnswersPacked (#288, ADR 0109): the large public answers and the files of the site come packed to a client that
// asks for gzip, and as they are to every other one, with the same headers either way.
func TestAnswersPacked(t *testing.T) {
	t.Parallel()
	e := packingEnv(t)
	client := asSent(t)
	ask := func(method, path string, hdr ...string) apiResp {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), method, e.srv.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		for i := 0; i < len(hdr); i += 2 {
			req.Header.Set(hdr[i], hdr[i+1])
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return apiResp{resp.StatusCode, body, resp.Header}
	}
	for _, path := range []string{"/api/boxes", "/api/stats", "/api/ledger", "/api/leaderboard", "/api/badges", "/_/messenger.js", "/_/messenger.css"} {
		plain := ask("GET", path).want(t, http.StatusOK)
		packed := ask("GET", path, "Accept-Encoding", "gzip, br, zstd").want(t, http.StatusOK)
		if got := plain.hdr.Get("Content-Encoding"); got != "" {
			t.Errorf("%s comes as %q to a client that asked for nothing", path, got)
			continue
		}
		if got := packed.hdr.Get("Content-Encoding"); got != "gzip" {
			t.Errorf("%s: Content-Encoding %q for a client that takes gzip, want gzip", path, got)
			continue
		}
		if len(packed.body)*3 >= len(plain.body) {
			t.Errorf("%s: %d bytes packed to %d, want under a third", path, len(plain.body), len(packed.body))
		}
		if !bytes.Equal(unpacked(t, packed.body), plain.body) {
			t.Errorf("%s: the packed answer is another one", path)
		}
		// http.ServeContent gives a packed file no length, and its end says how long it was.
		if got := packed.hdr.Get("Content-Length"); got != strconv.Itoa(len(packed.body)) && (got != "" || strings.HasPrefix(path, "/api/")) {
			t.Errorf("%s: Content-Length %q for %d bytes", path, got, len(packed.body))
		}
		for _, got := range []apiResp{plain, packed} {
			if vary := got.hdr.Values("Vary"); len(vary) != 1 || vary[0] != "Accept-Encoding" {
				t.Errorf("%s: Vary %q, want Accept-Encoding once", path, vary)
			}
		}
		for _, name := range []string{"Content-Type", "Cache-Control", "Content-Security-Policy", "Referrer-Policy", "X-Content-Type-Options",
			"Access-Control-Allow-Origin", "ETag"} {
			if p, z := plain.hdr.Get(name), packed.hdr.Get(name); p != z {
				t.Errorf("%s: %s is %q plain and %q packed", path, name, p, z)
			}
		}
		if ct := packed.hdr.Get("Content-Type"); strings.HasPrefix(path, "/api/") && (ct != "application/json" || packed.hdr.Get("Cache-Control") != "no-store") {
			t.Errorf("%s: headers %v", path, packed.hdr)
		}
		head := ask("HEAD", path, "Accept-Encoding", "gzip").want(t, http.StatusOK)
		if len(head.body) != 0 || head.hdr.Get("Content-Encoding") != "gzip" || head.hdr.Get("Content-Length") != packed.hdr.Get("Content-Length") {
			t.Errorf("HEAD %s: %d bytes, headers %v", path, len(head.body), head.hdr)
		}
		for _, no := range []string{"gzip;q=0", "br", "identity"} {
			if got := ask("GET", path, "Accept-Encoding", no); got.hdr.Get("Content-Encoding") != "" || !bytes.Equal(got.body, plain.body) {
				t.Errorf("%s: with Accept-Encoding %q it comes as %q", path, no, got.hdr.Get("Content-Encoding"))
			}
		}
		if part := ask("GET", path, "Accept-Encoding", "gzip", "Range", "bytes=0-99"); part.hdr.Get("Content-Encoding") != "" || !bytes.HasPrefix(plain.body, part.body) {
			t.Errorf("%s: a client that asks for a part gets %d as %q", path, part.status, part.hdr.Get("Content-Encoding"))
		}
	}

	// These stay as they are: downloads, whose bytes people check, small answers and errors.
	for _, tc := range []struct {
		path   string
		status int
	}{
		{"/install.sh", 200}, {"/dl/install.sh", 200}, {"/dl/SHA256SUMS", 200},
		{"/api/site", 200}, {"/api/showcase", 200}, {"/api/boxes/nobody", 404}, {"/api/activity?limit=x", 400},
	} {
		plain, asked := ask("GET", tc.path).want(t, tc.status), ask("GET", tc.path, "Accept-Encoding", "gzip").want(t, tc.status)
		if got := asked.hdr.Get("Content-Encoding"); got != "" || !bytes.Equal(asked.body, plain.body) || len(plain.body) == 0 {
			t.Errorf("%s comes as %q, %d bytes for %d", tc.path, got, len(asked.body), len(plain.body))
		}
	}
}

// TestEveryListedRoutePacks (ADR 0109): each route on the list, on each host that has it, says that its answer depends
// on Accept-Encoding, and sends a large one packed to a client that asks for gzip.
func TestEveryListedRoutePacks(t *testing.T) {
	t.Parallel()
	e := packingEnv(t)
	e.gw.ShowcaseEntries = true
	now, line := e.clock.Now(), strings.Repeat("Grow moss on a wet stone. ", 4)
	card := testCard("host-moss")
	for i := range 12 { // so that every one of these answers is large
		id := fmt.Sprintf("moss-%02d", i)
		card.Models = append(card.Models, proto.Model{Name: "model-" + id, ContextLength: 32768})
		e.enrollAt(id, card, now)
		if err := e.st.UpsertShowcase(t.Context(), store.Showcase{ID: id, OwnerID: "key:k", Title: id, Summary: line, NodesJSON: "[]", UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
		entry := store.ShowcaseEntry{Revision: "rev-" + id, Name: id, KeyID: "k", Kind: "game", Title: id, Line: line, SentAt: now}
		if err := e.st.SendShowcaseEntry(t.Context(), entry, store.EntryLimits{KeyWaiting: 20, KeyDay: 20, AddressWaiting: 20, Waiting: 20, Live: 20}); err != nil {
			t.Fatal(err)
		}
		if _, err := e.st.DecideShowcaseEntry(t.Context(), entry.Revision, store.EntryLive, "", false, now); err != nil {
			t.Fatal(err)
		}
		e.exec(`INSERT INTO constellation_gateways(id,name,public_url,public_key,token_hash,opt_in_dashboard,enrolled_at) VALUES(?,?,?,'','',1,?)`,
			id, id, "https://"+id+".example.org", now.UnixNano())
	}
	const apex, unified = "communitytokens.org", "gateway.communitytokens.org"
	for _, tc := range []struct{ host, path string }{
		{apex, "/api/boxes"}, {apex, "/api/boxes/moss-11"}, {apex, "/api/ledger"}, {apex, "/api/stats"}, {apex, "/api/showcase"},
		{apex, "/api/showcase/entries"}, {apex, "/api/activity"}, {apex, "/api/badges"}, {apex, "/api/leaderboard"}, {apex, "/api/heroes"},
		{apex, "/api/constellation"}, {unified, "/api/constellation"},
	} {
		plain := e.serve(atHost(t, "GET", tc.host, tc.path, "203.0.113.7")).want(t, http.StatusOK)
		r := atHost(t, "GET", tc.host, tc.path, "203.0.113.7")
		r.Header.Set("Accept-Encoding", "gzip")
		small := e.serve(r).want(t, http.StatusOK)
		for _, got := range []apiResp{plain, small} {
			if vary := got.hdr.Values("Vary"); len(vary) != 1 || vary[0] != "Accept-Encoding" {
				t.Errorf("%s%s: Vary %q, want Accept-Encoding once", tc.host, tc.path, vary)
			}
		}
		if got := small.hdr.Get("Content-Encoding"); got != "gzip" {
			t.Errorf("%s%s: Content-Encoding %q for %d bytes, want gzip", tc.host, tc.path, got, len(plain.body))
			continue
		}
		if got := plain.hdr.Get("Content-Encoding"); got != "" || !bytes.Equal(unpacked(t, small.body), plain.body) {
			t.Errorf("%s%s: the packed answer is another one, or the plain one comes as %q", tc.host, tc.path, got)
		}
	}
}

// TestSecretsAndStreamsStayPlain (ADR 0109): an answer that holds a secret or takes a key goes out as it is, and so
// does every stream, whatever the client takes.
func TestSecretsAndStreamsStayPlain(t *testing.T) {
	t.Parallel()
	e := newGatewayEnv(t, nil)
	card := testCard("sevs-mbp")
	en := e.enroll("sevslaptop", card, "")
	a := e.connectCard("sevslaptop", en.token, true, &card)
	client := asSent(t)
	send := func(req *http.Request) (http.Header, string) {
		t.Helper()
		req.Header.Set("Accept-Encoding", "gzip")
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Encoding") != "" {
			t.Errorf("%s %s: %d as %q, want 200 as it is", req.Method, req.URL.Path, resp.StatusCode, resp.Header.Get("Content-Encoding"))
		}
		if vary := resp.Header.Get("Vary"); strings.Contains(vary, "Accept-Encoding") { // a small answer is plain on every route
			t.Errorf("%s %s has Vary %q, so its route is one of those that pack", req.Method, req.URL.Path, vary)
		}
		first := make([]byte, 5)
		_, _ = io.ReadFull(resp.Body, first)
		return resp.Header, string(first)
	}
	request := func(method, path, key, body string) *http.Request {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), method, e.srv.URL+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		if key != "" {
			req.Header.Set("Authorization", "Bearer "+key)
		}
		return req
	}
	send(request("POST", "/api/keys", "", `{"accept":true}`))
	send(request("GET", "/api/boxes/sevslaptop/invites", en.ownerKey, ""))
	send(request("GET", "/api/boxes/sevslaptop/performance", en.ownerKey, ""))

	var room roomSnapshot
	e.openRoom(en.ownerKey, `{"title":"Vancouver Co-Create","handle":"Sev"}`).want(t, http.StatusOK).decode(t, &room)
	if hdr, first := send(request("GET", "/api/rooms/"+room.Code+"/stream", "", "")); !strings.HasPrefix(hdr.Get("Content-Type"), "text/event-stream") {
		t.Errorf("the stream of a room is %q and starts with %q", hdr.Get("Content-Type"), first)
	}

	go func() {
		select {
		case f := <-a.reqs:
			a.send(proto.Frame{T: "head", ID: f.ID, Status: 200, Header: map[string]string{"Content-Type": "text/event-stream"}},
				proto.Frame{T: "body", ID: f.ID, Body: []byte("data: " + strings.Repeat("the same words ", 400) + "\n\n")},
				proto.Frame{T: "end", ID: f.ID})
		case <-time.After(5 * time.Second): // the call below then fails with what the gateway says
		}
	}()
	chat := request("POST", "/v1/chat/completions", en.ownerKey, chatBody("qwen4:35b-a3b", "q", true))
	chat.Header.Set("X-CT-Box", "sevslaptop")
	if hdr, first := send(chat); hdr.Get("Content-Type") != "text/event-stream" || first != "data:" {
		t.Errorf("a streamed answer is %q and starts with %q", hdr.Get("Content-Type"), first)
	}
}

// TestSameAnswerPackedOnce (ADR 0102, ADR 0109): however many ask, one answer is packed once, and what the gateway
// keeps of packed answers has a limit. The boxes here are away, so their last_seen stands still. Beside a box that is
// online it moves, and /api/boxes is another answer each time.
func TestSameAnswerPackedOnce(t *testing.T) {
	t.Parallel()
	e := packingEnv(t)
	var all sync.WaitGroup
	for range 40 {
		all.Go(func() {
			r := atHost(t, "GET", "communitytokens.org", "/api/boxes", "203.0.113.7")
			r.Header.Set("Accept-Encoding", "gzip")
			if got := e.serve(r); got.status != http.StatusOK || got.hdr.Get("Content-Encoding") != "gzip" {
				t.Errorf("got %d as %q", got.status, got.hdr.Get("Content-Encoding"))
			}
		})
	}
	all.Wait()
	s := &e.gw.packedAnswers
	if n := s.packings.Load(); n != 1 {
		t.Errorf("one answer was packed %d times", n)
	}
	for i := range 3 * packedKept {
		body := []byte(strings.Repeat(strconv.Itoa(i)+" ", minPacked))
		if got := unpacked(t, s.pack(body)); !bytes.Equal(got, body) {
			t.Fatalf("answer %d opens as another one", i)
		}
	}
	if n := len(s.by); n != packedKept {
		t.Errorf("the gateway keeps %d packed answers, want %d", n, packedKept)
	}
}

func BenchmarkPackAnswer(b *testing.B) {
	var body bytes.Buffer
	for i := range 230 { // 60 KB, as /api/boxes had on 31 December 2026
		fmt.Fprintf(&body, `{"name":"maple-%d","status":"online","slots":%d,"models":[{"name":"qwen3:%db","context":32768}],"usage":{"requests":%d,"completion_tokens":%d},"enrolled_at":"2026-12-%02dT10:%02d:00Z","api_base":"https://maple-%d.communitytokens.org/v1"},`,
			i, i%4, i%70, i*7919, i*104729, i%28+1, i%60, i)
	}
	b.Run("anew", func(b *testing.B) {
		b.SetBytes(int64(body.Len()))
		for b.Loop() {
			if _, err := packed(body.Bytes()); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("again", func(b *testing.B) {
		var s packedShelf
		b.SetBytes(int64(body.Len()))
		for b.Loop() {
			s.pack(body.Bytes())
		}
	})
}
