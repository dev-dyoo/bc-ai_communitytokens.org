package web

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestFilesPacked: our pages, style sheets, scripts and fonts go out packed to a browser that takes gzip, under the
// same weak ETag, and as they are to any other client. So does the program that runs a model in a tab (ADR 0109).
// Pictures go out as they are.
func TestFilesPacked(t *testing.T) {
	h := Handler()
	get := func(path string, hdr ...string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequestWithContext(t.Context(), "GET", path, nil)
		for i := 0; i < len(hdr); i += 2 {
			r.Header.Set(hdr[i], hdr[i+1])
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		return rec
	}
	for _, path := range []string{"/home.css", "/frame.css", "/showcase.css", "/entries.css", "/network-map.js", "/app.js", "/fonts/VT323-Regular.ttf",
		"/dashboard", "/faq", "/security", "/hero", "/hero/moss-rig", "/donate", "/vendor/web-llm.js"} {
		plain, packed := get(path), get(path, "Accept-Encoding", "br, gzip;q=0.8")
		if plain.Code != 200 || packed.Code != 200 || plain.Header().Get("Content-Encoding") != "" || packed.Header().Get("Content-Encoding") != "gzip" ||
			plain.Header().Get("Vary") != "Accept-Encoding" || packed.Header().Get("Vary") != "Accept-Encoding" || packed.Header().Get("Content-Type") != plain.Header().Get("Content-Type") {
			t.Errorf("%s: %d %v and %d %v", path, plain.Code, plain.Header(), packed.Code, packed.Header())
			continue
		}
		etag := plain.Header().Get("ETag")
		if !strings.HasPrefix(etag, `W/"`) || packed.Header().Get("ETag") != etag {
			t.Errorf("%s: ETag %s as it is and %s packed, want one weak ETag", path, etag, packed.Header().Get("ETag"))
		}
		if packed.Body.Len()*3 > plain.Body.Len()*2 {
			t.Errorf("%s: %d bytes packed to %d", path, plain.Body.Len(), packed.Body.Len())
		}
		z, err := gzip.NewReader(packed.Body)
		if err != nil {
			t.Fatal(err)
		}
		if body, err := io.ReadAll(z); err != nil || !bytes.Equal(body, plain.Body.Bytes()) {
			t.Errorf("%s: the packed file is another one: %v", path, err)
		}
		if again := get(path, "Accept-Encoding", "gzip", "If-None-Match", etag); again.Code != http.StatusNotModified {
			t.Errorf("%s with its ETag: %d", path, again.Code)
		}
		// Slack and others ask for the first part alone, and a piece of a packed file opens for nobody.
		if part := get(path, "Accept-Encoding", "gzip", "Range", "bytes=0-99"); part.Code != http.StatusPartialContent || part.Header().Get("Content-Encoding") != "" ||
			!bytes.Equal(part.Body.Bytes(), plain.Body.Bytes()[:100]) {
			t.Errorf("%s: its first part comes as %d %v", path, part.Code, part.Header())
		}
		for _, no := range []string{"gzip;q=0", "br", "xgzip", "identity"} {
			if got := get(path, "Accept-Encoding", no); got.Header().Get("Content-Encoding") != "" || got.Body.Len() != plain.Body.Len() {
				t.Errorf("%s: with Accept-Encoding %q the file comes packed", path, no)
			}
		}
	}
	if got := get("/img/hall.webp", "Accept-Encoding", "gzip"); got.Header().Get("Content-Encoding") != "" || strings.HasPrefix(got.Header().Get("ETag"), "W/") {
		t.Errorf("a picture: %v, want it as it is under a strong ETag", got.Header())
	}
}
