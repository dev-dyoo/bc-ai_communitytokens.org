// End-to-end headless Chrome test of the Public AI Messenger's image generation (/image),
// answer speech synthesis (Speak button and /speak), and audio transcription (#audio-file)
// against a real gateway, real agent and stub OpenAI-compatible media server under the live CSP.
//
//	CT_BROWSER=1 go test -v -count=1 -run TestChatMedia ./test/browser/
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
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/chromedp"

	"github.com/past5/communitytokens.org/internal/agent"
	"github.com/past5/communitytokens.org/internal/gateway"
	"github.com/past5/communitytokens.org/internal/proto"
)

// tinyPNG is a valid 1x1 PNG image so Chrome decodes it with naturalWidth === 1.
var tinyPNG = []byte{
	0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0x00, 0x00, 0x00, 0x0d,
	0x49, 0x48, 0x44, 0x52, 0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
	0x08, 0x06, 0x00, 0x00, 0x00, 0x1f, 0x15, 0xc4, 0x89, 0x00, 0x00, 0x00,
	0x0d, 0x49, 0x44, 0x41, 0x54, 0x78, 0x9c, 0x63, 0x60, 0x60, 0xf8, 0x0f,
	0x00, 0x01, 0x04, 0x01, 0x00, 0x18, 0xdd, 0x8d, 0xb4, 0x00, 0x00, 0x00,
	0x00, 0x49, 0x45, 0x4e, 0x44, 0xae, 0x42, 0x60, 0x82,
}

// tinyWAV is a valid 46-byte PCM WAV clip (1 silent sample at 8 kHz, mono, 16-bit).
var tinyWAV = []byte{
	'R', 'I', 'F', 'F', 38, 0, 0, 0, 'W', 'A', 'V', 'E',
	'f', 'm', 't', ' ', 16, 0, 0, 0, 1, 0, 1, 0,
	0x40, 0x1f, 0, 0, 0x80, 0x3e, 0, 0, 2, 0, 16, 0,
	'd', 'a', 't', 'a', 2, 0, 0, 0, 0, 0,
}

func TestChatMedia(t *testing.T) {
	if os.Getenv("CT_BROWSER") != "1" {
		t.Skip("set CT_BROWSER=1 to run the browser test: it starts headless Chrome")
	}
	s := startChatSite(t)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/models", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"object":"list","data":[{"id":"qwen4:35b-a3b","object":"model"}]}`)
	})
	mux.HandleFunc("POST /v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"Hello from Vancouver.\"}}]}\n\n")
		_, _ = io.WriteString(w, "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":5,\"completion_tokens\":3}}\n\n")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	})
	sseStep := make(chan struct{})
	mux.HandleFunc("POST /v1/images/generations", func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if strings.Contains(string(b), "sse-progress") {
			w.Header().Set("Content-Type", "text/event-stream")
			w.Header().Set("Cache-Control", "no-cache")
			f, _ := w.(http.Flusher)
			send := func(line string) {
				_, _ = io.WriteString(w, "data: "+line+"\n\n")
				if f != nil {
					f.Flush()
				}
			}
			send(`{"type":"image_generation.progress","step":1,"total_steps":3}`)
			send(`{"type":"image_generation.progress","step":2,"total_steps":3}`)
			<-sseStep
			send(`{"type":"image_generation.progress","step":3,"total_steps":3,"stage":"decoding"}`)
			send(fmt.Sprintf(`{"type":"image_generation.completed","b64_json":%q}`, base64.StdEncoding.EncodeToString(tinyPNG)))
			send(`[DONE]`)
			return
		}
		if strings.Contains(string(b), "raw-png") {
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(tinyPNG)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"created":1,"data":[{"b64_json":%q}]}`, base64.StdEncoding.EncodeToString(tinyPNG))
	})
	mux.HandleFunc("POST /v1/audio/speech", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "audio/wav")
		_, _ = w.Write(tinyWAV)
	})
	mux.HandleFunc("POST /v1/audio/transcriptions", func(w http.ResponseWriter, r *http.Request) {
		mr, err := r.MultipartReader()
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		for {
			p, perr := mr.NextPart()
			if perr == io.EOF {
				break
			}
			if perr != nil {
				http.Error(w, perr.Error(), http.StatusBadRequest)
				return
			}
			_, _ = io.Copy(io.Discard, io.LimitReader(p, 1<<20))
			_ = p.Close()
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"text":"Transcribed from audio clip"}`)
	})
	eng := httptest.NewServer(mux)
	t.Cleanup(eng.Close)

	out := &chatBuffer{}
	env := chatEnroll(t, s, eng.URL, out)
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
	chatPost(t, s, "/api/keys", map[string]any{"accept": true, "label": "media-test"}, nil, &k)

	vp := chatViewport{name: "media-1920x1080", width: 1920, height: 1080, scale: 1}
	p := newChatTab(t, vp)
	p.open(s.boxOrigin + "/#k=" + k.Key)
	p.wait("connected", `document.fonts.status === "loaded" && document.querySelector("#status").textContent === "Connected to the Vancouver Community Gateway"`,
		10*time.Second)

	// 0. Capability badges are dynamically probed and displayed for all four endpoints.
	p.wait("capability badges", `(() => {
		const badges = Array.from(document.querySelectorAll("#chat-caps .cap-badge")).map((b) => b.textContent);
		return badges.join(",") === "Chat,Images,Speech,Transcribe";
	})()`, 10*time.Second)

	// 1. /image renders a decoded blob: image under the live boxPageCSP (both b64_json and raw image/png)
	// with a community compute attribution caption naming the box, model and gateway.
	p.send("/image Sunset over Burrard Inlet", true)
	p.wait("generated image loaded with attribution (b64_json)", `(() => {
		const fig = document.querySelector(".convo:not([hidden]) .media-figure");
		const img = fig && fig.querySelector(".media-img");
		const cap = fig && fig.querySelector("figcaption.media-credit");
		return !!img && img.src.startsWith("blob:") && img.complete && img.naturalWidth === 1 &&
			!!cap && cap.textContent.includes("Powered by Community Compute") &&
			cap.textContent.includes("Vancouver Community Gateway") &&
			cap.textContent.includes("qwen4:35b-a3b") && cap.textContent.includes("Provider:");
	})()`, 10*time.Second)

	p.send("/image raw-png meetup background", true)
	p.wait("generated image loaded (raw PNG)", `(() => {
		const imgs = document.querySelectorAll(".convo:not([hidden]) .media-img");
		const img = imgs[1];
		return imgs.length === 2 && !!img && img.src.startsWith("blob:") && img.complete && img.naturalWidth === 1;
	})()`, 10*time.Second)

	// 1b. SSE streaming image progress updates <progress> across steps then displays final PNG.
	p.send("/image sse-progress Vancouver", true)
	p.wait("SSE progress step 2 of 3", `(() => {
		const bar = document.querySelector(".convo:not([hidden]) progress.media-progress");
		const label = document.querySelector(".convo:not([hidden]) .progress-wrap .meta");
		return !!bar && bar.max === 3 && bar.value === 2 && !!label && label.textContent.includes("step 2 of 3");
	})()`, 10*time.Second)
	close(sseStep)
	p.wait("SSE completed image loaded", `(() => {
		const imgs = document.querySelectorAll(".convo:not([hidden]) .media-img");
		const img = imgs[2];
		return imgs.length === 3 && !!img && img.src.startsWith("blob:") && img.complete && img.naturalWidth === 1;
	})()`, 10*time.Second)

	// 2. Chat answer gets a Speak button; clicking it mounts a blob: <audio> control.
	p.send("Say hello", true)
	p.waitAnswered(1, 10*time.Second)
	p.wait("speak button", `!!document.querySelector(".convo:not([hidden]) .answer-actions button")`, 5*time.Second)
	p.click(".convo:not([hidden]) .answer-actions button")
	p.wait("answer audio player", `(() => {
		const a = document.querySelector(".convo:not([hidden]) .answer-actions audio.media-audio");
		return !!a && a.src.startsWith("blob:");
	})()`, 10*time.Second)

	// 3. /speak renders a standalone blob: <audio> control with attribution in the transcript.
	p.send("/speak Good evening Vancouver", true)
	p.wait("/speak audio player with attribution", `(() => {
		const a = document.querySelector(".convo:not([hidden]) .line.media audio.media-audio");
		const fig = a && a.closest(".media-figure");
		const cap = fig && fig.querySelector("figcaption.media-credit");
		return !!a && a.src.startsWith("blob:") && !!cap && cap.textContent.includes("Powered by Community Compute") &&
			cap.textContent.includes("qwen4:35b-a3b");
	})()`, 10*time.Second)

	// 4. Audio file upload calls /v1/audio/transcriptions and puts the transcript in #message.
	wavPath := filepath.Join(t.TempDir(), "clip.wav")
	if err := os.WriteFile(wavPath, tinyWAV, 0o600); err != nil {
		t.Fatal(err)
	}
	p.do("upload audio clip", chromedp.SetUploadFiles(chromedp.CSS("#audio-file"), []string{wavPath}))
	p.wait("transcript in message box", `document.querySelector("#message").value === "Transcribed from audio clip"`, 10*time.Second)
	if !strings.Contains(strings.Join(p.metas(), "\n"), "Transcribed in ") {
		t.Errorf("missing transcription meta line: %q", p.metas())
	}
}

