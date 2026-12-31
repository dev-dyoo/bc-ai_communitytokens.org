// The Public AI Messenger in headless Chrome against a real gateway, a real agent and a stub
// engine, all in this process: a box host opened with a key in its address, a conversation of
// two messages with its history, Stop, another contact, a busy box, the site's /messenger calling
// the box from another origin, and the offline box.
//
// It runs only with CT_BROWSER=1, since it starts Chrome:
//
//	CT_BROWSER=1 go test -v -count=1 -run Chat ./test/browser/
//
// Screenshots go to dist/screenshots/chat-* at the repository root. The helpers here are this
// file's own (chat*), so the landing page's test can change without touching this one.
package browser

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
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
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/emulation"
	cdplog "github.com/chromedp/cdproto/log"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"

	"github.com/past5/communitytokens.org/internal/agent"
	"github.com/past5/communitytokens.org/internal/gateway"
	"github.com/past5/communitytokens.org/internal/proto"
	"github.com/past5/communitytokens.org/internal/store"
	"github.com/past5/communitytokens.org/web"
)

const (
	chatDomain  = "communitytokens.localhost"
	chatBox     = "sevslaptop"
	chatModel   = "qwen4:35b-a3b"
	chatOffline = 8 * time.Second // the hub's, shortened from 45 s
	chatPoem    = "Two screens glow on one street,\na neighbour's laptop answers mine."
	chatDonate  = "https://donate.stripe.com/test_ctdemo" // serve --donate-url
	// The Donate line, in the landing page's words.
	chatDonateLine = "Donate · The Economy of Wisdom Foundation is a not-for-profit society, so it does not issue tax receipts."
	// An engine's context-length error, as llama.cpp's server words it.
	chatContextError = "the request exceeds the available context size, try increasing it"
)

// The four contacts' system messages, as the brief gives them.
var chatPresets = map[string]string{
	"Creative Assistant":    "You are a creative assistant: help with ideas, design and storytelling. Keep answers short and friendly.",
	"Engineering Assistant": "You are an engineering assistant: help with systems, infrastructure and scale. Be precise and brief.",
	"Coding Assistant":      "You are a coding assistant: help write, debug and explain code. Prefer short, working examples.",
	"Research Assistant":    "You are a research assistant: help explore questions and summarize what is known, and say when you are unsure.",
}

type chatViewport struct {
	name          string
	width, height int64
	scale         float64
	mobile        bool
}

func TestChatMessenger(t *testing.T) {
	if os.Getenv("CT_BROWSER") != "1" {
		t.Skip("set CT_BROWSER=1 to run the browser test: it starts headless Chrome")
	}
	for _, vp := range []chatViewport{
		{name: "1920x1080", width: 1920, height: 1080, scale: 1},
		{name: "390x844", width: 390, height: 844, scale: 2, mobile: true},
	} {
		t.Run(vp.name, func(t *testing.T) { chatWalk(t, vp) })
	}
}

// chatSite is a gateway on the .localhost domain with its origin on a free port, the landing
// page and the messenger, as `ct-gateway serve --domain communitytokens.localhost --origin
// http://communitytokens.localhost:<port>` runs. A box takes no waiting calls, so a third call
// while two run is busy at once (production waits up to 90 s in a queue of 20).
type chatSite struct {
	origin, boxOrigin, server string
	port                      int
	st                        *store.Store
	gw                        *gateway.Gateway
}

func startChatSite(t *testing.T) *chatSite {
	t.Helper()
	return startChatSiteWith(t, nil)
}

// startChatSiteWith is startChatSite with the gateway's handler inside wrap, when wrap is not nil.
func startChatSiteWith(t *testing.T, wrap func(http.Handler) http.Handler) *chatSite {
	t.Helper()
	st, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "ct.db"))
	if err != nil {
		t.Fatal(err)
	}
	hub := gateway.NewHub(t.Context(), st, time.Now)
	hub.PingEvery, hub.OfflineAfter, hub.MaxWaiting = 2*time.Second, chatOffline, 0
	proxy := gateway.NewProxy(hub)
	proxy.Domain = chatDomain
	gw := gateway.NewGateway(hub, proxy)
	gw.Site = web.Handler()
	gw.Chat = web.Chat()
	if err := gw.SetDonateURL(chatDonate); err != nil {
		t.Fatal(err)
	}
	var h http.Handler = gw
	if wrap != nil {
		h = wrap(gw)
	}
	srv := httptest.NewUnstartedServer(h)
	addr, ok := srv.Listener.Addr().(*net.TCPAddr)
	if !ok {
		t.Fatalf("listener address %v is not TCP", srv.Listener.Addr())
	}
	port := addr.Port
	origin := "http://" + chatDomain + ":" + strconv.Itoa(port)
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
	return &chatSite{origin: origin, boxOrigin: "http://" + chatBox + "." + chatDomain + ":" + strconv.Itoa(port),
		server: srv.URL, port: port, st: st, gw: gw}
}

// chatEngine is a stub Ollama: detection for enrollment, and chat completions that stream with a
// usage report. The last user message picks the answer: a message given to answer gets its chunks,
// "hold" waits until release is closed, "long" streams for half a minute, "ponder" streams
// reasoning and then waits until thought is closed before the poem, "overflow" answers 400 with a
// context-length error, "spill" starts an answer and ends the stream with that error, and anything
// else gets a two-line poem. It records every chat request it gets.
type chatEngine struct {
	url     string
	release chan struct{}
	thought chan struct{}
	step    chan struct{} // a stepped answer sends each chunk after its first on a receive from step

	mu     sync.Mutex
	reqs   []*chatEngineReq
	canned map[string]chatCanned
	numCtx int // the model's num_ctx in /api/show, which the card reports as served; none when 0
}

type chatCanned struct {
	chunks  []string
	stepped bool
	// finish is the finish_reason of a last chunk after the content, none when "". prompt and
	// completion are the usage report's counts, 21 and the number of chunks when 0; noUsage sends
	// no usage report.
	finish             string
	prompt, completion int
	noUsage            bool
}

// answer makes the engine answer msg with these chunks, one content delta each; when stepped, each
// chunk after the first waits for the test to send on e.step.
func (e *chatEngine) answer(msg string, stepped bool, chunks ...string) {
	e.answerWith(msg, chatCanned{chunks: chunks, stepped: stepped})
}

// answerWith makes the engine answer msg as c says.
func (e *chatEngine) answerWith(msg string, c chatCanned) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.canned[msg] = c
}

type chatEngineReq struct {
	Model    string `json:"model"`
	Stream   bool   `json:"stream"`
	Messages []struct {
		Role    string `json:"role"`
		Content string `json:"content"`
	} `json:"messages"`
	auth      string
	cancelled bool // the request ended before its answer did
}

func (e *chatEngine) requests() []chatEngineReq {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]chatEngineReq, len(e.reqs))
	for i, r := range e.reqs {
		out[i] = *r
	}
	return out
}

func startChatEngine(t *testing.T) *chatEngine {
	t.Helper()
	e := &chatEngine{release: make(chan struct{}), thought: make(chan struct{}), step: make(chan struct{}),
		canned: map[string]chatCanned{}}
	m := http.NewServeMux()
	m.HandleFunc("GET /api/version", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"version":"0.40.21"}`)
	})
	m.HandleFunc("GET /api/tags", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"models":[{"name":"qwen4:35b-a3b","details":{"parameter_size":"56.8B","quantization_level":"nvfp4"}}]}`)
	})
	m.HandleFunc("POST /api/show", func(w http.ResponseWriter, r *http.Request) {
		e.mu.Lock()
		numCtx := e.numCtx
		e.mu.Unlock()
		params := ""
		if numCtx > 0 { // the model's own num_ctx: the card shows it as the served context
			params = fmt.Sprintf(`,"parameters":"num_ctx %d"`, numCtx)
		}
		_, _ = io.WriteString(w, `{"model_info":{"qwen3moe.context_length":1048576},"capabilities":["completion","tools","thinking"]`+params+`}`)
	})
	m.HandleFunc("POST /v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		req := &chatEngineReq{auth: r.Header.Get("Authorization")}
		if err := json.NewDecoder(r.Body).Decode(req); err != nil {
			http.Error(w, "bad body", 400)
			return
		}
		e.mu.Lock()
		e.reqs = append(e.reqs, req)
		e.mu.Unlock()
		last := ""
		if n := len(req.Messages); n > 0 {
			last = req.Messages[n-1].Content
		}
		words := strings.SplitAfter(strings.ReplaceAll(chatPoem, "\n", "\n "), " ")
		for i := range words {
			words[i] = strings.Replace(words[i], "\n ", "\n", 1)
		}
		every := 60 * time.Millisecond
		delta := func(field, text string) {
			b, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"index": 0, "delta": map[string]string{field: text}}}})
			_, _ = fmt.Fprintf(w, "data: %s\n\n", b)
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
		}
		cancelled := func() {
			e.mu.Lock()
			req.cancelled = true
			e.mu.Unlock()
		}
		e.mu.Lock()
		canned, ok := e.canned[last]
		e.mu.Unlock()
		if ok {
			w.Header().Set("Content-Type", "text/event-stream")
			for i, chunk := range canned.chunks {
				if i > 0 && canned.stepped {
					select {
					case <-e.step:
					case <-r.Context().Done():
						cancelled()
						return
					}
				}
				delta("content", chunk)
			}
			if canned.finish != "" {
				b, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"index": 0, "delta": map[string]string{},
					"finish_reason": canned.finish}}})
				_, _ = fmt.Fprintf(w, "data: %s\n\n", b)
			}
			if !canned.noUsage {
				prompt, completion := cmp.Or(canned.prompt, 21), cmp.Or(canned.completion, len(canned.chunks))
				_, _ = fmt.Fprintf(w, "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":%d,\"completion_tokens\":%d}}\n\n", prompt, completion)
			}
			_, _ = io.WriteString(w, "data: [DONE]\n\n")
			return
		}
		switch {
		case strings.Contains(last, "overflow"):
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = fmt.Fprintf(w, `{"error":{"code":400,"message":%q,"type":"exceed_context_size_error"}}`, chatContextError)
			return
		case strings.Contains(last, "spill"):
			w.Header().Set("Content-Type", "text/event-stream")
			delta("content", "Partial ")
			_, _ = fmt.Fprintf(w, "data: {\"error\":{\"message\":%q}}\n\n", "Context length exceeded.")
			_, _ = io.WriteString(w, "data: [DONE]\n\n")
			return
		case strings.Contains(last, "ponder"):
			w.Header().Set("Content-Type", "text/event-stream")
			for _, part := range []string{"The user ", "asks for ", "a design. "} {
				delta("reasoning", part)
				pause(context.WithoutCancel(r.Context()), every) // paced whether or not the page stays
			}
			select {
			case <-e.thought:
			case <-r.Context().Done():
				cancelled()
				return
			}
		case strings.Contains(last, "hold"):
			select {
			case <-e.release:
			case <-r.Context().Done():
				e.mu.Lock()
				req.cancelled = true
				e.mu.Unlock()
				return
			}
			words = []string{"Here ", "now."}
		case strings.Contains(last, "long"):
			words = nil
			for i := 0; i < 400; i++ {
				words = append(words, fmt.Sprintf("word%d ", i))
			}
			every = 80 * time.Millisecond
		}
		w.Header().Set("Content-Type", "text/event-stream")
		f, ok := w.(http.Flusher)
		if !ok {
			panic("the test server's ResponseWriter cannot flush")
		}
		for _, word := range words {
			select {
			case <-r.Context().Done():
				e.mu.Lock()
				req.cancelled = true
				e.mu.Unlock()
				return
			case <-time.After(every):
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
	e.url = srv.URL
	return e
}

// chatBuffer collects output that goroutines write: the agent's lines and the gateway's log.
type chatBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *chatBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *chatBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func chatPost(t *testing.T, s *chatSite, path string, body any, hdr map[string]string, out any) {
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
		t.Fatalf("%s: %d %s", path, resp.StatusCode, msg)
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		t.Fatal(err)
	}
}

