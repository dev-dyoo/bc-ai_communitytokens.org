package proto

import (
	"bytes"
	"context"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// pair returns a client and server codec joined by a real websocket.
func pair(t *testing.T) (client, server *Codec) {
	t.Helper()
	srvCh := make(chan *websocket.Conn, 1)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		srvCh <- c
		<-r.Context().Done()
	}))
	t.Cleanup(ts.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	//nolint:bodyclose // coder/websocket: "You never need to close resp.Body yourself."
	cc, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(ts.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	sc := <-srvCh
	cc.SetReadLimit(1 << 22)
	sc.SetReadLimit(1 << 22)
	t.Cleanup(func() { _ = cc.CloseNow(); _ = sc.CloseNow() })
	return NewCodec(cc), NewCodec(sc)
}

func TestCodecRoundTrip(t *testing.T) {
	cl, sv := pair(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	want := Frame{T: "req", ID: 7, Method: "POST", Path: "/v1/chat/completions",
		Header: map[string]string{"Content-Type": "application/json"}, Body: []byte{1, 2, 3}}
	if err := cl.Send(ctx, want); err != nil {
		t.Fatal(err)
	}
	got, err := sv.Recv(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v want %+v", got, want)
	}
}

func TestCodecConcurrentSend(t *testing.T) {
	cl, sv := pair(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	const n = 100
	var wg sync.WaitGroup
	for i := 1; i <= n; i++ {
		wg.Add(1)
		go func(id uint64) {
			defer wg.Done()
			body := []byte(strings.Repeat("x", 2000))
			if err := cl.Send(ctx, Frame{T: "body", ID: id, Body: body}); err != nil {
				t.Error(err)
			}
		}(uint64(i))
	}
	seen := map[uint64]bool{}
	for i := 0; i < n; i++ {
		f, err := sv.Recv(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if f.T != "body" || len(f.Body) != 2000 || seen[f.ID] {
			t.Fatalf("bad or duplicate frame %d", f.ID)
		}
		seen[f.ID] = true
	}
	wg.Wait()
	if len(seen) != n {
		t.Fatalf("got %d frames", len(seen))
	}
}

// TestFrameWireKeys pins the JSON keys the agent and the gateway exchange, so the contract cannot drift.
func TestFrameWireKeys(t *testing.T) {
	f := Frame{T: "hello", ID: 7, Method: "POST", Path: "/v1/chat/completions", Status: 200,
		Header: map[string]string{"Content-Type": "application/json"}, Body: []byte("hi"), Err: "boom",
		Card: &Card{Hostname: "sevslaptop",
			Hardware:     Hardware{Chip: "Apple M4 Max", MemoryGB: 48, GPU: "Apple M4 Max", GPUCores: 40, OS: "macOS 26.1", Arch: "arm64"},
			Engine:       EngineInfo{Name: "ollama", Version: "0.40.21", BaseURL: "http://127.0.0.1:11434"},
			Models:       []Model{{Name: "qwen4:35b-a3b", Parameters: "56.8B", Quantization: "nvfp4", ContextLength: 1048576, ThinkOff: json.RawMessage(`{"think":false}`)}},
			AgentVersion: "0.1.0"}}
	const golden = `{"t":"hello","id":7,"m":"POST","p":"/v1/chat/completions","s":200,` +
		`"h":{"Content-Type":"application/json"},"b":"aGk=","e":"boom",` +
		`"card":{"Hostname":"sevslaptop",` +
		`"Hardware":{"Chip":"Apple M4 Max","MemoryGB":48,"GPU":"Apple M4 Max","GPUCores":40,"OS":"macOS 26.1","Arch":"arm64"},` +
		`"Engine":{"Name":"ollama","Version":"0.40.21","BaseURL":"http://127.0.0.1:11434"},` +
		`"Models":[{"Name":"qwen4:35b-a3b","Parameters":"56.8B","Quantization":"nvfp4","ContextLength":1048576,"think_off":{"think":false}}],` +
		`"AgentVersion":"0.1.0"}}`
	b, err := json.Marshal(f)
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != golden {
		t.Fatalf("wire format changed:\n got %s\nwant %s", b, golden)
	}
	var back Frame
	if err := json.Unmarshal([]byte(golden), &back); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(back, f) {
		t.Fatalf("decode: got %+v want %+v", back, f)
	}
	// Empty fields are omitted, so a ping is only its type.
	b, _ = json.Marshal(Frame{T: "ping"})
	if string(b) != `{"t":"ping"}` {
		t.Fatalf("ping: %s", b)
	}
}

// TestModelKeyOnce: the gateway and the agent both refuse a chat body that names its model in a
// second spelling or twice. Ollama decodes keys without regard to case and keeps the last value,
// while both check the exact key "model", so either could run a model the check never saw.
func TestModelKeyOnce(t *testing.T) {
	for body, ok := range map[string]bool{
		`{"model":"qwen2.5:0.5b","messages":[]}`:               true,
		`{"messages":[],"model":"qwen2.5:0.5b","stream":true}`: true,
		`{"messages":[]}`: true, // no model: the caller's own check answers
		`{}`:              true,
		`{"models":"x","model_name":"y","model":"qwen2.5:0.5b"}`:       true, // other keys that start with model
		`{"options":{"Model":"x","model":"y"},"model":"qwen2.5:0.5b"}`: true, // nested keys are not the model
		`{"model":"qwen2.5:0.5b","Model":"llama3.2:3b"}`:               false,
		`{"MODEL":"llama3.2:3b","model":"qwen2.5:0.5b"}`:               false,
		`{"model":"qwen2.5:0.5b","mODEL":"llama3.2:3b"}`:               false,
		`{"Model":"qwen2.5:0.5b","messages":[]}`:                       false,
		`{"model":"llama3.2:3b","model":"qwen2.5:0.5b"}`:               false,
		`{"model":"qwen2.5:0.5b","model":"qwen2.5:0.5b"}`:              false,
		"{\"mod\\u0065l\":\"llama3.2:3b\",\"model\":\"qwen2.5:0.5b\"}": false, // an escaped spelling is the same key
		`["model"]`: false,
		`not json`:  false,
		`{"model":`: false,
	} {
		if got := ModelKeyOnce([]byte(body)); got != ok {
			t.Errorf("ModelKeyOnce(%s) = %v, want %v", body, got, ok)
		}
	}
}

// TestMultipartModel verifies multipart/form-data parsing for audio transcriptions: it extracts
// the single "model" field, requires a non-empty "file" part, and refuses duplicate or
// differently cased model fields without mutating the body.
func TestMultipartModel(t *testing.T) {
	makeForm := func(fields [][2]string, files [][3]string) (string, []byte) {
		var buf bytes.Buffer
		w := multipart.NewWriter(&buf)
		for _, f := range fields {
			if err := w.WriteField(f[0], f[1]); err != nil {
				t.Fatal(err)
			}
		}
		for _, f := range files {
			p, err := w.CreateFormFile(f[0], f[1])
			if err != nil {
				t.Fatal(err)
			}
			if _, err := p.Write([]byte(f[2])); err != nil {
				t.Fatal(err)
			}
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		return w.FormDataContentType(), buf.Bytes()
	}

	t.Run("valid form", func(t *testing.T) {
		ct, body := makeForm([][2]string{{"model", "whisper-large-v3"}, {"response_format", "vtt"}}, [][3]string{{"file", "clip.wav", "RIFFdata"}})
		before := append([]byte(nil), body...)
		model, err := MultipartModel(ct, body)
		if err != nil || model != "whisper-large-v3" {
			t.Fatalf("got (%q, %v), want (%q, nil)", model, err, "whisper-large-v3")
		}
		if !bytes.Equal(body, before) {
			t.Fatal("MultipartModel mutated the request body")
		}
	})

	t.Run("file before model", func(t *testing.T) {
		var buf bytes.Buffer
		w := multipart.NewWriter(&buf)
		p, _ := w.CreateFormFile("file", "clip.mp3")
		_, _ = p.Write([]byte{0xff, 0xfb, 0x90, 0x00})
		_ = w.WriteField("model", "whisper-1")
		_ = w.Close()
		model, err := MultipartModel(w.FormDataContentType(), buf.Bytes())
		if err != nil || model != "whisper-1" {
			t.Fatalf("got (%q, %v), want (%q, nil)", model, err, "whisper-1")
		}
	})

	for _, tc := range []struct {
		name string
		ct   string
		body []byte
		want string
	}{
		{"wrong content type", "application/json", []byte(`{"model":"whisper-1"}`), "multipart/form-data"},
		{"missing boundary", "multipart/form-data", []byte("--x--"), "multipart/form-data"},
		{"malformed body", "multipart/form-data; boundary=abc", []byte("not multipart"), "malformed multipart"},
	} {
		if _, err := MultipartModel(tc.ct, tc.body); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: got %v, want %q", tc.name, err, tc.want)
		}
	}

	for _, tc := range []struct {
		name   string
		fields [][2]string
		files  [][3]string
		want   string
	}{
		{"duplicate model", [][2]string{{"model", "a"}, {"model", "b"}}, [][3]string{{"file", "a.wav", "x"}}, `request must name the model once, as "model"`},
		{"case variant model", [][2]string{{"Model", "a"}}, [][3]string{{"file", "a.wav", "x"}}, `request must name the model once, as "model"`},
		{"model plus case variant", [][2]string{{"model", "a"}, {"MODEL", "b"}}, [][3]string{{"file", "a.wav", "x"}}, `request must name the model once, as "model"`},
		{"missing model", [][2]string{{"language", "en"}}, [][3]string{{"file", "a.wav", "x"}}, "model is required"},
		{"empty model", [][2]string{{"model", "   "}}, [][3]string{{"file", "a.wav", "x"}}, "model is required"},
		{"missing file", [][2]string{{"model", "whisper-1"}}, nil, "file is required"},
		{"empty file", [][2]string{{"model", "whisper-1"}}, [][3]string{{"file", "empty.wav", ""}}, "file is required"},
	} {
		ct, body := makeForm(tc.fields, tc.files)
		if _, err := MultipartModel(ct, body); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: got %v, want %q", tc.name, err, tc.want)
		}
	}
}

// TestRetryAfter (#298): a Retry-After crosses the connection on a 503 or a 429 when it is whole
// seconds, as RFC 9110 writes delta-seconds, of at most 10 digits.
func TestRetryAfter(t *testing.T) {
	for _, tc := range []struct {
		status      int
		value, want string
	}{
		{http.StatusServiceUnavailable, "600", "600"},
		{http.StatusTooManyRequests, "30", "30"},
		{http.StatusServiceUnavailable, "0", "0"},
		{http.StatusServiceUnavailable, "1234567890", "1234567890"},
		{http.StatusServiceUnavailable, "12345678901", ""},
		{http.StatusServiceUnavailable, "Wed, 23 Dec 2026 07:28:00 GMT", ""},
		{http.StatusServiceUnavailable, "-5", ""},
		{http.StatusServiceUnavailable, "1.5", ""},
		{http.StatusServiceUnavailable, " 60", ""},
		{http.StatusServiceUnavailable, "", ""},
		{http.StatusInternalServerError, "600", ""},
		{http.StatusOK, "600", ""},
	} {
		if got := RetryAfter(tc.status, tc.value); got != tc.want {
			t.Errorf("RetryAfter(%d, %q) = %q, want %q", tc.status, tc.value, got, tc.want)
		}
	}
}
