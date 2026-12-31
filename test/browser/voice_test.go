// Every mode of the Public AI Messenger in headless Chrome, typed and spoken: an image or video
// request that skips the chat boxes, the end of each hands-free turn (spoken, then listening
// again), and quorum and peer review with boxes that never answer (#396, ADR 0055).
//
//	CT_BROWSER=1 go test -v -count=1 -run 'TestChatMediaIntent|TestChatVoice|TestQuorum' ./test/browser/
package browser

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"

	"github.com/past5/communitytokens.org/internal/agent"
)

// modeSetup runs before the page's own script. The page's long waits (8 s to 5 minutes) pass in a
// few seconds, and a stand-in microphone hears a clip as soon as a recording stops. __listens counts
// the times the page began to listen, __live the microphones now open, and __plays the clips
// started. A test sets __mic and __decode (ms the microphone and the decoder take), __play
// ("refuse", or "hold" for a clip that plays until the test ends it) and __offline.
const modeSetup = `(() => {
	const later = window.setTimeout.bind(window);
	const quick = { 8000: 400, 45000: 1500, 60000: 1500, 120000: 2000, 150000: 5000, 300000: 2500 };
	window.setTimeout = (fn, ms, ...args) => later(fn, quick[ms] || ms, ...args);
	window.__listens = 0;
	class StubRecorder extends EventTarget {
		constructor() { super(); this.state = "inactive"; this.mimeType = "audio/webm"; }
		start() { this.state = "recording"; window.__listens++; }
		stop() {
			this.state = "inactive";
			later(() => {
				const e = new Event("dataavailable");
				e.data = new Blob(["clip"], { type: "audio/webm" });
				this.dispatchEvent(e);
				this.dispatchEvent(new Event("stop"));
			}, 0);
		}
		static isTypeSupported(t) { return t === "audio/webm"; }
	}
	window.MediaRecorder = StubRecorder;
	const wait = (ms) => new Promise((done) => later(done, ms || 0));
	window.__live = 0;
	if (navigator.mediaDevices) {
		navigator.mediaDevices.getUserMedia = async () => {
			await wait(window.__mic);
			window.__live++;
			let on = true;
			const track = { stop() { if (on) { on = false; window.__live--; } } };
			return { getTracks: () => [track] };
		};
	}
	const decode = AudioContext.prototype.decodeAudioData;
	AudioContext.prototype.decodeAudioData = async function (raw) {
		await wait(window.__decode);
		return decode.call(this, raw);
	};
	const media = HTMLMediaElement.prototype, play = media.play, stop = media.pause;
	window.__plays = 0;
	media.play = function () {
		window.__plays++;
		window.__clip = this;
		this.held = window.__play === "hold";
		if (window.__play === "refuse") {
			return Promise.reject(new DOMException("play() needs a tap first", "NotAllowedError"));
		}
		return this.held ? Promise.resolve() : play.call(this);
	};
	media.pause = function () { this.held = false; stop.call(this); };
	const call = window.fetch.bind(window);
	window.fetch = (url, ...rest) => window.__offline && String(url).includes("/v1/") ?
		Promise.reject(new TypeError("Failed to fetch")) : call(url, ...rest);
})();`

// modeCall is one call an engine got. kind is chat, panel, synthesis, review, image, video,
// speech or transcription.
type modeCall struct {
	box, kind, body string
}

// modeSite is a gateway with stub boxes whose answers a test sets as it goes.
type modeSite struct {
	*chatSite
	t     *testing.T
	p     *chatTab
	key   string
	count int // its boxes

	mu     sync.Mutex
	calls  []modeCall
	gone   []string                 // "<box> <kind>" of each hung call the page gave up on
	hang   map[string]bool          // "<box> <kind>" that never answers
	slow   map[string]time.Duration // how long "<box> <kind>" takes to answer
	refuse map[string]string        // a path the gateway answers 503, and the words
	fail   map[string]bool          // "<box> <kind>" that answers 500
	stall  map[string]bool          // "<box> <kind>" that sends a 503 header and a body with no end
	heard  string                   // the next transcript
	answer string                   // what a chat box says, "" for the usual words
	badWAV bool                     // the speech box sends a clip that does not decode
	jobs   bool                     // a video box answers with a job, which is done when first asked about
	trips  []int                    // what the gateway answers the next reads of a video job: a status, 0 for a dropped connection, tripCut for one dropped inside the answer, -1 for the answer itself
	files  int                      // how many reads of a video job's file came
	spoken []string                 // what the speech box was asked to say
}

// tripCut is a read of a video job whose connection drops after the first bytes of its answer.
const tripCut = -2

func (m *modeSite) set(f func()) {
	m.mu.Lock()
	defer m.mu.Unlock()
	f()
}

