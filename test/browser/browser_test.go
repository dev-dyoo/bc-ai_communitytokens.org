// Package browser walks the landing page and the Community Compute Dashboard in headless Chrome
// against a real gateway, a real agent and a stub engine, all in this process. One tab is the
// landing page, where a producer enrolls a computer and a consumer gets a key; a second tab is the
// dashboard, as the projector shows it, where the box comes online, the consumer calls it, the
// console, throughput, stats and ledger show the call, and the box goes grey when the agent stops.
//
// It runs only with CT_BROWSER=1, since it starts Chrome:
//
//	./check.sh browser
//
// or, for one test, CT_BROWSER=1 go test -v -count=1 -run TestLandingPage ./test/browser/
//
// Screenshots of every window and step go to dist/screenshots/ at the repository root.
package browser

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	cdpbrowser "github.com/chromedp/cdproto/browser"
	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/fetch"
	cdplog "github.com/chromedp/cdproto/log"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"

	"github.com/past5/communitytokens.org/internal/agent"
	"github.com/past5/communitytokens.org/internal/gateway"
	"github.com/past5/communitytokens.org/internal/proto"
	"github.com/past5/communitytokens.org/internal/store"
	"github.com/past5/communitytokens.org/web"
)

const (
	domain       = "communitytokens.localhost"
	box          = "sevslaptop"
	model        = "qwen4:35b-a3b"
	offlineAfter = 8 * time.Second // the hub's, shortened from 45 s; above one page refresh
	refresh      = 5 * time.Second // the ledger's refresh
	live         = 2 * time.Second // the dashboard's stats, boxes and activity refresh
	firstToken   = 3500 * time.Millisecond
	donateURL    = "https://donate.stripe.com/test_ctdemo"
)

type viewport struct {
	name          string
	width, height int64
	scale         float64
	mobile        bool
}

func TestLandingPage(t *testing.T) {
	if os.Getenv("CT_BROWSER") != "1" {
		t.Skip("set CT_BROWSER=1 to run the browser test: it starts headless Chrome")
	}
	for _, vp := range []viewport{
		{name: "1920x1080", width: 1920, height: 1080, scale: 1},
		{name: "390x844", width: 390, height: 844, scale: 2, mobile: true},
	} {
		t.Run(vp.name, func(t *testing.T) { walk(t, vp) })
	}
}

// site is a gateway on the .localhost domain with its origin on a free port, as
// `ct-gateway serve --domain communitytokens.localhost --origin http://communitytokens.localhost:<port>` runs.
type site struct {
	origin, server string // the page's origin; the address the agent uses
	port           int
	st             *store.Store
	hub            *gateway.Hub
	gw             *gateway.Gateway
}

func startSite(t *testing.T) *site {
	t.Helper()
	return startSiteAt(t, time.Now)
}

// The days the tests of the badges for joining start on: while Genesis Member can be had, while the next one can,
// and once both are over. The day of December is behind any day that a test runs on, since what an admin awards in one
// carries the real time and comes after what the gateway found by its own clock.
var (
	inDecember = time.Date(2026, 12, 28, 20, 0, 0, 0, time.UTC)
	inJanuary  = time.Date(2027, 1, 2, 20, 0, 0, 0, time.UTC)
	inApril    = time.Date(2027, 4, 1, 20, 0, 0, 0, time.UTC)
)

// startSiteOn is startSite with a clock that begins at that moment and runs on.
func startSiteOn(t *testing.T, at time.Time) *site {
	t.Helper()
	ahead := time.Until(at)
	return startSiteAt(t, func() time.Time { return time.Now().Add(ahead) })
}

// startSiteAt is startSite with a clock of the gateway's own.
func startSiteAt(t *testing.T, now func() time.Time) *site {
	t.Helper()
	st, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "ct.db"))
	if err != nil {
		t.Fatal(err)
	}
	hub := gateway.NewHub(t.Context(), st, now)
	hub.PingEvery, hub.OfflineAfter = 2*time.Second, offlineAfter
	proxy := gateway.NewProxy(hub)
	proxy.Domain = domain
	gw := gateway.NewGateway(hub, proxy)
	gw.Site = web.Handler()
	srv := httptest.NewUnstartedServer(gw)
	addr, ok := srv.Listener.Addr().(*net.TCPAddr)
	if !ok {
		t.Fatalf("listener address %v is not TCP", srv.Listener.Addr())
	}
	port := addr.Port
	origin := "http://" + domain + ":" + strconv.Itoa(port)
	if err := gw.SetOrigin(origin); err != nil {
		t.Fatal(err)
	}
	if err := gw.RecordSite(t.Context()); err != nil { // as serve does: admin commands read the http origin
		t.Fatal(err)
	}
	srv.Start()
	t.Cleanup(func() {
		hub.Close()
		srv.CloseClientConnections()
		srv.Close()
		_ = st.Close()
	})
	return &site{origin: origin, server: srv.URL, port: port, st: st, hub: hub, gw: gw}
}

// stubEngine answers Ollama's detection calls and streams a short chat completion with a usage
// report. It exists only in this test.
func stubEngine(t *testing.T) string {
	t.Helper()
	return stubEngineWith(t, 0)
}

