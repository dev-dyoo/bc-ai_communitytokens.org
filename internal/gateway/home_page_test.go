package gateway

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/past5/communitytokens.org/web"
)

// TestHomeServesMakers: the landing page shows the four newest live entries of makers at the next request,
// whichever run on community computers, and one that was taken down is gone at the next one after it.
func TestHomeServesMakers(t *testing.T) {
	t.Parallel()
	e := newShelfEnv(t)
	e.gw.cover = func(raw []byte, _ bool) ([]byte, string, error) { return raw, "image/png", nil }
	for i, title := range []string{"First Box", "Second Box", "Third Box", "Fourth Box", "Fifth Box", "Waiting Box"} {
		var out entryJSON
		e.as(e.maker(fmt.Sprint("maker", i)), fmt.Sprint("203.0.113.", i+1), "POST", entriesPath, entryBody(t, map[string]any{"title": title})).want(t, http.StatusCreated).decode(t, &out)
		e.clock.Advance(time.Minute)
		if title != "Waiting Box" {
			e.decide(out.Revision, "live", "", title == "First Box" || title == "Third Box")
		}
	}
	if got, want := e.shelf("/"), []string{"fifth-box", "fourth-box", "third-box", "second-box"}; !slices.Equal(got, want) {
		t.Errorf("the landing page holds %q, want %q", got, want)
	}
	if got, want := e.shelf("/showcase"), []string{"third-box", "first-box", "fifth-box", "fourth-box", "second-box"}; !slices.Equal(got, want) {
		t.Errorf("the showcase holds %q, want %q", got, want)
	}
	if page := string(e.do("GET", "/", nil).want(t, http.StatusOK).body); !strings.Contains(page, `href="/showcase#add"`) || strings.Contains(page, "Waiting Box") {
		t.Error("the page lacks the empty box, or tells of an entry that waits")
	}
	e.as("ctk_maker4", entryTestAddr, "DELETE", entriesPath+"/fifth-box", nil).want(t, http.StatusNoContent)
	if got, want := e.shelf("/"), []string{"fourth-box", "third-box", "second-box", "first-box"}; !slices.Equal(got, want) {
		t.Errorf("after one was taken down the landing page holds %q, want %q", got, want)
	}

	e.gw.ShowcaseEntries = false
	if got := e.shelf("/"); len(got) != 0 {
		t.Errorf("a gateway that takes no entries shows %q", got)
	}
	e.gw.proxy.Domain = "frankfurt.example"
	r := httptest.NewRequestWithContext(t.Context(), "GET", "/", nil)
	r.Host = "frankfurt.example"
	if page := string(e.serve(r).want(t, http.StatusOK).body); !strings.Contains(page, `href="https://communitytokens.org/showcase#add"`) {
		t.Error("another gateway's empty box does not lead to the hub's form")
	}
}

// TestHomeWithoutStore: when the entries cannot be read, the landing page answers with our own boxes, and
// the log has the fault.
func TestHomeWithoutStore(t *testing.T) {
	t.Parallel()
	var logged lockedLog
	e := newShelfEnv(t, func(g *Gateway) {
		g.hub.logf = func(format string, args ...any) { _, _ = fmt.Fprintf(&logged, format+"\n", args...) }
	})
	if err := e.st.Close(); err != nil {
		t.Fatal(err)
	}
	page := string(e.do("GET", "/", nil).want(t, http.StatusOK).body)
	for _, own := range web.Entries()[:7] { // with the empty box they fill two rows, and the rest of ours makes room
		if !strings.Contains(page, `data-entry="`+own.Name+`"`) {
			t.Errorf("the shelf lacks %s", own.Name)
		}
	}
	if got := string(logged.bytes()); strings.Count(got, "showcase") != 1 {
		t.Errorf("the log says %q, want one line for the shelf", got)
	}
}