// chatEnroll enrolls the box as a producer does, with the API standing in for the page: start,
// the agent's enroll (redeem, then the token after Confirm), and Confirm with the code the agent
// prints. It returns the agent's environment for run.
func chatEnroll(t *testing.T, s *chatSite, engineURL string, out *chatBuffer) agent.Env {
	t.Helper()
	var inv bytes.Buffer
	if err := gateway.Admin(t.Context(), s.st, []string{"invite", "messenger test"}, &inv); err != nil {
		t.Fatal(err)
	}
	var st struct {
		Code          string `json:"code"`
		BrowserSecret string `json:"browser_secret"`
	}
	chatPost(t, s, "/api/enroll/start", map[string]string{"invite": strings.TrimSpace(inv.String()), "box": chatBox,
		"display_name": "Studio laptop", "location": "Vancouver"}, nil, &st)
	env := agent.Env{
		ConfigPath: filepath.Join(t.TempDir(), "config.json"),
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
	go func() { enrolled <- agent.Enroll(context.Background(), env, st.Code, s.server, chatModel) }()
	confirmRE := regexp.MustCompile(`Confirmation code: ([0-9A-HJKMNP-TV-Z]{3}-[0-9A-HJKMNP-TV-Z]{3})`)
	var confirm string
	for deadline := time.Now().Add(10 * time.Second); confirm == ""; pause(t.Context(), 100*time.Millisecond) {
		if m := confirmRE.FindStringSubmatch(out.String()); m != nil {
			confirm = m[1]
		} else if time.Now().After(deadline) {
			t.Fatalf("no confirmation code in the agent's output:\n%s", out.String())
		}
	}
	var cf map[string]any
	chatPost(t, s, "/api/enroll/confirm", map[string]string{"code": st.Code, "confirm_code": confirm},
		map[string]string{"X-Browser-Secret": st.BrowserSecret}, &cf)
	select {
	case err := <-enrolled:
		if err != nil {
			t.Fatalf("enroll: %v\n%s", err, out.String())
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("enroll did not end after Confirm:\n%s", out.String())
	}
	return env
}

// chatTab drives one Chrome tab and records what must not happen on the page.
type chatTab struct {
	t    *testing.T
	ctx  context.Context
	vp   chatViewport
	dir  string
	shot int

	mu       sync.Mutex
	problems []string
	urls     []string
	docs     []string // the page each request in urls came from
	console  []string // every console message, to search for the key
	expected []chatExpected
	csp      []string
}

type chatExpected struct {
	path   string
	status int64
}

func (p *chatTab) fail(format string, args ...any) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.problems = append(p.problems, fmt.Sprintf(format, args...))
}

// expect allows one kind of error answer for the rest of the walk: a step that shows an error on
// purpose (a busy box, an offline box).
func (p *chatTab) expect(path string, status int64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.expected = append(p.expected, chatExpected{path, status})
}

// expectRoomReads allows status as the answer to a read of any one room.
func (p *chatTab) expectRoomReads(status int64) {
	p.expect(chatAnyRoom, status)
}

// chatAnyRoom stands for the path of any one room in expect.
const chatAnyRoom = "/api/rooms/*"

func (p *chatTab) isExpected(rawURL string, status int64) bool {
	u, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, e := range p.expected {
		if ok, _ := path.Match(e.path, u.Path); ok && (status == 0 || status == e.status) {
			return true
		}
	}
	return false
}

// listen records console errors, uncaught exceptions, CSP violations and other browser log
// errors, failed requests, error answers, every console message and every URL requested.
func (p *chatTab) listen() {
	failedStatus := regexp.MustCompile(`status of (\d{3})`)
	err := chromedp.Listen(p.ctx, func(ev any) {
		switch e := ev.(type) {
		case *runtime.EventConsoleAPICalled:
			var args []string
			for _, a := range e.Args {
				args = append(args, string(a.Value)+a.Description)
			}
			p.mu.Lock()
			p.console = append(p.console, strings.Join(args, " "))
			p.mu.Unlock()
			if e.Type == runtime.ConsoleAPICalledTypeError || e.Type == runtime.ConsoleAPICalledTypeAssert {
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
			p.mu.Lock()
			p.console = append(p.console, en.Text+" "+en.URL)
			p.mu.Unlock()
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
			p.urls = append(p.urls, e.Request.URL+e.Request.URLFragment)
			p.docs = append(p.docs, e.DocumentURL)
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

func (p *chatTab) do(what string, steps ...chromedp.Action[chromedp.Void]) {
	p.t.Helper()
	if err := chromedp.Do(p.ctx, steps...); err != nil {
		p.t.Fatalf("%s: %v", what, err)
	}
}

func chatRun[T any](p *chatTab, what string, a chromedp.Action[T]) T {
	p.t.Helper()
	v, err := chromedp.Run(p.ctx, a)
	if err != nil {
		p.t.Fatalf("%s: %v", what, err)
	}
	return v
}

func (p *chatTab) eval(what, expr string) string {
	p.t.Helper()
	return chatRun(p, what, chromedp.Evaluate[string](expr))
}

func (p *chatTab) check(what, expr string) bool {
	p.t.Helper()
	return chatRun(p, what, chromedp.Evaluate[bool](expr))
}

func (p *chatTab) text(sel string) string {
	p.t.Helper()
	return strings.TrimSpace(chatRun(p, "text of "+sel, chromedp.TextContent(chromedp.CSS(sel))))
}

// wait polls a JavaScript predicate until it is true, for at most d.
func (p *chatTab) wait(what, predicate string, d time.Duration) {
	p.t.Helper()
	deadline := time.Now().Add(d)
	var err error
	for {
		_, err = chromedp.Run(p.ctx, chromedp.Poll[chromedp.Void](predicate,
			chromedp.WithPollingInterval(100*time.Millisecond), chromedp.WithPollingTimeout(time.Until(deadline))))
		// A newly loaded page can drop the context the poll started in; poll again.
		if err == nil || !strings.Contains(err.Error(), "Cannot find context") || time.Now().After(deadline) {
			break
		}
		pause(p.t.Context(), 100*time.Millisecond)
	}
	if err != nil {
		p.t.Fatalf("waiting %v for %s: %v", d, what, err)
	}
}

// waitOr is wait that reports a timeout as an error and lets the walk go on, for a check the
// steps after it do not depend on.
func (p *chatTab) waitOr(what, predicate string, d time.Duration) bool {
	p.t.Helper()
	deadline := time.Now().Add(d)
	var err error
	for {
		_, err = chromedp.Run(p.ctx, chromedp.Poll[chromedp.Void](predicate,
			chromedp.WithPollingInterval(100*time.Millisecond), chromedp.WithPollingTimeout(time.Until(deadline))))
		if err == nil || !strings.Contains(err.Error(), "Cannot find context") || time.Now().After(deadline) {
			break
		}
		pause(p.t.Context(), 100*time.Millisecond)
	}
	if err != nil {
		p.t.Errorf("waiting %v for %s: %v", d, what, err)
		return false
	}
	return true
}

// checkDonate waits for the footer's Donate line, which the page shows once the site gives it the
// payment link, and checks its words and link. The link opens a new tab, so the key and the
// conversation this tab holds in memory survive it.
func (p *chatTab) checkDonate(where string) {
	p.t.Helper()
	if !p.waitOr("the Donate line "+where, `!document.querySelector("[data-donate-line]").hidden`, 5*time.Second) {
		return
	}
	got := p.eval("the Donate line", `(() => { const l = document.querySelector("[data-donate-line]"), a = l.querySelector("a[data-donate]");
		return [a.getAttribute("href"), a.target, a.rel, a.hidden, l.closest("#about footer.foot") !== null, l.textContent.replace(/\s+/g, " ").trim()].join(" | "); })()`)
	if want := chatDonate + " | _blank | noopener noreferrer | false | true | " + chatDonateLine; got != want {
		p.t.Errorf("Donate line %s %q, want %q", where, got, want)
	}
}

// open collects the CSP violations of the page it leaves, then navigates.
func (p *chatTab) open(u string) {
	p.t.Helper()
	p.collectCSP()
	p.do("open "+u, chromedp.Navigate(u))
}

func (p *chatTab) collectCSP() {
	p.t.Helper()
	v, err := chromedp.Run(p.ctx, chromedp.Evaluate[[]string](`window.__csp || []`))
	if err != nil {
		return // no page yet
	}
	p.mu.Lock()
	p.csp = append(p.csp, v...)
	p.mu.Unlock()
}

// snap saves a screenshot of the element sel, or of the viewport when sel is "".
func (p *chatTab) snap(name, sel string) {
	p.t.Helper()
	p.shot++
	var a chromedp.Action[[]byte]
	if sel == "" {
		a = chromedp.CaptureScreenshot()
	} else {
		a = chromedp.Screenshot(chromedp.CSS(sel))
	}
	b := chatRun(p, "screenshot "+name, a)
	path := filepath.Join(p.dir, fmt.Sprintf("chat-%s-%02d-%s.png", p.vp.name, p.shot, name))
	if err := os.WriteFile(path, b, 0o600); err != nil {
		p.t.Fatal(err)
	}
	p.t.Logf("screenshot %s", path)
}

func (p *chatTab) click(sel string) {
	p.t.Helper()
	p.do("click "+sel, chromedp.Click(chromedp.CSS(sel)))
}

func (p *chatTab) typeInto(sel, s string) {
	p.t.Helper()
	p.do("type into "+sel, chromedp.SendKeys(chromedp.CSS(sel), s))
}

func newChatTab(t *testing.T, vp chatViewport) *chatTab {
	t.Helper()
	dir := filepath.Join("..", "..", "dist", "screenshots")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	old, _ := filepath.Glob(filepath.Join(dir, "chat-"+vp.name+"-*.png"))
	for _, f := range old {
		_ = os.Remove(f)
	}
	ctx := startChrome(t, 4*time.Minute, chromeOptions(int(vp.width), int(vp.height)))
	p := &chatTab{t: t, ctx: ctx, vp: vp, dir: dir}
	p.listen()
	vopts := []chromedp.EmulateViewportOption{chromedp.EmulateScale(vp.scale)}
	if vp.mobile {
		vopts = append(vopts, chromedp.EmulateMobile, chromedp.EmulateTouch)
	}
	p.do("emulate", chromedp.EmulateViewport(vp.width, vp.height, vopts...),
		chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
			_, err := cdp.Call(ctx, tg, emulation.SetEmulatedMedia, emulation.SetEmulatedMediaParams{
				Features: []*emulation.MediaFeature{{Name: "prefers-reduced-motion", Value: "reduce"}}})
			if err != nil {
				return err
			}
			// CSP violations also reach the page as events; count them in case the log misses one.
			_, err = cdp.Call(ctx, tg, page.AddScriptToEvaluateOnNewDocument, page.AddScriptToEvaluateOnNewDocumentParams{
				Source: `window.__csp = []; document.addEventListener("securitypolicyviolation",
					(e) => window.__csp.push(e.violatedDirective + " " + e.blockedURI));`})
			return err
		}))
	return p
}

// The visible conversation, its lines and its notes.
const (
	jsConvo = `document.querySelector(".convo:not([hidden])")`
	jsMetas = `[...` + jsConvo + `.querySelectorAll(".meta")].map(e => e.textContent)`
	// jsMarks is the colour of the contacts' online marks, "<colour> x<count>" when all agree.
	jsMarks = `(() => { const c = [...document.querySelectorAll("#contacts li:not([hidden]) .contact-name")].map(e => getComputedStyle(e, "::before").backgroundColor);
		return new Set(c).size === 1 ? c[0] + " x" + c.length : c.join(", "); })()`
)

func (p *chatTab) metas() []string {
	p.t.Helper()
	return chatRun(p, "notes", chromedp.Evaluate[[]string](jsMetas))
}

// lines are the visible conversation's lines, "<who> (<time>): <text>".
func (p *chatTab) lines() []string {
	p.t.Helper()
	return chatRun(p, "lines", chromedp.Evaluate[[]string](`[...`+jsConvo+`.querySelectorAll(".line")].map(e => e.textContent)`))
}

// send types a message and sends it with Enter, or with the Send button when click is set.
func (p *chatTab) send(msg string, click bool) {
	p.t.Helper()
	if click {
		p.typeInto("#message", msg)
		p.click("#send")
		return
	}
	p.typeInto("#message", msg+kb.Enter)
}

// waitAnswered waits until the visible conversation has n token lines.
func (p *chatTab) waitAnswered(n int, d time.Duration) {
	p.t.Helper()
	p.wait(fmt.Sprintf("answer %d", n), jsMetas+`.filter(t => t.includes("completion tokens")).length >= `+strconv.Itoa(n)+
		` && !document.querySelector("#send").disabled`, d)
}

func chatWalk(t *testing.T, vp chatViewport) {
	s := startChatSite(t)
	eng := startChatEngine(t)
	gwLog := &chatBuffer{}
	log.SetOutput(gwLog)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	out := &chatBuffer{}
	env := chatEnroll(t, s, eng.url, out)
	runCtx, stopAgent := context.WithCancel(context.Background())
	ran := make(chan struct{})
	go func() {
		defer close(ran)
		if err := agent.Run(runCtx, env); err != nil {
			t.Errorf("run: %v", err)
		}
	}()
	t.Cleanup(func() {
		stopAgent()
		<-ran
	})
	var k struct {
		Key string `json:"key"`
	}
	chatPost(t, s, "/api/keys", map[string]any{"accept": true, "label": "messenger"}, nil, &k)
	key := k.Key
	if !regexp.MustCompile(`^ctk_[a-z2-7]{32}$`).MatchString(key) {
		t.Fatalf("key %q", key)
	}
	creative := chatPresets["Creative Assistant"]

	// 1. The box host, opened with the key in its address, as a card's Chat link does.
	p := newChatTab(t, vp)
	p.open(s.boxOrigin + "/#k=" + key)
	p.wait("connected", `document.fonts.status === "loaded" && document.querySelector("#status").textContent === "Connected to the Vancouver Community Gateway"`,
		10*time.Second)
	if got := p.eval("address", `location.href`); got != s.boxOrigin+"/" {
		t.Errorf("address after load %q, want %q", got, s.boxOrigin+"/")
	}
	if p.check("key anywhere", `[location.href, document.URL, JSON.stringify(history.state), document.documentElement.outerHTML,
		document.querySelector("#key").value].some(v => String(v).includes("`+key[4:]+`"))`) {
		t.Error("the key is in the address, the page or a field after load")
	}
	if !p.check("no storage", `localStorage.length === 0 && sessionStorage.length === 0 && document.cookie === ""`) {
		t.Error("the page stored something")
	}
	if !p.check("key held", `document.querySelector("#key-ask").hidden && !document.querySelector("#key-held").hidden`) {
		t.Error("the key from the address is not in use")
	}
	nav := p.eval("navigation entry", `performance.getEntriesByType("navigation").map(e => e.name).join(" ")`)
	t.Logf("navigation timing entry: %q (holds the key: %v)", strings.ReplaceAll(nav, key, "ctk_<key>"), strings.Contains(nav, key))
	if got := p.text("#chat-runs"); got != "on "+chatBox+" · "+chatModel {
		t.Errorf("runs on %q", got)
	}
	runs := chatRun(p, "contact runs", chromedp.Evaluate[[]string](`[...document.querySelectorAll("#contacts li:not([hidden]) .contact")].map(b =>
		b.querySelector(".contact-name").textContent + " | " + b.querySelector(".contact-runs").textContent)`))
	if len(runs) != 4 {
		t.Errorf("contacts %q", runs)
	}
	for _, r := range runs {
		name, on, _ := strings.Cut(r, " | ")
		if _, ok := chatPresets[name]; !ok || on != "on "+chatBox+" · "+chatModel {
			t.Errorf("contact %q", r)
		}
	}
	if got := p.text("#load"); got != "0 of 2 slots in use, 0 waiting" {
		t.Errorf("load %q", got)
	}
	if got := p.eval("online marks", jsMarks); got != "rgb(57, 255, 20) x4" {
		t.Errorf("contacts' online marks %q, want green on all four", got)
	}
	if got := p.text("#box-name"); got != "Studio laptop ("+chatBox+")" {
		t.Errorf("box %q", got)
	}
	p.checkDonate("on the box host")
	checkChatPage(t, p)
	p.snap("box-host-open", "")
	p.snap("window", ".window")

	// The status bar and the box's lines are written only when what they say changes: polls that
	// find the box as it was leave them alone, so a selection or a screen reader is undisturbed.
	statusPolls := func() int {
		p.mu.Lock()
		defer p.mu.Unlock()
		n := 0
		for _, u := range p.urls {
			if strings.HasSuffix(u, "/_/status") {
				n++
			}
		}
		return n
	}
	p.do("watch the status", chromedp.Evaluate[chromedp.Void](`window.__writes = [];
		for (const sel of [".statusbar", "#contacts", "#chat-runs", "#box-fixed"]) {
			new MutationObserver((rs) => { for (const r of rs) window.__writes.push(sel + " " + r.type + " " + (r.attributeName || "")); })
				.observe(document.querySelector(sel), { subtree: true, childList: true, characterData: true, attributes: true });
		}`))
	polls := statusPolls()
	pause(t.Context(), 4500*time.Millisecond)
	if n := statusPolls() - polls; n < 2 {
		t.Errorf("%d status polls in 4.5 s, want 2 or more", n)
	}
	if writes := chatRun(p, "status writes", chromedp.Evaluate[[]string](`window.__writes`)); len(writes) > 0 {
		t.Errorf("polls that found nothing new wrote to the page %d times: %q", len(writes), writes)
	}

	// 2. Two messages: both answers stream, and the second carries the first as history.
	p.do("watch the answer grow", chromedp.Evaluate[chromedp.Void](`window.__lens = [];
		new MutationObserver(() => { const t = [...document.querySelectorAll(".convo:not([hidden]) .them .text")].pop();
			if (t) window.__lens.push(t.textContent.length); })
		.observe(document.querySelector("#transcript"), { subtree: true, childList: true, characterData: true })`))
	first := "Write two lines about sharing a laptop."
	p.send(first, false)
	p.waitAnswered(1, 15*time.Second)
	lines := p.lines()
	timeRE := `\(\d{1,2}:\d{2}\s?[AP]M\): `
	if len(lines) != 2 || !regexp.MustCompile(`^You `+timeRE+regexp.QuoteMeta(first)+`$`).MatchString(lines[0]) ||
		!regexp.MustCompile(`^Creative Assistant `+timeRE+regexp.QuoteMeta(chatPoem)+`$`).MatchString(lines[1]) {
		t.Errorf("lines %q", lines)
	}
	metaRE := regexp.MustCompile(`^21 prompt and 11 completion tokens, first token in \d+\.\d\d s$`)
	if m := p.metas(); len(m) != 1 || !metaRE.MatchString(m[0]) {
		t.Errorf("token line %q", m)
	}
	grew := chatRun(p, "answer lengths", chromedp.Evaluate[[]int](`[...new Set(window.__lens)]`))
	if len(grew) < 4 {
		t.Errorf("the first answer arrived in %d steps %v, want it streamed", len(grew), grew)
	}
	p.do("watch again", chromedp.Evaluate[chromedp.Void](`window.__lens = []`))
	second := "Now make them rhyme."
	p.send(second, true)
	p.waitAnswered(2, 15*time.Second)
	if grew := chatRun(p, "answer lengths", chromedp.Evaluate[[]int](`[...new Set(window.__lens)]`)); len(grew) < 4 {
		t.Errorf("the second answer arrived in %d steps %v, want it streamed", len(grew), grew)
	}
	reqs := eng.requests()
	if len(reqs) != 2 {
		t.Fatalf("engine got %d requests, want 2", len(reqs))
	}
	type msg struct{ role, content string }
	got := func(r chatEngineReq) []msg {
		var out []msg
		for _, m := range r.Messages {
			out = append(out, msg{m.Role, m.Content})
		}
		return out
	}
	if want := []msg{{"system", creative}, {"user", first}}; fmt.Sprint(got(reqs[0])) != fmt.Sprint(want) {
		t.Errorf("first request %q, want %q", got(reqs[0]), want)
	}
	if want := []msg{{"system", creative}, {"user", first}, {"assistant", chatPoem}, {"user", second}}; fmt.Sprint(got(reqs[1])) != fmt.Sprint(want) {
		t.Errorf("second request %q, want %q", got(reqs[1]), want)
	}
	for i, r := range reqs {
		if r.Model != chatModel || !r.Stream {
			t.Errorf("request %d: model %q, stream %v", i, r.Model, r.Stream)
		}
	}
	p.snap("conversation", "")
	p.snap("transcript", "#transcript")

	// 3. Stop: the answer stops growing, the box's request ends, and Send is back.
	p.send("Tell me a long story.", false)
	p.wait("the long answer under way", `([...`+jsConvo+`.querySelectorAll(".them .text")].pop()?.textContent || "").startsWith("word0 word1 word2")`+
		` && document.querySelectorAll(".convo:not([hidden]) .them").length === 3`, 15*time.Second)
	p.click("#stop")
	p.wait("Stopped.", jsMetas+`.includes("Stopped.")`, 5*time.Second)
	if !p.check("buttons after Stop", `!document.querySelector("#send").disabled && document.querySelector("#stop").disabled`) {
		t.Error("Send and Stop did not reset after Stop")
	}
	stoppedAt := p.eval("stopped answer", `[...`+jsConvo+`.querySelectorAll(".them .text")].pop().textContent`)
	deadline := time.Now().Add(5 * time.Second)
	for {
		rs := eng.requests()
		if len(rs) == 3 && rs[2].cancelled {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the engine's request did not end after Stop")
		}
		pause(t.Context(), 50*time.Millisecond)
	}
	pause(t.Context(), 600*time.Millisecond)
	if now := p.eval("stopped answer", `[...`+jsConvo+`.querySelectorAll(".them .text")].pop().textContent`); now != stoppedAt {
		t.Errorf("the answer grew after Stop: %d then %d characters", len(stoppedAt), len(now))
	}
	if n := len(strings.Fields(stoppedAt)); n >= 400 || n < 3 {
		t.Errorf("stopped after %d words", n)
	}
	p.snap("stopped", "")

	// 4. Another contact has its own conversation and system message; Clear empties one.
	p.click(`.contact[data-preset="coding"]`)
	if got := p.text("#chat-name"); got != "Coding Assistant" {
		t.Errorf("chat name %q", got)
	}
	if !p.check("pressed", `document.querySelector('.contact[data-preset="coding"]').getAttribute("aria-pressed") === "true" &&
		document.querySelector('.contact[data-preset="creative"]').getAttribute("aria-pressed") === "false"`) {
		t.Error("aria-pressed does not follow the chosen contact")
	}
	if got := p.text(".convo:not([hidden])"); got != "Say hello to Coding Assistant." {
		t.Errorf("new conversation %q", got)
	}
	p.send("How do I reverse a list in Go?", true)
	p.waitAnswered(1, 15*time.Second)
	if rs := eng.requests(); len(rs) != 4 || fmt.Sprint(got(rs[3])) != fmt.Sprint([]msg{{"system", chatPresets["Coding Assistant"]}, {"user", "How do I reverse a list in Go?"}}) {
		t.Errorf("coding request %q", got(rs[len(rs)-1]))
	}
	p.snap("coding-assistant", "")
	p.click(`.contact[data-preset="creative"]`)
	if n := len(p.lines()); n != 6 {
		t.Errorf("the creative conversation has %d lines after switching back, want 6", n)
	}
	p.click("#clear")
	if got := p.text(".convo:not([hidden])"); got != "Say hello to Creative Assistant." {
		t.Errorf("after Clear %q", got)
	}
	p.send("Hello again.", false)
	p.waitAnswered(1, 15*time.Second)
	if rs := eng.requests(); len(rs) != 5 || fmt.Sprint(got(rs[4])) != fmt.Sprint([]msg{{"system", creative}, {"user", "Hello again."}}) {
		t.Errorf("after Clear the request was %q", got(rs[len(rs)-1]))
	}

	// 4b. A model that reasons first: "Thinking." stands while only reasoning arrives, and the
	// answer replaces it. The reasoning is not shown.
	p.click(`.contact[data-preset="engineering"]`)
	p.send("Please ponder a design.", false)
	jsAnswerLines := `(` + jsConvo + `.querySelectorAll(".them").length)`
	if p.waitOr("Thinking.", jsMetas+`.includes("Thinking.") && `+jsAnswerLines+` === 0`, 10*time.Second) {
		p.snap("thinking", "")
	}
	close(eng.thought)
	p.waitAnswered(1, 15*time.Second)
	if m := p.metas(); slices.Contains(m, "Thinking.") || len(m) != 1 {
		t.Errorf("notes after the answer %q, want only its token line", m)
	}
	if l := p.lines(); len(l) != 2 || !strings.HasSuffix(l[1], "): "+chatPoem) {
		t.Errorf("lines after reasoning %q, want the answer alone", l)
	}

	// An engine's context-length error, as an answer and inside a stream, and a message over the
	// gateway's 1 MB: each line leads with the box and says how to go on; Clear does it.
	jsSystem := `[...` + jsConvo + `.querySelectorAll(".system")].map(e => e.textContent)`
	const clearHint = " Clear the conversation to start again."
	p.expect("/v1/chat/completions", 400)
	p.send("Read this overflow.", false)
	p.waitOr("the context error", jsSystem+`.includes("`+chatBox+`: `+chatContextError+`.`+clearHint+`")`, 10*time.Second)
	p.send("Then spill.", false)
	p.waitOr("the context error in the stream", jsSystem+`.includes("`+chatBox+`: Context length exceeded.`+clearHint+`")`, 10*time.Second)
	p.snap("context-error", "")
	p.expect("/v1/chat/completions", 413)
	p.do("a message over 1 MB", chromedp.Evaluate[chromedp.Void](`document.querySelector("#message").value = "word ".repeat(220000)`))
	p.click("#send")
	p.waitOr("request too large", jsSystem+`.includes("`+chatBox+`: This is too much for one message. Make it shorter, or send a smaller file.`+clearHint+`")`, 15*time.Second)
	if got := chatRun(p, "system lines", chromedp.Evaluate[[]string](jsSystem)); len(got) != 3 {
		t.Errorf("error lines %q, want 3", got)
	}
	p.click("#clear")
	if got := p.text(".convo:not([hidden])"); got != "Say hello to Engineering Assistant." {
		t.Errorf("after Clear %q", got)
	}
	if rs := eng.requests(); len(rs) != 8 || rs[5].Messages[len(rs[5].Messages)-1].Content != "Please ponder a design." ||
		len(rs[6].Messages) != 4 || len(rs[7].Messages) != 4 {
		t.Errorf("engine requests %d; a failed turn must stay out of the history", len(rs))
	}

	// 5. Busy: two calls hold both slots; the page shows the load and says that the computer is busy.
	held := make(chan int, 2)
	for i := 0; i < 2; i++ {
		go func() {
			b, _ := json.Marshal(map[string]any{"model": chatModel, "stream": true, "messages": []map[string]string{{"role": "user", "content": "hold"}}})
			req, _ := http.NewRequestWithContext(t.Context(), "POST", s.server+"/v1/chat/completions", bytes.NewReader(b))
			req.Header.Set("X-CT-Box", chatBox)
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer "+key)
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				held <- 0
				return
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			held <- resp.StatusCode
		}()
	}
	p.wait("both slots in use", `document.querySelector("#load").textContent === "2 of 2 slots in use, 0 waiting"`, 10*time.Second)
	p.expect("/v1/chat/completions", 429)
	p.send("Are you there?", false)
	p.waitOr("box busy", `[...`+jsConvo+`.querySelectorAll(".system")].some(e => e.textContent === "`+chatBox+`: This computer is busy with other questions. Try again in a minute, or pick another one.")`, 10*time.Second)
	p.snap("busy", "")
	close(eng.release)
	for i := 0; i < 2; i++ {
		select {
		case st := <-held:
			if st != 200 {
				t.Errorf("held call: %d", st)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("held calls did not finish")
		}
	}

	// 6. The site's /messenger, with the key in its address as the key panel links it: starts in
	// Community Pool (__pool__) mode via same-origin /v1, and lets the user pin an individual box
	// so direct cross-origin calls to the box host still work.
	p.open(s.origin + "/messenger#k=" + key)
	p.wait("connected on the site", `document.querySelector("#status").textContent === "Connected to the Vancouver Community Gateway" &&
		document.querySelector("#box-pick").value === "__pool__"`, 10*time.Second)
	if got := p.eval("address", `location.href`); got != s.origin+"/messenger" {
		t.Errorf("site address after load %q", got)
	}
	if !p.check("site layout", `!document.querySelector("#box-pick-wrap").hidden && document.querySelector("#box-fixed").hidden &&
		document.querySelector("#key-ask").hidden && document.querySelector("#model-pick").value === "auto"`) {
		t.Error("the site's messenger does not default to Community Pool with auto model, or lost the key")
	}
	if got := p.text(`#box-pick option[value="` + chatBox + `"]`); got != "\u2068Studio laptop\u2069 (\u2068"+chatBox+"\u2069) · \u2068Vancouver\u2069" {
		t.Errorf("box option %q", got)
	}
	p.checkDonate("on the site")
	checkChatPage(t, p)
	p.snap("site-open", ".window")
	// Pin the individual box to verify direct cross-origin chat and per-box offline behaviour.
	p.eval("pin chat box", `(() => {
		const pick = document.querySelector("#box-pick");
		pick.value = "`+chatBox+`";
		pick.dispatchEvent(new Event("change"));
		return pick.value;
	})()`)
	p.wait("pinned box model loaded", `document.querySelector("#box-pick").value === "`+chatBox+`" && document.querySelector("#model-pick").value === "`+chatModel+`"`, 10*time.Second)
	p.click(`.contact[data-preset="research"]`)
	p.send("What is community compute?", false)
	p.waitAnswered(1, 15*time.Second)
	if rs := eng.requests(); fmt.Sprint(got(rs[len(rs)-1])) != fmt.Sprint([]msg{{"system", chatPresets["Research Assistant"]}, {"user", "What is community compute?"}}) {
		t.Errorf("site request %q", got(rs[len(rs)-1]))
	}
	p.snap("site", "")

	// 7. The agent stops: the status bar says so, and a message gets the gateway's "box offline".
	stopped := time.Now()
	stopAgent()
	<-ran
	p.wait("offline on the site", `document.querySelector("#status").textContent === "`+chatBox+` is offline"`, chatOffline)
	t.Logf("offline on the site %.1f s after the agent stopped", time.Since(stopped).Seconds())
	p.expect("/v1/chat/completions", 503)
	p.send("Still there?", false)
	p.waitOr("box offline", `[...`+jsConvo+`.querySelectorAll(".system")].some(e => e.textContent === "`+chatBox+`: This computer is offline now. Try again later, or pick another one.")`, 10*time.Second)
	p.snap("site-offline", "")

	// The box host without a key: the paste field, then the offline answer.
	p.open(s.boxOrigin + "/")
	p.wait("offline on the box host", `document.querySelector("#status").textContent === "`+chatBox+` is offline"`, 10*time.Second)
	if !p.check("paste field", `!document.querySelector("#key-ask").hidden && document.querySelector("#key-held").hidden &&
		document.querySelector("#key").type === "password" && document.querySelector("#key").autocomplete === "off"`) {
		t.Error("no paste field without a key")
	}
	if got := chatRun(p, "get a key", chromedp.Evaluate[string](`document.querySelector("#get-key").href`)); got != s.origin+"/#get-an-api-key" {
		t.Errorf("get a key links to %q", got)
	}
	if got := p.text("#load"); got != "" {
		t.Errorf("load while offline %q", got)
	}
	if got := p.eval("offline marks", jsMarks); got != "rgb(128, 128, 128) x4" {
		t.Errorf("contacts' marks while offline %q, want grey on all four", got)
	}
	p.snap("box-host-offline", "")
	p.click("#box-start-paste")
	p.typeInto("#key", key)
	p.click("#key-use")
	if !p.check("key taken", `document.querySelector("#key-ask").hidden && document.querySelector("#key").value === ""`) {
		t.Error("the pasted key was not taken, or stays in its field")
	}
	p.send("Hello?", true)
	p.waitOr("box offline on the box host", `[...`+jsConvo+`.querySelectorAll(".system")].some(e => e.textContent === "`+chatBox+`: This computer is offline now. Try again later, or pick another one.")`, 10*time.Second)
	p.snap("box-host-offline-answer", "")
	checkChatPage(t, p)

	// What must not have happened anywhere in the walk.
	p.collectCSP()
	for _, v := range p.csp {
		p.fail("CSP violation: %s", v)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	apex, boxHost := chatDomain+":"+strconv.Itoa(s.port), chatBox+"."+chatDomain+":"+strconv.Itoa(s.port)
	crossOrigin := false
	for i, u := range p.urls {
		pu, err := url.Parse(u)
		if err != nil || pu.Scheme == "data" {
			continue
		}
		if pu.Host != apex && pu.Host != boxHost {
			p.problems = append(p.problems, "request to another site: "+u)
		}
		if pu.Host == boxHost && pu.Path == "/v1/chat/completions" && strings.HasPrefix(p.docs[i], s.origin+"/messenger") {
			crossOrigin = true
		}
		if strings.Contains(u, key[4:]) && !strings.HasSuffix(u, "#k="+key) {
			p.problems = append(p.problems, "a request URL holds the key: "+strings.ReplaceAll(u, key, "ctk_<key>"))
		}
	}
	if !crossOrigin {
		p.problems = append(p.problems, "no chat call went from the site's /messenger to the box host")
	}
	for _, c := range p.console {
		if strings.Contains(c, key[4:]) {
			p.problems = append(p.problems, "the console shows the key")
		}
	}
	for name, l := range map[string]string{"gateway log": gwLog.String(), "agent output": out.String()} {
		if strings.Contains(l, key[4:]) {
			p.problems = append(p.problems, "the "+name+" holds the key")
		}
	}
	for _, r := range eng.requests() {
		if r.auth != "" {
			p.problems = append(p.problems, "the engine got an Authorization header")
		}
	}
	for _, pr := range p.problems {
		t.Error(pr)
	}
	t.Logf("%d requests, all to %s and %s; %d engine calls", len(p.urls), apex, boxHost, len(eng.requests()))
}

// checkChatPage checks what the screenshots cannot prove: the fonts, text sizes for the room,
// contrast, one column and no sideways scroll on a phone, and a name on every control.
func checkChatPage(t *testing.T, p *chatTab) {
	t.Helper()
	fonts := chatRun(p, "fonts", chromedp.Evaluate[[]string](
		`[...document.fonts].filter(f => f.status === "loaded").map(f => f.family.replace(/"/g, ""))`))
	if !strings.Contains(strings.Join(fonts, ","), "Pixelify CT") {
		t.Errorf("fonts loaded %q, want Pixelify CT", fonts)
	}
	fam := chatRun(p, "families", chromedp.Evaluate[[]string](`["h1", ".contact-name", "#transcript", "#message", "body"]
		.map(s => s + ": " + getComputedStyle(document.querySelector(s)).fontFamily)`))
	for _, f := range fam {
		heading := strings.HasPrefix(f, "h1") || strings.HasPrefix(f, ".contact-name")
		if heading != strings.Contains(f, "Pixelify CT") || (!heading && !strings.Contains(f, "Verdana")) {
			t.Errorf("font family %q", f)
		}
	}
	minSize := 16.0
	if p.vp.width >= 1920 {
		minSize = 20
	}
	// Every piece of visible text: its size and its contrast with the background behind it.
	bad := chatRun(p, "text sizes and contrast", chromedp.Evaluate[[]string](`(() => {
		const parse = (c) => { const m = /rgba?\(([^)]+)\)/.exec(c); if (!m) return null;
			const v = m[1].split(/[\s,\/]+/).filter(Boolean).map(Number); return { r: v[0], g: v[1], b: v[2], a: v.length > 3 ? v[3] : 1 }; };
		const lum = (c) => { const f = (x) => { x /= 255; return x <= 0.04045 ? x / 12.92 : Math.pow((x + 0.055) / 1.055, 2.4); };
			return 0.2126 * f(c.r) + 0.7152 * f(c.g) + 0.0722 * f(c.b); };
		const behind = (el) => { for (let e = el; e; e = e.parentElement) { const c = parse(getComputedStyle(e).backgroundColor);
			if (c && c.a >= 1) return c; if (c && c.a > 0) return null; } return { r: 255, g: 255, b: 255, a: 1 }; };
		const out = [];
		const seen = new Set();
		const w = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT);
		while (w.nextNode()) {
			const n = w.currentNode, el = n.parentElement;
			if (!n.data.trim() || !el || seen.has(el)) continue;
			seen.add(el);
			if (!el.getClientRects().length || el.closest("[hidden], [aria-hidden=true], select, option, button:disabled")) continue;
			const cs = getComputedStyle(el);
			if (cs.visibility === "hidden") continue;
			const what = el.tagName.toLowerCase() + (el.id ? "#" + el.id : "") + (el.className ? "." + el.className : "") + " " + JSON.stringify(n.data.trim().slice(0, 24));
			if (parseFloat(cs.fontSize) < `+strconv.FormatFloat(minSize, 'f', 0, 64)+`) out.push(what + " " + cs.fontSize);
			const fg = parse(cs.color), bg = behind(el);
			if (!fg || !bg) { out.push(what + " unknown colours"); continue; }
			const a = lum(fg), b = lum(bg), ratio = (Math.max(a, b) + 0.05) / (Math.min(a, b) + 0.05);
			if (ratio < 4.5) out.push(what + " contrast " + ratio.toFixed(2));
		}
		return out;
	})()`))
	if len(bad) > 0 {
		t.Errorf("text below %.0f px or 4.5:1 at %s: %q", minSize, p.vp.name, bad)
	}
	if p.vp.mobile {
		over := chatRun(p, "sideways scroll", chromedp.Evaluate[float64](`document.documentElement.scrollWidth - window.innerWidth`))
		if over > 0 {
			t.Errorf("the page scrolls sideways by %.0f px on a phone", over)
		}
		cols := chatRun(p, "panes", chromedp.Evaluate[string](`getComputedStyle(document.querySelector(".panes")).gridTemplateColumns`))
		if strings.Contains(strings.TrimSpace(cols), " ") {
			t.Errorf("the panes have more than one column on a phone: %q", cols)
		}
	}
	// A code block scrolls sideways on purpose (overflow-x auto), so its own scroll is no cut.
	cut := chatRun(p, "cut off", chromedp.Evaluate[[]string](`[...document.querySelectorAll(".code, .transcript, .contact-plate, .toolbar, .statusbar")]
		.filter(el => el.offsetParent !== null && el.scrollWidth > el.clientWidth + 1 &&
			!(el.matches("pre.code") && getComputedStyle(el).overflowX === "auto"))
		.map(el => { const edge = el.getBoundingClientRect().right;
			const past = [...el.querySelectorAll("*")].filter(d => d.getBoundingClientRect().right > edge + 1)
				.map(d => d.tagName.toLowerCase() + (d.id ? "#" + d.id : "") + " " + Math.round(d.getBoundingClientRect().width) + "px").slice(0, 4);
			return (el.id || el.className) + " " + el.scrollWidth + ">" + el.clientWidth + " (" + past.join(", ") + ")"; })`))
	if len(cut) > 0 {
		t.Errorf("cut off sideways at %s: %q", p.vp.name, cut)
	}
	unnamed := chatRun(p, "control names", chromedp.Evaluate[[]string](`[...document.querySelectorAll("button, input, select, textarea, a[href]")]
		.filter(el => {
			const label = el.labels && el.labels.length ? el.labels[0].textContent.trim() : "";
			return !(label || el.getAttribute("aria-label") || el.getAttribute("aria-labelledby") || el.textContent.trim());
		})
		.map(el => el.outerHTML.slice(0, 80))`))
	if len(unnamed) > 0 {
		t.Errorf("controls without a name: %q", unnamed)
	}
	if p.vp.width >= 1920 {
		fits := chatRun(p, "one screen", chromedp.Evaluate[float64](`document.documentElement.scrollHeight - window.innerHeight`))
		if fits > 0 {
			t.Errorf("the messenger is %.0f px taller than the 1920x1080 screen", fits)
		}
	}
}

// TestChatCommands checks #38: the slash command line, autocomplete listbox, /help with its
// lingo glossary, unknown-command hint, // escape and zero network calls for local commands,
// on both a box host and the site's /messenger at desktop and phone sizes.
func TestChatCommands(t *testing.T) {
	if os.Getenv("CT_BROWSER") != "1" {
		t.Skip("set CT_BROWSER=1 to run the browser test: it starts headless Chrome")
	}
	for _, vp := range []chatViewport{
		{name: "1920x1080", width: 1920, height: 1080, scale: 1},
		{name: "390x844", width: 390, height: 844, scale: 2, mobile: true},
	} {
		t.Run(vp.name, func(t *testing.T) { chatCommandsWalk(t, vp) })
	}
}

func chatCommandsWalk(t *testing.T, vp chatViewport) {
	s := startChatSite(t)
	eng := startChatEngine(t)
	out := &chatBuffer{}
	env := chatEnroll(t, s, eng.url, out)
	runCtx, stopAgent := context.WithCancel(context.Background())
	ran := make(chan struct{})
	go func() {
		defer close(ran)
		if err := agent.Run(runCtx, env); err != nil {
			t.Errorf("run: %v", err)
		}
	}()
	t.Cleanup(func() {
		stopAgent()
		<-ran
	})
	var k struct {
		Key string `json:"key"`
	}
	chatPost(t, s, "/api/keys", map[string]any{"accept": true, "label": "commands"}, nil, &k)
	key := k.Key

	p := newChatTab(t, vp)

	checkOrigin := func(label, pageURL string, withKey bool) {
		p.open(pageURL)
		p.wait("connected "+label, `document.fonts.status === "loaded" && document.querySelector("#status").textContent === "Connected to the Vancouver Community Gateway"`, 10*time.Second)

		// Snapshot network count before running local commands.
		nonPollRequests := func() []string {
			p.mu.Lock()
			defer p.mu.Unlock()
			var reqs []string
			for _, u := range p.urls {
				pu, err := url.Parse(u)
				if err != nil {
					continue
				}
				switch pu.Path {
				case "/_/status", "/_/site", "/api/boxes", "/api/browser-nodes", "/api/site", "/api/stats", "/api/boxes/" + chatBox:
					continue
				}
				if strings.Contains(pu.Path, "/img/") { // the edge of a button that is pressed for the first time
					continue
				}
				reqs = append(reqs, u)
			}
			return reqs
		}
		beforeReqs := len(nonPollRequests())
		beforeEngine := len(eng.requests())

		// 1. Typing / opens the listbox and announces the selection; Escape closes it.
		p.typeInto("#message", "/")
		p.wait("listbox open", `!document.querySelector("#cmd-list").hidden && document.querySelector("#message").getAttribute("aria-expanded") === "true"`, 5*time.Second)
		if !p.check("listbox role and active option", `document.querySelector("#cmd-list").getAttribute("role") === "listbox" &&
			document.querySelectorAll('#cmd-list [role="option"]').length >= 1 &&
			document.querySelector('#cmd-list [role="option"][aria-selected="true"]') !== null &&
			document.querySelector("#message").getAttribute("aria-activedescendant") !== "" &&
			document.querySelector("#cmd-announce").textContent.includes("/help")`) {
			t.Errorf("%s: autocomplete listbox attributes or announcement missing", label)
		}
		checkChatPage(t, p)

		// Escape closes the listbox.
		p.typeInto("#message", kb.Escape)
		if !p.check("listbox closed after escape", `document.querySelector("#cmd-list").hidden && document.querySelector("#message").getAttribute("aria-expanded") === "false"`) {
			t.Errorf("%s: Escape did not close autocomplete", label)
		}

		// 2. Typing /he narrows to /help; ArrowDown + Tab chooses /help.
		p.do("clear message", chromedp.Evaluate[chromedp.Void](`document.querySelector("#message").value = ""`))
		p.typeInto("#message", "/he")
		p.wait("narrowed listbox", `!document.querySelector("#cmd-list").hidden && document.querySelectorAll('#cmd-list [role="option"]').length === 1`, 5*time.Second)
		p.typeInto("#message", kb.ArrowDown+kb.Tab)
		if got := p.eval("value after Tab", `document.querySelector("#message").value`); got != "/help" {
			t.Errorf("%s: value after Tab %q, want /help", label, got)
		}
		if !p.check("listbox closed after Tab", `document.querySelector("#cmd-list").hidden`) {
			t.Errorf("%s: Tab did not close autocomplete", label)
		}

		// 3. Enter runs /help locally with no network request and lists commands + 14 abbreviations.
		p.typeInto("#message", kb.Enter)
		p.wait("/help answer", `document.querySelectorAll(".convo:not([hidden]) .line.cmd").length >= 1`, 5*time.Second)
		helpText := p.eval("/help text", `document.querySelector(".convo:not([hidden]) .line.cmd").textContent`)
		if !p.check("cmd label", `document.querySelector(".convo:not([hidden]) .line.cmd").getAttribute("aria-label") === "Messenger"`) {
			t.Errorf("%s: command output missing screen-reader label", label)
		}
		for _, want := range []string{"/help", "BRB", "BBL", "BBS", "WB", "GTG", "TTYL", "BTW", "ROFL", "LOL", "IMO", "IMHO", "AFAIK", "IDK", "TMI"} {
			if !strings.Contains(helpText, want) {
				t.Errorf("%s: /help output missing %q", label, want)
			}
		}
		if got := strings.TrimSpace(p.eval("message cleared after /help", `document.querySelector("#message").value`)); got != "" {
			t.Errorf("%s: message box not cleared after /help: %q", label, got)
		}

		// 4. /help help shows usage for one command.
		p.do("clear message before /help help", chromedp.Evaluate[chromedp.Void](`document.querySelector("#message").value = ""`))
		p.send("/help help", true)
		p.wait("/help help answer", `document.querySelectorAll(".convo:not([hidden]) .line.cmd").length >= 2`, 5*time.Second)
		oneHelp := p.eval("/help help text", `[...document.querySelectorAll(".convo:not([hidden]) .line.cmd")].pop().textContent`)
		if !strings.Contains(oneHelp, "/help [command]") {
			t.Errorf("%s: /help help output %q missing usage", label, oneHelp)
		}

		// 5. Unknown command suggests closest command, escapes markup, and keeps input in box.
		p.send("/halp <b>raw</b>", true)
		p.wait("unknown command hint", `document.querySelectorAll(".convo:not([hidden]) .line.cmd").length >= 3`, 5*time.Second)
		unkText := p.eval("unknown text", `[...document.querySelectorAll(".convo:not([hidden]) .line.cmd")].pop().textContent`)
		if !strings.Contains(unkText, "/help") || !strings.Contains(unkText, "<b>raw</b>") {
			t.Errorf("%s: unknown command hint %q missing /help or escaped text", label, unkText)
		}
		if !p.check("no raw b element", `document.querySelector(".convo:not([hidden]) .line.cmd b") === null`) {
			t.Errorf("%s: unknown command output rendered raw HTML", label)
		}
		if got := p.eval("kept in message box", `document.querySelector("#message").value`); got != "/halp <b>raw</b>" {
			t.Errorf("%s: unknown command did not stay in message box: %q", label, got)
		}

		// Zero new non-poll network requests and zero engine calls from all local commands.
		if got := len(nonPollRequests()); got != beforeReqs {
			t.Errorf("%s: local commands made %d unexpected requests: %q", label, got-beforeReqs, nonPollRequests()[beforeReqs:])
		}
		if got := len(eng.requests()); got != beforeEngine {
			t.Errorf("%s: local commands reached the engine %d times", label, got-beforeEngine)
		}

		// 6. // escape sends a message starting with a single / to the model.
		if withKey {
			p.do("clear message for //", chromedp.Evaluate[chromedp.Void](`document.querySelector("#message").value = ""`))
			p.send("//hello world", true)
			p.waitAnswered(1, 15*time.Second)
			rs := eng.requests()
			if len(rs) != beforeEngine+1 {
				t.Fatalf("%s: //hello world made %d engine calls, want 1", label, len(rs)-beforeEngine)
			}
			last := rs[len(rs)-1]
			if got := last.Messages[len(last.Messages)-1].Content; got != "/hello world" {
				t.Errorf("%s: //hello world sent %q to model, want /hello world", label, got)
			}
		}

		checkChatPage(t, p)
	}

	// Box host without a key (local commands work before pasting a key), site /messenger with key,
	// then box host with key (real document navigation between each).
	if !vp.mobile { // on a phone the start has the whole screen until there is a key
		checkOrigin("box host no key", s.boxOrigin+"/", false)
	}
	checkOrigin("site /messenger", s.origin+"/messenger#k="+key, true)
	checkOrigin("box host with key", s.boxOrigin+"/#k="+key, true)

	p.collectCSP()
	for _, v := range p.csp {
		p.fail("CSP violation: %s", v)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, pr := range p.problems {
		t.Error(pr)
	}
}

// TestChatRooms walks a Co-Create room on the site's /messenger (ADR 0032). With no key the room
// bar says to get one and the page asks the gateway nothing. A key the gateway refuses is
// forgotten; a key that holds 3 open rooms reads the gateway's own words and stays. In a room
// opened with a key, each line and member shows the tag of the key that posted it beside the
// isolated name: a second key that types the same name is another member, on a line marked as
// someone else's, and the model's answer names the box that served it and carries the asker's tag.
// Opening and posting send the key; reading and the stream send none, and no address holds it.
func TestChatRooms(t *testing.T) {
	if os.Getenv("CT_BROWSER") != "1" {
		t.Skip("set CT_BROWSER=1 to run the browser test: it starts headless Chrome")
	}
	var mu sync.Mutex
	var calls []string // "<method> <path after /api/rooms> key=<sent>"
	s := startChatSiteWith(t, func(h http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasPrefix(r.URL.Path, "/api/rooms") {
				mu.Lock()
				calls = append(calls, fmt.Sprintf("%s %s key=%t", r.Method, strings.TrimPrefix(r.URL.Path, "/api/rooms"),
					r.Header.Get("Authorization") != ""))
				mu.Unlock()
			}
			h.ServeHTTP(w, r)
		})
	})
	roomCalls := func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(calls)
	}
	eng := startChatEngine(t)
	env := chatEnroll(t, s, eng.url, &chatBuffer{})
	runCtx, stopAgent := context.WithCancel(context.Background())
	ran := make(chan struct{})
	go func() {
		defer close(ran)
		if err := agent.Run(runCtx, env); err != nil {
			t.Errorf("run: %v", err)
		}
	}()
	t.Cleanup(func() {
		stopAgent()
		<-ran
	})
	var keys [3]string
	for i := range keys {
		var k struct {
			Key string `json:"key"`
		}
		chatPost(t, s, "/api/keys", map[string]any{"accept": true, "label": "rooms " + strconv.Itoa(i)}, nil, &k)
		keys[i] = k.Key
	}
	mine, theirs, busy := keys[0], keys[1], keys[2]
	bearerOf := func(k string) map[string]string { return map[string]string{"Authorization": "Bearer " + k} }
	for range 3 {
		var rm map[string]any
		chatPost(t, s, "/api/rooms", map[string]string{"title": "Busy"}, bearerOf(busy), &rm)
	}
	opened := len(roomCalls())

	p := newChatTab(t, chatViewport{name: "rooms", width: 1920, height: 1080, scale: 1})
	p.open(s.origin + "/messenger")
	p.wait("connected", `document.querySelector("#status").textContent === "Connected to the Vancouver Community Gateway"`, 15*time.Second)
	p.click(`.contact[data-preset="group"]`)
	p.typeInto("#room-handle", "Sev")
	const meta = `document.querySelector("#room-meta").textContent`

	// 1. No key: the room bar says to get one, with the key field's link.
	p.click("#room-new")
	p.wait("the room bar to ask for a key", meta+` === "Press Accept & Start Chatting first. Get a key"`, 5*time.Second)
	if got, want := p.eval("the room bar's link", `document.querySelector("#room-meta a").href`), s.origin+"/#get-an-api-key"; got != want {
		t.Errorf("the room bar links %q, want the key field's link %q", got, want)
	}
	if got := roomCalls()[opened:]; len(got) != 0 {
		t.Errorf("with no key the page called %q", got)
	}

	// 2. A made-up key: the gateway refuses it, and the page forgets it.
	const refused = "We do not know this key. Paste another one."
	p.expect("/api/rooms", http.StatusUnauthorized)
	p.click("#quick-start-paste")
	p.typeInto("#key", "ctk_"+strings.Repeat("a", 32))
	p.click("#key-use")
	p.click("#room-new")
	p.wait("the refusal", meta+` === "`+refused+`"`, 5*time.Second)
	if !p.check("the key is forgotten", `!document.querySelector("#key-ask").hidden && document.querySelector("#key-held").hidden &&
		document.querySelector("#key-note").textContent === "`+refused+`"`) {
		t.Fatal("the page kept a key the gateway refused")
	}

	// 3. A key that holds 3 open rooms: the room bar shows the gateway's words, and the key stays.
	p.expect("/api/rooms", http.StatusTooManyRequests)
	p.typeInto("#key", busy)
	p.click("#key-use")
	p.click("#room-new")
	p.wait("the gateway's words", meta+`.startsWith("This key has 3 open rooms")`, 5*time.Second)
	if !p.check("the key stays", `document.querySelector("#key-ask").hidden && !document.querySelector("#key-held").hidden`) {
		t.Fatal("the page forgot a key the gateway did not refuse")
	}
	p.click("#key-forget")

	// 4. A room opened with a key, and a line of mine.
	p.typeInto("#key", mine)
	p.click("#key-use")
	p.click("#room-new")
	p.wait("the room to open", `document.querySelector("#room-code-badge").textContent !== ""`, 10*time.Second)
	code := p.text("#room-code-badge")
	if !regexp.MustCompile(`^[a-z]+-[23456789abcdefghjkmnpqrstuvwxyz]{8}$`).MatchString(code) {
		t.Errorf("room code %q is not a word, a hyphen and 8 code characters", code)
	}
	p.send("hello room", false)
	// The page learns its tag from the gateway's answer to the post, which ends this fetch.
	p.wait("the answer to my post", `performance.getEntriesByType("resource").some(e => e.name.endsWith("/api/rooms/`+code+`/messages"))`, 10*time.Second)
	pause(t.Context(), 300*time.Millisecond)

	// 5. A second key posts under the same typed name.
	var their struct {
		Tag string `json:"tag"`
	}
	chatPost(t, s, "/api/rooms/"+code+"/messages", map[string]string{"author": "Sev", "text": "I am Sev too"}, bearerOf(theirs), &their)
	const jsRoomLines = `[...` + jsConvo + `.querySelectorAll(".line")].map(e => e.className + " | " + e.textContent)`
	p.wait("their line", jsRoomLines+`.length >= 2`, 10*time.Second)

	// 6. Ask AI, past the gap between posts.
	pause(t.Context(), roomGap)
	p.click("#ask-ai")
	p.wait("the model's line", jsRoomLines+`.length >= 3`, 20*time.Second)

	lines := chatRun(p, "room lines", chromedp.Evaluate[[]string](jsRoomLines))
	if len(lines) != 3 {
		t.Fatalf("room lines %q, want 3", lines)
	}
	m := regexp.MustCompile(`^line you \| \x{2068}Sev\x{2069} #([a-z2-7]{5}) \([^)]*\): hello room$`).FindStringSubmatch(lines[0])
	if m == nil {
		t.Fatalf("my line %q", lines[0])
	}
	myTag := m[1]
	if their.Tag == myTag || !regexp.MustCompile(`^line them \| \x{2068}Sev\x{2069} #`+their.Tag+` \([^)]*\): I am Sev too$`).MatchString(lines[1]) {
		t.Errorf("their line %q, want theirs with tag %q beside mine %q", lines[1], their.Tag, myTag)
	}
	if !regexp.MustCompile(`^line them \| ` + chatBox + ` · \x{2068}` + regexp.QuoteMeta(chatModel) + `\x{2069} #` + myTag + ` \([^)]*\): Two screens glow`).MatchString(lines[2]) {
		t.Errorf("the model's line %q, want %s, the model and my tag %q", lines[2], chatBox, myTag)
	}
	if got, want := p.text("#room-meta"), "Connected live · Participants: \u2068Sev\u2069 #"+myTag+", \u2068Sev\u2069 #"+their.Tag; got != want {
		t.Errorf("room bar %q, want %q", got, want)
	}

	var gets, posts int
	for _, c := range roomCalls()[opened:] {
		switch {
		case strings.HasPrefix(c, "GET ") && strings.HasSuffix(c, " key=false"):
			gets++
		case strings.HasPrefix(c, "POST ") && strings.HasSuffix(c, " key=true"):
			posts++
		default:
			t.Errorf("room call %q: posts send the key, reads send none", c)
		}
	}
	// Posts: three opens (refused, at the limit, mine), my line, their line and the model's line.
	if !slices.Contains(roomCalls(), "GET /"+code+"/stream key=false") || gets < 2 || posts != 6 {
		t.Errorf("room calls %q, want the stream, a read and 6 posts", roomCalls()[opened:])
	}
	if !p.check("no storage", `localStorage.length === 0 && sessionStorage.length === 0 && document.cookie === ""`) {
		t.Error("the page stored something")
	}
	p.collectCSP()
	for _, v := range p.csp {
		p.fail("CSP violation: %s", v)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, u := range p.urls {
		for _, k := range keys {
			if strings.Contains(u, k[4:]) {
				t.Errorf("a key is in the address %s", u)
			}
		}
	}
	for _, pr := range p.problems {
		t.Error(pr)
	}
}

// roomReads is how often one address may read Co-Create rooms in a minute, and roomStreams how many
// room streams it may hold open (#373).
const (
	roomReads   = 300
	roomStreams = 150
)

// chatRoomTab opens the messenger on the room contact with a new key in use. It returns the tab and
// the key.
func chatRoomTab(t *testing.T, s *chatSite, name string) (*chatTab, string) {
	t.Helper()
	var k struct {
		Key string `json:"key"`
	}
	chatPost(t, s, "/api/keys", map[string]any{"accept": true, "label": name}, nil, &k)
	p := newChatTab(t, chatViewport{name: name, width: 1920, height: 1080, scale: 1})
	p.open(s.origin + "/messenger")
	p.wait("the room contact", `document.querySelector('.contact[data-preset="group"]').offsetParent !== null`, 5*time.Second)
	p.click(`.contact[data-preset="group"]`)
	p.typeInto("#room-handle", "Sev")
	p.click("#quick-start-paste")
	p.typeInto("#key", k.Key)
	p.click("#key-use")
	return p, k.Key
}

func chatOpenRoom(t *testing.T, s *chatSite, key string) string {
	t.Helper()
	var rm struct {
		Code string `json:"code"`
	}
	chatPost(t, s, "/api/rooms", map[string]string{"title": "Limits"}, map[string]string{"Authorization": "Bearer " + key}, &rm)
	return rm.Code
}

// chatGetRoom reads path under /api/rooms/ from the page's own address and wants a 200. The caller
// closes the body.
func chatGetRoom(t *testing.T, s *chatSite, path string) io.ReadCloser {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, s.server+"/api/rooms/"+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		_ = resp.Body.Close()
		t.Fatalf("GET /api/rooms/%s: status %d", path, resp.StatusCode)
	}
	return resp.Body
}

func chatSpendRoomReads(t *testing.T, s *chatSite, code string, n int) {
	t.Helper()
	for range n {
		body := chatGetRoom(t, s, code)
		_, _ = io.Copy(io.Discard, body)
		_ = body.Close()
	}
}

// TestChatRoomStreamRefused: the page joins a room and the gateway refuses its stream. An
// EventSource that is refused stays closed, so the room bar says that live updates stopped and what
// to do, which depends on why.
func TestChatRoomStreamRefused(t *testing.T) {
	if os.Getenv("CT_BROWSER") != "1" {
		t.Skip("set CT_BROWSER=1 to run the browser test: it starts headless Chrome")
	}
	for _, c := range []struct {
		name string
		// before runs with the page ready to join; gone sends the page's stream, and each room read
		// after it, to a code that opens no room.
		before func(t *testing.T, s *chatSite, code string)
		gone   bool
		status int64 // the stream's answer
		again  int64 // the answer to the read that follows it
		want   string
	}{
		{name: "too many reads", status: http.StatusTooManyRequests, again: http.StatusTooManyRequests,
			before: func(t *testing.T, s *chatSite, code string) { chatSpendRoomReads(t, s, code, roomReads-1) },
			want:   "Live updates stopped. Leave the room, wait a minute, then join again."},
		{name: "too many streams", status: http.StatusTooManyRequests, again: http.StatusOK,
			before: func(t *testing.T, s *chatSite, code string) {
				for range roomStreams {
					body := chatGetRoom(t, s, code+"/stream")
					t.Cleanup(func() { _ = body.Close() })
				}
			},
			want: "Live updates stopped. Too many people may be watching from this address. Leave the room and join again later."},
		{name: "room gone", status: http.StatusNotFound, again: http.StatusNotFound, gone: true,
			want: "This room has closed. Copy what you want to keep: leaving clears it from this page."},
	} {
		t.Run(c.name, func(t *testing.T) {
			var gone atomic.Bool
			s := startChatSiteWith(t, func(h http.Handler) http.Handler {
				return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if rest, ok := strings.CutPrefix(r.URL.Path, "/api/rooms/"); ok && c.gone && r.Method == http.MethodGet {
						_, sub, stream := strings.Cut(rest, "/")
						if stream {
							gone.Store(true)
							sub = "/" + sub
						}
						if gone.Load() {
							r = r.Clone(r.Context())
							r.URL.Path = "/api/rooms/cedar-22222222" + sub
						}
					}
					h.ServeHTTP(w, r)
				})
			})
			p, key := chatRoomTab(t, s, "room stream refused")
			code := chatOpenRoom(t, s, key)
			p.typeInto("#room-code-in", code)
			if c.before != nil {
				c.before(t, s, code)
			}
			p.expect("/api/rooms/"+code+"/stream", c.status)
			p.expect("/api/rooms/"+code, c.again)
			p.click("#room-join")

			says := fmt.Sprintf(`document.querySelector("#room-meta").textContent.startsWith(%q)`, c.want)
			if !p.waitOr("the room bar to say what to do", says, 5*time.Second) {
				t.Fatalf("the room bar says %q, want %q", p.text("#room-meta"), c.want)
			}
			if !c.gone {
				p.send("anyone here?", false)
				p.wait("the member list to show my post", `/#[a-z2-7]{5}/.test(document.querySelector("#room-meta").textContent)`, 10*time.Second)
				if !p.check("the room bar after a post", says) {
					t.Errorf("after a post the room bar says %q", p.text("#room-meta"))
				}
			}
			p.done()
		})
	}
}

// TestChatRoomKeepsCodeWhenRefused: opening a room spends no read, so a person at the read limit
// opens one and is refused its first read. The code stays in the box, ready to join a minute later,
// for a new room and for an invite link.
func TestChatRoomKeepsCodeWhenRefused(t *testing.T) {
	if os.Getenv("CT_BROWSER") != "1" {
		t.Skip("set CT_BROWSER=1 to run the browser test: it starts headless Chrome")
	}
	s := startChatSite(t)
	p, key := chatRoomTab(t, s, "room code kept")
	code := chatOpenRoom(t, s, key)
	chatSpendRoomReads(t, s, code, roomReads)

	const refused = `document.querySelector("#room-meta").textContent.startsWith("Too many room reads from this address. Try again in a minute.")`
	const field = `document.querySelector("#room-code-in").value`
	p.expectRoomReads(http.StatusTooManyRequests)
	p.click("#room-new")
	p.wait("the new room's read to be refused", refused, 5*time.Second)
	if !p.check("the new room's code in the box", `/^[a-z]+-[2-9a-z]{8}$/.test(`+field+`)`) {
		t.Error("the new room's code is not in the code box")
	}

	p.open(s.origin + "/messenger?invite#room=" + code)
	p.wait("the invited room's read to be refused", refused, 5*time.Second)
	if !p.check("the invited room's code in the box", field+` === "`+code+`"`) {
		t.Error("the invite's code is not in the code box")
	}
	p.done()
}

// roomGap is longer than the gateway's gap between one key's room posts (400 ms).
const roomGap = 500 * time.Millisecond