// stubEngineWith is stubEngine with a wait before a streamed answer's first token, so a page can
// see the box busy while a call is in flight.
func stubEngineWith(t *testing.T, wait time.Duration) string {
	t.Helper()
	m := http.NewServeMux()
	m.HandleFunc("GET /api/version", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"version":"0.40.21"}`)
	})
	m.HandleFunc("GET /api/tags", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"models":[{"name":"qwen4:35b-a3b","details":{"parameter_size":"56.8B","quantization_level":"nvfp4"}},`+
			`{"name":"qwen2.5:0.5b","details":{"parameter_size":"494.03M","quantization_level":"Q4_K_M"}}]}`)
	})
	m.HandleFunc("POST /api/show", func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Model string }
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.Model == "qwen4:35b-a3b" {
			_, _ = io.WriteString(w, `{"model_info":{"qwen3moe.context_length":1048576},"capabilities":["completion","tools","thinking"]}`)
			return
		}
		_, _ = io.WriteString(w, `{"model_info":{"qwen2.context_length":32768},"capabilities":["completion"]}`)
	})
	m.HandleFunc("POST /v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Stream bool }
		_ = json.NewDecoder(r.Body).Decode(&req)
		words := []string{"Two ", "screens ", "glow ", "on ", "one ", "street,\n", "a ", "neighbour's ", "laptop ", "answers ", "mine."}
		if !req.Stream {
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{"choices":[{"index":0,"message":{"role":"assistant","content":%q}}],"usage":{"prompt_tokens":21,"completion_tokens":%d}}`,
				strings.Join(words, ""), len(words))
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		f, ok := w.(http.Flusher)
		if !ok {
			panic("the test server's ResponseWriter cannot flush")
		}
		f.Flush()
		select {
		case <-r.Context().Done():
			return
		case <-time.After(wait):
		}
		for _, word := range words {
			select {
			case <-r.Context().Done():
				return
			case <-time.After(60 * time.Millisecond):
			}
			b, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"index": 0, "delta": map[string]string{"content": word}}}})
			_, _ = fmt.Fprintf(w, "data: %s\n\n", b)
			f.Flush()
		}
		_, _ = fmt.Fprintf(w, "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":21,\"completion_tokens\":%d}}\n\n", len(words))
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
		f.Flush()
	})
	srv := httptest.NewServer(m)
	t.Cleanup(func() {
		srv.CloseClientConnections()
		srv.Close()
	})
	return srv.URL
}

// enrollOverHTTP enrolls a box through the API as an agent and a browser would, with no agent
// left running: the box exists and is offline.
func enrollOverHTTP(t *testing.T, s *site, name string) {
	t.Helper()
	enrollOverHTTPAt(t, s, name, "")
}

// enrollOverHTTPAt is enrollOverHTTP with a declared location ("" declares none). It returns the
// box's owner key.
func enrollOverHTTPAt(t *testing.T, s *site, name, location string) string {
	t.Helper()
	return enrollCardOverHTTP(t, s, name, location, proto.Card{Hostname: "other-" + name,
		Hardware: proto.Hardware{Chip: "Apple M2", MemoryGB: 16, OS: "macOS 15.7.4"},
		Engine:   proto.EngineInfo{Name: "Ollama", Version: "0.40.21"}, Models: []proto.Model{{Name: "qwen2.5:0.5b"}}})
}

// enrollCardOverHTTP is enrollOverHTTPAt with the card the agent would send. It returns the box's
// owner key.
func enrollCardOverHTTP(t *testing.T, s *site, name, location string, card proto.Card) string {
	t.Helper()
	var inv bytes.Buffer
	if err := gateway.Admin(t.Context(), s.st, []string{"invite", "browser test, " + name}, &inv); err != nil {
		t.Fatal(err)
	}
	return enrollWithInvite(t, s, strings.TrimSpace(inv.String()), name, location, card)
}

// enrollWithInvite is enrollCardOverHTTP with an invite the caller has.
func enrollWithInvite(t *testing.T, s *site, invite, name, location string, card proto.Card) string {
	t.Helper()
	post := func(path string, body any, hdr map[string]string, out any) {
		t.Helper()
		b, _ := json.Marshal(body)
		req, _ := http.NewRequestWithContext(t.Context(), "POST", s.server+path, bytes.NewReader(b))
		req.Header.Set("Content-Type", "application/json")
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != 200 {
			msg, _ := io.ReadAll(resp.Body)
			t.Fatalf("%s for %s: %d %s", path, name, resp.StatusCode, msg)
		}
		if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
			t.Fatal(err)
		}
	}
	var st struct {
		Code          string `json:"code"`
		BrowserSecret string `json:"browser_secret"`
	}
	start := map[string]string{"invite": invite, "box": name}
	if location != "" {
		start["location"] = location
	}
	post("/api/enroll/start", start, nil, &st)
	var rd struct {
		ConfirmCode string `json:"confirm_code"`
	}
	post("/api/enroll/redeem", map[string]any{"code": st.Code, "card": card}, nil, &rd)
	var cf struct {
		OwnerKey string `json:"owner_key"`
	}
	post("/api/enroll/confirm", map[string]string{"code": st.Code, "confirm_code": rd.ConfirmCode},
		map[string]string{"X-Browser-Secret": st.BrowserSecret}, &cf)
	return cf.OwnerKey
}

// lockedBuffer collects the agent's output, which its goroutines write.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// tab drives one Chrome tab and records what must not happen on the page.
type tab struct {
	t    *testing.T
	ctx  context.Context
	vp   viewport
	dir  string
	shot int
	name string // the screenshot prefix after the size; "" for the first tab

	mu       sync.Mutex
	problems []string
	urls     []string
	expected []expectedFailure // API errors a step asks for on purpose
}

type expectedFailure struct {
	path   string
	status int64
}

func (p *tab) fail(format string, args ...any) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.problems = append(p.problems, fmt.Sprintf(format, args...))
}

// expect allows one kind of error answer for the rest of the walk: a step that shows an error on
// purpose (a wrong confirmation code, a call to an offline box).
func (p *tab) expect(path string, status int64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.expected = append(p.expected, expectedFailure{path, status})
}

func (p *tab) isExpected(rawURL string, status int64) bool {
	u, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, e := range p.expected {
		if u.Path == e.path && (status == 0 || status == e.status) {
			return true
		}
	}
	return false
}

// listen records console errors, uncaught exceptions, CSP violations and other browser log
// errors, failed requests, error answers, and every URL the page requests.
func (p *tab) listen() {
	failedStatus := regexp.MustCompile(`status of (\d{3})`)
	err := chromedp.Listen(p.ctx, func(ev any) {
		switch e := ev.(type) {
		case *runtime.EventConsoleAPICalled:
			if e.Type == runtime.ConsoleAPICalledTypeError || e.Type == runtime.ConsoleAPICalledTypeAssert {
				var args []string
				for _, a := range e.Args {
					args = append(args, string(a.Value)+a.Description)
				}
				p.fail("console.%s: %s", e.Type, strings.Join(args, " "))
			}
		case *runtime.EventExceptionThrown:
			d := e.ExceptionDetails
			msg := d.Text
			if d.Exception != nil {
				msg += " " + d.Exception.Description
			}
			p.fail("uncaught exception: %s (%s:%d)", msg, d.URL, d.LineNumber)
		case *cdplog.EventEntryAdded:
			en := e.Entry
			if en.Level != cdplog.EntryLevelError {
				if en.Level == cdplog.EntryLevelWarning {
					p.t.Logf("browser warning (%s): %s", en.Source, en.Text)
				}
				return
			}
			if en.Source == cdplog.EntrySourceNetwork {
				if m := failedStatus.FindStringSubmatch(en.Text); m != nil {
					status, _ := strconv.ParseInt(m[1], 10, 64)
					if p.isExpected(en.URL, status) {
						return
					}
				}
			}
			p.fail("browser log error (%s): %s %s", en.Source, en.Text, en.URL)
		case *network.EventRequestWillBeSent:
			p.mu.Lock()
			p.urls = append(p.urls, e.Request.URL)
			p.mu.Unlock()
		case *network.EventResponseReceived:
			if s := e.Response.Status; s >= 400 && !p.isExpected(e.Response.URL, s) {
				p.fail("%d from %s", s, e.Response.URL)
			}
		case *network.EventLoadingFailed:
			if !e.Canceled {
				p.fail("request failed: %s %s (blocked %q)", e.ErrorText, e.Type, e.BlockedReason)
			}
		}
	})
	if err != nil {
		p.t.Fatal(err)
	}
}

func (p *tab) do(what string, steps ...chromedp.Action[chromedp.Void]) {
	p.t.Helper()
	if err := chromedp.Do(p.ctx, steps...); err != nil {
		p.t.Fatalf("%s: %v", what, err)
	}
}

func run[T any](p *tab, what string, a chromedp.Action[T]) T {
	p.t.Helper()
	v, err := chromedp.Run(p.ctx, a)
	if err != nil {
		p.t.Fatalf("%s: %v", what, err)
	}
	return v
}

func (p *tab) text(sel string) string {
	p.t.Helper()
	return strings.TrimSpace(run(p, "text of "+sel, chromedp.TextContent(chromedp.CSS(sel))))
}

// eval runs a JavaScript expression and returns its value.
func eval[T any](p *tab, what, js string) T {
	p.t.Helper()
	return run(p, what, chromedp.Evaluate[T](js))
}

// wait polls a JavaScript predicate until it is true, for at most d.
func (p *tab) wait(what, predicate string, d time.Duration) {
	p.t.Helper()
	deadline := time.Now().Add(d)
	var err error
	for {
		_, err = chromedp.Run(p.ctx, chromedp.Poll[chromedp.Void](predicate,
			chromedp.WithPollingInterval(100*time.Millisecond), chromedp.WithPollingTimeout(time.Until(deadline))))
		// A page that has just loaded can drop the context the poll started in, before it or during it; poll again.
		dropped := err != nil && (strings.Contains(err.Error(), "Cannot find context") || strings.Contains(err.Error(), "navigated or closed") || strings.Contains(err.Error(), "Inspected target navigated"))
		if !dropped || time.Now().After(deadline) {
			break
		}
		pause(p.t.Context(), 100*time.Millisecond)
	}
	if err != nil {
		// The screen as it stood, to see why.
		if b, serr := chromedp.Run(p.ctx, chromedp.CaptureScreenshot()); serr == nil {
			name := strings.Trim(regexp.MustCompile(`[^a-z0-9]+`).ReplaceAllString(strings.ToLower(what), "-"), "-")
			path := filepath.Join(p.dir, filepath.Base(fmt.Sprintf("%s-%s-failed-%s.png", p.vp.name, p.name, name)))
			if os.WriteFile(path, b, 0o600) == nil {
				p.t.Logf("screenshot %s", path)
			}
		}
		p.t.Fatalf("waiting %v for %s: %v", d, what, err)
	}
}

// snap saves a screenshot of the element sel, or of the viewport when sel is "".
func (p *tab) snap(name, sel string) {
	p.t.Helper()
	p.shot++
	var a chromedp.Action[[]byte]
	if sel == "" {
		a = chromedp.CaptureScreenshot()
	} else {
		a = chromedp.Screenshot(chromedp.CSS(sel))
	}
	b := run(p, "screenshot "+name, a)
	prefix := p.vp.name
	if p.name != "" {
		prefix += "-" + p.name
	}
	path := filepath.Join(p.dir, fmt.Sprintf("%s-%02d-%s.png", prefix, p.shot, name))
	if err := os.WriteFile(path, b, 0o600); err != nil {
		p.t.Fatal(err)
	}
	p.t.Logf("screenshot %s", path)
}

func (p *tab) click(sel string) {
	p.t.Helper()
	// Let any pending focus scroll settle, then jump straight to the target without smooth-scroll
	// lag so chromedp clicks its settled coordinates.
	p.do("scroll to "+sel, chromedp.Evaluate[chromedp.Void](`new Promise((done) => requestAnimationFrame(() => {
		const el = document.querySelector(`+jsString(sel)+`);
		if (el) el.scrollIntoView({ block: "center", inline: "nearest", behavior: "instant" });
		requestAnimationFrame(done);
	}))`, chromedp.EvalAwaitPromise))
	p.do("click "+sel, chromedp.Click(chromedp.CSS(sel)))
}

func (p *tab) typeInto(sel, s string) {
	p.t.Helper()
	p.do("type into "+sel, chromedp.SendKeys(chromedp.CSS(sel), s))
}

// chromeOptions are chromedp's defaults at a viewport's size, with Chrome's own sandbox off: on
// macOS ./check.sh browser runs the tests inside sandbox-exec, where Chrome cannot start its own,
// and the pages it loads are this repository's, served on loopback.
func chromeOptions(width, height int) []chromedp.ExecAllocatorOption {
	return append(chromedp.DefaultExecAllocatorOptions[:], chromedp.WindowSize(width, height), chromedp.NoSandbox)
}

func newTab(t *testing.T, vp viewport, more ...chromedp.ExecAllocatorOption) *tab {
	t.Helper()
	dir := filepath.Join("..", "..", "dist", "screenshots")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	old, _ := filepath.Glob(filepath.Join(dir, vp.name+"-*.png"))
	for _, f := range old {
		_ = os.Remove(f)
	}
	ctx := startChrome(t, 5*time.Minute, append(chromeOptions(int(vp.width), int(vp.height)), more...))
	p := &tab{t: t, ctx: ctx, vp: vp, dir: dir, expected: []expectedFailure{{"/404", http.StatusNotFound}}} // the page for a wrong address
	p.setUp()
	return p
}

// openTab opens a second tab in the same browser, as the projector's dashboard beside the
// producer's landing page. Its screenshots are named <size>-<name>-NN-<step>.png.
func (p *tab) openTab(name string) *tab {
	p.t.Helper()
	ctx, cancel := chromedp.NewContext(p.ctx)
	p.t.Cleanup(cancel)
	q := &tab{t: p.t, ctx: ctx, vp: p.vp, dir: p.dir, name: name}
	if err := chromedp.Do(ctx); err != nil {
		p.t.Fatal(err)
	}
	q.setUp()
	return q
}

// setUp listens to the tab and emulates the viewport, reduced motion and a focused page.
func (p *tab) setUp() {
	p.listen()
	vopts := []chromedp.EmulateViewportOption{chromedp.EmulateScale(p.vp.scale)}
	if p.vp.mobile {
		vopts = append(vopts, chromedp.EmulateMobile, chromedp.EmulateTouch)
	}
	p.do("emulate", chromedp.EmulateViewport(p.vp.width, p.vp.height, vopts...),
		chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
			// Steady screenshots, and a check that the page honours the setting.
			if err := setMotion(ctx, tg, "reduce"); err != nil {
				return err
			}
			// Both tabs stay focused and visible, as two windows side by side would.
			if _, err := cdp.Call(ctx, tg, emulation.SetFocusEmulationEnabled, emulation.SetFocusEmulationEnabledParams{Enabled: true}); err != nil {
				return err
			}
			// CSP violations also reach the page as events; count them in case the log misses one.
			_, err := cdp.Call(ctx, tg, page.AddScriptToEvaluateOnNewDocument, page.AddScriptToEvaluateOnNewDocumentParams{
				// The address as it stands when the body element appears: before it, nothing of the
				// page can be drawn.
				Source: `window.__csp = []; document.addEventListener("securitypolicyviolation",
					(e) => window.__csp.push(e.violatedDirective + " " + e.blockedURI));
					new MutationObserver((m, o) => { if (document.body) { window.__hashAtBody = location.hash; o.disconnect(); } })
						.observe(document, { childList: true, subtree: true });`})
			return err
		}))
}

func setMotion(ctx context.Context, tg *chromedp.Target, value string) error {
	_, err := cdp.Call(ctx, tg, emulation.SetEmulatedMedia, emulation.SetEmulatedMediaParams{
		Features: []*emulation.MediaFeature{{Name: "prefers-reduced-motion", Value: value}}})
	return err
}

// finish fails the test on every problem the tab recorded and on any request to another site.
func (p *tab) finish(s *site) {
	p.t.Helper()
	csp := eval[[]string](p, "CSP violations", `window.__csp || []`)
	for _, v := range csp {
		p.fail("CSP violation: %s", v)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, u := range p.urls {
		pu, err := url.Parse(u)
		if err != nil || pu.Scheme == "data" {
			continue
		}
		if h := pu.Host; h != domain+":"+strconv.Itoa(s.port) && h != box+"."+domain+":"+strconv.Itoa(s.port) {
			p.problems = append(p.problems, "request to another site: "+u)
		}
	}
	for _, pr := range p.problems {
		p.t.Error(pr)
	}
	p.t.Logf("%s tab: %d requests, all to %s and %s", map[bool]string{true: "dashboard", false: "landing"}[p.name != ""],
		len(p.urls), domain, box+"."+domain)
}

func walk(t *testing.T, vp viewport) {
	s := startSite(t)
	// The projector run shows Donate with a Stripe test link; the phone run shows the page without it.
	donate := ""
	if !vp.mobile {
		donate = donateURL
		if err := s.gw.SetDonateURL(donate); err != nil {
			t.Fatal(err)
		}
	}
	// The phone run declares a right-to-left location, which must not reorder the lines it is on.
	place := "Vancouver"
	if vp.mobile {
		place = "תל אביב"
	}
	engineURL := stubEngineWith(t, firstToken)
	var inv bytes.Buffer
	if err := gateway.Admin(t.Context(), s.st, []string{"invite", "browser test"}, &inv); err != nil {
		t.Fatal(err)
	}
	invite := strings.TrimSpace(inv.String())

	// ---- The landing page ----
	p := newTab(t, vp)
	p.do("open the page", chromedp.Navigate(s.origin+"/"))
	p.wait("fonts", `document.fonts.status === "loaded"`, 10*time.Second)
	if donate != "" {
		p.wait("Donate", `[...document.querySelectorAll("a[data-donate]")].every(a => !a.hidden && a.href === "`+donate+`") &&
			!document.querySelector("[data-donate-line]").hidden`, 5*time.Second)
		// Donate opens a new tab, so a secret this page holds in memory survives it. The head button
		// is a plain link to /donate and carries no data-donate; the footer line's link does.
		if got := eval[[]string](p, "Donate's tab", `[...document.querySelectorAll("a[data-donate]")].map(a => a.target + " " + a.rel)`); len(got) != 1 ||
			got[0] != "_blank noopener noreferrer" {
			t.Errorf("Donate links open %q, want _blank noopener noreferrer once", got)
		}
	} else {
		pause(t.Context(), 500*time.Millisecond) // /api/site has answered
		if !eval[bool](p, "Donate hidden", `[...document.querySelectorAll("[data-donate], [data-donate-line]")].every(e => e.getClientRects().length === 0)`) {
			t.Error("Donate shows without a donate URL")
		}
	}
	// The door to the key and its form each show the limits /api/site gives, the proxy's defaults here.
	p.wait("the rate lines", `[...document.querySelectorAll("[data-rate-line]")].every((l) => !l.hidden)`, 5*time.Second)
	if got, want := eval[[]string](p, "the rate lines", `[...document.querySelectorAll("[data-rate-line]")].map((l) => l.textContent)`),
		[]string{"120 calls a minute and 2,000 a day", "Each key allows 120 calls a minute and 2,000 a day."}; !slices.Equal(got, want) {
		t.Errorf("rate lines %q, want %q", got, want)
	}
	checkPage(t, p)
	checkTextSizes(t, p)
	if got := eval[[]string](p, "ticker", `[...document.querySelectorAll(".ticker .run:not(.copy) .line:not(.greeting)")].map(l => l.textContent)`); strings.Join(got, "|") !=
		"1999: The People Shared Music.|2026: The People Share Compute.|The Next Frontier: Community-Powered Intelligence." {
		t.Errorf("ticker %q", got)
	}
	if got := eval[[]string](p, "headline", `[...document.querySelectorAll("h1")].map(h => h.textContent)`); strings.Join(got, "|") != "AI that runs on computers people share" {
		t.Errorf("headline %q", got)
	}
	if !vp.mobile { // at rest each of the three lines is whole on the projector
		if wrapped := eval[[]string](p, "ticker lines", `[...document.querySelectorAll(".ticker .run:not(.copy) .line:not(.greeting)")]
			.filter(l => l.getBoundingClientRect().height > 1.6 * parseFloat(getComputedStyle(l).fontSize)).map(l => l.textContent)`); len(wrapped) > 0 {
			t.Errorf("ticker lines wrap at %s: %q", vp.name, wrapped)
		}
	}
	// The invite request button sits inside the share window and fits its width. On a phone the closed door
	// has room for one button, and the first step behind it asks.
	if vp.mobile {
		behindDoor(p, "share")
	}
	if got := eval[string](p, "invite request", `(() => {
		const w = document.querySelector("#share-your-computer");
		const a = w && [...w.querySelectorAll('a.btn[href^="mailto:compute@communitytokens.org?subject=Community%20Tokens%20invite%20request"]')].find((el) => el.checkVisibility());
		if (!a) return "missing";
		const r = a.getBoundingClientRect(), b = w.getBoundingClientRect();
		if (r.width === 0 || r.height === 0) return "hidden";
		if (r.left < b.left || r.right > b.right) return "overflows the share window";
		if (a.scrollWidth > a.clientWidth) return "text overflows the button";
		if (document.documentElement.scrollWidth > window.innerWidth) return "page scrolls sideways";
		return a.textContent.trim();
	})()`); got != "Request an invite code" {
		t.Errorf("invite request button at %s: %s", vp.name, got)
	}
	if got := eval[[]string](p, "form titles", `["#share-title", "#key-title"].map(s => document.querySelector(s).textContent)`); strings.Join(got, "|") != "Share your computer|Get an API key" {
		t.Errorf("form titles %q", got)
	}
	if got := eval[[]string](p, "nav", `[...document.querySelectorAll(".menubar a")].slice(0, 3).map(a => a.textContent + "=" + a.getAttribute("href"))`); strings.Join(got, "|") != "How it works=#how-it-works|Share your computer=#share-your-computer|API key=#get-an-api-key" {
		t.Errorf("nav %q", got)
	}
	p.snap("page-top", "")
	p.snap("header", "header.headbar")
	p.snap("night", ".night")
	p.snap("shelf", "#community-showcase")
	p.snap("how-it-works", "#how-it-works")
	p.snap("get-an-api-key", "#get-an-api-key")
	if !vp.mobile {
		behindDoor(p, "share")
	}
	p.snap("share-form", "#share-your-computer")
	p.snap("join", "#join-the-community")
	p.snap("footer", "footer")

	// ---- The dashboard, empty ----
	d := p.openTab("dash")
	d.do("open the dashboard", chromedp.Navigate(s.origin+"/dashboard"))
	d.wait("the first figures", `document.fonts.status === "loaded" && document.querySelector('[data-stat="tokens_all"]').textContent === "0" &&
		document.querySelector("#rows-body tr") !== null && document.querySelector("#thr-svg rect") !== null &&
		document.querySelector("#dash-status").textContent.startsWith("Live")`, 10*time.Second)
	if vis := eval[[]string](p, "visibility", `[document.visibilityState]`); vis[0] != "visible" {
		t.Fatalf("the landing tab is %s with the dashboard open; its polls would stop", vis[0])
	}
	checkPage(t, d)
	checkTextSizes(t, d)
	// Every window, the cards and the ledger sit in a landmark, and the one main holds all but
	// the header and the footer: "Skip to the dashboard" and landmark navigation reach the cards.
	if outside := eval[[]string](d, "landmarks", `[...document.querySelectorAll("section, .window")]
		.filter(e => !e.closest("main, header, footer, template")).map(e => e.id || e.className)
		.concat([...document.querySelectorAll("section")].filter(s => !s.closest("main")).map(s => "outside main: " + s.id))
		.concat(document.querySelector('a.skip[href="#main"]') && document.querySelectorAll("main").length === 1 ? [] : ["skip link or main"])`); len(outside) > 0 {
		t.Errorf("the dashboard's landmarks leave out %q", outside)
	}
	if !strings.Contains(strings.Join(eval[[]string](d, "fonts", `[...document.fonts].filter(f => f.status === "loaded").map(f => f.family)`), ","), "VT323") {
		t.Error("the console font VT323 did not load")
	}
	for sel, want := range map[string]string{"#net-empty": "Waiting for a box to come online.", "#load-empty": "Waiting for a box to come online.",
		"#activity-empty": "Events appear here as boxes come online and serve calls.", "#top-empty": "A box appears here once it answers a call.",
		"#console-empty":             "Waiting for the first event.",
		`[data-stat="boxes_online"]`: "0", `[data-stat="calls_today"]`: "0", "#thr-now": "0"} {
		if got := d.text(sel); got != want {
			t.Errorf("empty dashboard %s %q, want %q", sel, got, want)
		}
	}
	checkFits(t, d)
	d.snap("screen-empty", "")
	for _, w := range []string{"stats", "network", "console", "activity", "throughput", "load", "top", "mascots"} {
		d.snapPart(w+"-empty", w+"-window")
	}
	d.snap("compute-empty", "#compute-you-can-use")
	d.snap("ledger-empty", "#usage-ledger")
	d.snap("footer", "footer")

	// Boxes named after dashboard elements: a card must never take a page element's id. The second
	// declares a right-to-left location, which every place shows isolated.
	// A test box (a name starting test-) is enrolled first and must stay off every panel.
	rtl := "القاهرة"
	enrollOverHTTPAt(t, s, "test-hidden", "Vancouver")
	enrollOverHTTPAt(t, s, "card-template", "")
	enrollOverHTTPAt(t, s, "live-console", rtl)
	d.wait("the two offline cards", `document.querySelector("#box-card-template") && document.querySelector("#box-live-console") &&
		document.querySelector('[data-stat="boxes_total_text"]').textContent === "of 2 enrolled"`, 2*live)
	if shown := eval[[]string](d, "test box", `[...document.querySelectorAll('[data-box="test-hidden"], #box-test-hidden, #rows-body tr, #totals-body tr')]
		.filter(e => e.matches('[data-box], [id^="box-"]') || e.textContent.includes("test-hidden")).map(e => e.outerHTML.slice(0, 60))
		.concat(document.body.textContent.includes("test-hidden") ? ["page text"] : [])`); len(shown) > 0 {
		t.Errorf("the test box shows on the dashboard: %q", shown)
	}
	if !eval[bool](d, "page ids intact", `document.querySelectorAll('[id="live-console"]').length === 1 &&
		document.getElementById("live-console").classList.contains("console") &&
		document.getElementById("card-template").tagName === "TEMPLATE"`) {
		t.Error("a box name took over a page element's id")
	}
	checkIsolated(t, d, "live-console", rtl)
	for _, name := range []string{"card-template", "live-console"} {
		if got := d.text("#box-" + name + " [data-f=hours]"); got != "\u2013" {
			t.Errorf("%s never connected: time online %q, want a dash", name, got)
		}
	}

	// ---- Producer: invite, box, display name and location; the command; the agent runs it ----
	// The invite is masked like a password; Show shows it and Hide masks it again, and the
	// command masks it whatever Show said, since the form may be scrolled back into view.
	const inviteState = `[document.querySelector("#invite").type, document.querySelector("#invite-show")?.getAttribute("aria-pressed"),
		document.querySelector("#invite-show")?.textContent].join(" ")`
	p.next()
	p.typeInto("#invite", invite)
	if got := eval[string](p, "the invite field", inviteState); got != "password false Show" {
		t.Errorf("invite field %q, want password false Show", got)
	}
	if eval[bool](p, "the Show button", `document.querySelector("#invite-show") !== null`) {
		p.click("#invite-show")
		if got := eval[string](p, "the invite shown", inviteState); got != "text true Hide" {
			t.Errorf("invite field after Show %q, want text true Hide", got)
		}
		if got := run(p, "the invite's value", chromedp.Value(chromedp.CSS("#invite"))); got != invite {
			t.Error("Show changed the invite")
		}
	}
	p.next()
	p.typeInto("#box", box)
	p.typeInto("#display-name", "Studio laptop")
	p.do("type the location", chromedp.SetValue(chromedp.CSS("#location"), place))
	p.click("#start-button")
	p.wait("the command", `!document.querySelector("#enroll-command").hidden && document.querySelector("#command").textContent !== ""`, 10*time.Second)
	if got := eval[string](p, "the invite after Get the command", inviteState); got != "password false Show" {
		t.Errorf("invite field after Get the command %q, want password false Show", got)
	}
	command := p.text("#command")
	prefix := "curl -fsSL " + s.origin + "/install.sh | CT_SERVER=" + s.origin + " sh -s -- "
	code, ok := strings.CutPrefix(command, prefix)
	if !ok || code == "" || strings.ContainsAny(code, " ;|&") {
		t.Fatalf("command %q, want %q followed by the code", command, prefix)
	}
	if !strings.Contains(p.text("#waiting-status"), "Checking every 2 seconds") {
		t.Errorf("waiting status %q", p.text("#waiting-status"))
	}
	p.snap("command-waiting", "#share-your-computer")

	cfgDir := t.TempDir()
	out := &lockedBuffer{}
	env := agent.Env{
		ConfigPath: filepath.Join(cfgDir, "config.json"),
		Out:        out,
		EngineURL:  engineURL,
		Hardware: func(context.Context) (proto.Hardware, error) {
			return proto.Hardware{Chip: "Apple M4 Pro", MemoryGB: 48, GPU: "Apple M4 Pro", GPUCores: 20, OS: "macOS 15.7.4", Arch: "arm64"}, nil
		},
		Hostname:  func() string { return "studio-mbp" },
		PollEvery: 500 * time.Millisecond,
		PingEvery: time.Second,
		Silence:   5 * time.Second,
	}
	enrolled := make(chan error, 1)
	go func() { enrolled <- agent.Enroll(context.Background(), env, code, s.server, model) }()
	confirmRE := regexp.MustCompile(`Confirmation code: ([0-9A-HJKMNP-TV-Z]{3}-[0-9A-HJKMNP-TV-Z]{3})`)
	var confirmCode string
	for deadline := time.Now().Add(10 * time.Second); confirmCode == ""; pause(t.Context(), 100*time.Millisecond) {
		if m := confirmRE.FindStringSubmatch(out.String()); m != nil {
			confirmCode = m[1]
		} else if time.Now().After(deadline) {
			t.Fatalf("no confirmation code in the agent's output:\n%s", out.String())
		}
	}

	p.wait("the machine summary", `!document.querySelector("#enroll-machine").hidden`, 10*time.Second)
	facts := p.text("#machine-facts")
	for _, want := range []string{"studio-mbp", "Apple M4 Pro", "48 GB", "20", "macOS", "Ollama", model + " (56.8B, nvfp4, context 1,048,576, model maximum)"} {
		if !strings.Contains(facts, want) {
			t.Errorf("machine summary %q lacks %q", facts, want)
		}
	}
	for _, leak := range []string{"15.7.4", "0.40.21"} {
		if strings.Contains(facts, leak) {
			t.Errorf("machine summary %q leaked version %q", facts, leak)
		}
	}
	p.snap("machine-confirm", "#enroll-machine")

	wrong := "ZZZ-ZZZ"
	if wrong == confirmCode {
		wrong = "YYY-YYY"
	}
	p.expect("/api/enroll/confirm", 403)
	p.typeInto("#confirm-code", wrong)
	p.click("#confirm-button")
	p.wait("the wrong-code message", `document.querySelector("#confirm-message").textContent === "This code differs from the one in your terminal. Check it there, and type it again."`, 10*time.Second)
	p.snap("wrong-code", "#enroll-machine")
	p.do("clear the code", chromedp.Evaluate[chromedp.Void](`document.querySelector("#confirm-code").value = ""`))
	p.typeInto("#confirm-code", strings.ToLower(confirmCode))
	p.click("#confirm-button")
	p.wait("Your computer has joined", `!document.querySelector("#enroll-live").hidden`, 10*time.Second)
	if got := p.text("#live-title"); got != "Your computer has joined" {
		t.Errorf("live title %q", got)
	}
	// The owner key is masked on the screen; Copy copies it without showing it; Show shows it.
	if got := p.text("#owner-key-value"); !regexp.MustCompile(`^ctk_\x{2022}{32}$`).MatchString(got) {
		t.Errorf("owner key on screen %q, want ctk_ and 32 dots", got)
	}
	if got := run(p, "Show pressed", chromedp.AttributeValue(chromedp.CSS("#owner-key-show"), "aria-pressed")); got.Value != "false" {
		t.Errorf("Show aria-pressed %q before a click", got.Value)
	}
	for _, perm := range []string{"clipboard-read", "clipboard-write"} {
		if _, err := chromedp.CallBrowser(p.ctx, cdpbrowser.SetPermission, cdpbrowser.SetPermissionParams{
			Permission: &cdpbrowser.PermissionDescriptor{Name: perm}, Setting: cdpbrowser.PermissionSettingGranted, Origin: s.origin}); err != nil {
			t.Fatal(err)
		}
	}
	p.click(`#owner-key-once button.copy`)
	p.wait("Copied", `document.querySelector("#owner-key-once button.copy").textContent === "Copied"`, 5*time.Second)
	copied := run(p, "clipboard", chromedp.Evaluate[string](`navigator.clipboard.readText()`, chromedp.EvalAwaitPromise))
	if !regexp.MustCompile(`^ctk_[a-z2-7]{32}$`).MatchString(copied) {
		t.Errorf("copied owner key %q", copied)
	}
	if got := p.text("#owner-key-value"); strings.Contains(got, copied[4:]) {
		t.Error("Copy showed the owner key")
	}
	// A clipboard that refuses the write (the page lost focus, a denied permission) leaves the key
	// masked and unselected: the button says it did not copy, and only Show shows the key.
	p.wait("the Copy button back", `document.querySelector("#owner-key-once button.copy").textContent === "Copy"`, 5*time.Second)
	p.do("refuse the clipboard", chromedp.Evaluate[chromedp.Void](
		`(navigator.clipboard.writeText = () => Promise.reject(new DOMException("refused", "NotAllowedError")), undefined)`))
	p.click(`#owner-key-once button.copy`)
	p.wait("the refused copy", `document.querySelector("#owner-key-once button.copy").textContent !== "Copy"`, 5*time.Second)
	if got := p.text("#owner-key-once button.copy"); got != "Not copied" {
		t.Errorf("after a refused copy the button reads %q, want Not copied", got)
	}
	if got := p.text("#owner-key-value"); !regexp.MustCompile(`^ctk_\x{2022}{32}$`).MatchString(got) {
		t.Errorf("a refused copy put the owner key on the screen: %q", got)
	}
	if got := eval[string](p, "selection", `String(getSelection())`); got != "" {
		t.Errorf("a refused copy selected %q", got)
	}
	p.do("restore the clipboard", chromedp.Evaluate[chromedp.Void](`(delete navigator.clipboard.writeText, undefined)`))
	p.snap("box-live", "#enroll-live")
	p.snap("box-live-viewport", "")
	checkCode(t, p)
	p.click("#owner-key-show")
	ownerKey := p.text("#owner-key-value")
	if ownerKey != copied {
		t.Errorf("shown owner key %q, copied %q", ownerKey, copied)
	}
	if got := run(p, "Show pressed", chromedp.AttributeValue(chromedp.CSS("#owner-key-show"), "aria-pressed")); got.Value != "true" {
		t.Errorf("Show aria-pressed %q after a click", got.Value)
	}
	p.click("#owner-key-show")
	if got := p.text("#owner-key-value"); got == ownerKey {
		t.Error("Hide left the owner key on the screen")
	}
	boxURL := "http://" + box + "." + domain + ":" + strconv.Itoa(s.port)
	if got := p.text("#live-address"); got != boxURL {
		t.Errorf("live address %q, want %q", got, boxURL)
	}
	if !strings.Contains(p.text("#enroll-live"), "Save it now: it lets your own calls go first and proves you own this box") {
		t.Error("the owner key lacks its warning")
	}
	if got := run(p, "card link", chromedp.AttributeValue(chromedp.CSS("#live-card-link"), "href")); got.Value != "/dashboard#"+box {
		t.Errorf("card link %q", got.Value)
	}

	select {
	case err := <-enrolled:
		if err != nil {
			t.Fatalf("enroll: %v\n%s", err, out.String())
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("enroll did not end after Confirm:\n%s", out.String())
	}
	runCtx, stopAgent := context.WithCancel(context.Background())
	var runErr error
	ran := make(chan struct{}) // closed when Run returns
	go func() {
		defer close(ran)
		runErr = agent.Run(runCtx, env)
	}()
	t.Cleanup(func() {
		stopAgent()
		<-ran
	})

	// ---- The dashboard sees the box come online ----
	node := `#net-svg .node[data-box="` + box + `"]`
	connected := time.Now()
	d.wait("the node online", `document.querySelector('`+node+`')?.getAttribute("data-status") === "online"`, 3*live)
	t.Logf("node online on the dashboard %.1f s after the agent started", time.Since(connected).Seconds())
	if got := eval[string](d, "node label", `document.querySelector('`+node+` text').textContent`); !netLabel(box, place).MatchString(got) {
		t.Errorf("node label %q, want %q", got, box+" · "+place)
	}
	d.wait("the stats", `document.querySelector('[data-stat="boxes_online"]').textContent === "1"`, 3*live)
	for stat, want := range map[string]string{"memory_gb_shared": "48 GB", "gpus_shared": "1", "gpu_detail_text": "", "gpu_cores_text": "20 Apple cores", "boxes_total_text": "of 3 enrolled"} {
		if got := d.text(`[data-stat="` + stat + `"]`); got != want {
			t.Errorf("stat %s %q, want %q", stat, got, want)
		}
	}
	online := box + " · " + place + " connected (Apple M4 Pro, 48 GB)"
	d.wait("the console line", `[...document.querySelectorAll("#console-lines .line")].some(l => l.textContent.endsWith(`+jsString(online)+`))`, 3*live)
	d.wait("the activity line", `document.querySelector("#activity li").textContent.endsWith(`+jsString(box+" · "+place+" came online")+`)`, 3*live)
	if got := d.text(`#loads li[data-box="` + box + `"]`); got != box+"0 of 2 slots in use, 0 waiting" {
		t.Errorf("compute load %q", got)
	}
	checkIsolated(t, d, box, place)
	card := "#box-" + box
	d.pick(box)
	d.wait("the card online", `document.querySelector("`+card+`")?.dataset.status === "online"`, 3*live)
	// The badges the box holds from Confirm (GPU Contributor, as its card reports a GPU, and Genesis
	// Member before the deadline) show on its card, in award order.
	badgeRow := func() string {
		var hashes []string
		for _, id := range awardIDs(t, s, box) {
			hashes = append(hashes, "#"+id)
		}
		return strings.Join(hashes, " ")
	}
	if held := badgeRow(); !strings.Contains(held, "#gpu-contributor") {
		t.Errorf("%s holds %q after Confirm, want GPU Contributor among them", box, held)
	}
	d.wait("the badges on the card", `[...document.querySelectorAll("`+card+` .badge-row a")].map((a) => a.hash).join(" ") === `+jsString(badgeRow()), 3*live)
	cardText := d.text(card)
	for _, want := range []string{"Studio laptop", "Box: online", "Location declared" + place, "Apple M4 Pro, 48 GB memory, 20 GPU cores, macOS",
		"Ollama", model + " (56.8B, nvfp4, context 1,048,576, model maximum)", boxURL + "/v1", "0 waiting, 0 running", "0 requests, 0 tokens",
		"It takes an API key: get one on the home page, then open the dashboard from its link."} {
		if !strings.Contains(cardText, want) {
			t.Errorf("card %q lacks %q", cardText, want)
		}
	}
	for _, leak := range []string{"15.7.4", "0.40.21"} {
		if strings.Contains(cardText, leak) {
			t.Errorf("card %q leaked version %q", cardText, leak)
		}
	}
	// The title is the producer's declared display name, tagged as the other declared fields are.
	if got := eval[string](d, "the title's link", `document.querySelector("`+card+` .card-title a")?.getAttribute("href") || ""`); got != "/hero/sevslaptop" {
		t.Errorf("the card's title links to %q, want the box's hero profile", got)
	}
	if got := d.text(card + " .card-title"); got != "Studio laptop declared" {
		t.Errorf("card title %q, want Studio laptop with its declared tag", got)
	}
	if got := run(d, "chat link", chromedp.AttributeValue(chromedp.CSS(card+" [data-f=chat]"), "href")); got.Value != "/messenger?box="+box {
		t.Errorf("Chat link without a key %q, want the messenger with this box chosen", got.Value)
	}
	if got := followed(d, card+" [data-f=chat]"); got != s.origin+"/messenger?box="+box {
		t.Errorf("Chat followed without a key goes to %q, want the messenger, which needs none", got)
	}
	d.do("scroll to the top", chromedp.Evaluate[chromedp.Void](`window.scrollTo(0, 0)`))
	checkFits(t, d)
	d.snap("screen-online", "")
	d.snap("network-online", "#network-window")
	d.snap("console-online", "#console-window")
	d.snap("card-online", card)
	// The agent prints https://<site>/#<box>: the dashboard follows that to the card.
	d.do("follow #"+box, chromedp.Evaluate[chromedp.Void](`location.hash = "#`+box+`"`))
	d.wait("the card in sight", cardInSight(box), 5*time.Second)

	// ---- Consumer: accept the notice, get a key, hand it to the dashboard ----
	if got := d.text(`[data-stat="keys_today"]`); got != "0" {
		t.Errorf("keys issued today %q before the first key, want 0", got)
	}
	behindDoor(p, "key")
	p.click("#key-button")
	p.wait("the notice reminder", `document.querySelector("#key-message").textContent.includes("accept the notice")`, 5*time.Second)
	p.click("#accept")
	p.typeInto("#key-label", "phone")
	p.click("#key-button")
	p.wait("the key", `!document.querySelector("#key-result").hidden`, 10*time.Second)
	// The consumer key is masked on the screen behind Show/Copy, and the examples show ctk_your_key
	// until Show is toggled on while Copy puts the working command on the clipboard.
	if got := p.text("#key-value"); !regexp.MustCompile(`^ctk_\x{2022}{32}$`).MatchString(got) {
		t.Errorf("consumer key on screen %q, want ctk_ and 32 dots", got)
	}
	if got := run(p, "key Show pressed", chromedp.AttributeValue(chromedp.CSS("#key-show"), "aria-pressed")); got.Value != "false" {
		t.Errorf("key Show aria-pressed %q before a click", got.Value)
	}
	p.click(`button[data-copy="key-value"]`)
	p.wait("key Copied", `document.querySelector('button[data-copy="key-value"]').textContent === "Copied"`, 5*time.Second)
	key := run(p, "consumer key clipboard", chromedp.Evaluate[string](`navigator.clipboard.readText()`, chromedp.EvalAwaitPromise))
	if !regexp.MustCompile(`^ctk_[a-z2-7]{32}$`).MatchString(key) {
		t.Errorf("key %q", key)
	}
	if got := p.text("#key-value"); strings.Contains(got, key[4:]) {
		t.Error("Copy showed the consumer key")
	}
	curlHidden, pythonHidden := p.text("#example-curl"), p.text("#example-python")
	if !strings.Contains(curlHidden, "Bearer ctk_your_key") || strings.Contains(curlHidden, key) {
		t.Errorf("hidden curl example %q should show ctk_your_key", curlHidden)
	}
	if !strings.Contains(pythonHidden, `api_key="ctk_your_key"`) || strings.Contains(pythonHidden, key) {
		t.Errorf("hidden Python example %q should show ctk_your_key", pythonHidden)
	}
	p.click(`button[data-copy="example-curl"]`)
	p.wait("curl Copied", `document.querySelector('button[data-copy="example-curl"]').textContent === "Copied"`, 5*time.Second)
	copiedCurl := run(p, "curl clipboard", chromedp.Evaluate[string](`navigator.clipboard.readText()`, chromedp.EvalAwaitPromise))
	for _, want := range []string{"curl " + boxURL + "/v1/chat/completions", "Bearer " + key, `"model": "` + model + `",` + "\n"} {
		if !strings.Contains(copiedCurl, want) {
			t.Errorf("copied curl example %q lacks %q", copiedCurl, want)
		}
	}
	p.click(`button[data-copy="example-python"]`)
	p.wait("python Copied", `document.querySelector('button[data-copy="example-python"]').textContent === "Copied"`, 5*time.Second)
	copiedPython := run(p, "python clipboard", chromedp.Evaluate[string](`navigator.clipboard.readText()`, chromedp.EvalAwaitPromise))
	for _, want := range []string{`base_url="` + boxURL + `/v1"`, `api_key="` + key + `"`, `model="` + model + `"`} {
		if !strings.Contains(copiedPython, want) {
			t.Errorf("copied Python example %q lacks %q", copiedPython, want)
		}
	}
	p.click("#key-show")
	if got := p.text("#key-value"); got != key {
		t.Errorf("shown consumer key %q, want %q", got, key)
	}
	if got := run(p, "key Show pressed", chromedp.AttributeValue(chromedp.CSS("#key-show"), "aria-pressed")); got.Value != "true" {
		t.Errorf("key Show aria-pressed %q after a click", got.Value)
	}
	curl, python := p.text("#example-curl"), p.text("#example-python")
	for _, want := range []string{"curl " + boxURL + "/v1/chat/completions", "Bearer " + key, `"model": "` + model + `",` + "\n"} {
		if !strings.Contains(curl, want) {
			t.Errorf("curl example %q lacks %q", curl, want)
		}
	}
	for _, want := range []string{`base_url="` + boxURL + `/v1"`, `api_key="` + key + `"`, `model="` + model + `"`} {
		if !strings.Contains(python, want) {
			t.Errorf("Python example %q lacks %q", python, want)
		}
	}
	p.click("#key-show")
	if got := p.text("#key-value"); got == key {
		t.Error("Hide left the consumer key on the screen")
	}
	if !strings.Contains(p.text("#example-curl"), "Bearer ctk_your_key") || !strings.Contains(p.text("#example-python"), `api_key="ctk_your_key"`) {
		t.Error("Hide left the consumer key in the examples")
	}
	followedKey := map[string]string{}
	for id, plain := range map[string]string{"#key-dashboard": "/dashboard", "#key-messenger": "/messenger"} {
		if got := run(p, id, chromedp.AttributeValue(chromedp.CSS(id), "href")); got.Value != plain {
			t.Errorf("%s shows %q on hover, want %q", id, got.Value, plain)
		}
		followedKey[id] = followed(p, id)
		if want := s.origin + plain + "#k=" + key; followedKey[id] != want {
			t.Errorf("%s followed goes to %q, want %q", id, followedKey[id], want)
		}
		p.wait(id+" plain again", `document.querySelector("`+id+`").getAttribute("href") === "`+plain+`"`, 2*time.Second)
	}
	p.snap("key-issued", "#get-an-api-key")
	d.wait("the Keys issued today tile to count the key", `document.querySelector('[data-stat="keys_today"]').textContent === "1"`, 3*live)
	checkCode(t, p)

	// The dashboard opened from the key's link: the key leaves the address before the first paint.
	// (Leaving first makes it a full load, as following the link from the landing page is.)
	d.do("leave the dashboard", chromedp.Navigate("about:blank"))
	d.do("open the dashboard with the key", chromedp.Navigate(followedKey["#key-dashboard"]))
	d.wait("the dashboard with a key", `document.querySelector("`+card+`")?.dataset.status === "online" && !document.querySelector("#key-held").hidden`, 10*time.Second)
	if got := eval[string](d, "address", `location.href`); strings.Contains(got, key) || strings.Contains(got, "#") {
		t.Errorf("the address still holds the key: %q", got)
	}
	if got := eval[string](d, "address at the body", `window.__hashAtBody`); strings.Contains(got, "k=") {
		t.Errorf("the address held the key when the page body began: %q", got)
	}
	if got := eval[int](d, "history", `history.length`); got < 1 {
		t.Errorf("history length %d", got)
	}
	if got := run(d, "chat link", chromedp.AttributeValue(chromedp.CSS(card+" [data-f=chat]"), "href")); got.Value != "/messenger?box="+box {
		t.Errorf("Chat link shows %q on hover with a key held, want its plain address", got.Value)
	}
	if got := followed(d, card+" [data-f=chat]"); got != s.origin+"/messenger?box="+box+"#k="+key {
		t.Errorf("Chat followed goes to %q, want the messenger with this box and the key", got)
	}
	d.pick(box)
	if !eval[bool](d, "the form in place of the way to a key", `document.querySelector("`+card+` [data-f=no-key]").hidden && document.querySelector("`+card+` [data-f=send]").checkVisibility()`) {
		t.Error("with a key held the card still leads to one, or shows no form")
	}

	// Try it from the card. While the call is in flight the node pulses (without motion here,
	// since the page is asked for reduced motion) and Compute Load counts the slot.
	d.click(card + " button[type=submit]")
	d.wait("the node serving", `document.querySelector('`+node+`').classList.contains("serving")`, firstToken)
	if got := d.text(`#loads li[data-box="` + box + `"]`); got != box+"1 of 2 slots in use, 0 waiting" {
		t.Errorf("compute load while serving %q", got)
	}
	still := eval[string](d, "pulse with reduced motion", `getComputedStyle(document.querySelector('`+node+` .screen')).animationName`)
	d.do("allow motion", chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error { return setMotion(ctx, tg, "no-preference") }))
	moving := eval[string](d, "pulse with motion", `getComputedStyle(document.querySelector('`+node+` .screen')).animationName`)
	d.do("reduce motion", chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error { return setMotion(ctx, tg, "reduce") }))
	if still != "none" || moving != "blink" {
		t.Errorf("pulse animation %q with reduced motion, %q without; want none and blink", still, moving)
	}
	d.snap("network-serving", "#network-window")
	d.snap("load-serving", "#load-window")
	d.wait("the streamed answer", `document.querySelector("`+card+` [data-f=meta]").textContent.includes("completion tokens")`, 15*time.Second)
	answered := time.Now()
	if answer := d.text(card + " [data-f=answer]"); answer != "Two screens glow on one street,\na neighbour's laptop answers mine." {
		t.Errorf("answer %q", answer)
	}
	if meta := d.text(card + " [data-f=meta]"); !regexp.MustCompile(`^21 prompt and 11 completion tokens, first token in \d+\.\d\d s, \d+\.\d\d s in all\.$`).MatchString(meta) {
		t.Errorf("Try it summary %q", meta)
	}
	callLine := "call finished " + box + " " + model + " 32 tokens"
	d.wait("the console line and throughput", `[...document.querySelectorAll("#console-lines .line")].some(l => l.textContent.includes(`+jsString(callLine)+`)) &&
		[...document.querySelectorAll("#thr-svg rect")].reduce((a, r) => a + Number(r.dataset.tokens || 0), 0) === 11`, 6*time.Second)
	t.Logf("console line and throughput %.1f s after Try it finished", time.Since(answered).Seconds())
	if !eval[bool](d, "console scrolled", `(() => { const c = document.querySelector("#live-console"); return c.scrollTop + c.clientHeight >= c.scrollHeight - 2; })()`) {
		t.Error("the console did not scroll to its last line")
	}
	d.wait("the stats after the call", `document.querySelector('[data-stat="calls_today"]').textContent === "1" &&
		document.querySelector('[data-stat="tokens_today"]').textContent === "32" &&
		document.querySelector('[data-stat="tokens_all"]').textContent === "32" &&
		document.querySelector('[data-stat="keys_today"]').textContent === "1"`, 3*live)
	// The consumer's call earns Compute Provider, whose line follows the call's.
	d.wait("the activity and top boxes", `[...document.querySelectorAll("#activity li")].length >= 2 &&
		document.querySelectorAll("#activity li")[0].textContent.endsWith(`+jsString(box+" received the Compute Provider badge")+`) &&
		document.querySelectorAll("#activity li")[1].textContent.endsWith(`+jsString(box+" served 32 tokens")+`) &&
		document.querySelector('#tops li[data-box="`+box+`"]')?.textContent === "1`+box+`1 call, 32 tokens"`, 3*live)
	d.wait("Compute Provider on the card", `[...document.querySelectorAll("`+card+` .badge-row a")].map((a) => a.hash).join(" ") === `+jsString(badgeRow()), 3*live)
	if held := badgeRow(); !strings.HasSuffix(held, "#compute-provider") {
		t.Errorf("%s holds %q after the consumer's call, want Compute Provider last", box, held)
	}
	// Keys show only as a count: the gateway sends no event for a key, and the page names none.
	if strings.Contains(d.text("#console-lines"), "key") || strings.Contains(d.text("#activity"), "key") {
		t.Error("the console or the activity mentions a key")
	}
	d.snap("try-it", card)
	d.wait("the ledger row", `[...document.querySelectorAll("#rows-body tr")].some(r => r.textContent.includes("`+box+`") && r.textContent.includes("200"))`, 2*refresh)
	row := d.text("#rows-body tr")
	for _, want := range []string{box, model, key[4:10], "21", "11", "200"} {
		if !strings.Contains(row, want) {
			t.Errorf("ledger row %q lacks %q", row, want)
		}
	}
	if totals := d.text("#totals-body"); !strings.Contains(totals, box) || !strings.Contains(totals, "32") {
		t.Errorf("ledger totals %q", totals)
	}
	d.wait("the card's count", `document.querySelector("`+card+` [data-f=served]").textContent === "1 request, 32 tokens"`, 3*live)
	d.snap("ledger-row", "#usage-ledger")
	d.do("scroll to the top", chromedp.Evaluate[chromedp.Void](`window.scrollTo(0, 0)`))
	checkFits(t, d)
	checkTextSizes(t, d)
	d.snap("screen-after-call", "")
	if !vp.mobile {
		// Screens near the projector's, with live figures on screen. Where the one-screen layout
		// applies (at least 1700x1040) the bottom row keeps the height its content needs and the
		// network row gives way; where even that does not fit the page scrolls. 1903 is 1920 less a
		// classic scrollbar. Never a window cut off or a drawing squashed.
		for _, sz := range [][2]int64{{1700, 1040}, {1800, 1080}, {1820, 1040}, {1880, 1040}, {1900, 1040}, {1903, 1040}, {1903, 1080}, {1920, 1040},
			{2560, 1440}, {1920, 960}, {1512, 860}, {1512, 1080}} {
			name := fmt.Sprintf("%dx%d", sz[0], sz[1])
			d.do("resize to "+name, chromedp.EmulateViewport(sz[0], sz[1], chromedp.EmulateScale(1)))
			d.wait("the layout at "+name, `window.innerWidth === `+strconv.FormatInt(sz[0], 10)+` && window.innerHeight === `+strconv.FormatInt(sz[1], 10), 5*time.Second)
			pause(t.Context(), 300*time.Millisecond) // the drawings lay out again on the next frame
			checkFits(t, d)
			d.snap("screen-"+name, "")
		}
		d.do("back to "+vp.name, chromedp.EmulateViewport(vp.width, vp.height, chromedp.EmulateScale(vp.scale)))
		d.wait("the layout at "+vp.name, `window.innerWidth === 1920 && window.innerHeight === 1080`, 5*time.Second)
		pause(t.Context(), 300*time.Millisecond)
		checkFits(t, d)

		const live, stale, waiting = "Live: the figures refresh every 2 seconds.", "Cannot reach the server. The figures may be out of date.",
			"Waiting for the first figures."
		statusIs := func(text string) string {
			return `document.querySelector("#dash-status").textContent === ` + jsString(text) +
				` && document.querySelector("#dash-status").classList.contains("error") === ` + strconv.FormatBool(text == stale)
		}
		in := intercept(d)

		// Polls that hang (stats, boxes and activity all held, so only the read timeout and the
		// watchdog can notice): the line stops saying Live within about 7 s, and says it again once
		// the figures come back.
		in.start(0)
		held := time.Now()
		d.wait("the status line to say the figures are stale", statusIs(stale), 10*time.Second)
		took := time.Since(held)
		t.Logf("status line stale %.1f s after the live polls stopped answering", took.Seconds())
		if took > 8500*time.Millisecond { // the next poll within 2 s, the 5 s read timeout, 1.5 s of slack
			t.Errorf("the status line said Live for %.1f s over stalled figures", took.Seconds())
		}
		d.snap("status-stale", ".control .lintel")
		in.stop()
		d.wait("the status line Live again", statusIs(live), 10*time.Second)

		// Slow but healthy: every live poll answers after 4.5 s, inside the 5 s read timeout with
		// room for a loaded machine. The line keeps saying Live.
		in.start(4500 * time.Millisecond)
		seen := statuses(d, 15*time.Second)
		in.stop()
		t.Logf("with 4.5 s answers for 15 s the status line read %q", seen)
		if len(seen) != 1 || seen[0] != live {
			t.Errorf("with slow but healthy answers the status line read %q, want only %q", seen, live)
		}
		d.wait("the status line Live after the slow answers", statusIs(live), 10*time.Second)

		// Nothing says Live before the first answers: a new dashboard whose polls are held from
		// the start reads "Waiting for the first figures.", then Live once they answer.
		f := p.openTab("first")
		fin := intercept(f)
		fin.start(0)
		f.do("open a dashboard with its polls held", chromedp.Navigate(s.origin+"/dashboard"))
		seen = statuses(f, 3*time.Second)
		f.snap("status-waiting", ".control .lintel")
		fin.stop()
		f.wait("the new dashboard Live", statusIs(live), 10*time.Second)
		if len(seen) != 1 || seen[0] != waiting {
			t.Errorf("before its first answers a dashboard read %q, want only %q", seen, waiting)
		}
		f.finish(s)
	}
	for _, w := range []string{"stats", "console", "activity", "throughput", "top"} {
		d.snapPart(w+"-after-call", w+"-window")
	}

	// A call from somewhere else, as a phone in the room makes it: the dashboard shows it within
	// 6 s through its own polling.
	req, _ := http.NewRequestWithContext(t.Context(), "POST", s.server+"/v1/chat/completions", strings.NewReader(`{"model":"`+model+`","stream":true,"messages":[{"role":"user","content":"Hello"}]}`))
	req.Host = box + "." + domain
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("call from elsewhere: %d", resp.StatusCode)
	}
	elsewhere := time.Now()
	d.wait("the second call on the dashboard", `[...document.querySelectorAll("#console-lines .line")].filter(l => l.textContent.includes(`+jsString(callLine)+`)).length === 2 &&
		[...document.querySelectorAll("#thr-svg rect")].reduce((a, r) => a + Number(r.dataset.tokens || 0), 0) === 22`, 6*time.Second)
	t.Logf("a call from elsewhere on the console and throughput %.1f s after it finished", time.Since(elsewhere).Seconds())

	// ---- Stop the agent: the node turns grey, the card offline, and a call gets "box offline" ----
	stopped := time.Now()
	stopAgent()
	<-ran
	if runErr != nil {
		t.Errorf("run: %v", runErr)
	}
	d.wait("the node offline", `document.querySelector('`+node+`')?.getAttribute("data-status") === "offline"`, offlineAfter)
	t.Logf("node grey on the dashboard %.1f s after the agent stopped", time.Since(stopped).Seconds())
	if got := eval[string](d, "the face and the screen", `document.querySelector('`+node+`').dataset.face + " " + getComputedStyle(document.querySelector('`+node+` .screen')).fill`); got != "asleep rgb(16, 20, 58)" {
		t.Errorf("offline the computer is %q, want asleep with its screen dark, rgb(16, 20, 58)", got)
	}
	d.wait("the card offline", `document.querySelector("`+card+`")?.dataset.status === "offline"`, 3*live)
	if got := d.text(card + " .status"); got != "Box: offline" {
		t.Errorf("status label %q", got)
	}
	d.wait("the offline line", `[...document.querySelectorAll("#console-lines .line")].some(l => l.textContent.endsWith(`+jsString(box+" · "+place+" offline")+`)) &&
		document.querySelector('[data-stat="boxes_online"]').textContent === "0" && !document.querySelector("#net-empty").hidden`, 3*live)
	d.expect("/v1/chat/completions", 503)
	d.click(card + " button[type=submit]")
	d.wait("the offline message", `document.querySelector("`+card+` [data-f=meta]").textContent === "This computer is offline now. Try again later, or pick another one."`, 10*time.Second)
	d.wait("the refused call in the console", `[...document.querySelectorAll("#console-lines .line")].some(l => l.textContent.includes(`+jsString("call ended "+box)+`) && l.textContent.endsWith("status 503"))`, 3*live)
	d.snap("card-offline", card)
	d.do("scroll to the top", chromedp.Evaluate[chromedp.Void](`window.scrollTo(0, 0)`))
	d.snap("screen-offline", "")
	d.snap("network-offline", "#network-window")

	// ---- A taken name: the page fills in the box's location and offers the owner key ----
	inv.Reset()
	if err := gateway.Admin(t.Context(), s.st, []string{"invite", "browser test, second"}, &inv); err != nil {
		t.Fatal(err)
	}
	behindDoor(p, "share")
	p.click("#share-another")
	p.do("empty the location", chromedp.Evaluate[chromedp.Void](`document.querySelector("#location").value = ""`))
	p.next()
	p.typeInto("#invite", strings.TrimSpace(inv.String()))
	p.next()
	p.click("#start-button")
	p.wait("the taken note", `!document.querySelector("#taken").hidden`, 10*time.Second)
	if got := p.text("#taken .note"); got != "This name is taken. Is the box yours? Run the command on the computer that serves it, or enter its owner key. Otherwise press Start again and choose another name." {
		t.Errorf("taken note %q", got)
	}
	p.wait("the location filled in", `document.querySelector("#location").value === `+jsString(place), 5*time.Second)
	if typ := run(p, "owner key field type", chromedp.AttributeValue(chromedp.CSS("#owner-key"), "type")); typ.Value != "password" {
		t.Errorf("owner key field type %q", typ.Value)
	}
	p.snap("name-taken", "#enroll-command")
	p.typeInto("#owner-key", ownerKey)
	p.click("#owner-button")
	p.wait("the owner key accepted", `!document.querySelector("#proved").hidden && document.querySelector("#taken").hidden`, 10*time.Second)
	if v := run(p, "owner key field", chromedp.Value(chromedp.CSS("#owner-key"))); v != "" {
		t.Error("the owner key stays in its field after it was used")
	}
	p.snap("owner-key-accepted", "#enroll-command")

	// Five wrong confirmation codes expire the enrollment: the server's message and Start again.
	code, ok = strings.CutPrefix(p.text("#command"), prefix)
	if !ok {
		t.Fatalf("command %q", p.text("#command"))
	}
	redeem, _ := json.Marshal(map[string]any{"code": code, "card": proto.Card{Hostname: "studio-mbp",
		Hardware: proto.Hardware{Chip: "Apple M4 Pro", MemoryGB: 48, OS: "macOS 15.7.4"},
		Engine:   proto.EngineInfo{Name: "Ollama", Version: "0.40.21"}, Models: []proto.Model{{Name: model}}}})
	redeemReq, err := http.NewRequestWithContext(t.Context(), http.MethodPost, s.server+"/api/enroll/redeem", bytes.NewReader(redeem))
	if err != nil {
		t.Fatal(err)
	}
	redeemReq.Header.Set("Content-Type", "application/json")
	resp, err = http.DefaultClient.Do(redeemReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("redeem: %d", resp.StatusCode)
	}
	p.wait("the machine summary again", `!document.querySelector("#enroll-machine").hidden`, 10*time.Second)
	for i := 1; i <= 5; i++ {
		p.do("clear the code", chromedp.Evaluate[chromedp.Void](`document.querySelector("#confirm-code").value = ""`))
		p.typeInto("#confirm-code", wrong)
		p.click("#confirm-button")
		p.wait(fmt.Sprintf("wrong code %d", i), `/^(This code differs|That was the fifth code)/.test(document.querySelector("#confirm-message").textContent) &&
			!document.querySelector("#confirm-button").disabled`, 10*time.Second)
	}
	p.wait("Start again", `!document.querySelector("#enroll-expired").hidden`, 10*time.Second)
	if got := p.text("#expired-message"); got != "That was the fifth code that did not match, so this command has ended. Press Start again for a new one." {
		t.Errorf("expired message %q", got)
	}
	p.snap("expired-start-again", "#share-your-computer")
	p.click("#start-again")
	p.wait("the form again", `document.querySelector("#enroll-expired").hidden && document.querySelector("#enroll-machine").hidden`, 5*time.Second)

	p.snap("page-full", "body")
	d.snap("page-full", "body")
	for _, tb := range []*tab{p, d} {
		checkNames(t, tb)
		checkCode(t, tb)
	}

	// The agent's printed card address, #<box> on the landing page, goes to the dashboard. The
	// page moves on by itself, so the check is retried across the navigation.
	p.do("leave the landing page", chromedp.Navigate("about:blank"))
	p.do("follow the agent's card address", chromedp.Navigate(s.origin+"/#"+box))
	arrived := false
	for deadline := time.Now().Add(10 * time.Second); !arrived && time.Now().Before(deadline); pause(t.Context(), 200*time.Millisecond) {
		ok, err := chromedp.Run(p.ctx, chromedp.Evaluate[bool](`location.pathname === "/dashboard" && location.hash === "#`+box+`" &&
			`+cardInSight(box)))
		arrived = err == nil && ok
	}
	if !arrived {
		t.Error("the agent's card address on the landing page did not reach the card on the dashboard")
	}

	if !strings.Contains(out.String(), "stopped: "+box+" is offline") {
		t.Errorf("agent output lacks the stop line:\n%s", out.String())
	}
	p.finish(s)
	d.finish(s)
}