// TestHomePolicy: the landing page has the site's own policy, which lets it show no other site in a frame.
func TestHomePolicy(t *testing.T) {
	t.Parallel()
	got := siteEnv(t).do("GET", "/", nil).want(t, http.StatusOK)
	if csp := got.hdr.Get("Content-Security-Policy"); csp != wantCSP("https://*.communitytokens.org") || strings.Contains(csp, "frame-src") {
		t.Errorf("policy %q", csp)
	}
	if rp, ns := got.hdr.Get("Referrer-Policy"), got.hdr.Get("X-Content-Type-Options"); rp != "no-referrer" || ns != "nosniff" {
		t.Errorf("Referrer-Policy %q, X-Content-Type-Options %q", rp, ns)
	}
}

// TestHomeAnswers: / answers as the site's other pages do: GET and HEAD alone, with a type, a size and an
// ETag that a browser may check, and packed for a browser that takes gzip.
func TestHomeAnswers(t *testing.T) {
	t.Parallel()
	e := siteEnv(t)
	ask := func(method string, hdr ...string) apiResp {
		r := httptest.NewRequestWithContext(t.Context(), method, "/?ref=sevslaptop", nil)
		r.Host = "communitytokens.org"
		for i := 0; i < len(hdr); i += 2 {
			r.Header.Set(hdr[i], hdr[i+1])
		}
		return e.serve(r)
	}
	got, head := ask("GET").want(t, http.StatusOK), ask("HEAD").want(t, http.StatusOK)
	if got.hdr.Get("Content-Type") != "text/html; charset=utf-8" || got.hdr.Get("Cache-Control") != "no-cache" || !strings.Contains(string(got.body), "<title>Community Tokens</title>") {
		t.Errorf("GET: headers %v", got.hdr)
	}
	etag := got.hdr.Get("ETag")
	if etag == "" || head.hdr.Get("ETag") != etag || len(head.body) != 0 || head.hdr.Get("Content-Length") != fmt.Sprint(len(got.body)) {
		t.Errorf("HEAD: %d bytes, headers %v; GET sent %d", len(head.body), head.hdr, len(got.body))
	}
	ask("GET", "If-None-Match", etag).want(t, http.StatusNotModified)
	z, err := gzip.NewReader(bytes.NewReader(ask("GET", "Accept-Encoding", "gzip").want(t, http.StatusOK).body))
	if err != nil {
		t.Fatal(err)
	}
	if body, err := io.ReadAll(z); err != nil || !bytes.Equal(body, got.body) {
		t.Errorf("the packed page is another one: %v", err)
	}
	if post := ask("POST").want(t, http.StatusMethodNotAllowed); post.hdr.Get("Allow") != "GET, HEAD" {
		t.Errorf("POST allows %q", post.hdr.Get("Allow"))
	}
	newGatewayEnv(t, nil).do("GET", "/", nil).want(t, http.StatusNotFound)
}

// TestHomeHosts: the site, www and a local address have the landing page at /. A box's own address keeps its
// messenger there, the alias leads to the site, and the pool's address has no page.
func TestHomeHosts(t *testing.T) {
	t.Parallel()
	e := siteEnv(t, func(g *Gateway) {
		g.Chat = web.Chat()
		if err := g.SetAlias(hubAlias); err != nil {
			t.Fatal(err)
		}
	})
	e.enroll("sevslaptop", testCard("sevs-mbp"), "")
	const home, messenger = `id="community-showcase"`, "/_/messenger.js"
	for host, want := range map[string]string{
		"communitytokens.org": home, "www.communitytokens.org": home, "127.0.0.1:8080": home, "sevslaptop.communitytokens.org": messenger,
	} {
		got := onHost(t, e, "GET", host, "/").want(t, http.StatusOK)
		if page := string(got.body); strings.Contains(page, home) != (want == home) || !strings.Contains(page, want) {
			t.Errorf("%s has another page at /", host)
		}
	}
	if got := onHost(t, e, "GET", hubAlias, "/").want(t, http.StatusTemporaryRedirect).hdr.Get("Location"); got != "https://communitytokens.org/" {
		t.Errorf("the alias leads to %q", got)
	}
	for _, host := range []string{"gateway.communitytokens.org", "nobody.communitytokens.org"} {
		onHost(t, e, "GET", host, "/").want(t, http.StatusNotFound)
	}
}