func chatEnrollNamed(t *testing.T, s *chatSite, boxName, displayName, engineURL, model string) agent.Env {
	t.Helper()
	var inv bytes.Buffer
	if err := gateway.Admin(t.Context(), s.st, []string{"invite", "routing test"}, &inv); err != nil {
		t.Fatal(err)
	}
	var st struct {
		Code          string `json:"code"`
		BrowserSecret string `json:"browser_secret"`
	}
	chatPost(t, s, "/api/enroll/start", map[string]string{
		"invite": strings.TrimSpace(inv.String()), "box": boxName,
		"display_name": displayName, "location": "Vancouver",
	}, nil, &st)
	out := &chatBuffer{}
	env := agent.Env{
		ConfigPath: filepath.Join(t.TempDir(), boxName+".json"),
		Out:        out,
		EngineURL:  engineURL,
		Hardware: func(context.Context) (proto.Hardware, error) {
			return proto.Hardware{Chip: "Apple M4 Pro", MemoryGB: 48, GPU: "Apple M4 Pro", GPUCores: 20, OS: "macOS 15.7.4", Arch: "arm64"}, nil
		},
		Hostname:  func() string { return boxName + "-host" },
		PollEvery: 500 * time.Millisecond,
		PingEvery: time.Second,
		Silence:   5 * time.Second,
	}
	enrolled := make(chan error, 1)
	go func() { enrolled <- agent.Enroll(context.Background(), env, st.Code, s.server, model) }()
	confirmRE := regexp.MustCompile(`Confirmation code: ([0-9A-HJKMNP-TV-Z]{3}-[0-9A-HJKMNP-TV-Z]{3})`)
	var confirm string
	for deadline := time.Now().Add(10 * time.Second); confirm == ""; pause(t.Context(), 100*time.Millisecond) {
		if m := confirmRE.FindStringSubmatch(out.String()); m != nil {
			confirm = m[1]
		} else if time.Now().After(deadline) {
			t.Fatalf("no confirmation code for %s:\n%s", boxName, out.String())
		}
	}
	var cf map[string]any
	chatPost(t, s, "/api/enroll/confirm", map[string]string{"code": st.Code, "confirm_code": confirm},
		map[string]string{"X-Browser-Secret": st.BrowserSecret}, &cf)
	if err := <-enrolled; err != nil {
		t.Fatalf("enroll %s: %v", boxName, err)
	}
	return env
}

