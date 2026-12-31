package gateway

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/past5/communitytokens.org/internal/passkey"
	"github.com/past5/communitytokens.org/internal/preview"
	"github.com/past5/communitytokens.org/internal/store"
	"github.com/past5/communitytokens.org/web"
)

// The steward's desk (ADR 0090): the pages at steward.<domain> on which the steward looks at what makers
// sent, dresses its box, decides, and puts it in front, from a phone or any other device. A passkey opens it.
// It is a host of its own, so it is an origin of its own: the site's pages, its API and the boxes' pages have
// no reach there, and none of them is served there.

const (
	deskSessionTime    = 30 * 24 * time.Hour // since the last use
	deskSessionStep    = 24 * time.Hour      // a session in use is written anew this often at most
	deskCodeTime       = 10 * time.Minute
	deskCodeLen        = 8  // 40 bits: ten thousand guesses a second for those ten minutes find one in 180,000 codes
	deskTriesPerMinute = 20 // to sign in or register, for a client address
	testMailsPerHour   = 6
	maxDeskForm        = 16 << 10

	deskCookie    = "__Host-desk"
	deskTryCookie = "__Host-desk-try" // the ceremony under way

	rulesPath = "/security#community-rules"
)

// deskStore is all that the desk reaches of the database: the showcase, its own tables, and a new invite.
type deskStore interface {
	stewardStore
	DeskCode(ctx context.Context, hash string, now time.Time) (string, error)
	AddDeskPasskey(ctx context.Context, code string, k store.DeskPasskey, now time.Time) (int64, error)
	DeskPasskeys(ctx context.Context) ([]store.DeskPasskey, error)
	OpenDesk(ctx context.Context, k store.DeskPasskey, session string, now, until time.Time) error
	InsertInvite(ctx context.Context, code, note string) error
	DeskSession(ctx context.Context, hash string, now time.Time) (passkey int64, until time.Time, err error)
	KeepDeskSession(ctx context.Context, hash string, now, until time.Time) error
	CloseDesk(ctx context.Context, hash string) error
}

// desk serves the steward's host.
type desk struct {
	st    deskStore
	now   func() time.Time
	press *coverPress
	drawn *drawnShelf
	files http.Handler // the site, of which the desk serves pictures, fonts and style sheets
	site  string       // the site's address, for the links that lead there
	mails mailbox
	door  *passkey.Door
	mux   *http.ServeMux
	cross *http.CrossOriginProtection
	tries *rateWindow
	tests *rateWindow
	addr  func(*http.Request) string // whose tries count together (Gateway.clientNetwork)
	// refused counts the tries that a passkey or a code did not pass, for the journal's line each hour.
	refused atomic.Int64
}

// deskHolder makes the desk when its host is first asked for, since the site's address is set after
// NewGateway.
type deskHolder struct {
	once sync.Once
	desk atomic.Pointer[desk]
}

// made is the desk, or nil while nobody has asked for it.
func (h *deskHolder) made() *desk { return h.desk.Load() }

// hostOf is the host that a request names, in lower case and without a port.
func hostOf(r *http.Request) string {
	host := strings.ToLower(r.Host)
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	return strings.TrimSuffix(host, ".")
}

func (g *Gateway) deskHost() string { return "steward." + g.proxy.Domain }

// isDesk reports whether r is for the steward's desk, which stands where entries are taken.
func (g *Gateway) isDesk(r *http.Request) bool {
	return g.ShowcaseEntries && hostOf(r) == g.deskHost()
}

func (g *Gateway) theDesk() *desk {
	g.steward.once.Do(func() {
		press := g.drawn.press
		if press == nil {
			press = coverDesk
		}
		door, err := passkey.New(g.deskHost(), g.hostURL(g.deskHost()), g.now)
		if err != nil {
			panic(err) // the domain is one that serve took
		}
		d := &desk{st: g.st, now: g.now, press: press, drawn: &g.drawn, files: g.Site, site: g.baseURL(), mails: mailbox{g.AlertDir}, door: door,
			mux: http.NewServeMux(), cross: http.NewCrossOriginProtection(), tries: newRateWindow(time.Minute), tests: newRateWindow(time.Hour), addr: g.clientNetwork}
		d.routes()
		g.steward.desk.Store(d)
	})
	return g.steward.made()
}

func (d *desk) routes() {
	m := d.mux
	m.HandleFunc("POST /sign-in/start", d.signInStart)
	m.HandleFunc("POST /sign-in/finish", d.signInFinish)
	m.HandleFunc("POST /register/start", d.registerStart)
	m.HandleFunc("POST /register/finish", d.registerFinish)
	m.HandleFunc("GET /register", func(w http.ResponseWriter, _ *http.Request) {
		page(w, http.StatusOK, web.DeskPage("door", web.DeskDoor{DeskFrame: web.DeskFrame{Title: "A new passkey"}, Register: true}))
	})
	for pattern, do := range map[string]func(w http.ResponseWriter, r *http.Request, s steward){
		"GET /{$}":                      d.home,
		"GET /sign-in":                  func(w http.ResponseWriter, r *http.Request, _ steward) { http.Redirect(w, r, "/", http.StatusSeeOther) },
		"GET /e/{revision}":             d.entry,
		"GET /e/{revision}/picture":     d.picture,
		"GET /e/{revision}/box":         d.box,
		"GET /e/{revision}/view/{view}": d.view,
		"GET /e/{revision}/ask":         d.reasonPage,
		"GET /e/{revision}/decline":     d.reasonPage,
		"POST /e/{revision}/approve":    d.approve,
		"POST /e/{revision}/ask":        d.reasoned,
		"POST /e/{revision}/decline":    d.reasoned,
		"GET /n/{name}":                 d.live,
		"POST /n/{name}/dress":          d.dressLive,
		"POST /n/{name}/front":          d.front,
		"POST /n/{name}/unfront":        d.unfront,
		"POST /n/{name}/premiere-end":   d.endPremiere,
		"POST /n/{name}/remove":         d.remove,
		"POST /n/{name}/undo":           d.undo,
		"POST /n/{name}/forget":         d.forget,
		"GET /invite":                   d.invitePage,
		"POST /invite":                  d.makeInvite,
		"POST /test-mail":               d.testMail,
		"POST /sign-out":                d.signOut,
		"GET /":                         d.nowhere,
	} {
		m.HandleFunc(pattern, d.open(do))
	}
}