// followed clicks the link sel and returns the address it would have gone to, after the page's
// own click handlers ran; the navigation itself is stopped.
func followed(p *tab, sel string) string {
	p.t.Helper()
	return eval[string](p, "follow "+sel, `(() => {
		const a = document.querySelector(`+jsString(sel)+`);
		let to = "";
		document.addEventListener("click", (e) => { to = a.href; e.preventDefault(); }, { once: true });
		a.click();
		return to;
	})()`)
}

// interceptor holds a tab's requests to the live polls (stats, boxes, activity) through CDP Fetch:
// held until stop, or answered after a delay.
type interceptor struct {
	p     *tab
	mu    sync.Mutex
	delay time.Duration // 0 holds a request until stop
	held  []fetch.RequestID
}

func intercept(p *tab) *interceptor {
	p.t.Helper()
	in := &interceptor{p: p}
	err := chromedp.Listen(p.ctx, func(ev any) {
		e, ok := ev.(*fetch.EventRequestPaused)
		if !ok {
			return
		}
		in.mu.Lock()
		delay := in.delay
		if delay == 0 {
			in.held = append(in.held, e.RequestID)
		}
		in.mu.Unlock()
		if delay > 0 {
			go func(id fetch.RequestID) {
				pause(p.t.Context(), delay)
				in.release(id)
			}(e.RequestID)
		}
	})
	if err != nil {
		p.t.Fatal(err)
	}
	return in
}

