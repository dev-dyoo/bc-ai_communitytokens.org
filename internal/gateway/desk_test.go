package gateway

import (
	"bytes"
	"encoding/json"
	"html"
	"image"
	"image/color"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/past5/communitytokens.org/internal/store"
)

// deskEnv is a hub with the desk, and a session that a passkey opened. The passkey itself is tested in
// test/browser, with Chrome's virtual authenticator.
type deskEnv struct {
	entryEnv
	cookie string
	mails  string // the folder for mails, which has no out in it at first
}

func newDeskEnv(t *testing.T) deskEnv {
	t.Helper()
	dir := t.TempDir()
	e := deskEnv{entryEnv: newShelfEnv(t, func(g *Gateway) { g.AlertDir = dir }), mails: dir}
	e.cookie = e.session("Sev's phone")
	return e
}

// session registers a passkey and opens a session with it.
func (e deskEnv) session(label string) string {
	e.t.Helper()
	now := e.clock.Now()
	record := `{"id":"AA=="}`
	if err := e.st.AddDeskCode(e.t.Context(), "code", label, now.Add(time.Minute)); err != nil {
		e.t.Fatal(err)
	}
	id, err := e.st.AddDeskPasskey(e.t.Context(), "code", store.DeskPasskey{CredentialID: []byte(label), Credential: record, CreatedAt: now}, now)
	if err != nil {
		e.t.Fatal(err)
	}
	raw := "session of " + label
	if err := e.st.OpenDesk(e.t.Context(), store.DeskPasskey{ID: id, Credential: record}, hashSecret(raw), now, now.Add(deskSessionTime)); err != nil {
		e.t.Fatal(err)
	}
	return url.QueryEscape(raw)
}

const (
	deskDomain = "communitytokens.org"
	deskHost   = "steward." + deskDomain
)

type deskAnswer struct {
	*httptest.ResponseRecorder
	page string
}

// at sends a request to the desk's host as a browser does: with the session's cookie, and for a POST with
// the header that says which site it comes from.
func (e deskEnv) at(method, path string, form url.Values, header ...string) deskAnswer {
	e.t.Helper()
	var body *strings.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	} else {
		body = strings.NewReader("")
	}
	r := httptest.NewRequestWithContext(e.t.Context(), method, path, body)
	r.Host, r.RemoteAddr = deskHost, "127.0.0.1:1"
	r.Header.Set("X-Forwarded-For", "198.51.100.4")
	if method == http.MethodPost {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("Sec-Fetch-Site", "same-origin")
	}
	if e.cookie != "" {
		r.Header.Set("Cookie", deskCookie+"="+e.cookie)
	}
	for i := 0; i < len(header); i += 2 {
		if r.Header.Del(header[i]); header[i+1] != "" {
			r.Header.Set(header[i], header[i+1])
		}
	}
	w := httptest.NewRecorder()
	e.gw.ServeHTTP(w, r)
	return deskAnswer{w, html.UnescapeString(w.Body.String())}
}

func (e deskEnv) sent(edit map[string]any) entryJSON {
	e.t.Helper()
	b := map[string]any{"cover": calmCover(e.t, color.RGBA{R: 200, G: 40, B: 40, A: 255})}
	for k, v := range edit {
		b[k] = v
	}
	return e.send(e.maker("ada"), b)
}

func wantStatus(t *testing.T, what string, a deskAnswer, status int, has ...string) {
	t.Helper()
	if a.Code != status {
		t.Errorf("%s: status %d, want %d: %.300s", what, a.Code, status, a.page)
	}
	for _, h := range has {
		if !strings.Contains(a.page, h) {
			t.Errorf("%s: the page lacks %q", what, h)
		}
	}
}

// goes checks that the answer leads on to that address.
func goes(t *testing.T, what string, a deskAnswer, to string) {
	t.Helper()
	if a.Code != http.StatusSeeOther || a.Header().Get("Location") != to {
		t.Errorf("%s: %d to %q, want 303 to %q: %.200s", what, a.Code, a.Header().Get("Location"), to, a.page)
	}
}