// reset clears what the last step set and recorded.
func (m *modeSite) reset() {
	m.set(func() {
		m.calls, m.gone, m.spoken = nil, nil, nil
		m.hang, m.slow, m.refuse = map[string]bool{}, map[string]time.Duration{}, map[string]string{}
		m.fail, m.stall = map[string]bool{}, map[string]bool{}
		m.answer, m.badWAV, m.jobs, m.trips = "", false, false, nil
		m.files = 0
	})
}

func (m *modeSite) never(boxes ...string) {
	m.set(func() {
		for _, b := range boxes {
			m.hang[b] = true
		}
	})
}

// boxesCalled lists the boxes that got a call of this kind, in the order the calls came.
func (m *modeSite) boxesCalled(kind string) []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []string
	for _, c := range m.calls {
		if c.kind == kind {
			out = append(out, c.box)
		}
	}
	return out
}

func (m *modeSite) said() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return strings.Join(m.spoken, "\n")
}

func (m *modeSite) gaveUp(call string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Contains(m.gone, call)
}

func (m *modeSite) until(what string, ok func() bool) {
	m.t.Helper()
	for deadline := time.Now().Add(10 * time.Second); !ok(); pause(m.t.Context(), 50*time.Millisecond) {
		if time.Now().After(deadline) {
			m.t.Fatalf("waited 10s for %s; the stage says %q", what, m.p.text("#voice-stage-status"))
		}
	}
}

func modeKind(path, body string) string {
	switch {
	case strings.HasSuffix(path, "/images/generations"):
		return "image"
	case strings.HasSuffix(path, "/videos"):
		return "video"
	case strings.HasSuffix(path, "/audio/speech"):
		return "speech"
	case strings.HasSuffix(path, "/audio/transcriptions"):
		return "transcription"
	case strings.Contains(body, "independent peer reviewer"):
		return "review"
	case strings.Contains(body, "consensus synthesizer"):
		return "synthesis"
	case strings.Contains(body, "distributed community AI quorum"):
		return "panel"
	}
	return "chat"
}