// release lets one held request go on; the page may have given up on it already.
func (in *interceptor) release(id fetch.RequestID) {
	_ = chromedp.Do(in.p.ctx, chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
		_, _ = cdp.Call(ctx, tg, fetch.ContinueRequest, fetch.ContinueRequestParams{RequestID: id})
		return nil
	}))
}

func (in *interceptor) start(delay time.Duration) {
	in.p.t.Helper()
	in.mu.Lock()
	in.delay = delay
	in.mu.Unlock()
	in.p.do("intercept the live polls", chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
		_, err := cdp.Call(ctx, tg, fetch.Enable, fetch.EnableParams{Patterns: []*fetch.RequestPattern{
			{URLPattern: "*/api/stats*"}, {URLPattern: "*/api/boxes*"}, {URLPattern: "*/api/activity*"}}})
		return err
	}))
}

func (in *interceptor) stop() {
	in.p.t.Helper()
	in.mu.Lock()
	ids := in.held
	in.held = nil
	in.mu.Unlock()
	for _, id := range ids {
		in.release(id)
	}
	in.p.do("stop intercepting", chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
		_, err := cdp.Call(ctx, tg, fetch.Disable, cdp.Empty{})
		return err
	}))
}

// statuses reads the dashboard's status line every 100 ms for d and returns each text it showed,
// in order of first appearance.
func statuses(p *tab, d time.Duration) []string {
	p.t.Helper()
	var seen []string
	for end := time.Now().Add(d); time.Now().Before(end); pause(p.t.Context(), 100*time.Millisecond) {
		got := eval[string](p, "status line", `document.querySelector("#dash-status").textContent`)
		if !slices.Contains(seen, got) {
			seen = append(seen, got)
		}
	}
	return seen
}