// ServeHTTP answers on the desk's host. Whoever has no session gets the same page at every address but those
// of the passkey and the files.
func (d *desk) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Robots-Tag", "noindex, nofollow")
	h.Set("Cross-Origin-Opener-Policy", "same-origin")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Security-Policy", deskPolicy("'self'", "'none'"))
	if body, ctype, ok := web.DeskFile(r.URL.Path); ok && r.Method == http.MethodGet {
		h.Set("Content-Type", ctype)
		h.Set("Cache-Control", "no-cache")
		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(body))
		return
	}
	if p := r.URL.Path; strings.HasPrefix(p, "/img/") || strings.HasPrefix(p, "/fonts/") || web.DeskShares(p) {
		if d.files == nil {
			http.NotFound(w, r)
			return
		}
		d.files.ServeHTTP(w, r)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		// A box's page is on the same site, so its presses would carry the cookie: the browser's word for
		// where a press comes from has to be this very origin. A browser that says nothing is refused.
		if d.cross.Check(r) != nil || r.Header.Get("Sec-Fetch-Site") != "same-origin" {
			http.Error(w, "a press counts when it comes from the desk's own page, in a browser that says so", http.StatusForbidden)
			return
		}
	}
	d.mux.ServeHTTP(w, r)
}

// deskPolicy is the Content-Security-Policy of the desk's pages: everything from the desk itself.
func deskPolicy(scripts, framedBy string) string {
	return "default-src 'none'; script-src " + scripts + "; style-src 'self'; img-src 'self'; font-src 'self'; connect-src 'self'; frame-src 'self'; form-action 'self'; base-uri 'none'; frame-ancestors " + framedBy
}

func page(w http.ResponseWriter, status int, body []byte) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(body) //nolint:gosec // G705: html/template wrote and escaped the page (web/desk.go)
}

// open lets a request through that has a session, and shows the closed door to any other.
func (d *desk) open(do func(w http.ResponseWriter, r *http.Request, s steward)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, err := d.session(w, r)
		if errors.Is(err, store.ErrNoRows) {
			if r.Method == http.MethodPost { // the page that the press came from, since the browser loads it again after the passkey
				http.Redirect(w, r, path.Dir(r.URL.Path), http.StatusSeeOther) //nolint:gosec // G710: the routes begin with /e/, /n/, or have one part, so it stays on this host
				return
			}
			page(w, http.StatusUnauthorized, web.DeskPage("door", web.DeskDoor{DeskFrame: web.DeskFrame{Title: "Closed"}}))
			return
		}
		if err != nil {
			d.broken(w, err)
			return
		}
		if r.Method == http.MethodPost {
			r.Body = http.MaxBytesReader(w, r.Body, maxDeskForm)
			if err := r.ParseForm(); err != nil {
				http.Error(w, "the form could not be read", http.StatusBadRequest)
				return
			}
		}
		do(w, r.WithContext(context.WithoutCancel(r.Context())), steward{st: d.st, now: d.now, press: d.press, passkey: id})
	}
}

// session returns the number of the passkey whose session the request carries, or ErrNoRows. A session in use
// lasts for deskSessionTime from then on, here and in the browser.
func (d *desk) session(w http.ResponseWriter, r *http.Request) (int64, error) {
	raw, err := cookieOf(r, deskCookie)
	if err != nil {
		return 0, store.ErrNoRows
	}
	ctx, hash, now := context.WithoutCancel(r.Context()), hashSecret(raw), d.now()
	id, until, err := d.st.DeskSession(ctx, hash, now)
	if err != nil {
		return 0, err
	}
	if longer := now.Add(deskSessionTime); longer.Sub(until) >= deskSessionStep {
		if err := d.st.KeepDeskSession(ctx, hash, now, longer); err != nil {
			log.Printf("desk: %v", err) // it is open for now all the same
			return id, nil
		}
		setCookie(w, deskCookie, raw, deskSessionTime, http.SameSiteLaxMode)
	}
	return id, nil
}

func cookieOf(r *http.Request, name string) (string, error) {
	c, err := r.Cookie(name)
	if err != nil || c.Value == "" {
		return "", http.ErrNoCookie
	}
	return url.QueryUnescape(c.Value)
}

func setCookie(w http.ResponseWriter, name, value string, life time.Duration, same http.SameSite) {
	age := int(life.Seconds())
	if value == "" {
		age = -1
	}
	http.SetCookie(w, &http.Cookie{Name: name, Value: value, Path: "/", MaxAge: age, Secure: true, HttpOnly: true, SameSite: same}) //nolint:gosec // G124: each caller names Lax or Strict
}

func (d *desk) broken(w http.ResponseWriter, err error) {
	log.Printf("desk: %v", err)
	page(w, http.StatusInternalServerError, web.DeskPage("word", web.DeskWord{DeskFrame: web.DeskFrame{Title: "Something is wrong"}, Head: "Something is wrong",
		Text: "The gateway could not do that now. The commands of deploy/admin.sh may still work.", Back: "/", Way: "Back to the desk"}))
}