// TestChatCapabilityRouting verifies /messenger prefers a chat-capable box over an alphabetically
// earlier image-only box, routes /image to the online image-capable box, and keeps chat contacts
// paired with the chat-capable box even when the image-only box is selected in the picker.
func TestChatCapabilityRouting(t *testing.T) {
	if os.Getenv("CT_BROWSER") != "1" {
		t.Skip("set CT_BROWSER=1 to run the browser test: it starts headless Chrome")
	}
	s := startChatSite(t)

	// Image-only engine (serves POST /v1/images/generations only).
	imgMux := http.NewServeMux()
	imgMux.HandleFunc("GET /v1/models", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"object":"list","data":[{"id":"z-image-turbo","object":"model"}]}`)
	})
	imgMux.HandleFunc("POST /v1/images/generations", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"created":1,"data":[{"b64_json":%q}]}`, base64.StdEncoding.EncodeToString(tinyPNG))
	})
	imgEng := httptest.NewServer(imgMux)
	t.Cleanup(imgEng.Close)

	// Chat-only engine (serves POST /v1/chat/completions only).
	chatMux := http.NewServeMux()
	chatMux.HandleFunc("GET /v1/models", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"object":"list","data":[{"id":"qwen4:35b-a3b","object":"model"}]}`)
	})
	chatMux.HandleFunc("POST /v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"Routed to chat box.\"}}]}\n\n")
		_, _ = io.WriteString(w, "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":4,\"completion_tokens\":4}}\n\n")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	})
	chatEng := httptest.NewServer(chatMux)
	t.Cleanup(chatEng.Close)

	startBox := func(boxName, displayName, url, model string) {
		env := chatEnrollNamed(t, s, boxName, displayName, url, model)
		ctx, stop := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() {
			defer close(done)
			if err := agent.Run(ctx, env); err != nil {
				t.Errorf("run %s: %v", boxName, err)
			}
		}()
		t.Cleanup(func() {
			stop()
			<-done
		})
	}
	startBox("aaa-img", "Image Node", imgEng.URL, "z-image-turbo")
	startBox("zzz-chat", "Chat Node", chatEng.URL, "qwen4:35b-a3b")

	// Wait until both boxes are online on /api/boxes so initial listBoxes sees both.
	for deadline := time.Now().Add(10 * time.Second); ; pause(t.Context(), 100*time.Millisecond) {
		req, rerr := http.NewRequestWithContext(t.Context(), http.MethodGet, s.server+"/api/boxes", nil)
		if rerr == nil {
			resp, err := http.DefaultClient.Do(req)
			if err == nil {
				b, _ := io.ReadAll(resp.Body)
				_ = resp.Body.Close()
				if strings.Contains(string(b), `"aaa-img"`) && strings.Contains(string(b), `"zzz-chat"`) &&
					strings.Count(string(b), `"status":"online"`) >= 2 {
					break
				}
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for both boxes online")
		}
	}

	var k struct {
		Key string `json:"key"`
	}
	chatPost(t, s, "/api/keys", map[string]any{"accept": true, "label": "routing-test"}, nil, &k)

	vp := chatViewport{name: "routing-1920x1080", width: 1920, height: 1080, scale: 1}
	p := newChatTab(t, vp)
	p.open(s.origin + "/messenger#k=" + k.Key)

	// 1. Defaults to Community Pool (__pool__) aggregating capabilities across both online boxes.
	p.wait("defaulted to Community Pool", `(() => {
		const pick = document.querySelector("#box-pick");
		const caps = Array.from(document.querySelectorAll("#chat-caps .cap-badge")).map((b) => b.textContent);
		return !!pick && pick.value === "__pool__" && caps.includes("Chat") && caps.includes("Images");
	})()`, 10*time.Second)

	// 2. /image automatically routes through unified /v1 to aaa-img and renders a blob PNG with aaa-img credit.
	p.send("/image Burrard Inlet sunset", true)
	p.wait("routed image loaded", `(() => {
		const fig = document.querySelector(".convo:not([hidden]) .media-figure");
		const img = fig && fig.querySelector(".media-img");
		const cap = fig && fig.querySelector("figcaption.media-credit");
		return !!img && img.src.startsWith("blob:") && img.complete && img.naturalWidth === 1 &&
			!!cap && cap.textContent.includes("aaa-img");
	})()`, 10*time.Second)

	// 3. Selecting aaa-img keeps Coding Assistant paired with zzz-chat and routes plain chat there.
	p.eval("select aaa-img", `(() => {
		const pick = document.querySelector("#box-pick");
		pick.value = "aaa-img";
		pick.dispatchEvent(new Event("change"));
		return pick.value;
	})()`)
	p.wait("aaa-img selected with chat fallback on contacts", `(() => {
		const caps = Array.from(document.querySelectorAll("#chat-caps .cap-badge")).map((b) => b.textContent);
		const coding = document.querySelector('.contact[data-preset="coding"] [data-f="runs"]');
		const creative = document.querySelector('.contact[data-preset="creative"] [data-f="runs"]');
		return caps.join(",") === "Images" &&
			!!coding && coding.textContent.includes("zzz-chat") && !coding.textContent.includes("z-image-turbo") &&
			!!creative && creative.textContent.includes("zzz-chat") && creative.textContent.includes("/image on aaa-img");
	})()`, 10*time.Second)

	p.send("Hello from image selection", true)
	p.waitAnswered(1, 10*time.Second)
	p.wait("chat routed to zzz-chat", `(() => {
		const t = document.querySelector(".convo:not([hidden]) .line.them .text");
		return !!t && t.textContent.includes("Routed to chat box.");
	})()`, 10*time.Second)
}

// TestChatDualModelAudioRouting verifies that a dual-model audio box advertising both TTS and STT
// (for example kokoro first, whisper second) routes /v1/audio/transcriptions to whisper and
// /v1/audio/speech to kokoro, both when auto-routed from a chat box and when selected directly.
func TestChatDualModelAudioRouting(t *testing.T) {
	if os.Getenv("CT_BROWSER") != "1" {
		t.Skip("set CT_BROWSER=1 to run the browser test: it starts headless Chrome")
	}
	s := startChatSite(t)

	audioMux := http.NewServeMux()
	audioMux.HandleFunc("GET /v1/models", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"object":"list","data":[{"id":"kokoro","object":"model"},{"id":"whisper","object":"model"}]}`)
	})
	audioMux.HandleFunc("POST /v1/audio/speech", func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if !strings.Contains(string(b), `"kokoro"`) {
			http.Error(w, `{"error":{"message":"expected kokoro for speech"}}`, http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "audio/wav")
		_, _ = w.Write(tinyWAV)
	})
	audioMux.HandleFunc("POST /v1/audio/transcriptions", func(w http.ResponseWriter, r *http.Request) {
		mr, err := r.MultipartReader()
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		var gotModel string
		for {
			part, perr := mr.NextPart()
			if perr == io.EOF {
				break
			}
			if perr != nil {
				http.Error(w, perr.Error(), http.StatusBadRequest)
				return
			}
			data, _ := io.ReadAll(io.LimitReader(part, 1<<20))
			if part.FormName() == "model" {
				gotModel = strings.TrimSpace(string(data))
			}
			_ = part.Close()
		}
		if gotModel != "whisper" {
			http.Error(w, `{"error":{"message":"Audio request could not be completed"}}`, http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"text":"Whisper heard you loud and clear"}`)
	})
	audioEng := httptest.NewServer(audioMux)
	t.Cleanup(audioEng.Close)

	chatMux := http.NewServeMux()
	chatMux.HandleFunc("GET /v1/models", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"object":"list","data":[{"id":"qwen4:35b-a3b","object":"model"}]}`)
	})
	chatMux.HandleFunc("POST /v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"Chat online.\"}}]}\n\n")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	})
	chatEng := httptest.NewServer(chatMux)
	t.Cleanup(chatEng.Close)

	startBox := func(boxName, displayName, url, model string) {
		env := chatEnrollNamed(t, s, boxName, displayName, url, model)
		ctx, stop := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() {
			defer close(done)
			if err := agent.Run(ctx, env); err != nil {
				t.Errorf("run %s: %v", boxName, err)
			}
		}()
		t.Cleanup(func() {
			stop()
			<-done
		})
	}
	startBox("kk-audio", "Audio M2", audioEng.URL, "kokoro,whisper")
	startBox("zzz-chat", "Chat Node", chatEng.URL, "qwen4:35b-a3b")

	for deadline := time.Now().Add(10 * time.Second); ; pause(t.Context(), 100*time.Millisecond) {
		req, rerr := http.NewRequestWithContext(t.Context(), http.MethodGet, s.server+"/api/boxes", nil)
		if rerr == nil {
			resp, err := http.DefaultClient.Do(req)
			if err == nil {
				b, _ := io.ReadAll(resp.Body)
				_ = resp.Body.Close()
				if strings.Contains(string(b), `"kk-audio"`) && strings.Contains(string(b), `"whisper"`) &&
					strings.Contains(string(b), `"zzz-chat"`) && strings.Count(string(b), `"status":"online"`) >= 2 {
					break
				}
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for dual-model audio and chat boxes online")
		}
	}

	var k struct {
		Key string `json:"key"`
	}
	chatPost(t, s, "/api/keys", map[string]any{"accept": true, "label": "audio-routing"}, nil, &k)

	vp := chatViewport{name: "audio-1920x1080", width: 1920, height: 1080, scale: 1}
	p := newChatTab(t, vp)
	p.open(s.origin + "/messenger#k=" + k.Key)
	p.wait("defaulted to Community Pool", `document.querySelector("#box-pick").value === "__pool__"`, 10*time.Second)

	wavPath := filepath.Join(t.TempDir(), "clip.wav")
	if err := os.WriteFile(wavPath, tinyWAV, 0o600); err != nil {
		t.Fatal(err)
	}
	// 1. Through Community Pool (/v1), transcription routes to kk-audio with whisper (not kokoro).
	p.do("upload audio clip from Community Pool", chromedp.SetUploadFiles(chromedp.CSS("#audio-file"), []string{wavPath}))
	p.wait("whisper transcript filled", `document.querySelector("#message").value === "Whisper heard you loud and clear"`, 10*time.Second)

	// 2. /speak through Community Pool (/v1) routes to kk-audio and picks kokoro.
	p.eval("clear message input", `document.querySelector("#message").value = ""`)
	p.send("/speak Testing kokoro speech", true)
	p.wait("kokoro speech audio loaded", `(() => {
		const a = document.querySelector(".convo:not([hidden]) .line.media audio.media-audio");
		const cap = a && a.closest(".media-figure") && a.closest(".media-figure").querySelector("figcaption.media-credit");
		return !!a && a.src.startsWith("blob:") && !!cap && cap.textContent.includes("kokoro") && cap.textContent.includes("kk-audio");
	})()`, 10*time.Second)

	// 3. Even when kk-audio is directly selected (with kokoro active in #model-pick), transcription still picks whisper.
	p.eval("select kk-audio", `(() => {
		const pick = document.querySelector("#box-pick");
		pick.value = "kk-audio";
		pick.dispatchEvent(new Event("change"));
		return pick.value;
	})()`)
	p.wait("kk-audio selected with kokoro default", `document.querySelector("#box-pick").value === "kk-audio" && document.querySelector("#model-pick").value === "kokoro"`, 10*time.Second)
	p.eval("clear message input again", `document.querySelector("#message").value = ""`)
	p.do("upload audio clip on kk-audio", chromedp.SetUploadFiles(chromedp.CSS("#audio-file"), []string{wavPath}))
	p.wait("whisper transcript filled on kk-audio", `document.querySelector("#message").value === "Whisper heard you loud and clear"`, 10*time.Second)
}