// jsString quotes s for a JavaScript expression.
func jsString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// netLabel matches a network node's label: the box name, then " · " and the declared location
// inside first-strong isolates, on one line or (a narrow drawing) on two.
func netLabel(name, place string) *regexp.Regexp {
	return regexp.MustCompile("^" + regexp.QuoteMeta(name) + " ?\u00b7 \u2068" + regexp.QuoteMeta(place) + "\u2069$")
}

// checkIsolated checks that a box's declared location is isolated wherever the dashboard shows
// it: inside first-strong isolates in the network label, and in a <bdi> on its card and in the
// console and activity lines that name it.
func checkIsolated(t *testing.T, p *tab, name, place string) {
	t.Helper()
	got := eval[[]string](p, "isolated "+name, `(() => {
		const out = [];
		const label = document.querySelector('#net-svg .node[data-box="`+name+`"] text');
		out.push(label ? label.textContent : "no node");
		const card = document.querySelector("#box-`+name+` [data-f=place] bdi");
		out.push(card ? card.textContent + "|" + getComputedStyle(card).unicodeBidi : "no card bdi");
		for (const line of document.querySelectorAll("#console-lines .line, #activity li")) {
			if (!line.textContent.includes(`+jsString(name+" · ")+`)) continue;
			const b = line.querySelector("bdi");
			out.push(b ? b.textContent + "|" + getComputedStyle(b).unicodeBidi : "line without bdi: " + line.textContent);
		}
		return out;
	})()`)
	if len(got) < 2 || !netLabel(name, place).MatchString(got[0]) || got[1] != place+"|isolate" {
		t.Errorf("%s: location shown as %q, want the label %q and %q first", name, got, netLabel(name, place), place+"|isolate")
	}
	for _, g := range got[min(2, len(got)):] {
		if g != place+"|isolate" {
			t.Errorf("%s: a line shows the location as %q", name, g)
		}
	}
}