// word answers with one sentence and a way on.
func (d *desk) word(w http.ResponseWriter, r *http.Request, status int, head, text, back, way string) {
	page(w, status, web.DeskPage("word", web.DeskWord{DeskFrame: d.frame(r.Context(), head), Head: head, Text: text, Back: back, Way: way}))
}

// frame is what stands around a page.
func (d *desk) frame(ctx context.Context, title string) web.DeskFrame {
	f := web.DeskFrame{Title: title, Open: true}
	queue, err := d.st.ShowcaseQueue(ctx)
	if err != nil {
		log.Printf("desk: %v", err)
	}
	f.Waits = len(queue)
	return f
}

// ---- The passkey ----

// tryAllowed counts a try from the request's address, and answers when it had too many.
func (d *desk) tryAllowed(w http.ResponseWriter, r *http.Request) bool {
	if d.tries.allow(d.addr(r), d.now(), deskTriesPerMinute, 0) {
		return true
	}
	w.Header().Set("Retry-After", "60")
	writeError(w, http.StatusTooManyRequests, "too many tries: wait a minute")
	return false
}

func (d *desk) records(ctx context.Context) ([]store.DeskPasskey, []string, error) {
	keys, err := d.st.DeskPasskeys(ctx)
	records := make([]string, len(keys))
	for i, k := range keys {
		records[i] = k.Credential
	}
	return keys, records, err
}

func (d *desk) signInStart(w http.ResponseWriter, r *http.Request) {
	var none struct{}
	if !d.tryAllowed(w, r) || !decodeJSON(w, r, maxDeskForm, &none) {
		return
	}
	options, id, err := d.door.BeginOpen(d.addr(r))
	if err != nil {
		internalError(w, "desk sign-in", err)
		return
	}
	setCookie(w, deskTryCookie, id, passkey.Life, http.SameSiteStrictMode)
	writeJSON(w, http.StatusOK, options)
}

// answer reads the browser's answer and the ceremony that it belongs to.
func (d *desk) answer(w http.ResponseWriter, r *http.Request) (id string, body []byte, ok bool) {
	if !d.tryAllowed(w, r) {
		return "", nil, false
	}
	id, _ = cookieOf(r, deskTryCookie) // without it no ceremony is found
	setCookie(w, deskTryCookie, "", 0, http.SameSiteStrictMode)
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
	if err != nil {
		writeError(w, http.StatusBadRequest, "the answer could not be read")
		return "", nil, false
	}
	return id, body, true
}

// refuse answers a try that did not pass. What was wrong with it goes nowhere: neither to the browser nor to
// the journal, which counts the tries.
func (d *desk) refuse(w http.ResponseWriter, err error) {
	d.refused.Add(1)
	text := passkey.ErrRefused.Error()
	if errors.Is(err, passkey.ErrCeremony) {
		text = passkey.ErrCeremony.Error()
	}
	writeError(w, http.StatusForbidden, text)
}

func (d *desk) signInFinish(w http.ResponseWriter, r *http.Request) {
	id, body, ok := d.answer(w, r)
	if !ok {
		return
	}
	ctx := context.WithoutCancel(r.Context())
	keys, records, err := d.records(ctx)
	if err != nil {
		internalError(w, "desk sign-in", err)
		return
	}
	at, record, err := d.door.FinishOpen(id, body, records)
	if err != nil {
		d.refuse(w, err)
		return
	}
	k := keys[at]
	k.Credential = record
	d.begin(ctx, w, k)
}

// begin opens a session for a passkey that passed.
func (d *desk) begin(ctx context.Context, w http.ResponseWriter, k store.DeskPasskey) {
	raw, now := randomB32(32), d.now()
	if err := d.st.OpenDesk(ctx, k, hashSecret(raw), now, now.Add(deskSessionTime)); errors.Is(err, store.ErrNoRows) {
		d.refuse(w, err) // removed since the challenge
		return
	} else if err != nil {
		internalError(w, "desk sign-in", err)
		return
	}
	log.Printf("desk: opened with passkey %d", k.ID)
	setCookie(w, deskCookie, raw, deskSessionTime, http.SameSiteLaxMode) // Lax, so that the link in a mail finds it
	writeJSON(w, http.StatusOK, map[string]bool{"open": true})
}

func (d *desk) registerStart(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Code string `json:"code"`
	}
	if !d.tryAllowed(w, r) || !decodeJSON(w, r, maxDeskForm, &req) {
		return
	}
	ctx := context.WithoutCancel(r.Context())
	code := hashSecret(normConfirm(req.Code))
	if _, err := d.st.DeskCode(ctx, code, d.now()); errors.Is(err, store.ErrNoRows) {
		d.refused.Add(1)
		writeError(w, http.StatusForbidden, "This code does not work. It may be older than 10 minutes: make another with desk-code.")
		return
	} else if err != nil {
		internalError(w, "desk registration", err)
		return
	}
	_, records, err := d.records(ctx)
	if err != nil {
		internalError(w, "desk registration", err)
		return
	}
	options, id, err := d.door.BeginRegister(d.addr(r), code, records)
	if err != nil {
		internalError(w, "desk registration", err)
		return
	}
	setCookie(w, deskTryCookie, id, passkey.Life, http.SameSiteStrictMode)
	writeJSON(w, http.StatusOK, options)
}