// TestDeskClosed: whoever has no session sees the same page at every address, and it changes nothing: no
// name of an entry, and no word of whether one exists.
func TestDeskClosed(t *testing.T) {
	t.Parallel()
	e := newDeskEnv(t)
	sent := e.sent(nil)
	good := e.cookie
	paths := []string{"/", "/e/" + sent.Revision, "/e/rev_none", "/e/" + sent.Revision + "/picture", "/e/" + sent.Revision + "/box", "/e/" + sent.Revision + "/view/phone",
		"/e/" + sent.Revision + "/ask", "/n/moss-garden", "/n/none", "/invite", "/sign-in", "/nowhere"}
	for name, cookie := range map[string]string{"no cookie": "", "another": "other", "the hash itself": hashSecret("session of Sev's phone")} {
		e.cookie = cookie
		first := e.at("GET", "/", nil)
		wantStatus(t, name, first, http.StatusUnauthorized, "Open with my passkey")
		for _, p := range paths {
			if a := e.at("GET", p, nil); a.Code != first.Code || a.page != first.page {
				t.Errorf("%s: %s answers %d and another page than /", name, p, a.Code)
			}
		}
		// A press leads to the page above it, which shows the same closed door, whether or not the entry exists.
		for _, p := range []string{"/e/" + sent.Revision + "/approve", "/e/" + sent.Revision + "/decline", "/e/rev_none/approve", "/n/moss-garden/remove", "/n/none/remove", "/n/moss-garden/front", "/invite", "/test-mail", "/sign-out"} {
			goes(t, name+" "+p, e.at("POST", p, url.Values{"reason": {"x"}}), path.Dir(p))
		}
	}
	e.cookie = good
	e.clock.Advance(deskSessionTime)
	wantStatus(t, "after thirty days without use", e.at("GET", "/", nil), http.StatusUnauthorized)
	if es := e.mine("ctk_ada"); es[0].State != store.EntryWaiting {
		t.Errorf("the entry is %s", es[0].State)
	}
}

// TestDeskStaysOpen: a device stays signed in for 30 days after its last use. Signing out, desk-close and the end
// of its passkey close it at once, and use after that opens nothing.
func TestDeskStaysOpen(t *testing.T) {
	t.Parallel()
	const day = 24 * time.Hour
	e := newDeskEnv(t)
	sentCookie := func(a deskAnswer) *http.Cookie {
		for _, c := range (&http.Response{Header: a.Header()}).Cookies() {
			if c.Name == deskCookie {
				return c
			}
		}
		return nil
	}
	if c := sentCookie(e.at("GET", "/", nil)); c != nil {
		t.Errorf("a session of today is renewed at each look: %+v", c)
	}
	for range 4 { // a look every 29 days keeps it open for months
		e.clock.Advance(29 * day)
		a := e.at("GET", "/", nil)
		wantStatus(t, "within thirty days of the last use", a, http.StatusOK)
		c := sentCookie(a)
		if c == nil || c.Value != "session of Sev's phone" || c.MaxAge != 30*24*60*60 || !c.Secure || !c.HttpOnly || c.SameSite != http.SameSiteLaxMode {
			t.Fatalf("the cookie that the browser keeps for thirty days more: %+v", c)
		}
	}
	e.clock.Advance(30 * day)
	a := e.at("GET", "/", nil)
	wantStatus(t, "thirty days after the last use", a, http.StatusUnauthorized)
	if c := sentCookie(a); c != nil {
		t.Errorf("a session that is over gets a cookie: %+v", c)
	}

	for name, end := range map[string]func(){
		"signing out": func() {
			out := e.at("POST", "/sign-out", url.Values{})
			goes(t, "signing out", out, "/")
			cookies := (&http.Response{Header: out.Header()}).Cookies()
			if n := len(cookies); n == 0 || cookies[n-1].Name != deskCookie || cookies[n-1].MaxAge != -1 {
				t.Errorf("signing out leaves the browser %+v", cookies)
			}
		},
		"desk-close":          func() { e.mustAdmin("desk-close") },
		"desk-passkey-remove": func() { e.mustAdmin("desk-passkey-remove", strconv.FormatInt(lastPasskey(t, e), 10)) },
	} {
		e.cookie = e.session(name)
		e.clock.Advance(2 * day)
		wantStatus(t, "before "+name, e.at("GET", "/", nil), http.StatusOK)
		e.clock.Advance(2 * day)
		end()
		wantStatus(t, "after "+name, e.at("GET", "/", nil), http.StatusUnauthorized)
	}
}