// checkPage checks the layout rules the screenshots cannot prove: the fonts are the self-hosted
// ones, text is large enough for the room, the phone layout has one column and no sideways
// scroll, and every control has a name.
func checkPage(t *testing.T, p *tab) {
	t.Helper()
	// The landing page has the look of the showcase, with its font.
	font, least := "Pixelify Sans normal", 20.0
	if run(p, "the page's look", chromedp.Evaluate[bool](atNight)) {
		font = "Pixelify CT normal"
		if run(p, "the showcase", chromedp.Evaluate[bool](`/^\/(showcase|sysop)/.test(location.pathname)`)) {
			least = 16
		}
	}
	fonts := run(p, "fonts", chromedp.Evaluate[[]string](
		`[...document.fonts].filter(f => f.status === "loaded").map(f => f.family.replace(/"/g, "") + " " + f.style)`))
	if !strings.Contains(strings.Join(fonts, ","), font) {
		t.Errorf("fonts loaded %q, want %s", fonts, font)
	}
	size := run(p, "body font size", chromedp.Evaluate[float64](`parseFloat(getComputedStyle(document.body).fontSize)`))
	if p.vp.width >= 1920 && size < least {
		t.Errorf("body text %.1f px at %d wide, want at least %.0f", size, p.vp.width, least)
	}
	if p.vp.mobile {
		if size < 16 {
			t.Errorf("body text %.1f px on a phone", size)
		}
		over := run(p, "sideways scroll", chromedp.Evaluate[float64](`document.documentElement.scrollWidth - window.innerWidth`))
		if over > 0 {
			t.Errorf("the page scrolls sideways by %.0f px on a phone", over)
		}
		// A phone widens its layout viewport to fit content that is too wide, and then nothing
		// scrolls sideways; the width says so.
		if w := run(p, "layout width", chromedp.Evaluate[int64](`window.innerWidth`)); w != p.vp.width {
			t.Errorf("the page lays out %d px wide on a %d px phone: something is too wide", w, p.vp.width)
		}
		cols := run(p, "grid columns", chromedp.Evaluate[[]string](
			`[".cards", ".consoles", ".two", ".opening", ".plan ol", ".doors", ".door-in", ".pair", ".gateway-list", ".next .glowing"].filter(s => document.querySelector(s) && document.querySelector(s).checkVisibility() && getComputedStyle(document.querySelector(s)).display === "grid")
				.map(s => s + ": " + getComputedStyle(document.querySelector(s)).gridTemplateColumns)`))
		for _, c := range cols {
			if _, v, _ := strings.Cut(c, ": "); strings.Contains(strings.TrimSpace(v), " ") {
				t.Errorf("a grid has more than one column on a phone: %q", c)
			}
		}
	}
	checkNames(t, p)
}