func (d *desk) registerFinish(w http.ResponseWriter, r *http.Request) {
	id, body, ok := d.answer(w, r)
	if !ok {
		return
	}
	ctx := context.WithoutCancel(r.Context())
	_, records, err := d.records(ctx)
	if err != nil {
		internalError(w, "desk registration", err)
		return
	}
	credential, record, code, err := d.door.FinishRegister(id, body, records)
	if err != nil {
		d.refuse(w, err)
		return
	}
	k := store.DeskPasskey{CredentialID: credential, Credential: record, CreatedAt: d.now()}
	if k.ID, err = d.st.AddDeskPasskey(ctx, code, k, d.now()); errors.Is(err, store.ErrNoRows) {
		d.refuse(w, err) // the code ended meanwhile
		return
	} else if err != nil {
		internalError(w, "desk registration", err)
		return
	}
	log.Printf("desk: passkey %d is registered", k.ID) //nolint:gosec // G706: a number that the database gave
	d.begin(ctx, w, k)
}

func (d *desk) signOut(w http.ResponseWriter, r *http.Request, _ steward) {
	raw, _ := cookieOf(r, deskCookie) // open read it already
	if err := d.st.CloseDesk(r.Context(), hashSecret(raw)); err != nil {
		d.broken(w, err)
		return
	}
	setCookie(w, deskCookie, "", 0, http.SameSiteLaxMode)
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// ---- The lists ----

// deskTime writes a time as the steward reads it, in Vancouver.
func deskTime(t, now time.Time) string {
	l, today := t.In(vancouver), dayStart(now)
	switch {
	case !t.Before(today):
		return "today at " + l.Format("15:04")
	case !t.Before(today.Add(-24 * time.Hour)):
		return "yesterday at " + l.Format("15:04")
	}
	return "on " + l.Format("2 January at 15:04")
}

func undoOn(u store.ShowcaseUndo, now time.Time) *web.DeskUndo {
	return &web.DeskUndo{At: u.At.UnixNano(), Name: u.Name, Title: u.Title, Did: undoWords(u.Act), Minutes: int((u.Until.Sub(now) + time.Minute - 1) / time.Minute), Until: u.Until.Unix()}
}

func (d *desk) home(w http.ResponseWriter, r *http.Request, s steward) {
	ctx, now := r.Context(), d.now()
	queue, err := d.st.ShowcaseQueue(ctx)
	if err != nil {
		d.broken(w, err)
		return
	}
	live, err := d.st.LiveShowcaseEntries(ctx)
	if err != nil {
		d.broken(w, err)
		return
	}
	undos, err := d.st.ShowcaseUndos(ctx, now)
	if err != nil {
		d.broken(w, err)
		return
	}
	p := web.DeskHome{DeskFrame: web.DeskFrame{Title: "The desk", Waits: len(queue), Open: true}, Mails: d.mails.state(now)}
	p.Mails.Test = r.URL.Query().Has("test")
	for _, e := range queue {
		p.Queue = append(p.Queue, web.DeskCard{Href: "/e/" + e.Revision, Picture: "/e/" + e.Revision + "/picture", Title: e.Title, By: e.By,
			Text: web.DeskName(web.KindOf(e.Kind).Spoken()) + ", sent " + deskTime(e.SentAt, now)})
	}
	for _, e := range frontsFirst(live, now) {
		p.Live = append(p.Live, web.DeskCard{Href: "/n/" + e.Name, Picture: "/e/" + e.Revision + "/box", Title: e.Title, By: e.By,
			Text: "On the shelf since " + strings.TrimPrefix(deskTime(e.DecidedAt, now), "on "), Front: e.Front.At(now)})
	}
	for _, u := range undos {
		p.Undos = append(p.Undos, *undoOn(u, now))
	}
	page(w, http.StatusOK, web.DeskPage("home", p))
}

func (d *desk) nowhere(w http.ResponseWriter, r *http.Request, _ steward) {
	d.word(w, r, http.StatusNotFound, "There is no such page", "The desk has no page at this address.", "/", "Back to the desk")
}

// ---- One version ----

// dressFields are the values of the form for a box, in the order in which an address has them.
var dressFields = []string{"closer", "letters", "place", "side", "x", "y"}

// dressIn reads the values that v has over d, and reports whether it has any.
func dressIn(v url.Values, d preview.Dress) (preview.Dress, bool, error) {
	set := map[string]string{}
	for _, f := range dressFields {
		if v.Has(f) {
			set[f] = v.Get(f)
		}
	}
	if len(set) == 0 {
		return d, false, nil
	}
	at := func(name string, or int) string {
		if s, ok := set[name]; ok {
			return s
		}
		return strconv.Itoa(or)
	}
	set["at"] = at("x", d.X) + "," + at("y", d.Y)
	d, err := changeDress(d, set)
	return d, true, err
}

func dressQuery(d preview.Dress) string {
	return url.Values{"letters": {d.Letters}, "place": {d.Place}, "side": {strconv.Itoa(d.Side)}, "closer": {strconv.Itoa(d.Closer)}, "x": {strconv.Itoa(d.X)}, "y": {strconv.Itoa(d.Y)}}.Encode()
}

// found answers for a version that there is not, and for a fault.
func (d *desk) found(w http.ResponseWriter, r *http.Request, err error) bool {
	switch {
	case err == nil:
		return true
	case errors.Is(err, store.ErrNoRows):
		d.word(w, r, http.StatusNotFound, "There is no such entry", "Its maker may have taken it down, or the address is cut short.", "/", "Back to the desk")
	default:
		d.broken(w, err)
	}
	return false
}

// boxes reads the version that a request for a picture or a frame is about, with the dress in its address.
func (d *desk) boxes(w http.ResponseWriter, r *http.Request, s steward) (store.ShowcaseEntry, preview.Dress, bool) {
	e, err := d.st.ShowcaseEntryAt(r.Context(), r.PathValue("revision"))
	if err == nil && len(e.Cover) == 0 {
		err = store.ErrNoRows
	}
	if !d.found(w, r, err) {
		return e, preview.Dress{}, false
	}
	have, err := s.dressOf(r.Context(), e)
	if !d.found(w, r, err) {
		return e, preview.Dress{}, false
	}
	dress, _, err := dressIn(r.URL.Query(), have.Dress)
	if err != nil {
		http.Error(w, errDress.Error(), http.StatusBadRequest)
		return e, dress, false
	}
	return e, dress, true
}

// box serves the front of a version's box in the dress that the address asks for.
func (d *desk) box(w http.ResponseWriter, r *http.Request, s steward) {
	e, dress, ok := d.boxes(w, r, s)
	if !ok {
		return
	}
	pic, err := d.drawn.get("desk "+lookID(e.Revision, dress), func() ([]byte, error) {
		cover, _, err := drawBox(e, dress)
		return cover, err
	})
	switch {
	case errors.Is(err, errDrawnBusy):
		w.Header().Set("Retry-After", "2")
		http.Error(w, "the gateway is busy with other pictures", http.StatusServiceUnavailable)
	case err != nil:
		d.broken(w, err)
	default:
		servePicture(w, pic)
	}
}

func servePicture(w http.ResponseWriter, pic []byte) {
	h := w.Header()
	h.Set("Content-Type", http.DetectContentType(pic))
	h.Set("Cache-Control", "private, max-age=600")
	_, _ = w.Write(pic)
}

func (d *desk) picture(w http.ResponseWriter, r *http.Request, _ steward) {
	e, err := d.st.ShowcaseEntryAt(r.Context(), r.PathValue("revision"))
	if err == nil && len(e.Cover) == 0 {
		err = store.ErrNoRows
	}
	if d.found(w, r, err) {
		servePicture(w, e.Cover)
	}
}

// boxed is a version as the shelf would show it in that dress.
func boxed(e store.ShowcaseEntry, dress preview.Dress) web.Entry {
	out := makerEntry(e)
	out.Cover = "/e/" + e.Revision + "/box?" + dressQuery(dress)
	out.Dressed = dress.Side
	return out
}

// view serves what the frame shows: the shelf with the box on it, the entry's own page, or its premiere as it stands
// at the end of the opening, written by the templates of the showcase. It runs no script, and its links lead nowhere.
func (d *desk) view(w http.ResponseWriter, r *http.Request, s steward) {
	e, dress, ok := d.boxes(w, r, s)
	if !ok {
		return
	}
	w.Header().Set("Content-Security-Policy", deskPolicy("'none'", "'self'"))
	shown := boxed(e, dress)
	switch r.PathValue("view") {
	case "phone", "laptop":
		page(w, http.StatusOK, web.DeskShelf(shown))
	case "page":
		page(w, http.StatusOK, web.DeskEntryPage(shown))
	case "premiere":
		p := premiereOf(e, d.site)
		p.Cover = shown.Cover
		page(w, http.StatusOK, web.DeskPremierePage(p))
	default:
		http.NotFound(w, r)
	}
}

// about is what the pages of a version and of a live entry share. try has the values of a dress that the
// steward tries, and fault says that they are none.
func (d *desk) about(ctx context.Context, s steward, e store.ShowcaseEntry, try url.Values) (web.DeskEntry, error) {
	have, err := s.dressOf(ctx, e)
	if err != nil {
		return web.DeskEntry{}, err
	}
	dress, trying, err := dressIn(try, have.Dress)
	if err != nil {
		dress, trying = have.Dress, false
	}
	p := web.DeskEntry{Entry: boxed(e, dress), Revision: e.Revision, View: try.Get("view"), Query: dressQuery(dress), Trying: trying,
		Rules: d.site + rulesPath, Sent: deskTime(e.SentAt, d.now()), Address: asciiAddress(e.Address), Trailer: asciiAddress(e.Trailer), Shop: asciiAddress(e.Shop), CreatedWith: e.CreatedWith}
	if !slices.ContainsFunc(p.Views(), func(v web.DeskView) bool { return v.Name == p.View }) {
		p.View = "phone"
	}
	m, _, err := image.Decode(bytes.NewReader(e.Cover))
	if err != nil {
		return p, err
	}
	near := preview.SidesNear(m)
	if !slices.Contains(near, dress.Side) {
		near = append([]int{dress.Side}, near...)
	}
	p.Dress = web.DeskDress{Letterings: preview.Letterings(), Letters: dress.Letters, Place: dress.Place, Near: near, Side: dress.Side, Closer: dress.Closer, X: dress.X, Y: dress.Y,
		Lettered: preview.Lettered(e.Title), Chosen: have.chosen}
	for n := 1; n <= web.Sides; n++ {
		if !slices.Contains(near, n) {
			p.Dress.Rest = append(p.Dress.Rest, n)
		}
	}
	return p, nil
}

// newest returns the version of an entry that waits, or "" when none does.
func (d *desk) newest(ctx context.Context, name string) (string, error) {
	queue, err := d.st.ShowcaseQueue(ctx)
	for _, q := range queue {
		if q.Name == name {
			return q.Revision, err
		}
	}
	return "", err
}

func (d *desk) entry(w http.ResponseWriter, r *http.Request, s steward) {
	ctx := r.Context()
	e, err := d.st.ShowcaseEntryAt(ctx, r.PathValue("revision"))
	if !d.found(w, r, err) {
		return
	}
	undo, err := s.undoOf(ctx, e.Name)
	if err != nil && !errors.Is(err, store.ErrNoUndo) {
		d.broken(w, err)
		return
	}
	undoable := err == nil && undo.Revision == e.Revision
	switch e.State {
	case store.EntryLive:
		http.Redirect(w, r, "/n/"+e.Name, http.StatusSeeOther)
		return
	case store.EntryReplaced:
		if next, err := d.newest(ctx, e.Name); err != nil {
			d.broken(w, err)
			return
		} else if next != "" {
			http.Redirect(w, r, "/e/"+next+"?newer=1", http.StatusSeeOther)
			return
		}
	}
	if e.State != store.EntryWaiting && (e.State != store.EntryAsk || undoable) {
		d.after(w, r, e, undo, undoable)
		return
	}
	live, err := d.st.LiveShowcaseEntry(ctx, e.Name)
	if err != nil && !errors.Is(err, store.ErrNoRows) {
		d.broken(w, err)
		return
	}
	p, err := d.about(ctx, s, e, r.URL.Query())
	if err != nil {
		d.broken(w, err)
		return
	}
	p.DeskFrame = d.frame(ctx, e.Title)
	p.New, p.Asked, p.Newer = live.Revision == "", e.State == store.EntryAsk, r.URL.Query().Has("newer")
	p.Costs = map[bool]string{true: "It costs money, the maker says", false: "Free, the maker says"}[e.Paid]
	p.StripStays = live.Pool && live.Address == e.Address
	p.Claimed = e.ClaimsPool && !p.StripStays
	switch {
	case !e.ClaimsPool:
		p.Pool = "Not claimed"
	case web.KindOf(e.Kind).Finished():
		p.Pool = "Claimed, so look for the calls in the ledger, by the label of the maker's key. The command showcase-queue has it"
	default:
		p.Pool = "Claimed, so look for the calls"
	}
	for _, c := range entryChecks(e, live) {
		p.Checks = append(p.Checks, c.Text)
	}
	if !p.New {
		p.Changes = entryChanges(live, e)
	}
	page(w, http.StatusOK, web.DeskPage("entry", p))
}

// entryChanges are the fields in which a version differs from the live one.
func entryChanges(live, e store.ShowcaseEntry) []web.DeskChange {
	money := map[bool]string{true: "Money", false: "Free"}
	var out []web.DeskChange
	for _, c := range []web.DeskChange{{What: "Title", Was: live.Title, Now: e.Title}, {What: "Line", Was: live.Line, Now: e.Line}, {What: "By", Was: live.By, Now: e.By},
		{What: "Created with", Was: live.CreatedWith, Now: e.CreatedWith},
		{What: "Address", Was: asciiAddress(live.Address), Now: asciiAddress(e.Address)},
		{What: "Trailer", Was: asciiAddress(live.Trailer), Now: asciiAddress(e.Trailer)}, {What: "Shop", Was: asciiAddress(live.Shop), Now: asciiAddress(e.Shop)}, {What: "Costs", Was: money[live.Paid], Now: money[e.Paid]},
		{What: "Kind", Was: web.KindOf(live.Kind).Spoken(), Now: web.KindOf(e.Kind).Spoken()}, {What: "Made", Was: live.Made, Now: e.Made}} {
		if c.Was != c.Now {
			out = append(out, c)
		}
	}
	if !bytes.Equal(live.Cover, e.Cover) {
		out = append(out, web.DeskChange{What: "Picture", Was: "The one on the shelf", Now: "Another one"})
	}
	return out
}

// after shows what became of a version that takes no decision now, with Undo while there is one.
func (d *desk) after(w http.ResponseWriter, r *http.Request, e store.ShowcaseEntry, undo store.ShowcaseUndo, undoable bool) {
	p := web.DeskEntry{DeskFrame: d.frame(r.Context(), e.Title), Entry: makerEntry(e), Reason: e.Reason,
		State: map[string]string{store.EntryAsk: "Sent back", store.EntryDeclined: "Declined", store.EntryRemoved: "Taken down", store.EntryReplaced: "Replaced by its maker"}[e.State]}
	if undoable {
		p.Undo = undoOn(undo, d.now())
	}
	page(w, http.StatusOK, web.DeskPage("after", p))
}

// decided leads on after a decision that did not stand, or answers for a fault.
func (d *desk) decided(w http.ResponseWriter, r *http.Request, e store.ShowcaseEntry, err error) bool {
	switch {
	case err == nil:
		return true
	case errors.Is(err, store.ErrStale) && e.Revision != "":
		http.Redirect(w, r, "/e/"+e.Revision+"?newer=1", http.StatusSeeOther)
	case errors.Is(err, store.ErrStale):
		d.word(w, r, http.StatusConflict, "It has its answer already", "This version waits for no decision. Its page says what became of it.", "/e/"+r.PathValue("revision"), "See its page")
	case errors.Is(err, store.ErrEntryShelfFull):
		d.word(w, r, http.StatusConflict, "The shelf is full", fmt.Sprintf("It holds %d entries. Take one down first.", store.MaxLiveShowcaseEntries), "/#shelf", "See the shelf")
	case errors.Is(err, errCoverBusy):
		d.word(w, r, http.StatusServiceUnavailable, "One moment", "The gateway draws other pictures now. Press again.", "/e/"+r.PathValue("revision"), "Back to the entry")
	case errors.Is(err, errDress):
		d.word(w, r, http.StatusBadRequest, "That is no dress for a box", "The values were not among those that the form offers.", "/", "Back to the desk")
	default:
		return d.found(w, r, err)
	}
	return false
}

func (d *desk) approve(w http.ResponseWriter, r *http.Request, s steward) {
	ctx := r.Context()
	e, err := d.st.ShowcaseEntryAt(ctx, r.PathValue("revision"))
	if !d.found(w, r, err) {
		return
	}
	if e.State == store.EntryWaiting || e.State == store.EntryAsk { // the store refuses any other
		have, err := s.dressOf(ctx, e)
		if !d.found(w, r, err) {
			return
		}
		dress, _, err := dressIn(r.PostForm, have.Dress)
		if err == nil && (dress != have.Dress || !have.chosen) {
			err = s.dress(ctx, e, dress)
		}
		if err != nil && !errors.Is(err, store.ErrStale) { // a newer version came meanwhile: the decision names it
			d.decided(w, r, e, err)
			return
		}
	}
	e, err = s.decide(ctx, e.Revision, store.EntryLive, "", r.PostForm.Get("pool") == "1")
	if d.decided(w, r, e, err) {
		http.Redirect(w, r, "/n/"+e.Name, http.StatusSeeOther)
	}
}

// reasonPage is the sheet as a page of its own, for a browser without scripts.
func (d *desk) reasonPage(w http.ResponseWriter, r *http.Request, _ steward) {
	e, err := d.st.ShowcaseEntryAt(r.Context(), r.PathValue("revision"))
	if d.found(w, r, err) {
		d.reasonSheet(w, r, http.StatusOK, e, "", "")
	}
}

func (d *desk) reasonSheet(w http.ResponseWriter, r *http.Request, status int, e store.ShowcaseEntry, text, fault string) {
	what := r.URL.Path[strings.LastIndexByte(r.URL.Path, '/')+1:]
	page(w, status, web.DeskPage("reason", web.DeskReason{DeskFrame: d.frame(r.Context(), e.Title), Revision: e.Revision, Title: e.Title, What: what,
		Ready: web.DeskReady(what, makerEntry(e)), Text: text, Fault: fault}))
}

// reasoned sends a version back or declines it, with the words that its maker reads.
func (d *desk) reasoned(w http.ResponseWriter, r *http.Request, s steward) {
	e, err := d.st.ShowcaseEntryAt(r.Context(), r.PathValue("revision"))
	if !d.found(w, r, err) {
		return
	}
	reason := cleanEntryLine(r.PostForm.Get("reason"))
	if n := utf8.RuneCountInString(reason); n == 0 || n > maxEntryReason {
		fault := "Write what the maker reads."
		if n > 0 {
			fault = fmt.Sprintf("At most %d letters: these are %d.", maxEntryReason, n)
		}
		d.reasonSheet(w, r, http.StatusBadRequest, e, reason, fault)
		return
	}
	state := store.EntryAsk
	if strings.HasSuffix(r.URL.Path, "/decline") {
		state = store.EntryDeclined
	}
	next, err := s.decide(r.Context(), e.Revision, state, reason, false)
	if d.decided(w, r, next, err) {
		http.Redirect(w, r, "/e/"+e.Revision, http.StatusSeeOther)
	}
}

// ---- One live entry ----

func (d *desk) live(w http.ResponseWriter, r *http.Request, s steward) {
	ctx, now := r.Context(), d.now()
	e, err := d.st.LiveShowcaseEntry(ctx, r.PathValue("name"))
	if !d.found(w, r, err) {
		return
	}
	p, err := d.about(ctx, s, e, r.URL.Query())
	if err != nil {
		d.broken(w, err)
		return
	}
	p.DeskFrame = d.frame(ctx, e.Title)
	p.Action, p.Share, p.Sent = "/n/"+e.Name+"/dress", d.site+"/showcase/"+e.Name, strings.TrimPrefix(deskTime(e.DecidedAt, now), "on ")
	if !e.Premiere.IsZero() {
		p.Premiere = d.site + premierePath(e.Name)
	}
	p.Big = web.Entries()[0].Title
	if p.Next, err = d.newest(ctx, e.Name); err != nil {
		d.broken(w, err)
		return
	}
	if undo, err := s.undoOf(ctx, e.Name); err == nil {
		p.Undo = undoOn(undo, now)
	} else if !errors.Is(err, store.ErrNoUndo) {
		d.broken(w, err)
		return
	}
	all, err := d.st.LiveShowcaseEntries(ctx)
	if err != nil {
		d.broken(w, err)
		return
	}
	others := 0
	for _, o := range all {
		if o.Name != e.Name && o.Front.At(now) {
			others++
		}
	}
	p.Full = others >= store.MaxFront
	if e.Front.At(now) {
		p.Front = &web.DeskFront{Big: e.Front.Big}
		if !e.Front.Until.IsZero() {
			p.Front.Until = e.Front.Until.In(vancouver).Format("2 January 2006")
		}
	}
	page(w, http.StatusOK, web.DeskPage("live", p))
}

func (d *desk) dressLive(w http.ResponseWriter, r *http.Request, s steward) {
	ctx := r.Context()
	e, err := d.st.LiveShowcaseEntry(ctx, r.PathValue("name"))
	if !d.found(w, r, err) {
		return
	}
	if r.PostForm.Get("revision") != e.Revision {
		d.word(w, r, http.StatusConflict, "Another version is live now", "It was approved after this page opened. Look at it first.", "/n/"+e.Name, "See it")
		return
	}
	have, err := s.dressOf(ctx, e)
	if !d.found(w, r, err) {
		return
	}
	dress, _, err := dressIn(r.PostForm, have.Dress)
	if err == nil {
		err = s.dress(ctx, e, dress)
	}
	if d.decided(w, r, e, err) {
		http.Redirect(w, r, "/n/"+e.Name, http.StatusSeeOther)
	}
}

func (d *desk) front(w http.ResponseWriter, r *http.Request, s steward) {
	name := r.PathValue("name")
	days, err := strconv.Atoi(r.PostForm.Get("days"))
	if err != nil || days < 0 || days > 365 {
		d.word(w, r, http.StatusBadRequest, "For how long?", "Choose one of the times that the form offers.", "/n/"+name, "Back to the entry")
		return
	}
	_, err = s.front(r.Context(), name, days, r.PostForm.Get("big") == "1", r.PostForm.Get("premiere") == "1")
	if errors.Is(err, store.ErrFrontFull) {
		d.word(w, r, http.StatusConflict, "Three stand in front already", "That is as many as may. Stop one of them first.", "/#shelf", "See the shelf")
		return
	}
	d.leadTo(w, r, "/n/"+name, err)
}

func (d *desk) unfront(w http.ResponseWriter, r *http.Request, s steward) {
	name := r.PathValue("name")
	d.leadTo(w, r, "/n/"+name, s.unfront(r.Context(), name))
}

// endPremiere ends an entry's premiere. A second press finds it ended, which is what it asks for.
func (d *desk) endPremiere(w http.ResponseWriter, r *http.Request, s steward) {
	name := r.PathValue("name")
	err := s.endPremiere(r.Context(), name)
	if errors.Is(err, errNoPremiere) {
		err = nil
	}
	d.leadTo(w, r, "/n/"+name, err)
}

// leadTo goes on to a page when err is nil.
func (d *desk) leadTo(w http.ResponseWriter, r *http.Request, to string, err error) {
	if d.found(w, r, err) {
		http.Redirect(w, r, to, http.StatusSeeOther) //nolint:gosec // G710: to begins with /n/ or /e/, so it stays on this host
	}
}

func (d *desk) remove(w http.ResponseWriter, r *http.Request, s steward) {
	ctx, name := r.Context(), r.PathValue("name")
	err := s.remove(ctx, name)
	if err != nil {
		d.found(w, r, err)
		return
	}
	u, err := s.undoOf(ctx, name)
	d.leadTo(w, r, "/e/"+u.Revision, err)
}

// seen returns the decision that a press on Undo or Forget is about: the last one on the entry, when it is
// the one that the page showed. It answers for any other.
func (d *desk) seen(w http.ResponseWriter, r *http.Request, s steward) (store.ShowcaseUndo, bool) {
	u, err := s.undoOf(r.Context(), r.PathValue("name"))
	switch {
	case errors.Is(err, store.ErrNoUndo):
		d.overdue(w, r)
	case err != nil:
		d.broken(w, err)
	case r.PostForm.Get("at") != strconv.FormatInt(u.At.UnixNano(), 10):
		d.word(w, r, http.StatusConflict, "It has another answer since", "Somebody decided again after this page opened. Look at that answer first.", "/e/"+u.Revision, "See it")
	default:
		return u, true
	}
	return u, false
}

func (d *desk) undo(w http.ResponseWriter, r *http.Request, s steward) {
	if _, ok := d.seen(w, r, s); !ok {
		return
	}
	u, err := s.undo(r.Context(), r.PathValue("name"))
	switch {
	case errors.Is(err, store.ErrNoUndo):
		d.overdue(w, r)
	case errors.Is(err, store.ErrEntryShelfFull):
		d.decided(w, r, store.ShowcaseEntry{}, err)
	case u.Act == store.EntryRemoved || u.Act == "strip":
		e, lerr := d.st.LiveShowcaseEntry(r.Context(), u.Name)
		if err == nil && lerr == nil {
			http.Redirect(w, r, "/n/"+e.Name, http.StatusSeeOther)
			return
		}
		d.leadTo(w, r, "/e/"+u.Revision, err)
	default:
		d.leadTo(w, r, "/e/"+u.Revision, err)
	}
}

func (d *desk) overdue(w http.ResponseWriter, r *http.Request) {
	d.word(w, r, http.StatusConflict, "That is over", "The decision cannot be taken back now: 30 minutes have passed, or its maker sent another version. What is on the shelf can still be taken down on its page.", "/", "Back to the desk")
}

func (d *desk) forget(w http.ResponseWriter, r *http.Request, s steward) {
	u, ok := d.seen(w, r, s)
	if !ok {
		return
	}
	err := s.forget(r.Context(), r.PathValue("name"))
	if errors.Is(err, store.ErrNoUndo) {
		d.overdue(w, r)
		return
	}
	d.leadTo(w, r, "/e/"+u.Revision, err)
}

// ---- The mails ----

func (d *desk) testMail(w http.ResponseWriter, r *http.Request, _ steward) {
	now := d.now()
	if !d.mails.on() {
		d.word(w, r, http.StatusConflict, "The mails are off", "This server has no folder for them. docs/operations.md says how to set them up.", "/", "Back to the desk")
		return
	}
	if d.tests.wait("test", now, testMailsPerHour*60, testMailsPerHour) > 0 {
		d.word(w, r, http.StatusTooManyRequests, "That is enough for now", fmt.Sprintf("The desk sends %d test mails an hour.", testMailsPerHour), "/", "Back to the desk")
		return
	}
	if err := d.mails.put(mail{Name: fmt.Sprintf("test-%d", now.UnixNano()), Subject: "Community Tokens Showcase: a test mail",
		Text: "This is the test that you asked for on the steward's desk.\n\nMails like this one come when something waits for you there.\n"}); err != nil {
		d.broken(w, err)
		return
	}
	http.Redirect(w, r, "/?test=1#mails", http.StatusSeeOther)
}