func lastPasskey(t *testing.T, e deskEnv) int64 {
	t.Helper()
	keys, err := e.st.DeskPasskeys(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return keys[len(keys)-1].ID
}

// TestDeskTakesItsOwnPressesAlone: a press counts when it comes from the desk's own page. Boxes stand on the
// same site, and their pages, other sites and old browsers are refused.
func TestDeskTakesItsOwnPressesAlone(t *testing.T) {
	t.Parallel()
	e := newDeskEnv(t)
	sent := e.sent(nil)
	path := "/e/" + sent.Revision + "/approve"
	for name, h := range map[string][]string{
		"a box's page":                      {"Sec-Fetch-Site", "same-site", "Origin", "http://sev." + deskDomain},
		"another site":                      {"Sec-Fetch-Site", "cross-site", "Origin", "https://evil.example"},
		"typed":                             {"Sec-Fetch-Site", "none"},
		"no such header":                    {"Sec-Fetch-Site", ""},
		"our own origin without the header": {"Sec-Fetch-Site", "", "Origin", "https://" + deskHost},
	} {
		wantStatus(t, name, e.at("POST", path, url.Values{}, h...), http.StatusForbidden)
	}
	for _, method := range []string{"PUT", "DELETE", "PATCH", "OPTIONS"} {
		if a := e.at(method, path, nil); a.Code < 400 {
			t.Errorf("%s answers %d", method, a.Code)
		}
	}
	for _, p := range []string{path, "/e/" + sent.Revision + "/dress", "/n/moss-garden/remove", "/sign-out", "/test-mail"} {
		if a := e.at("GET", p, nil); a.Code < 400 {
			t.Errorf("GET %s answers %d", p, a.Code)
		}
	}
	if es := e.mine("ctk_ada"); es[0].State != store.EntryWaiting {
		t.Errorf("the entry is %s", es[0].State)
	}
}

// TestDeskReach: the desk's host has the desk alone. The API, the site, the messenger and the tools are
// absent there, and a gateway that takes no entries has no desk.
func TestDeskReach(t *testing.T) {
	t.Parallel()
	e := newDeskEnv(t)
	for _, p := range []string{"/api/boxes", "/api/keys", "/api/site", "/api/showcase/mine", "/v1/models", "/v1/chat/completions", "/mcp", "/dashboard", "/messenger", "/_/status", "/showcase", "/install.sh",
		"/dl/SHA256SUMS", "/agent/connect", "/internal/tls-ask", "/entries.json", "/home.js", "/common.js", "/style.css", "/desk.html", "/img/../index.html"} {
		for _, method := range []string{"GET", "POST"} {
			a := e.at(method, p, nil)
			if a.Code != http.StatusNotFound && a.Code != http.StatusMethodNotAllowed {
				t.Errorf("%s %s answers %d on the desk's host", method, p, a.Code)
			}
		}
	}
	for p, ctype := range map[string]string{"/desk.css": "text/css; charset=utf-8", "/desk.js": "text/javascript; charset=utf-8", "/showcase.css": "text/css; charset=utf-8", "/img/logo.webp": "image/webp", "/fonts/PixelifyCT.ttf": "font/ttf"} {
		if a := e.at("GET", p, nil); a.Code != http.StatusOK || a.Header().Get("Content-Type") != ctype {
			t.Errorf("%s: %d %s", p, a.Code, a.Header().Get("Content-Type"))
		}
	}
	for _, p := range []string{"/desk.css", "/desk.js"} {
		if r := e.do("GET", p, nil); r.status != http.StatusNotFound {
			t.Errorf("the site serves %s: %d", p, r.status)
		}
	}

	ask := func() int {
		r, err := http.Get(e.internal.URL + "/internal/tls-ask?domain=" + deskHost) //nolint:noctx // the test's own server
		if err != nil {
			t.Fatal(err)
		}
		_ = r.Body.Close()
		return r.StatusCode
	}
	if got := ask(); got != http.StatusOK {
		t.Errorf("the certificate is refused: %d", got)
	}
	e.gw.ShowcaseEntries = false
	if got := ask(); got != http.StatusNotFound {
		t.Errorf("a gateway without a desk asks for its certificate: %d", got)
	}
	if a := e.at("GET", "/", nil); strings.Contains(a.page, "passkey") || a.Code == http.StatusOK && strings.Contains(a.page, "desk") {
		t.Errorf("a gateway without a desk answers %d %.200s", a.Code, a.page)
	}
}

// TestDeskHeaders: the pages stay out of caches, of other pages' frames and of search, and run no script but
// the desk's own.
func TestDeskHeaders(t *testing.T) {
	t.Parallel()
	e := newDeskEnv(t)
	sent := e.sent(nil)
	for path, frame := range map[string]string{"/": "'none'", "/e/" + sent.Revision: "'none'", "/register": "'none'", "/e/" + sent.Revision + "/view/phone": "'self'", "/e/" + sent.Revision + "/view/page": "'self'", "/e/" + sent.Revision + "/view/premiere": "'self'"} {
		h := e.at("GET", path, nil).Header()
		for name, want := range map[string]string{"Cache-Control": "no-store", "Referrer-Policy": "no-referrer", "X-Robots-Tag": "noindex, nofollow", "X-Content-Type-Options": "nosniff", "Cross-Origin-Opener-Policy": "same-origin"} {
			if got := h.Get(name); got != want {
				t.Errorf("%s: %s is %q, want %q", path, name, got, want)
			}
		}
		csp := h.Get("Content-Security-Policy")
		if !strings.HasPrefix(csp, "default-src 'none'; ") || !strings.Contains(csp, "frame-ancestors "+frame) || strings.Contains(csp, "unsafe") || strings.Contains(csp, "http") {
			t.Errorf("%s: the policy is %q", path, csp)
		}
		if frame == "'self'" && !strings.Contains(csp, "script-src 'none'") {
			t.Errorf("%s: a frame may run scripts: %q", path, csp)
		}
	}
}

// TestDeskDecides walks one entry from the mail's link to the shelf and back: looked at, dressed, approved,
// undone, put in front and taken down, all on the desk.
func TestDeskDecides(t *testing.T) {
	t.Parallel()
	e := newDeskEnv(t)
	sent := e.sent(nil)
	path := "/e/" + sent.Revision
	wantStatus(t, "the first page", e.at("GET", "/", nil), http.StatusOK, "1 waits", "Moss Garden", path)
	a := e.at("GET", path, nil)
	wantStatus(t, "the entry", a, http.StatusOK, "Moss Garden", "From ", "Ada", "https://moss.example.org/play", "It costs money", "Claimed, so look for the calls", "Claims community computers. <a href=\"#strip\">Check</a>", "One evening.", "New game", "Community Rules", `href="https://moss.example.org/play" target="_blank" rel="noopener noreferrer nofollow"`)
	form := formValues(t, a.page)
	if form.Get("side") != "11" || form.Get("place") != "top" || form.Get("closer") != "100" || form.Has("pool") {
		t.Errorf("the form begins with %v", form)
	}

	// The pictures and the frames show the values in the address, and nothing is kept until the press.
	q := "?letters=gold&place=foot&side=40&closer=130&x=20&y=80"
	for _, p := range []string{"/box", "/box" + q, "/picture"} {
		r := e.at("GET", path+p, nil)
		if size, _, err := image.DecodeConfig(bytes.NewReader(r.Body.Bytes())); err != nil || size.Width != 720 || size.Height != 960 {
			t.Errorf("%s: %v, %v", p, size, err)
		}
	}
	if x, y := e.at("GET", path+"/box", nil), e.at("GET", path+"/box"+q, nil); bytes.Equal(x.Body.Bytes(), y.Body.Bytes()) {
		t.Error("the box is the same with other values")
	}
	for _, view := range []string{"phone", "laptop", "page"} {
		wantStatus(t, "the frame "+view, e.at("GET", path+"/view/"+view+q, nil), http.StatusOK, path+"/box?closer=130&letters=gold&place=foot&side=40&x=20&y=80", `data-side="40"`, "Moss Garden")
		if strings.Contains(e.at("GET", path+"/view/"+view+q, nil).page, "<script") {
			t.Errorf("the frame %s has a script", view)
		}
	}
	for _, bad := range []string{"?side=99", "?letters=comic", "?closer=5", "?side=x"} {
		wantStatus(t, "odd values "+bad, e.at("GET", path+"/box"+bad, nil), http.StatusBadRequest)
	}
	wantStatus(t, "a view that there is not", e.at("GET", path+"/view/watch", nil), http.StatusNotFound)

	form.Set("letters", "gold")
	form.Set("side", "40")
	form.Set("pool", "1")
	goes(t, "the approval", e.at("POST", path+"/approve", form), "/n/moss-garden")
	live := e.live()
	if len(live) != 1 || !live[0].Pool || !strings.Contains(live[0].Cover, sent.Revision+".") {
		t.Fatalf("the shelf: %+v", live)
	}
	if got := e.mustAdmin("showcase-dress", "moss-garden"); !strings.Contains(got, "gold at the top, side 40") {
		t.Errorf("the box is dressed as %q", got)
	}
	a = e.at("GET", "/n/moss-garden", nil)
	wantStatus(t, "the live entry", a, http.StatusOK, "Approved.", "Undo", "for 30 more minutes", "https://"+deskDomain+"/showcase/moss-garden", "Vancouver Pixels", "All decided")
	goes(t, "the version's own address once it is live", e.at("GET", path, nil), "/n/moss-garden")

	goes(t, "put in front", e.at("POST", "/n/moss-garden/front", url.Values{"days": {"7"}, "big": {"1"}}), "/n/moss-garden")
	wantStatus(t, "in front", e.at("GET", "/n/moss-garden", nil), http.StatusOK, "It stands in front", "as the big box of the landing page")
	goes(t, "no longer in front", e.at("POST", "/n/moss-garden/unfront", nil), "/n/moss-garden")
	goes(t, "dressed again", e.at("POST", "/n/moss-garden/dress", url.Values{"revision": {sent.Revision}, "letters": {"none"}, "place": {"top"}, "side": {"3"}, "closer": {"100"}, "x": {"50"}, "y": {"50"}}), "/n/moss-garden")
	if got := e.mustAdmin("showcase-dress", "moss-garden"); !strings.Contains(got, "no letters, side 3, the whole picture") {
		t.Errorf("dressed again as %q", got)
	}
	wantStatus(t, "an odd dress", e.at("POST", "/n/moss-garden/dress", url.Values{"revision": {sent.Revision}, "letters": {"none"}, "side": {"300"}}), http.StatusBadRequest)

	goes(t, "taken down", e.at("POST", "/n/moss-garden/remove", nil), path)
	wantStatus(t, "after it", e.at("GET", path, nil), http.StatusOK, "Taken down", "Undo", "Forget it now")
	wantEntries(t, "the shelf after it", e.live(), "")
	goes(t, "undone", e.takeBack(path, "undo"), "/n/moss-garden")
	wantEntries(t, "the shelf after Undo", e.live(), "moss-garden Moss Garden")

	acts := e.mustAdmin("desk-log")
	for _, want := range []string{"  live  passkey 1\n", "  in front  passkey 1\n", "  removed  passkey 1\n", "  undo of removed  passkey 1\n"} {
		if !strings.Contains(acts, want) {
			t.Errorf("the log lacks %q:\n%s", want, acts)
		}
	}
}

// formValues are the values that the form for the box holds in a page.
func formValues(t *testing.T, page string) url.Values {
	t.Helper()
	v := url.Values{}
	for _, m := range regexp.MustCompile(`<input ([^>]*)>`).FindAllStringSubmatch(page, -1) {
		at := func(name string) string {
			if x := regexp.MustCompile(` ?\b` + name + `="([^"]*)"`).FindStringSubmatch(m[1]); x != nil {
				return x[1]
			}
			return ""
		}
		if name, kind := at("name"), at("type"); name != "" && (kind == "range" || strings.HasSuffix(m[1], " checked")) {
			v.Set(name, at("value"))
		}
	}
	return v
}

// TestDeskAsksAndDeclines: the maker reads the steward's words, which have a limit, and Undo and Forget
// follow.
func TestDeskAsksAndDeclines(t *testing.T) {
	t.Parallel()
	e := newDeskEnv(t)
	sent := e.sent(nil)
	path := "/e/" + sent.Revision
	wantStatus(t, "the page to ask on", e.at("GET", path+"/ask", nil), http.StatusOK, "Ask for a change", "What the maker reads")
	for name, reason := range map[string]string{"no words": " \u200b", "too many": strings.Repeat("é", 501)} {
		wantStatus(t, name, e.at("POST", path+"/ask", url.Values{"reason": {reason}}), http.StatusBadRequest, "What the maker reads")
	}
	goes(t, "an ask", e.at("POST", path+"/ask", url.Values{"reason": {"Louder,\r\nplease."}}), path)
	if es := e.mine("ctk_ada"); es[0].State != store.EntryAsk || es[0].Reason != "Louder, please." {
		t.Errorf("the maker sees %+v", es[0])
	}
	wantStatus(t, "after it", e.at("GET", path, nil), http.StatusOK, "Sent back", "Louder, please.", "Undo")
	goes(t, "undone", e.takeBack(path, "undo"), path)
	goes(t, "a decline", e.at("POST", path+"/decline", url.Values{"reason": {"<b>No</b>"}}), path)
	wantStatus(t, "after the decline", e.at("GET", path, nil), http.StatusOK, "Declined", "<b>No</b>", "Undo", "Forget it now")
	if raw := e.at("GET", path, nil).Body.String(); strings.Contains(raw, "<b>No</b>") {
		t.Error("the reason stands on the page as markup")
	}
	goes(t, "forgotten", e.takeBack(path, "forget"), path)
	if a := e.at("GET", path, nil); strings.Contains(a.page, "Undo") {
		t.Error("Undo stays after Forget it now")
	}
	wantStatus(t, "an undo that is over", e.at("POST", "/n/moss-garden/undo", nil), http.StatusConflict, "cannot be taken back")
	wantStatus(t, "a decision on what was declined", e.at("POST", path+"/approve", formValues(t, "")), http.StatusConflict)
	wantStatus(t, "a version that there is not", e.at("GET", "/e/rev_none", nil), http.StatusNotFound)
	wantStatus(t, "an entry that there is not", e.at("GET", "/n/none", nil), http.StatusNotFound)
	wantStatus(t, "a removal of none", e.at("POST", "/n/none/remove", nil), http.StatusNotFound)
}

// TestDeskNewerVersion: a press on a version that its maker replaced decides nothing, and the desk shows the
// one that waits.
func TestDeskNewerVersion(t *testing.T) {
	t.Parallel()
	e := newDeskEnv(t)
	old := e.sent(nil)
	form := formValues(t, e.at("GET", "/e/"+old.Revision, nil).page)
	next := e.change("ctk_ada", "moss-garden", map[string]any{"title": "Moss Two"})
	goes(t, "the approval of the old one", e.at("POST", "/e/"+old.Revision+"/approve", form), "/e/"+next.Revision+"?newer=1")
	goes(t, "a decline of the old one", e.at("POST", "/e/"+old.Revision+"/decline", url.Values{"reason": {"no"}}), "/e/"+next.Revision+"?newer=1")
	goes(t, "the mail's link to the old one", e.at("GET", "/e/"+old.Revision, nil), "/e/"+next.Revision+"?newer=1")
	wantStatus(t, "the new one", e.at("GET", "/e/"+next.Revision+"?newer=1", nil), http.StatusOK, "Moss Two", "This is a newer version.")
	wantEntries(t, "the shelf", e.live(), "")

	// A change to a live entry shows what is new, beside what stands.
	e.mustAdmin("showcase-approve", next.Revision, "--pool")
	change := e.change("ctk_ada", "moss-garden", map[string]any{"title": "Moss Two", "address": "https://new.example.org/", "paid": false})
	a := e.at("GET", "/e/"+change.Revision, nil)
	wantStatus(t, "a change", a, http.StatusOK, "A change", "What is new", "https://moss.example.org/play", "https://new.example.org/", "the address is new", "unless you give it again")
	if strings.Contains(a.page, ">Title</th>") {
		t.Error("the page lists a field that stayed the same")
	}
	same := e.change("ctk_ada", "moss-garden", map[string]any{"title": "Moss Two", "line": "More."})
	wantStatus(t, "a change at the same address", e.at("GET", "/e/"+same.Revision, nil), http.StatusOK, "It keeps the lime strip")
}

// TestDeskFullFront: three stand in front, and the desk says so.
func TestDeskFullFront(t *testing.T) {
	t.Parallel()
	e := newDeskEnv(t)
	for _, title := range []string{"One Box", "Two Box", "Red Box", "Blue Box"} {
		sent := e.send(e.maker(title[:3]), map[string]any{"title": title})
		e.decide(sent.Revision, store.EntryLive, "", false)
	}
	for _, n := range []string{"one-box", "two-box", "red-box"} {
		goes(t, n, e.at("POST", "/n/"+n+"/front", url.Values{"days": {"0"}}), "/n/"+n)
	}
	wantStatus(t, "a fourth", e.at("POST", "/n/blue-box/front", url.Values{"days": {"14"}}), http.StatusConflict, "Three stand in front already")
	wantStatus(t, "its page", e.at("GET", "/n/blue-box", nil), http.StatusOK, "Three stand in front already")
	wantStatus(t, "odd days", e.at("POST", "/n/blue-box/front", url.Values{"days": {"-3"}}), http.StatusBadRequest)
	wantStatus(t, "the first page", e.at("GET", "/", nil), http.StatusOK, "In front")
}

// TestDeskMakersWordsAreText: what a maker typed stands on the desk as text.
func TestDeskMakersWordsAreText(t *testing.T) {
	t.Parallel()
	e := newDeskEnv(t)
	sent := e.sent(map[string]any{"title": `<script>alert(1)</script>`, "name": "odd", "by": `"><img src=x>`, "line": `</p><form action="/n/odd/remove">`, "made": "</details><b>x</b>"})
	for _, p := range []string{"/", "/e/" + sent.Revision, "/e/" + sent.Revision + "/view/phone", "/e/" + sent.Revision + "/view/page", "/e/" + sent.Revision + "/view/premiere"} {
		raw := e.at("GET", p, nil).Body.String()
		for _, bad := range []string{"<script>alert", "<img src=x>", "</p><form action", "</details><b>"} {
			if strings.Contains(raw, bad) {
				t.Errorf("%s: a maker's %q is markup", p, bad)
			}
		}
	}
}

// TestDeskPasskeyRoutes: the ways to a challenge are open to all, take a few tries a minute, and a code that
// is wrong registers nothing and leaves the steward's code as it is.
func TestDeskPasskeyRoutes(t *testing.T) {
	t.Parallel()
	e := newDeskEnv(t)
	e.cookie = ""
	post := func(path, body string, header ...string) deskAnswer {
		t.Helper()
		r := httptest.NewRequestWithContext(t.Context(), "POST", path, strings.NewReader(body))
		r.Host, r.RemoteAddr = deskHost, "127.0.0.1:1"
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		for i := 0; i < len(header); i += 2 {
			r.Header.Set(header[i], header[i+1])
		}
		w := httptest.NewRecorder()
		e.gw.ServeHTTP(w, r)
		return deskAnswer{w, w.Body.String()}
	}
	start := post("/sign-in/start", "{}")
	wantStatus(t, "a sign-in", start, http.StatusOK, `"challenge"`, `"userVerification":"required"`, `"rpId":"`+deskHost+`"`)
	cookies := start.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Name != deskTryCookie || !cookies[0].HttpOnly || !cookies[0].Secure || cookies[0].SameSite != http.SameSiteStrictMode {
		t.Fatalf("the cookie of a try: %+v", cookies)
	}
	wantStatus(t, "an answer that is none", post("/sign-in/finish", "{}", "Cookie", cookies[0].Name+"="+cookies[0].Value), http.StatusForbidden)
	wantStatus(t, "the same try again", post("/sign-in/finish", "{}", "Cookie", cookies[0].Name+"="+cookies[0].Value), http.StatusForbidden, "begin again")
	wantStatus(t, "from a box's page", post("/sign-in/start", "{}", "Sec-Fetch-Site", "same-site"), http.StatusForbidden)
	wantStatus(t, "a wrong code", post("/register/start", `{"code":"AAAA-AAAA"}`), http.StatusForbidden, "code")

	code := e.mustAdmin("desk-code", "Sev's", "phone")
	m := regexp.MustCompile(`(?m)^([0-9A-Z]{4}-[0-9A-Z]{4})$`).FindString(code)
	if m == "" {
		t.Fatalf("desk-code prints %q", code)
	}
	wantStatus(t, "the code in small letters", post("/register/start", `{"code":" `+strings.ToLower(m)+`"}`), http.StatusOK, `"challenge"`, `"residentKey":"required"`, `"attestation":"none"`)
	for range 9 { // a stranger's tries cost the stranger alone
		post("/register/start", `{"code":"AAAA-AAAA"}`, "X-Forwarded-For", "203.0.113.200")
	}
	wantStatus(t, "the code after nine wrong ones of a stranger", post("/register/start", `{"code":"`+m+`"}`), http.StatusOK)
	last := deskAnswer{}
	for range deskTriesPerMinute + 1 {
		last = post("/sign-in/start", "{}", "X-Forwarded-For", "203.0.113.201")
	}
	wantStatus(t, "one try too many", last, http.StatusTooManyRequests)
	e.clock.Advance(10*time.Minute - time.Second)
	wantStatus(t, "the code a second before its end", post("/register/start", `{"code":"`+m+`"}`), http.StatusOK)
	e.clock.Advance(time.Second)
	wantStatus(t, "the code after ten minutes", post("/register/start", `{"code":"`+m+`"}`), http.StatusForbidden, "older than 10 minutes")
	if keys := e.mustAdmin("desk-passkeys"); !strings.Contains(keys, "1  Sev's phone  registered ") || strings.Count(keys, "\n") != 1 {
		t.Errorf("the passkeys: %q", keys)
	}
}

// TestDeskCommands: the terminal lists the passkeys, ends one with its sessions, and closes the desk.
func TestDeskCommands(t *testing.T) {
	t.Parallel()
	e := newDeskEnv(t)
	first := e.cookie
	second := e.session("the laptop")
	open := func(cookie string) bool {
		e.cookie = cookie
		return e.at("GET", "/", nil).Code == http.StatusOK
	}
	if !open(first) || !open(second) {
		t.Fatal("a session does not open the desk")
	}
	wantText(t, "a passkey removed", e.mustAdmin("desk-passkey-remove", "1"), "passkey 1 opens the desk no more, and its sessions are over\n")
	if open(first) || !open(second) {
		t.Error("the removal ended the wrong session")
	}
	wantText(t, "the desk closed", e.mustAdmin("desk-close"), "the desk is closed: 1 session ended; the passkeys stay\n")
	if open(second) {
		t.Error("desk-close left a session")
	}
	e.wantAdminError("no passkey 1", "desk-passkey-remove", "1")
	e.wantAdminError("desk-passkey-remove takes the number", "desk-passkey-remove", "x")
	e.wantAdminError("desk-code needs a LABEL", "desk-code")
	wantText(t, "none left", e.mustAdmin("desk-passkey-remove", "2"), "passkey 2 opens the desk no more, and its sessions are over\n")
	wantText(t, "an empty list", e.mustAdmin("desk-passkeys"), "no passkey opens the desk: make a code with desk-code LABEL\n")
}

// TestDeskSignOut: closing the desk ends the session at the server too.
func TestDeskSignOut(t *testing.T) {
	t.Parallel()
	e := newDeskEnv(t)
	a := e.at("POST", "/sign-out", nil)
	goes(t, "sign out", a, "/")
	if c := a.Result().Cookies(); len(c) != 1 || c[0].MaxAge >= 0 {
		t.Errorf("the cookie stays: %+v", c)
	}
	wantStatus(t, "after it", e.at("GET", "/", nil), http.StatusUnauthorized)
}

// TestDeskLogsNoWords: the journal gets a version's REVISION and the passkey's number, and no word of a maker
// or the steward.
//
// Serial: it reads the log, which the whole process shares.
func TestDeskLogsNoWords(t *testing.T) {
	var logged lockedLog
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	e := newDeskEnv(t)
	sent := e.sent(nil)
	path := "/e/" + sent.Revision
	e.at("POST", path+"/ask", url.Values{"reason": {"Secret words"}})
	e.takeBack(path, "undo")
	e.at("POST", path+"/approve", formValues(t, e.at("GET", path, nil).page))
	e.at("POST", "/n/moss-garden/front", url.Values{"days": {"7"}})
	text := string(logged.bytes())
	if !strings.Contains(text, "showcase entry "+sent.Revision+": ask (desk passkey 1)") || !strings.Contains(text, "showcase entry "+sent.Revision+": live (desk passkey 1)") {
		t.Errorf("the journal: %s", text)
	}
	for _, bad := range []string{"Secret", "moss", "Moss", "Ada", "198.51.100.4", e.cookie, "session of"} {
		if strings.Contains(text, bad) {
			t.Errorf("the journal holds %q: %s", bad, text)
		}
	}
}

// TestDeskTestMail: the button makes one mail in the folder, and the first page says how the mails stand.
func TestDeskTestMail(t *testing.T) {
	t.Parallel()
	e := newDeskEnv(t)
	wantStatus(t, "without a folder", e.at("GET", "/", nil), http.StatusOK, "They are off")
	wantStatus(t, "a test without a folder", e.at("POST", "/test-mail", nil), http.StatusConflict, "no folder")
	if err := os.Mkdir(filepath.Join(e.mails, "out"), 0o700); err != nil {
		t.Fatal(err)
	}
	goes(t, "a test mail", e.at("POST", "/test-mail", nil), "/?test=1#mails")
	wantStatus(t, "after it", e.at("GET", "/?test=1", nil), http.StatusOK, "The test mail is on its way", "One waits")
	files, err := os.ReadDir(filepath.Join(e.mails, "out"))
	if err != nil || len(files) != 1 {
		t.Fatalf("the folder: %v, %v", files, err)
	}
	for range 5 {
		e.at("POST", "/test-mail", nil)
	}
	if a := e.at("POST", "/test-mail", nil); a.Code != http.StatusTooManyRequests {
		t.Errorf("a seventh test mail: %d", a.Code)
	}
}

// TestDeskJSONErrors: an answer to the script is JSON.
func TestDeskJSONErrors(t *testing.T) {
	t.Parallel()
	e := newDeskEnv(t)
	a := e.at("POST", "/sign-in/start", url.Values{"x": {"y"}})
	var v struct{ Error struct{ Message string } }
	if err := json.Unmarshal(a.Body.Bytes(), &v); err != nil || v.Error.Message == "" || !slices.Contains([]int{400, 415}, a.Code) {
		t.Errorf("%d %s", a.Code, a.page)
	}
}