// atNight tells whether a page has the look of the showcase, whose pages all have a taskbar of their own.
const atNight = `document.querySelector("nav.task") !== null`

// checkTextSizes checks that at 1920 wide every piece of text on the screen is at least 20 px, or 16 px in the
// showcase.
func checkTextSizes(t *testing.T, p *tab) {
	t.Helper()
	if p.vp.width < 1920 {
		return
	}
	small := run(p, "text sizes", chromedp.Evaluate[[]string](`[...document.querySelectorAll("body *")]
		.filter(el => [...el.childNodes].some(n => n.nodeType === 3 && n.textContent.trim()))
		.filter(el => el.getClientRects().length && !el.closest(".visually-hidden, [hidden], template, .skip"))
		.map(el => [el, parseFloat(getComputedStyle(el).fontSize)])
		.filter(([, size]) => size < (location.pathname.startsWith("/showcase") ? 16 : 20))
		.map(([el, size]) => el.tagName.toLowerCase() + "." + (el.className.baseVal ?? el.className) + " " + JSON.stringify(el.textContent.trim().slice(0, 30)) + " " + size + "px")`))
	if len(small) > 0 {
		t.Errorf("text too small at %d wide: %q", p.vp.width, small)
	}
}

// checkFits checks the dashboard's live windows on a wide screen. On a projector (1920x1080, 1800x1080, the
// same less a classic scrollbar, and 2560x1440) every window ends above the taskbar; 1040 high (a
// 1080 screen less a browser's bar) they end at most 40 px past its top. At every wide size nothing
// in a window is cut off or drawn over (the console and the lists scroll by design), the two drawings
// keep their height while their windows show, and every label in the network stays inside it.
func checkFits(t *testing.T, p *tab) {
	t.Helper()
	if p.vp.mobile {
		return
	}
	var r struct {
		Size, Info string
		Fits       bool
		Over       float64 // how far the live windows run past the bottom of the screen, or the taskbar's top
		Problems   []string
	}
	if err := chromedp.Do(p.ctx, chromedp.Evaluate[chromedp.Void](`window.scrollTo(0, 0)`)); err != nil {
		t.Fatal(err)
	}
	got := run(p, "fit", chromedp.Evaluate[string](`JSON.stringify((() => {
		const out = [];
		const oneScreen = matchMedia("(min-width: 1700px) and (min-height: 1040px)").matches;
		const shown = (el) => !!el && el.getClientRects().length > 0;
		const bar = document.querySelector("nav.task");
		const foot = bar.getBoundingClientRect().top;
		let fits = true;
		for (const w of document.querySelectorAll("#stats-window, .consoles .window")) {
			const r = w.getBoundingClientRect();
			if (r.bottom > foot + 0.5 || r.right > innerWidth + 0.5) fits = false;
		}
		for (const b of document.querySelectorAll("#stats-window .window-body, .consoles .window-body")) {
			if (b.scrollHeight > b.clientHeight + 1 || b.scrollWidth > b.clientWidth + 1)
				out.push(b.parentElement.id + " body " + b.scrollWidth + "x" + b.scrollHeight + " in " + b.clientWidth + "x" + b.clientHeight);
		}
		for (const s of document.querySelectorAll("h1, #dash-status, #stats-window h2, .consoles .titlebar h2, .stat-label, .stat-value")) {
			if (s.scrollWidth > s.clientWidth + 1 || s.scrollHeight > s.clientHeight + 1) out.push("cut: " + s.textContent);
		}
		const net = document.querySelector("#net-svg").getBoundingClientRect();
		const thr = document.querySelector("#thr-svg").getBoundingClientRect();
		if (shown(document.querySelector("#net-svg")) && net.height < 160) out.push("network drawing " + net.height + " px high");
		if (shown(document.querySelector("#thr-svg")) && thr.height < 48) out.push("throughput drawing " + thr.height + " px high");
		const axis = document.querySelector(".thr-axis").getBoundingClientRect();
		const caption = document.querySelector("#thr-figures").getBoundingClientRect();
		if (axis.bottom > caption.top + 0.5) out.push("the throughput axis runs into its figures");
		for (const text of document.querySelectorAll("#net-svg text")) {
			if (!text.textContent || !shown(text)) continue; // the map draws the world or a gateway, and hides the other
			const r = text.getBoundingClientRect();
			if (r.left < net.left - 0.5 || r.right > net.right + 0.5 || r.top < net.top - 0.5 || r.bottom > net.bottom + 0.5)
				out.push("network label outside the drawing: " + text.textContent);
		}
		const screen = document.querySelector(".consoles").getBoundingClientRect(); // the first screen ends with the live windows
		return { size: innerWidth + "x" + innerHeight, fits: fits, over: screen.bottom - foot, problems: out,
			info: (oneScreen ? "one-screen layout" : "scrolling layout") + ", windows end at " + Math.round(screen.bottom) + " of " + innerHeight +
				", the taskbar starts at " + Math.round(foot) +
				", network " + Math.round(net.height) + " px, throughput " + Math.round(thr.height) + " px" };
	})())`))
	if err := json.Unmarshal([]byte(got), &r); err != nil {
		t.Fatal(err)
	}
	t.Logf("%s: %s", r.Size, r.Info)
	if slices.Contains([]string{"1920x1080", "1903x1080", "1800x1080", "2560x1440"}, r.Size) && !r.Fits {
		t.Errorf("%s: the live windows do not fit one screen (%s)", r.Size, r.Info)
	}
	if strings.HasSuffix(r.Size, "x1040") && r.Over > 40 {
		t.Errorf("%s: the live windows run %.0f px past the bottom of the screen, more than 40 (%s)", r.Size, r.Over, r.Info)
	}
	for _, pr := range r.Problems {
		t.Errorf("%s: %s", r.Size, pr)
	}
}