// TestChatMultimodalCrossBoxPool verifies #185 end-to-end in headless Chrome at phone viewport:
//  1. /messenger defaults to Community Pool (/v1) with compact horizontal contacts and zero overflow.
//  2. Attaching a photo via #image-file sends OpenAI multimodal image_url content through /v1,
//     automatically failing over past a text-only box to the vision-capable box and crediting it.
//  3. Switching mid-thread to a text-only box carries full conversation context (without re-sending
//     raw image_url payloads) and renders a cross-box handoff banner plus Copy/Regenerate/Speak.
func TestChatMultimodalCrossBoxPool(t *testing.T) {
	if os.Getenv("CT_BROWSER") != "1" {
		t.Skip("set CT_BROWSER=1 to run the browser test: it starts headless Chrome")
	}
	s := startChatSite(t)

	var textOnlyGotHistory string
	textMux := http.NewServeMux()
	textMux.HandleFunc("GET /v1/models", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"object":"list","data":[{"id":"qwen-text","object":"model"}]}`)
	})
	textMux.HandleFunc("POST /v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(io.LimitReader(r.Body, 2<<20))
		if strings.Contains(string(b), `"image_url"`) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":{"message":"At most 0 image(s) may be provided in one prompt."}}`)
			return
		}
		textOnlyGotHistory = string(b)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"Follow-up using the cedar tree description.\"}}]}\n\n")
		_, _ = io.WriteString(w, "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":30,\"completion_tokens\":8}}\n\n")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	})
	textEng := httptest.NewServer(textMux)
	t.Cleanup(textEng.Close)

	visionMux := http.NewServeMux()
	visionMux.HandleFunc("GET /v1/models", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"object":"list","data":[{"id":"qwen-vision","object":"model"}]}`)
	})
	visionMux.HandleFunc("POST /v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(io.LimitReader(r.Body, 2<<20))
		if !strings.Contains(string(b), `"image_url"`) || !strings.Contains(string(b), `data:image/`) {
			http.Error(w, `{"error":{"message":"expected image_url data URI"}}`, http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"I see a tall cedar tree by the ocean.\"}}]}\n\n")
		_, _ = io.WriteString(w, "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":42,\"completion_tokens\":9}}\n\n")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	})
	visionEng := httptest.NewServer(visionMux)
	t.Cleanup(visionEng.Close)

	startBox := func(boxName, displayName, url, model string) {
		env := chatEnrollNamed(t, s, boxName, displayName, url, model)
		ctx, stop := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() {
			defer close(done)
			if err := agent.Run(ctx, env); err != nil {
				t.Errorf("run %s: %v", boxName, err)
			}
		}()
		t.Cleanup(func() {
			stop()
			<-done
		})
	}
	startBox("box-text", "Text Box", textEng.URL, "qwen-text")
	startBox("box-vision", "Vision Box", visionEng.URL, "qwen-vision")

	for deadline := time.Now().Add(10 * time.Second); ; pause(t.Context(), 100*time.Millisecond) {
		req, rerr := http.NewRequestWithContext(t.Context(), http.MethodGet, s.server+"/api/boxes", nil)
		if rerr == nil {
			resp, err := http.DefaultClient.Do(req)
			if err == nil {
				b, _ := io.ReadAll(resp.Body)
				_ = resp.Body.Close()
				if strings.Contains(string(b), `"box-text"`) && strings.Contains(string(b), `"box-vision"`) &&
					strings.Count(string(b), `"status":"online"`) >= 2 {
					break
				}
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for box-text and box-vision online")
		}
	}

	var k struct {
		Key string `json:"key"`
	}
	chatPost(t, s, "/api/keys", map[string]any{"accept": true, "label": "multimodal-pool"}, nil, &k)

	vp := chatViewport{name: "multimodal-390x844", width: 390, height: 844, scale: 2, mobile: true}
	p := newChatTab(t, vp)
	p.open(s.origin + "/messenger#k=" + k.Key)
	p.wait("pool connected with 2 boxes", `document.querySelector("#box-pick").value === "__pool__" && document.querySelector("#load").textContent.includes("2 online boxes")`, 10*time.Second)
	checkChatPage(t, p)

	// Attach a photo and send a multimodal prompt through Community Pool (/v1).
	pngPath := filepath.Join(t.TempDir(), "cedar.png")
	if err := os.WriteFile(pngPath, tinyPNG, 0o600); err != nil {
		t.Fatal(err)
	}
	p.do("attach photo", chromedp.SetUploadFiles(chromedp.CSS("#image-file"), []string{pngPath}))
	p.wait("attachment chip visible", `!document.querySelector("#attach-strip").hidden && document.querySelectorAll(".attach-chip").length === 1`, 10*time.Second)

	p.send("What is in this photo?", true)
	p.wait("vision answer with provenance", `(() => {
		const thumb = document.querySelector(".convo:not([hidden]) .attach-thumb");
		const ans = document.querySelector(".convo:not([hidden]) .line.them .text");
		const prov = document.querySelector(".convo:not([hidden]) .turn-provenance");
		const btns = Array.from(document.querySelectorAll(".convo:not([hidden]) .answer-actions button")).map((b) => b.textContent);
		return !!thumb && thumb.src.startsWith("blob:") &&
			!!ans && ans.textContent.includes("tall cedar tree") &&
			!!prov && prov.textContent.includes("Served by box-vision") && prov.textContent.includes("qwen-vision") &&
			btns.includes("Speak") && btns.includes("Copy") && btns.includes("Regenerate");
	})()`, 15*time.Second)

	// Switch mid-conversation to text-only box-text and verify context handoff succeeds with zero image_url errors.
	p.eval("switch to box-text", `(() => {
		const pick = document.querySelector("#box-pick");
		pick.value = "box-text";
		pick.dispatchEvent(new Event("change"));
		return pick.value;
	})()`)
	p.wait("switched to box-text", `document.querySelector("#box-pick").value === "box-text" && document.querySelector("#model-pick").value === "qwen-text"`, 10*time.Second)

	p.send("Write a short haiku about it.", true)
	p.wait("cross-box follow-up answered with handoff banner", `(() => {
		const handoff = document.querySelector(".convo:not([hidden]) .handoff");
		const answers = Array.from(document.querySelectorAll(".convo:not([hidden]) .line.them .text"));
		return !!handoff && handoff.textContent.includes("Context carried from box-vision to box-text") &&
			answers.length === 2 && answers[1].textContent.includes("cedar tree description");
	})()`, 15*time.Second)

	if !strings.Contains(textOnlyGotHistory, "[Attached 1 photo] What is in this photo?") ||
		!strings.Contains(textOnlyGotHistory, "I see a tall cedar tree by the ocean.") {
		t.Errorf("box-text did not receive carried cross-box context: %s", textOnlyGotHistory)
	}
	checkChatPage(t, p)
}

// TestChatNaturalMultimodalAndAppShell verifies #190 end-to-end in headless Chrome at phone viewport:
//  1. Mobile 390x844 fits strictly inside 100dvh with zero vertical or horizontal page scroll.
//  2. Natural-language video prompt routes via chat LLM directive [[GENERATE_VIDEO: ...]] to the
//     online video box (Warden-style) and renders an inline <video> player with Hero Box credit.
//  3. A plain image request goes straight to the online image box, and one the page is unsure of
//     rescues a text-model refusal and routes there after it.
//  4. One-tap Image button mode (#mode-image) generates an image without typing /image.
func TestChatNaturalMultimodalAndAppShell(t *testing.T) {
	if os.Getenv("CT_BROWSER") != "1" {
		t.Skip("set CT_BROWSER=1 to run the browser test: it starts headless Chrome")
	}
	s := startChatSite(t)

	chatMux := http.NewServeMux()
	chatMux.HandleFunc("GET /v1/models", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"object":"list","data":[{"id":"qwen-chat","object":"model"}]}`)
	})
	chatMux.HandleFunc("POST /v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		body := string(b)
		w.Header().Set("Content-Type", "text/event-stream")
		switch {
		case strings.Contains(body, "cedar forest"):
			// Simulate a small text model declining image generation; Messenger rescues it.
			_, _ = io.WriteString(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"Sorry, I am a text model and cannot generate images.\"}}]}\n\n")
		case strings.Contains(body, "waves in Vancouver"):
			// LLM detects video intent and emits the refined prompt directive.
			_, _ = io.WriteString(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"[[GENERATE_VIDEO: Cinematic ocean waves rolling onto Vancouver shoreline at sunset]]\"}}]}\n\n")
		default:
			_, _ = io.WriteString(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"Hello from the community pool.\"}}]}\n\n")
		}
		_, _ = io.WriteString(w, "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":20,\"completion_tokens\":10}}\n\n")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	})
	chatEng := httptest.NewServer(chatMux)
	t.Cleanup(chatEng.Close)

	imgMux := http.NewServeMux()
	imgMux.HandleFunc("GET /v1/models", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"object":"list","data":[{"id":"z-image-turbo","object":"model"}]}`)
	})
	imgMux.HandleFunc("POST /v1/images/generations", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"created":1,"data":[{"b64_json":%q}]}`, base64.StdEncoding.EncodeToString(tinyPNG))
	})
	imgEng := httptest.NewServer(imgMux)
	t.Cleanup(imgEng.Close)

	vidMux := http.NewServeMux()
	vidMux.HandleFunc("GET /v1/models", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"object":"list","data":[{"id":"wan-video","object":"model"}]}`)
	})
	vidMux.HandleFunc("POST /v1/videos", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "video/mp4")
		_, _ = w.Write([]byte("fake-mp4-stream"))
	})
	vidEng := httptest.NewServer(vidMux)
	t.Cleanup(vidEng.Close)

	startBox := func(boxName, displayName, url, model string) {
		env := chatEnrollNamed(t, s, boxName, displayName, url, model)
		ctx, stop := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() {
			defer close(done)
			if err := agent.Run(ctx, env); err != nil {
				t.Errorf("run %s: %v", boxName, err)
			}
		}()
		t.Cleanup(func() {
			stop()
			<-done
		})
	}
	startBox("box-chat", "Chat Node", chatEng.URL, "qwen-chat")
	startBox("box-image", "Image Node", imgEng.URL, "z-image-turbo")
	startBox("box-video", "Warden Video", vidEng.URL, "wan-video")

	for deadline := time.Now().Add(10 * time.Second); ; pause(t.Context(), 100*time.Millisecond) {
		req, rerr := http.NewRequestWithContext(t.Context(), http.MethodGet, s.server+"/api/boxes", nil)
		if rerr == nil {
			resp, err := http.DefaultClient.Do(req)
			if err == nil {
				b, _ := io.ReadAll(resp.Body)
				_ = resp.Body.Close()
				if strings.Contains(string(b), `"box-chat"`) && strings.Contains(string(b), `"box-image"`) &&
					strings.Contains(string(b), `"box-video"`) && strings.Count(string(b), `"status":"online"`) >= 3 {
					break
				}
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for chat, image and video boxes online")
		}
	}

	var k struct {
		Key string `json:"key"`
	}
	chatPost(t, s, "/api/keys", map[string]any{"accept": true, "label": "natural-multimodal"}, nil, &k)

	vp := chatViewport{name: "appshell-390x844", width: 390, height: 844, scale: 2, mobile: true}
	p := newChatTab(t, vp)
	p.open(s.origin + "/messenger#k=" + k.Key)
	p.wait("pool online with 3 boxes", `document.querySelector("#box-pick").value === "__pool__" && document.querySelector("#load").textContent.includes("3 online boxes")`, 10*time.Second)

	// 1. Mobile app shell fits strictly inside 100dvh without page-level vertical or horizontal scroll,
	//    Send lives inside .compose-box, and Stop is hidden while idle.
	if !p.check("fixed mobile viewport", `document.documentElement.scrollHeight <= window.innerHeight + 1 && document.documentElement.scrollWidth <= window.innerWidth`) {
		t.Errorf("mobile messenger overflows viewport: scrollH=%v innerH=%v scrollW=%v innerW=%v",
			p.eval("scrollH", `String(document.documentElement.scrollHeight)`),
			p.eval("innerH", `String(window.innerHeight)`),
			p.eval("scrollW", `String(document.documentElement.scrollWidth)`),
			p.eval("innerW", `String(window.innerWidth)`))
	}
	if !p.check("send inside unified compose box and stop hidden when idle", `!!document.querySelector(".compose-box #send") && !document.querySelector("#send").hidden && document.querySelector("#stop").hidden`) {
		t.Error("expected #send inside .compose-box and #stop hidden while idle")
	}
	checkChatPage(t, p)

	// 2. Natural-language video prompt -> LLM emits [[GENERATE_VIDEO: ...]] -> auto-dispatches to box-video.
	p.send("Turn the waves in Vancouver into a short film", true)
	p.wait("auto-routed video rendered", `(() => {
		const vid = document.querySelector(".convo:not([hidden]) .media-video");
		const cap = vid && vid.closest(".media-figure") && vid.closest(".media-figure").querySelector("figcaption.media-credit");
		return !!vid && vid.src.startsWith("blob:") && !!cap && cap.textContent.includes("box-video");
	})()`, 15*time.Second)

	// 3. A plain image request goes straight to box-image. One in the middle of a sentence goes to the
	//    text model first, whose refusal is replaced by the image from box-image.
	p.send("Hello, can you create an image of a cedar grove?", true)
	p.wait("direct image rendered", `document.querySelectorAll(".convo:not([hidden]) .media-img").length === 1`, 15*time.Second)
	p.send("My teacher asked me to draw a cedar forest", true)
	p.wait("rescued image rendered", `(() => {
		const imgs = document.querySelectorAll(".convo:not([hidden]) .media-img");
		if (imgs.length < 2) return false;
		const fig = imgs[1].closest(".media-figure");
		const cap = fig && fig.querySelector("figcaption.media-credit");
		return imgs[1].src.startsWith("blob:") && imgs[1].complete && imgs[1].naturalWidth === 1 &&
			!!cap && cap.textContent.includes("box-image");
	})()`, 15*time.Second)

	// 4. Advanced mode hides extra media buttons by default; opening Advanced reveals #mode-image.
	if !p.check("advanced hidden by default", `document.querySelector("#compose-advanced").hidden === true && document.querySelector("#voice-stage").hidden === true`) {
		t.Error("expected #compose-advanced and #voice-stage hidden by default")
	}
	p.click("#advanced-toggle")
	p.wait("advanced tools shown", `document.querySelector("#compose-advanced").hidden === false`, 5*time.Second)
	p.click("#mode-image")
	p.wait("image mode active", `document.querySelector("#mode-image").getAttribute("aria-pressed") === "true"`, 5*time.Second)
	p.send("Neon Vancouver skyline", true)
	p.wait("button-mode image rendered", `document.querySelectorAll(".convo:not([hidden]) .media-img").length === 3 && document.querySelector("#mode-image").getAttribute("aria-pressed") === "false"`, 15*time.Second)
	checkChatPage(t, p)
}

// TestChatQuorumPeerReviewAndTools verifies #201 end-to-end in headless Chrome across 3 online
// Hero Boxes (box-tools with allow_tools=true, plus box-peer-a and box-peer-b):
//  1. Native OpenAI tool calling (calculate) executes safely in the browser tab and feeds the
//     verified result back into the model's answer with tool provenance.
//  2. Clicking Verify on an answer peer-reviews it on independent boxes (excluding the author box)
//     and renders a Peer Review verdict card with expandable peer notes.
//  3. Natural-language / voice-style quorum request ("Hey, ask the quorum what powers community
//     tokens?") fans out across all 3 boxes and renders a consensus answer + collapsible peer drawer.
//  4. Natural-language / voice-style peer review ("Can you peer review your last answer?") runs
//     verification automatically without clicking a button.
func TestChatQuorumPeerReviewAndTools(t *testing.T) {
	if os.Getenv("CT_BROWSER") != "1" {
		t.Skip("set CT_BROWSER=1 to run the browser test: it starts headless Chrome")
	}
	s := startChatSite(t)

	makeEngine := func(nodeLabel string, supportsTools bool) *httptest.Server {
		mux := http.NewServeMux()
		mux.HandleFunc("GET /v1/models", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"object":"list","data":[{"id":"qwen-peer","object":"model"}]}`)
		})
		mux.HandleFunc("POST /v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
			body := string(b)
			stream := strings.Contains(body, `"stream":true`)
			var reply string
			switch {
			case strings.Contains(body, `"role":"tool"`):
				// Second turn after local calculate tool ran in Messenger.
				reply = "The exact ratio is 21 (computed via community tool)."
			case supportsTools && strings.Contains(body, `"tools":`) && strings.Contains(body, "6 * 7 / 2"):
				// Emit a native OpenAI tool_call for calculate.
				if stream {
					w.Header().Set("Content-Type", "text/event-stream")
					_, _ = io.WriteString(w, `data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_math_1","type":"function","function":{"name":"calculate","arguments":"{\"expression\":\"6 * 7 / 2\"}"}}]},"finish_reason":"tool_calls"}]}`+"\n\n")
					_, _ = io.WriteString(w, "data: [DONE]\n\n")
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"choices":[{"index":0,"message":{"role":"assistant","tool_calls":[{"id":"call_math_1","type":"function","function":{"name":"calculate","arguments":"{\"expression\":\"6 * 7 / 2\"}"}}]},"finish_reason":"tool_calls"}]}`)
				return
			case strings.Contains(body, "independent peer reviewer"):
				// Thinking models (qwen3.5, gemma-4) need >= 1024 max_tokens so reasoning does not starve content.
				var reqPayload struct {
					MaxTokens int `json:"max_tokens"`
				}
				_ = json.Unmarshal(b, &reqPayload)
				if reqPayload.MaxTokens > 0 && reqPayload.MaxTokens < 1024 {
					t.Errorf("peer review %s received max_tokens=%d, want >= 1024 for thinking models", nodeLabel, reqPayload.MaxTokens)
				}
				if nodeLabel == "box-peer-b" {
					// Simulate a thinking model whose reasoning_content exhausted tokens before emitting content.
					w.Header().Set("Content-Type", "application/json")
					resp, _ := json.Marshal(map[string]any{
						"choices": []map[string]any{{
							"index": 0,
							"message": map[string]any{
								"role":              "assistant",
								"content":           "",
								"reasoning_content": "CONFIRMED: Checked 6 * 7 / 2 = 21 via reasoning fallback (box-peer-b).",
							},
						}},
					})
					_, _ = w.Write(resp)
					return
				}
				reply = "**CONFIRMED:** The calculation and explanation are accurate (" + nodeLabel + ")."
			case strings.Contains(body, "consensus synthesizer"):
				reply = "Consensus across all three Hero Boxes: volunteer-shared community GPUs power Community Tokens."
			case strings.Contains(body, "distributed community AI quorum"):
				reply = "Volunteer community hardware powers the shared pool (" + nodeLabel + ")."
			default:
				reply = "Community Tokens shares volunteer GPUs across neighbours."
			}
			if stream {
				w.Header().Set("Content-Type", "text/event-stream")
				chunk, _ := json.Marshal(map[string]any{
					"choices": []map[string]any{{"index": 0, "delta": map[string]any{"content": reply}}},
				})
				_, _ = w.Write([]byte("data: "))
				_, _ = w.Write(chunk)
				_, _ = w.Write([]byte("\n\n"))
				_, _ = io.WriteString(w, "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":18,\"completion_tokens\":12}}\n\n")
				_, _ = io.WriteString(w, "data: [DONE]\n\n")
				return
			}
			w.Header().Set("Content-Type", "application/json")
			resp, _ := json.Marshal(map[string]any{
				"choices": []map[string]any{{"index": 0, "message": map[string]any{"role": "assistant", "content": reply}}},
			})
			_, _ = w.Write(resp)
		})
		srv := httptest.NewServer(mux)
		t.Cleanup(srv.Close)
		return srv
	}

	engTools := makeEngine("box-tools", true)
	engPeerA := makeEngine("box-peer-a", false)
	engPeerB := makeEngine("box-peer-b", false)

	startBox := func(boxName, displayName, url string, allowTools bool) {
		env := chatEnrollNamed(t, s, boxName, displayName, url, "qwen-peer")
		if allowTools {
			env.AllowTools = true
			env.AllowToolsSet = true
		}
		ctx, stop := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() {
			defer close(done)
			if err := agent.Run(ctx, env); err != nil {
				t.Errorf("run %s: %v", boxName, err)
			}
		}()
		t.Cleanup(func() {
			stop()
			<-done
		})
	}
	startBox("box-tools", "Tools Node", engTools.URL, true)
	startBox("box-peer-a", "Peer A", engPeerA.URL, false)
	startBox("box-peer-b", "Peer B", engPeerB.URL, false)

	for deadline := time.Now().Add(10 * time.Second); ; pause(t.Context(), 100*time.Millisecond) {
		req, rerr := http.NewRequestWithContext(t.Context(), http.MethodGet, s.server+"/api/boxes", nil)
		if rerr == nil {
			resp, err := http.DefaultClient.Do(req)
			if err == nil {
				b, _ := io.ReadAll(resp.Body)
				_ = resp.Body.Close()
				if strings.Contains(string(b), `"box-tools"`) && strings.Contains(string(b), `"box-peer-a"`) &&
					strings.Contains(string(b), `"box-peer-b"`) && strings.Count(string(b), `"status":"online"`) >= 3 {
					break
				}
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for 3 boxes online")
		}
	}

	var k struct {
		Key string `json:"key"`
	}
	chatPost(t, s, "/api/keys", map[string]any{"accept": true, "label": "quorum-tools"}, nil, &k)

	vp := chatViewport{name: "quorum-1920x1080", width: 1920, height: 1080, scale: 1}
	p := newChatTab(t, vp)
	p.open(s.origin + "/messenger#k=" + k.Key)
	p.wait("pool online with 3 boxes", `document.querySelector("#box-pick").value === "__pool__" && document.querySelector("#load").textContent.includes("3 online boxes")`, 10*time.Second)

	// 1. Native OpenAI tool calling routed to allow_tools box (box-tools) -> executes calculate -> renders final answer.
	p.send("What is 6 * 7 / 2?", true)
	p.wait("native tool answer rendered", `(() => {
		const txt = document.querySelector(".convo:not([hidden])").textContent || "";
		return txt.includes("exact ratio is 21") && txt.includes("calculate");
	})()`, 15*time.Second)

	// 2. One-click Verify peer review button -> independent peers confirm the answer.
	p.wait("verify button present", `!!document.querySelector(".convo:not([hidden]) .answer-actions button[data-action='verify']")`, 5*time.Second)
	p.click(".convo:not([hidden]) .answer-actions button[data-action='verify']")
	p.wait("peer review card confirmed", `(() => {
		const card = document.querySelector(".convo:not([hidden]) .peer-review-card");
		return !!card && card.textContent.includes("Confirmed") && card.textContent.includes("box-peer-a") && card.textContent.includes("box-peer-b");
	})()`, 15*time.Second)

	// 3. Natural-language / voice-style quorum request -> consensus + collapsible drawer.
	p.send("Hey, ask the quorum what powers community tokens?", true)
	p.wait("natural quorum consensus rendered", `(() => {
		const convo = document.querySelector(".convo:not([hidden])");
		const txt = convo.textContent || "";
		const drawer = convo.querySelector("details.quorum-drawer");
		return txt.includes("Consensus across all three Hero Boxes") && !!drawer;
	})()`, 15*time.Second)

	// 4. Natural-language / voice-style peer review of the previous answer.
	p.send("Can you peer review your last answer?", true)
	p.wait("voice/natural peer review rendered", `document.querySelectorAll(".convo:not([hidden]) .peer-review-card").length === 2`, 15*time.Second)
	checkChatPage(t, p)
}