// engine is one box's stub engine, which lists models and answers every kind of call.
func (m *modeSite) engine(box, models string) *httptest.Server {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/models", func(w http.ResponseWriter, r *http.Request) {
		list := []map[string]string{}
		for _, id := range strings.Split(models, ",") {
			list = append(list, map[string]string{"id": id, "object": "model"})
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"object": "list", "data": list})
	})
	answer := func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(io.LimitReader(r.Body, 2<<20))
		c := modeCall{box: box, kind: modeKind(r.URL.Path, string(b)), body: string(b)}
		id := c.box + " " + c.kind
		m.mu.Lock()
		m.calls = append(m.calls, c)
		hang, slow, heard, jobs := m.hang[id], m.slow[id], m.heard, m.jobs
		fail, stall, said, badWAV := m.fail[id], m.stall[id], m.answer, m.badWAV
		m.mu.Unlock()
		if hang {
			<-r.Context().Done()
			m.set(func() { m.gone = append(m.gone, id) })
			return
		}
		if slow > 0 {
			pause(r.Context(), slow)
		}
		if fail {
			http.Error(w, `{"error":{"message":"out of memory"}}`, http.StatusInternalServerError)
			return
		}
		if stall {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = io.WriteString(w, `{"error":`)
			_ = http.NewResponseController(w).Flush()
			<-r.Context().Done()
			return
		}
		reply := ""
		switch c.kind {
		case "image":
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{"created":1,"data":[{"b64_json":%q}]}`, base64.StdEncoding.EncodeToString(tinyPNG))
			return
		case "video":
			if jobs {
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"id":"job_1","status":"queued"}`)
				return
			}
			w.Header().Set("Content-Type", "video/mp4")
			_, _ = w.Write([]byte("fake-mp4-stream"))
			return
		case "speech":
			var req struct {
				Input string `json:"input"`
			}
			_ = json.Unmarshal(b, &req)
			m.set(func() { m.spoken = append(m.spoken, req.Input) })
			w.Header().Set("Content-Type", "audio/wav")
			if badWAV {
				_, _ = io.WriteString(w, "not a clip")
				return
			}
			_, _ = w.Write(tinyWAV)
			return
		case "transcription":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{"text": heard})
			return
		case "review":
			reply = "**CONFIRMED:** the answer holds, says " + box + "."
		case "synthesis":
			reply = "**Consensus** put together by " + box + "."
		case "panel":
			reply = "A panel answer from " + box + "."
		default:
			reply = "A chat answer from " + box + "."
			if said != "" {
				reply = said
			}
		}
		if !strings.Contains(c.body, `"stream":true`) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"index": 0,
				"message": map[string]string{"role": "assistant", "content": reply}}}})
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		chunk, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"index": 0, "delta": map[string]string{"content": reply}}}})
		_, _ = fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", chunk)
	}
	// The agent reads a box's capabilities from the paths its engine serves.
	for model, path := range map[string]string{"qwen-peer": "/v1/chat/completions", "z-image-turbo": "/v1/images/generations",
		"wan-video": "/v1/videos", "kokoro": "/v1/audio/speech", "whisper": "/v1/audio/transcriptions"} {
		if strings.Contains(models, model) {
			mux.HandleFunc("POST "+path, answer)
		}
	}
	mux.HandleFunc("GET /v1/videos/job_1", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"job_1","status":"completed"}`)
	})
	mux.HandleFunc("GET /v1/videos/job_1/content", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "video/mp4")
		_, _ = io.WriteString(w, "fake-mp4-stream")
	})
	srv := httptest.NewServer(mux)
	m.t.Cleanup(func() {
		srv.CloseClientConnections()
		srv.Close()
	})
	return srv
}

// startModeSite starts a gateway with one box for each "<name>=<models>" and opens /messenger on it.
func startModeSite(t *testing.T, vpName string, boxes ...string) *modeSite {
	t.Helper()
	if os.Getenv("CT_BROWSER") != "1" {
		t.Skip("set CT_BROWSER=1 to run the browser test: it starts headless Chrome")
	}
	m := &modeSite{t: t}
	m.reset()
	m.chatSite = startChatSiteWith(t, func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			m.mu.Lock()
			words, refused := m.refuse[r.URL.Path]
			trip := -1
			if r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/v1/videos/") {
				if strings.HasSuffix(r.URL.Path, "/content") {
					m.files++
				}
				if len(m.trips) > 0 {
					trip, m.trips = m.trips[0], m.trips[1:]
				}
			}
			m.mu.Unlock()
			if trip == tripCut {
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("Content-Length", "100")
				_, _ = io.WriteString(w, `{"id":`)
				_ = http.NewResponseController(w).Flush()
			}
			if trip == 0 || trip == tripCut {
				panic(http.ErrAbortHandler)
			}
			if trip > 0 {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(trip)
				_, _ = io.WriteString(w, `{"error":{"message":"not now"}}`)
				return
			}
			if refused && r.Method == http.MethodPost {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusServiceUnavailable)
				_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"message": words}})
				return
			}
			next.ServeHTTP(w, r)
		})
	})
	for _, b := range boxes {
		name, models, _ := strings.Cut(b, "=")
		env := chatEnrollNamed(t, m.chatSite, name, name, m.engine(name, models).URL, models)
		ctx, stop := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() {
			defer close(done)
			if err := agent.Run(ctx, env); err != nil {
				t.Errorf("run %s: %v", name, err)
			}
		}()
		t.Cleanup(func() {
			stop()
			<-done
		})
	}
	var k struct {
		Key string `json:"key"`
	}
	chatPost(t, m.chatSite, "/api/keys", map[string]any{"accept": true, "label": "modes"}, nil, &k)
	m.key = k.Key
	m.p = newChatTab(t, chatViewport{name: vpName, width: 1280, height: 900, scale: 1})
	m.p.do("modes setup", chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
		_, err := cdp.Call(ctx, tg, page.AddScriptToEvaluateOnNewDocument,
			page.AddScriptToEvaluateOnNewDocumentParams{Source: modeSetup})
		return err
	}))
	m.count = len(boxes)
	m.fresh()
	t.Cleanup(func() {
		m.p.mu.Lock()
		defer m.p.mu.Unlock()
		for _, bad := range m.p.problems {
			if strings.Contains(bad, "uncaught exception") {
				t.Error(bad)
			}
		}
	})
	return m
}

// fresh opens the messenger anew, once every box is online.
func (m *modeSite) fresh() {
	m.t.Helper()
	m.reset()
	m.p.open("about:blank") // the address below differs from the open page's by its fragment alone
	m.p.open(m.origin + "/messenger#k=" + m.key)
	m.p.wait("every box online", `document.querySelector("#box-pick").value === "__pool__" &&
		document.querySelector("#load").textContent.includes("`+strconv.Itoa(m.count)+` online boxes")`, 15*time.Second)
}

const (
	jsText   = jsConvo + `.textContent`
	jsImages = jsConvo + `.querySelectorAll(".media-img").length`
	jsStage  = `document.querySelector("#voice-stage").dataset.phase`
)

func jsStageSays(words string) string {
	return `document.querySelector("#voice-stage-status").textContent.includes(` + strconv.Quote(words) + `)`
}

// listening waits until hands-free voice listens.
func (m *modeSite) listening(what string) {
	m.t.Helper()
	if !m.p.waitOr("listening "+what, jsStage+` === "listening"`, 10*time.Second) {
		m.t.Fatalf("the stage says %q, over %q", m.p.text("#voice-stage-status"), m.p.eval("conversation", jsText))
	}
}

// say speaks one request in voice mode: it starts to listen when it has to, and the stub
// transcription hears words.
func (m *modeSite) say(words string) {
	m.t.Helper()
	m.set(func() { m.heard = words })
	if m.p.check("text mode", `document.querySelector("#voice-stage").hidden`) {
		m.p.click("#chat-mode-voice")
	} else if m.p.eval("phase", jsStage) != "listening" {
		m.p.click("#voice-talk-btn")
	}
	m.listening("before " + words)
	m.p.eval("forget earlier listening", `String(window.__listens = 0)`)
	m.p.click("#voice-talk-btn")
}

// heardAgain waits until the page has said each of want, then listens again.
func (m *modeSite) heardAgain(want ...string) {
	m.t.Helper()
	for _, w := range want {
		m.until("the page to say "+strconv.Quote(w), func() bool { return strings.Contains(m.said(), w) })
	}
	m.p.wait("listening again", `window.__listens === 1 && `+jsStage+` === "listening"`, 10*time.Second)
}

// TestChatMediaIntentSkipsChatRound: with a chat box that never answers, a typed image or video
// request is made at once and no chat call leaves. The history holds the turn with no box
// credited. A look-alike goes to chat and stays an answer, and a box picked by hand makes the
// image itself when it can.
func TestChatMediaIntentSkipsChatRound(t *testing.T) {
	m := startModeSite(t, "media-first", "box-chat=qwen-peer", "img-a=z-image-turbo", "img-b=z-image-turbo", "box-video=wan-video")
	p := m.p

	m.never("box-chat chat")
	p.send("Hey, can you draw me a red fox?", true)
	p.wait("the image", jsImages+` === 1`, 15*time.Second)
	p.send("Make a short video of a wave", true)
	p.wait("the video", jsConvo+`.querySelectorAll(".media-video").length === 1`, 15*time.Second)
	if got := m.boxesCalled("chat"); len(got) != 0 {
		t.Errorf("chat calls went to %v, want none", got)
	}

	m.reset()
	p.send("What is in this picture?", true)
	p.wait("a chat answer", jsText+`.includes("A chat answer from box-chat.")`, 15*time.Second)
	m.mu.Lock()
	body := m.calls[0].body
	m.mu.Unlock()
	for _, want := range []string{"Hey, can you draw me a red fox?", "[Generated image: red fox]", "[Generated video: a wave]"} {
		if !strings.Contains(body, want) {
			t.Errorf("the history sent to chat lacks %q: %s", want, body)
		}
	}
	if p.check("handoff", jsText+`.includes("Context carried from")`) {
		t.Error("the page credits a box with a chat it did not have")
	}

	p.send("Paint a picture of the economy", true)
	p.wait("a second chat answer", jsConvo+`.querySelectorAll(".line.them").length === 2 && !document.querySelector("#send").hidden`, 15*time.Second)
	if n := p.eval("images", `String(`+jsImages+`)`); n != "1" {
		t.Errorf("%s images after a figure of speech, want 1", n)
	}

	m.reset()
	p.eval("pick img-b", `(() => { const s = document.querySelector("#box-pick"); s.value = "img-b"; s.dispatchEvent(new Event("change")); return s.value; })()`)
	p.wait("img-b picked", `document.querySelector("#model-pick").value === "z-image-turbo"`, 10*time.Second)
	p.send("Draw me a blue whale", true)
	p.wait("the image from img-b", jsImages+` === 2`, 15*time.Second)
	if got := m.boxesCalled("image"); !slices.Equal(got, []string{"img-b"}) {
		t.Errorf("the image was made by %v, want the picked box img-b", got)
	}
}

// TestChatVideoJobOutlivesAnInterruption (ADR 0111): the page asks again when a read of its video job
// meets a dropped connection, before the answer or inside it, a box that is away or a busy one, so a
// finished video still arrives. Its progress line says so meanwhile. A job the gateway does not know
// ends the wait at once, and so does a file that the box could not give.
func TestChatVideoJobOutlivesAnInterruption(t *testing.T) {
	m := startModeSite(t, "video-job", "box-chat=qwen-peer", "box-video=wan-video")
	// A 200 here is an answer with no status, which leaves the job at work.
	m.set(func() {
		m.jobs, m.trips = true, []int{0, 503, 200, 200, 200, tripCut, 502, 504, 429, -1, 503, tripCut, 0}
	})
	m.p.send("/video a wave", true)
	const line = jsConvo + `.querySelector(".progress-wrap .meta")?.textContent`
	m.p.wait("the line to say it asks again", line+`?.includes("asking again")`, 15*time.Second)
	m.p.wait("the line to go on", line+`?.includes("asking again") === false`, 15*time.Second)
	m.p.wait("the video", jsConvo+`.querySelectorAll(".media-video").length === 1`, 60*time.Second)
	if got := m.boxesCalled("video"); len(got) != 1 {
		t.Errorf("%d video calls, want the one job", len(got))
	}

	m.set(func() { m.trips = []int{404} })
	m.p.send("/video a hill", true)
	m.p.wait("the refusal", jsText+`.includes("not now")`, 15*time.Second)

	for _, status := range []int{502, 504} {
		m.fresh()
		m.set(func() { m.jobs, m.trips = true, []int{-1, status} })
		m.p.send("/video a lake", true)
		m.p.wait("the word that the file failed", jsText+`.includes("not now")`, 15*time.Second)
		m.mu.Lock()
		if m.files != 1 {
			t.Errorf("after a %d the page asked for the file %d times, want once", status, m.files)
		}
		m.mu.Unlock()
	}
}

// TestChatVoiceModes: in hands-free voice every mode ends the same way. The result is spoken and
// the page listens again; a failure is spoken and the page pauses and says why; Stop, text mode
// and another conversation work while a mode runs.
func TestChatVoiceModes(t *testing.T) {
	m := startModeSite(t, "voice-modes", "box-a=qwen-peer", "box-b=qwen-peer", "box-c=qwen-peer",
		"box-audio=kokoro,whisper", "box-image=z-image-turbo", "box-video=wan-video")
	p := m.p
	step := func(name string, f func(t *testing.T)) {
		t.Helper()
		t.Run(name, func(t *testing.T) {
			m.t, p.t = t, t
			m.fresh()
			f(t)
		})
		m.t, p.t = t, t
	}
	everyChatBoxHangs := func() { m.never("box-a chat", "box-b chat", "box-c chat") }

	step("chat", func(t *testing.T) {
		m.say("Tell me about the harbour")
		m.heardAgain("A chat answer from box-")
	})
	step("image", func(t *testing.T) {
		everyChatBoxHangs()
		m.set(func() { m.slow["box-image image"] = time.Second })
		m.say("Can you make a picture of a red fox?")
		p.wait("what it is doing", jsStageSays("Making your image..."), 10*time.Second)
		m.heardAgain("Your image is ready.")
		if got := m.boxesCalled("chat"); len(got) != 0 {
			t.Errorf("chat calls went to %v, want none", got)
		}
		if n := p.eval("images", `String(`+jsImages+`)`); n != "1" {
			t.Errorf("%s images on the page, want 1", n)
		}
		p.snap("voice-after-image", "")
	})
	step("video", func(t *testing.T) {
		everyChatBoxHangs()
		m.say("Make me a video of waves crashing")
		m.heardAgain("Your video is ready.")
	})
	step("quorum", func(t *testing.T) {
		everyChatBoxHangs()
		m.set(func() { m.slow["box-c panel"] = 2500 * time.Millisecond })
		m.say("Ask the quorum who built the harbour")
		p.wait("what it is doing", jsStageSays("Asking 3 boxes..."), 10*time.Second)
		m.heardAgain("Consensus put together by box-") // the ** marks are gone, as in a chat answer
		if got := m.boxesCalled("chat"); len(got) != 0 {
			t.Errorf("chat calls went to %v, want none", got)
		}
		p.snap("voice-after-quorum", "")
	})
	step("peer review", func(t *testing.T) {
		m.say("Tell me about the harbour")
		m.heardAgain("A chat answer from box-")
		m.say("Can you peer review your last answer?")
		m.heardAgain("Confirmed by 2 of 2", "the answer holds, says box-")
	})
	step("stop during an image", func(t *testing.T) {
		m.never("box-image image")
		m.say("Draw me a green heron")
		p.wait("what it is doing", jsStageSays("Making your image..."), 10*time.Second)
		m.until("the image call", func() bool { return len(m.boxesCalled("image")) == 1 })
		p.click("#voice-talk-btn")
		p.wait("paused", jsStage+` === "paused" && `+jsText+`.includes("Stopped.")`, 5*time.Second)
		m.until("the call to end", func() bool { return m.gaveUp("box-image image") })
		if said := m.said(); said != "" {
			t.Errorf("the page said %q after Stop", said)
		}
	})
	step("stop during a quorum", func(t *testing.T) {
		m.never("box-a panel", "box-b panel", "box-c panel")
		m.say("Ask the quorum about the tides")
		p.wait("what it is doing", jsStageSays("Asking 3 boxes..."), 10*time.Second)
		p.click("#voice-talk-btn")
		p.wait("paused", jsStage+` === "paused"`, 5*time.Second)
	})
	step("text mode during an image", func(t *testing.T) {
		m.never("box-image image")
		m.say("Draw me a blue heron")
		m.until("the image call", func() bool { return len(m.boxesCalled("image")) == 1 })
		p.click("#voice-to-text-btn")
		p.wait("text mode, ready to send", `document.querySelector("#voice-stage").hidden && !document.querySelector("#send").hidden && !document.querySelector("#send").disabled`, 5*time.Second)
		m.until("the call to end", func() bool { return m.gaveUp("box-image image") })
	})
	step("another conversation during an image", func(t *testing.T) {
		m.set(func() { m.slow["box-image image"] = time.Second })
		m.say("Draw me a grey heron")
		m.until("the image call", func() bool { return len(m.boxesCalled("image")) == 1 })
		p.click(`.contact[data-preset="coding"]`)
		p.wait("paused in the other conversation", jsStage+` === "paused" && `+jsStageSays("Creative Assistant"), 10*time.Second)
		if said := m.said(); said != "" {
			t.Errorf("the page said %q in another conversation", said)
		}
		p.click(`.contact[data-preset="creative"]`)
	})
	step("speech failing after an image", func(t *testing.T) {
		m.set(func() { m.refuse["/v1/audio/speech"] = "speech is down" })
		before := p.eval("images", `String(`+jsImages+`)`)
		m.say("Draw me a white heron")
		p.wait("paused with the image on the page", jsStage+` === "paused" && `+jsStageSays("on the page")+` && String(`+jsImages+`) !== "`+before+`"`, 10*time.Second)
	})
	step("speech that never comes", func(t *testing.T) {
		m.never("box-audio speech")
		m.say("Draw me a black heron")
		p.wait("paused", jsStage+` === "paused" && `+jsStageSays("on the page"), 10*time.Second)
	})
	step("pause while the speech is made", func(t *testing.T) {
		m.never("box-audio speech")
		m.say("Tell me about the harbour")
		m.until("the speech call", func() bool { return len(m.boxesCalled("speech")) == 1 })
		start := time.Now()
		p.click("#voice-pause-btn")
		m.until("the call to end", func() bool { return m.gaveUp("box-audio speech") })
		if took := time.Since(start); took > time.Second { // the page gives up by itself after 1.5 s
			t.Errorf("the speech call ended %v after Pause", took)
		}
		if got := p.text("#voice-stage-status"); got != "Voice paused" {
			t.Errorf("the stage says %q after Pause", got)
		}
	})
	step("interrupt while the speech is made", func(t *testing.T) {
		m.never("box-audio speech")
		m.say("Tell me about the harbour")
		m.until("the speech call", func() bool { return len(m.boxesCalled("speech")) == 1 })
		p.click("#voice-talk-btn")
		m.heardAgain()
	})
	step("another conversation while it transcribes", func(t *testing.T) {
		m.set(func() { m.slow["box-audio transcription"] = time.Second })
		m.say("Tell me about the harbour")
		p.click(`.contact[data-preset="coding"]`)
		p.wait("paused", jsStage+` === "paused"`, 5*time.Second)
	})
	step("a failed image", func(t *testing.T) {
		m.set(func() { m.refuse["/v1/images/generations"] = "all image boxes are busy" })
		m.say("Draw me a brown heron")
		m.until("the failure to be spoken", func() bool { return strings.Contains(m.said(), "The image could not be made.") })
		p.wait("paused, and says why", jsStage+` === "paused" && `+jsStageSays("The image could not be made."), 10*time.Second)
		if !p.check("retry", `!!`+jsConvo+`.querySelector(".retry-bar button:not([disabled])")`) {
			t.Error("the failure's Try again button is gone or disabled")
		}
	})
	step("a failed chat", func(t *testing.T) {
		m.set(func() { m.refuse["/v1/chat/completions"] = "every box is busy" })
		m.say("Tell me about the tides")
		m.until("the failure to be spoken", func() bool { return strings.Contains(m.said(), "The answer did not come back.") })
		p.wait("paused, and says why", jsStage+` === "paused" && `+jsStageSays("The answer did not come back."), 10*time.Second)
	})
	step("usable after a failure", func(t *testing.T) {
		m.set(func() { m.refuse["/v1/images/generations"] = "all image boxes are busy" })
		m.say("Draw me a brown heron")
		p.wait("paused", jsStage+` === "paused"`, 10*time.Second)
		m.say("Tell me about the harbour")
		m.heardAgain("A chat answer from box-")
	})
}

// TestQuorumSynthesizesAfterDeadline: a quorum and a peer review end with boxes that never answer.
// The page works from the replies in hand, names the boxes it left behind and ends their calls,
// and passes a consensus box that stalls.
func TestQuorumSynthesizesAfterDeadline(t *testing.T) {
	m := startModeSite(t, "quorum-deadline", "box-a=qwen-peer", "box-b=qwen-peer", "box-c=qwen-peer", "box-d=z-image-turbo,qwen-peer")
	p := m.p
	ask := func(t *testing.T, prompt string) {
		t.Helper()
		p.send(prompt, true)
	}
	const done = ` && !document.querySelector("#send").hidden`

	t.Run("a box that never answers", func(t *testing.T) {
		m.t, p.t = t, t
		m.fresh()
		m.never("box-b panel")
		ask(t, "/quorum Who built the harbour?")
		p.wait("the consensus", jsText+`.includes("Consensus put together by box-") && `+jsText+`.includes("Too slow, left out: box-b")`+done, 10*time.Second)
		m.until("box-b's call to end", func() bool { return m.gaveUp("box-b panel") })
		if by := m.boxesCalled("synthesis"); len(by) != 1 || by[0] == "box-b" {
			t.Errorf("the consensus went to %v", by)
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		for _, c := range m.calls {
			if c.box == "box-d" && !strings.Contains(c.body, `"model":"qwen-peer"`) {
				t.Errorf("an image model was asked to chat: %.120s", c.body)
			}
		}
	})
	t.Run("a consensus box that never answers", func(t *testing.T) {
		m.t, p.t = t, t
		m.fresh()
		m.set(func() {
			for _, b := range []string{"box-b", "box-c", "box-d"} {
				m.slow[b+" panel"] = 300 * time.Millisecond
			}
		})
		m.never("box-a synthesis")
		ask(t, "/quorum Who built the bridge?")
		p.wait("the consensus from another box", jsText+`.includes("Consensus put together by box-")`+done, 15*time.Second)
		if by := m.boxesCalled("synthesis"); len(by) != 2 || by[0] != "box-a" || by[1] == "box-a" {
			t.Errorf("the consensus went to %v, want box-a, the quickest, then another", by)
		}
	})
	t.Run("no consensus at all", func(t *testing.T) {
		m.t, p.t = t, t
		m.fresh()
		m.never("box-a synthesis", "box-b synthesis", "box-c synthesis", "box-d synthesis")
		ask(t, "/quorum Who built the road?")
		p.wait("the replies in hand", jsConvo+`.querySelector("details.quorum-drawer[open]") !== null && `+jsText+`.includes("A panel answer from box-a.")`+done, 15*time.Second)
	})
	t.Run("one reply", func(t *testing.T) {
		m.t, p.t = t, t
		m.fresh()
		m.never("box-a panel", "box-b panel", "box-d panel")
		ask(t, "/quorum Who built the pier?")
		p.wait("the one answer", jsText+`.includes("A panel answer from box-c.") && `+jsText+`.includes("Only box-c answered")`+done, 15*time.Second)
		if p.check("called a consensus", jsText+`.includes("Consensus (via")`) || len(m.boxesCalled("synthesis")) != 0 {
			t.Error("one box's answer is shown as a consensus")
		}
	})
	t.Run("a first reply after the deadline", func(t *testing.T) {
		m.t, p.t = t, t
		m.fresh()
		m.never("box-a panel", "box-b panel", "box-d panel")
		m.set(func() { m.slow["box-c panel"] = 2500 * time.Millisecond })
		ask(t, "/quorum Who built the dock?")
		p.wait("the late answer", jsText+`.includes("A panel answer from box-c.")`+done, 15*time.Second)
	})
	t.Run("an error whose words never end", func(t *testing.T) {
		m.t, p.t = t, t
		m.fresh()
		m.set(func() {
			m.stall["box-b panel"] = true
			m.slow["box-a synthesis"], m.slow["box-c synthesis"], m.slow["box-d synthesis"] = time.Second, time.Second, time.Second
		})
		ask(t, "/quorum Who built the lock?")
		p.wait("the consensus", jsText+`.includes("Consensus put together by box-") && `+jsText+`.includes("Too slow, left out: box-b")`+done, 10*time.Second)
		if p.check("named twice", jsText+`.includes("box-b skipped")`) {
			t.Error("box-b is named twice, with two reasons")
		}
	})
	t.Run("no reply", func(t *testing.T) {
		m.t, p.t = t, t
		m.fresh()
		m.never("box-a panel", "box-b panel", "box-c panel", "box-d panel")
		ask(t, "/quorum Who built the wall?")
		p.wait("the plain words", jsText+`.includes("The boxes took too long, and none answered.")`+done, 15*time.Second)
	})
	t.Run("a reviewer that never answers", func(t *testing.T) {
		m.t, p.t = t, t
		m.fresh()
		ask(t, "Tell me about the harbour")
		p.wait("an answer to review", jsText+`.includes("A chat answer from")`+done, 15*time.Second)
		author := m.boxesCalled("chat")[0]
		hung := "box-a"
		if author == hung {
			hung = "box-b"
		}
		m.never(hung + " review")
		m.poolOrder(author, hung, "box-c", "box-d")
		p.send("/verify", true)
		p.wait("the review from the other box", jsConvo+`.querySelector(".peer-review-card") !== null && `+jsText+`.includes("Too slow, left out: `+hung+`")`+done, 15*time.Second)
	})
	t.Run("the pool's order picks the boxes", func(t *testing.T) {
		m.t, p.t = t, t
		m.fresh()
		m.poolOrder("gone", "box-d", "box-b", "box-a")
		ask(t, "/quorum Who built the lighthouse?")
		p.wait("the consensus", jsText+`.includes("Asking 3 boxes at the same time (box-d, box-b, box-a)") && `+jsText+`.includes("Consensus put together by box-")`+done, 15*time.Second)
		if !p.check("the request for the order", `window.__order === "/api/pool/order?kind=chat Bearer ctk_"`) {
			t.Error("the page did not ask for the order of a chat with its key")
		}
		if asked := m.boxesCalled("panel"); len(asked) != 3 || slices.Contains(asked, "box-c") {
			t.Errorf("the panel was %v, want the 3 boxes the pool named", asked)
		}
		p.send("/verify", true)
		p.wait("the review", jsConvo+`.querySelector(".peer-review-card") !== null`+done, 15*time.Second)
		if by := m.boxesCalled("review"); len(by) != 2 || slices.Contains(by, "box-c") {
			t.Errorf("the reviewers were %v, want two boxes the pool named", by)
		}
	})
	t.Run("the pool gives no order in time", func(t *testing.T) {
		m.t, p.t = t, t
		m.fresh()
		m.poolOrder()
		ask(t, "/quorum Who built the jetty?")
		p.wait("the consensus of every box", jsText+`.includes("Asking 4 boxes at the same time (box-a, box-b, box-c, box-d)") && `+jsText+`.includes("Consensus put together by box-")`+done, 15*time.Second)
	})
	t.Run("a full box is left out", func(t *testing.T) {
		m.t, p.t = t, t
		m.fresh()
		m.never("box-a chat")
		ctx, free := context.WithCancel(t.Context())
		var calls sync.WaitGroup
		defer func() {
			free()
			calls.Wait()
		}()
		for i := 0; i < 8 && !m.full("box-a"); i++ {
			calls.Add(1)
			go func() {
				defer calls.Done()
				m.hold(ctx, "box-a")
			}()
			pause(t.Context(), 200*time.Millisecond)
		}
		if !m.full("box-a") {
			t.Fatal("box-a still has a free slot")
		}
		pause(t.Context(), 2500*time.Millisecond) // the page's poll of the pool runs every 2 s
		ask(t, "/quorum Who built the gate?")
		p.wait("the consensus", jsText+`.includes("Consensus put together by box-")`+done, 15*time.Second)
		if asked := m.boxesCalled("panel"); len(asked) != 3 || slices.Contains(asked, "box-a") {
			t.Errorf("the panel was %v, want the 3 boxes with a free slot", asked)
		}
	})
}

// poolOrder has the page's request for the pool's order answered with these boxes, or with none never
// answered, until the page is opened again. Without it the gateway draws one.
func (m *modeSite) poolOrder(boxes ...string) {
	m.t.Helper()
	answer := "new Promise(() => {})"
	if len(boxes) > 0 {
		answer = `Promise.resolve(new Response(JSON.stringify({ kind: "chat", boxes: "` + strings.Join(boxes, " ") +
			`".split(" ").map((b) => ({ box: b, model: "qwen-peer" })) }), { status: 200, headers: { "Content-Type": "application/json" } }))`
	}
	m.p.check("the pool's order", `((call) => {
		window.fetch = (url, init) => {
			if (!String(url).startsWith("/api/pool/order")) { return call(url, init); }
			window.__order = url + " " + String(init.headers.Authorization).slice(0, 11);
			return `+answer+`;
		};
		return true;
	})(window.fetch.bind(window))`)
}

// hold keeps one of a box's slots with a chat call that hangs until ctx ends.
func (m *modeSite) hold(ctx context.Context, box string) {
	b := []byte(`{"model":"qwen-peer","messages":[{"role":"user","content":"hold"}]}`)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.server+"/v1/chat/completions", bytes.NewReader(b))
	if err != nil {
		return
	}
	req.Host = strings.TrimPrefix(strings.Replace(m.origin, "://", "://"+box+".", 1), "http://")
	req.Header.Set("Authorization", "Bearer "+m.key)
	req.Header.Set("Content-Type", "application/json")
	if resp, err := http.DefaultClient.Do(req); err == nil {
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
	}
}

// full reports whether a box's card shows every slot taken.
func (m *modeSite) full(box string) bool {
	req, err := http.NewRequestWithContext(m.t.Context(), http.MethodGet, m.server+"/api/boxes", nil)
	if err != nil {
		return false
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return false
	}
	defer func() { _ = resp.Body.Close() }()
	var list []struct {
		Name     string `json:"name"`
		Slots    int    `json:"slots"`
		InFlight int    `json:"in_flight"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&list)
	for _, b := range list {
		if b.Name == box {
			return b.Slots > 0 && b.InFlight >= b.Slots
		}
	}
	return false
}