// checkCode checks what the room reads: at 1920 wide the command, keys, addresses and examples
// are at least 20 px; at every size no code block, table or the page itself is cut off sideways.
func checkCode(t *testing.T, p *tab) {
	t.Helper()
	if p.vp.width >= 1920 {
		small := run(p, "code sizes", chromedp.Evaluate[[]string](`[...document.querySelectorAll(".code, .console")]
			.map(el => [el.id || el.className, parseFloat(getComputedStyle(el).fontSize)])
			.filter(([, size]) => size < 20).map(([id, size]) => id + " " + size + "px")`))
		if len(small) > 0 {
			t.Errorf("code under 20 px at %d wide: %q", p.vp.width, small)
		}
	}
	cut := run(p, "cut off", chromedp.Evaluate[[]string](`[...document.querySelectorAll(".code, .table-wrap, .answer, .console")]
		.filter(el => el.offsetParent !== null && el.scrollWidth > el.clientWidth + 1)
		.map(el => (el.id || el.className) + " " + el.scrollWidth + ">" + el.clientWidth)
		.concat(document.documentElement.scrollWidth > window.innerWidth ? ["page " + document.documentElement.scrollWidth] : [])`))
	if len(cut) > 0 {
		t.Errorf("cut off sideways at %s: %q", p.vp.name, cut)
	}
}

// checkNames checks that every control on the page has an accessible name: a label, an
// aria-label or its own text.
func checkNames(t *testing.T, p *tab) {
	t.Helper()
	unnamed := run(p, "control names", chromedp.Evaluate[[]string](`[...document.querySelectorAll("button, input:not([type=hidden]), select, textarea, a[href]")]
		.filter(el => !(el.closest("template")))
		.filter(el => {
			const label = el.labels && el.labels.length ? el.labels[0].textContent.trim() : "";
			return !(label || el.getAttribute("aria-label") || el.getAttribute("aria-labelledby") || el.textContent.trim());
		})
		.map(el => el.outerHTML.slice(0, 80))`))
	if len(unnamed) > 0 {
		t.Errorf("controls without a name: %q", unnamed)
	}
}

// pause waits d on a timer, or less when ctx ends first.
func pause(ctx context.Context, d time.Duration) {
	tm := time.NewTimer(d)
	defer tm.Stop()
	select {
	case <-tm.C:
	case <-ctx.Done():
	}
}
