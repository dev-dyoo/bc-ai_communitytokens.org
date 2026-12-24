package gateway

import (
	"bytes"
	"encoding/binary"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/past5/communitytokens.org/internal/proto"
	"github.com/past5/communitytokens.org/internal/store"
)

// makeTestWAV builds a valid PCM WAV byte slice of the requested duration in milliseconds.
func makeTestWAV(sampleRate uint32, channels, bitsPerSample uint16, durationMS uint32) []byte {
	byteRate := sampleRate * uint32(channels) * uint32(bitsPerSample/8)
	dataBytes := (byteRate * durationMS) / 1000
	var b bytes.Buffer
	b.WriteString("RIFF")
	_ = binary.Write(&b, binary.LittleEndian, uint32(36+dataBytes))
	b.WriteString("WAVE")
	b.WriteString("fmt ")
	_ = binary.Write(&b, binary.LittleEndian, uint32(16))
	_ = binary.Write(&b, binary.LittleEndian, uint16(1)) // PCM
	_ = binary.Write(&b, binary.LittleEndian, channels)
	_ = binary.Write(&b, binary.LittleEndian, sampleRate)
	_ = binary.Write(&b, binary.LittleEndian, byteRate)
	_ = binary.Write(&b, binary.LittleEndian, channels*(bitsPerSample/8))
	_ = binary.Write(&b, binary.LittleEndian, bitsPerSample)
	b.WriteString("data")
	_ = binary.Write(&b, binary.LittleEndian, dataBytes)
	b.Write(make([]byte, dataBytes))
	return b.Bytes()
}

func TestWAVDurationSeconds(t *testing.T) {
	wav := makeTestWAV(24000, 1, 16, 2500) // 2.5 seconds
	sec, ok := wavDurationSeconds(wav[:min(len(wav), wavHeaderLimit)], int64(len(wav)))
	if !ok || store.RoundTenth(sec) != 2.5 {
		t.Fatalf("valid WAV: got (%v, %v), want (2.5, true)", sec, ok)
	}

	// Streamed WAV (0xFFFFFFFF or 0 data size) computes duration from totalBytes.
	for _, sentinel := range []uint32{0xFFFFFFFF, 0} {
		streamed := append([]byte(nil), wav...)
		binary.LittleEndian.PutUint32(streamed[40:44], sentinel)
		sec, ok = wavDurationSeconds(streamed[:min(len(streamed), wavHeaderLimit)], int64(len(streamed)))
		if !ok || store.RoundTenth(sec) != 2.5 {
			t.Fatalf("streamed WAV (%#x): got (%v, %v), want (2.5, true)", sentinel, sec, ok)
		}
	}

	// Odd-byte RIFF chunk before fmt/data (e.g. 5-byte JUNK chunk padded to 6 bytes).
	var padded bytes.Buffer
	padded.WriteString("RIFF")
	_ = binary.Write(&padded, binary.LittleEndian, binary.LittleEndian.Uint32(wav[4:8])+14)
	padded.WriteString("WAVE")
	padded.WriteString("JUNK")
	_ = binary.Write(&padded, binary.LittleEndian, uint32(5))
	padded.Write([]byte("12345\x00"))
	padded.Write(wav[12:])
	pb := padded.Bytes()
	sec, ok = wavDurationSeconds(pb[:min(len(pb), wavHeaderLimit)], int64(len(pb)))
	if !ok || store.RoundTenth(sec) != 2.5 {
		t.Fatalf("odd-padded RIFF WAV: got (%v, %v), want (2.5, true)", sec, ok)
	}

	// Forged WAV header claiming 1000 seconds on a tiny payload is clamped to actual delivered bytes.
	forged := append([]byte(nil), wav[:100]...)
	binary.LittleEndian.PutUint32(forged[40:44], 24000*2*1000)
	sec, ok = wavDurationSeconds(forged, int64(len(forged)))
	if !ok || sec > 0.01 {
		t.Fatalf("forged WAV dataSize was not clamped: got (%v, %v)", sec, ok)
	}

	// Forged PCM byteRate=1 (mismatched with sampleRate*channels*bps/8) is rejected so a tiny WAV
	// cannot claim 2 hours of audio.
	forgedRate := append([]byte(nil), wav[:min(len(wav), 7244)]...)
	binary.LittleEndian.PutUint32(forgedRate[28:32], 1)
	if sec, ok := wavDurationSeconds(forgedRate[:min(len(forgedRate), wavHeaderLimit)], int64(len(forgedRate))); ok {
		t.Fatalf("forged PCM byteRate=1 should be rejected, got %v s", sec)
	}

	// A format tag other than PCM (1) or IEEE float (3) gives no duration: the header's byte rate
	// is the only rate it states, and nothing the gateway reads checks it.
	for _, tag := range []uint16{0, 2, 0x11, 0x55, 0xFFFE} {
		other := append([]byte(nil), wav...)
		binary.LittleEndian.PutUint16(other[20:22], tag)
		binary.LittleEndian.PutUint32(other[28:32], 1000) // the lowest byte rate the old check took
		if sec, ok := wavDurationSeconds(other[:min(len(other), wavHeaderLimit)], int64(len(other))); ok {
			t.Errorf("format tag %#x: got %v s from the header's byte rate, want no duration", tag, sec)
		}
	}

	// Non-WAV returns false.
	if _, ok := wavDurationSeconds([]byte("ID3\x04\x00mp3data"), 1024); ok {
		t.Fatal("MP3 bytes should not parse as WAV")
	}
}

// oversizeImageJSON is an images answer past the meter's buffer that delivers k base64 images.
func oversizeImageJSON(k int) []byte {
	var b bytes.Buffer
	b.WriteString(`{"created":1,"data":[`)
	for i := range k {
		if i > 0 {
			b.WriteString(",")
		}
		b.WriteString(`{"b64_json":"`)
		b.Write(bytes.Repeat([]byte("QUFB"), MaxBody/4/k+64))
		b.WriteString(`"}`)
	}
	b.WriteString(`]}`)
	return b.Bytes()
}

// meterFor is the meter relay builds for a response of media type mt to a request rm.
func meterFor(mt string, rm requestMedia) *meter {
	return &meter{now: (&meterClock{}).now, sse: mt == "text/event-stream", jsonBody: mt == "application/json", respType: mt, req: rm}
}

// feedIn feeds body to m in frames of size bytes.
func feedIn(m *meter, body []byte, size int) {
	for rest := body; len(rest) > 0; {
		n := min(size, len(rest))
		m.feed(rest[:n])
		rest = rest[n:]
	}
}

// TestMeterImageCount: an image call records the images its answer delivered. A buffered answer
// counts the data items that hold a non-empty b64_json or url string. An answer past the meter's
// buffer, and a stream, are counted by their "b64_json" keys whose value is a non-empty string, as
// they pass, a key cut across frames included; a stream's partial images add none. An answer that
// delivers no image the meter can count records no image units, and the n the consumer asked for is
// never the count.
func TestMeterImageCount(t *testing.T) {
	huge := strings.Repeat("QUFB", MaxBody/4+64)
	for _, tc := range []struct {
		name, mt string
		n        int // the n the consumer asked for
		body     string
		want     float64 // 0: no image units
	}{
		{"oversize JSON, 1 of 3 asked", "application/json", 3, string(oversizeImageJSON(1)), 1},
		{"oversize JSON, 2 of 4 asked", "application/json", 4, string(oversizeImageJSON(2)), 2},
		{"oversize JSON, 4 delivered", "application/json", 4, string(oversizeImageJSON(4)), 4},
		{"oversize JSON, more than MaxImageN", "application/json", 4, string(oversizeImageJSON(MaxImageN + 1)), 0},
		{"oversize JSON, spaced key", "application/json", 2, "{\n  \"data\": [ {\"b64_json\" :\t\"" + huge + "\"} ]\n}", 1},
		{"oversize JSON, URL answer", "application/json", 2, `{"data":[{"url":"https://x/` + huge + `"}]}`, 0},
		{"oversize JSON, b64_json as a value", "application/json", 2, `{"response_format":"b64_json","data":[{"url":"` + huge + `"}]}`, 0},
		{"oversize JSON, null b64_json beside data URLs", "application/json", 2,
			`{"data":[{"b64_json":null,"url":"data:image/png;base64,` + huge + `"},{"b64_json" : null,"url":"x"}]}`, 0},
		{"oversize JSON, an empty b64_json and an image", "application/json", 2, `{"data":[{"b64_json":""},{"b64_json": "` + huge + `"}]}`, 1},
		{"oversize JSON, escaped first byte", "application/json", 1, `{"data":[{"b64_json":"\/9j` + huge + `"}]}`, 1},
		{"small JSON", "application/json", 3, `{"created":1,"data":[{"b64_json":"QUFB"},{"b64_json":"QUFB"}]}`, 2},
		{"small JSON, URL answer", "application/json", 1, `{"data":[{"url":"https://x/1.png"}]}`, 1},
		{"small JSON, empty items", "application/json", 2, `{"data":[{},{}]}`, 0},
		{"small JSON, an error item", "application/json", 1, `{"data":[{"error":"x"}]}`, 0},
		{"small JSON, null and empty images", "application/json", 3, `{"data":[{"b64_json":null},{"b64_json":""},{"url":""},{"b64_json":"QUFB"}]}`, 1},
		{"small JSON, an item that is no object", "application/json", 2, `{"data":["QUFB",{"b64_json":"QUFB"}]}`, 1},
		{"stream, null image", "text/event-stream", 1, "data: {\"type\":\"image_generation.completed\",\"b64_json\":null}\n\n", 0},
		{"stream, 1 of 2 asked", "text/event-stream", 2,
			"data: {\"type\":\"image_generation.progress\",\"step\":1,\"total_steps\":3}\n\n" +
				"data: {\"type\":\"image_generation.completed\",\"b64_json\":\"QUFB\"}\n\ndata: [DONE]\n\n", 1},
		{"stream, partial image then the image", "text/event-stream", 1,
			"data: {\"type\":\"image_generation.partial_image\",\"b64_json\":\"QUFB\",\"partial_image_index\":0}\n\n" +
				"data: {\"type\":\"image_generation.completed\",\"b64_json\":\"QUFB\"}\n\n", 1},
		{"stream, data array", "text/event-stream", 3, "data: {\"data\":[{\"b64_json\":\"QUFB\"},{\"b64_json\":\"QUFB\"}]}\n\n", 2},
		{"stream, oversize line", "text/event-stream", 2, "data: {\"type\":\"image_generation.completed\",\"b64_json\":\"" + huge + "\"}\n\ndata: [DONE]\n\n", 1},
		{"stream, progress alone", "text/event-stream", 1, "data: {\"type\":\"image_generation.progress\",\"step\":1,\"total_steps\":3}\n\n", 0},
	} {
		sizes := []int{7, 4096, len(tc.body)}
		if len(tc.body) < 1<<16 {
			sizes = append(sizes, 1)
		}
		for _, size := range sizes {
			m := meterFor(tc.mt, extractRequestMedia(pathImagesGenerations, "", []byte(`{"model":"z","prompt":"p","n":`+strconv.Itoa(tc.n)+`}`)))
			feedIn(m, []byte(tc.body), size)
			kind, unit, qty, eq := m.media(200, false)
			got := 0.0
			if qty != nil {
				got = *qty
			}
			if tc.want == 0 {
				if qty != nil || kind != "" || unit != "" || eq != nil {
					t.Errorf("%s in frames of %d: %q %q %v, want no image units", tc.name, size, kind, unit, got)
				}
				continue
			}
			if got != tc.want || unit != store.MediaUnitImage || kind != store.MediaKindImage {
				t.Errorf("%s in frames of %d: %q %q %v, want %v images", tc.name, size, kind, unit, got, tc.want)
			}
		}
	}
}

// TestMeterSpeechUnits: speech is credited only on an audio answer: seconds from a WAV header the
// gateway parsed, or the request's characters on another audio/* answer. A JSON or text answer
// with status 200, such as a chat-only box's error, records no speech.
func TestMeterSpeechUnits(t *testing.T) {
	wav := makeTestWAV(24000, 1, 16, 2000)
	mp3 := []byte("ID3\x04\x00fake-mp3-audio")
	for _, tc := range []struct {
		name, mt string
		body     []byte
		unit     string
		want     float64 // 0: no speech
	}{
		{"WAV", "audio/wav", wav, store.MediaUnitSecond, 2},
		{"WAV as octet-stream", "application/octet-stream", wav, store.MediaUnitSecond, 2},
		{"MP3", "audio/mpeg", mp3, store.MediaUnitCharacter, 16},
		{"Opus", "audio/ogg", []byte("OggS\x00fake-opus"), store.MediaUnitCharacter, 16},
		{"JSON error", "application/json", []byte(`{"error":{"message":"this box serves chat only"}}`), "", 0},
		{"JSON chat answer", "application/json", []byte(`{"choices":[{"message":{"content":"hi"}}]}`), "", 0},
		{"octet-stream that is not WAV", "application/octet-stream", mp3, "", 0},
	} {
		m := meterFor(tc.mt, extractRequestMedia(pathAudioSpeech, "", []byte(`{"model":"kokoro-82m","input":"Hello Vancouver!"}`)))
		feedIn(m, tc.body, 5)
		kind, unit, qty, eq := m.media(200, false)
		got := 0.0
		if qty != nil {
			got = *qty
		}
		if got != tc.want || unit != tc.unit || (tc.want != 0) != (kind == store.MediaKindSpeech) || (tc.want == 0) != (eq == nil) {
			t.Errorf("%s: %q %q %v, want %q %v", tc.name, kind, unit, got, tc.unit, tc.want)
		}
	}
}

// TestMeterTranscriptionSeconds: a transcription records the seconds the gateway measured in the
// upload when it can parse it, whatever the engine reports; the engine's duration counts only for
// an upload the gateway cannot measure. A transcript whose length neither gives records its kind
// with no unit, no quantity and no equivalent.
func TestMeterTranscriptionSeconds(t *testing.T) {
	wavCT, wavForm := makeTranscriptionForm(t, "whisper-large-v3", makeTestWAV(16000, 1, 16, 3000))
	mp3CT, mp3Form := makeTranscriptionForm(t, "whisper-large-v3", []byte("ID3\x04\x00fake-mp3-audio"))
	for _, tc := range []struct {
		name, reqCT string
		form        []byte
		mt, body    string
		want        float64 // 0: no seconds
		unknown     bool    // a transcript whose length nobody gave: the kind alone
	}{
		{"WAV upload, engine says 7,000 s", wavCT, wavForm, "application/json", `{"text":"hi","duration":7000}`, 3, false},
		{"WAV upload, engine usage says 7,000 s", wavCT, wavForm, "application/json", `{"text":"hi","usage":{"type":"duration","seconds":7000}}`, 3, false},
		{"WAV upload, engine says 4.5 s", wavCT, wavForm, "application/json", `{"text":"hi","duration":4.5}`, 3, false},
		{"WAV upload, captions", wavCT, wavForm, "application/x-subrip", "1\n00:00:00,000 --> 00:00:03,000\nhi\n", 3, false},
		{"MP3 upload, engine says 4.5 s", mp3CT, mp3Form, "application/json", `{"text":"hi","duration":4.5}`, 4.5, false},
		{"MP3 upload, engine usage says 4.5 s", mp3CT, mp3Form, "application/json", `{"text":"hi","usage":{"type":"duration","seconds":4.5}}`, 4.5, false},
		{"MP3 upload, engine says 9,000 s", mp3CT, mp3Form, "application/json", `{"text":"hi","duration":9000}`, 0, true},
		{"MP3 upload, captions", mp3CT, mp3Form, "text/plain", "hi", 0, true},
		{"WebM upload, as the Messenger sends it", mp3CT, mp3Form, "application/json", `{"text":"hi"}`, 0, true},
		{"MP3 upload, a chat-only box's JSON error", mp3CT, mp3Form, "application/json", `{"error":{"message":"Unexpected endpoint"}}`, 0, false},
		// Seconds count only on a transcript, however well the upload measured.
		{"WAV upload, empty transcript", wavCT, wavForm, "application/json", `{"text":""}`, 3, false},
		{"WAV upload, WebVTT", wavCT, wavForm, "text/vtt", "WEBVTT\n\n00:00.000 --> 00:03.000\nhi\n", 3, false},
		{"WAV upload, plain text", wavCT, wavForm, "text/plain", "hi", 3, false},
		{"WAV upload, a chat-only box's JSON error", wavCT, wavForm, "application/json", `{"error":{"message":"Unexpected endpoint"}}`, 0, false},
		{"WAV upload, a chat answer", wavCT, wavForm, "application/json", `{"choices":[{"message":{"content":"hi"}}]}`, 0, false},
		{"WAV upload, text is null", wavCT, wavForm, "application/json", `{"text":null,"duration":3}`, 0, false},
		{"WAV upload, an HTML page", wavCT, wavForm, "text/html", "<html><body>hi</body></html>", 0, false},
		{"WAV upload, a stream", wavCT, wavForm, "text/event-stream", "data: {\"type\":\"transcript.text.done\",\"text\":\"hi\"}\n\n", 0, false},
		{"WAV upload, JSON past the buffer", wavCT, wavForm, "application/json", `{"text":"` + strings.Repeat("a", MaxBody) + `"}`, 0, false},
	} {
		m := meterFor(tc.mt, extractRequestMedia(pathAudioTranscriptions, tc.reqCT, tc.form))
		m.feed([]byte(tc.body))
		kind, unit, qty, eq := m.media(200, false)
		got := 0.0
		if qty != nil {
			got = *qty
		}
		wantKind, wantUnit := "", ""
		switch {
		case tc.want != 0:
			wantKind, wantUnit = store.MediaKindTranscription, store.MediaUnitSecond
		case tc.unknown:
			wantKind = store.MediaKindTranscription
		}
		if got != tc.want || kind != wantKind || unit != wantUnit || (qty == nil) != (tc.want == 0) || (eq == nil) != (tc.want == 0) {
			t.Errorf("%s: %q %q %v eq %v, want %q %q %v", tc.name, kind, unit, got, eq, wantKind, wantUnit, tc.want)
		}
	}
}

// TestMediaAccountingEndToEnd exercises image, Kokoro speech (WAV + MP3 fallback), and
// Whisper transcription (SRT + verbose_json) calls through the Proxy and verifies SQLite rows,
// /api/ledger rows + totals + disclosed equivalent_formula, edge cases, and raw token separation.
func TestMediaAccountingEndToEnd(t *testing.T) {
	e := newGatewayEnv(t, nil)
	card := testCard("media-host")
	card.Models = []proto.Model{
		{Name: "z-image-turbo"},
		{Name: "kokoro-82m"},
		{Name: "whisper-large-v3"},
	}
	en := e.enroll("media", card, "Media Rig")
	conn := e.connectCard("media", en.token, true, &card)
	defer func() { _ = conn.ws.CloseNow() }()
	e.addKey("key_m1", "ctk_media_caller", "", false)

	doCall := func(path, reqCT string, reqBody []byte, respStatus int, respCT string, respBody []byte) result {
		t.Helper()
		ch := make(chan result, 1)
		go func() {
			r, _ := e.postPath("media", path, "ctk_media_caller", reqCT, reqBody)
			ch <- r
		}()
		f := conn.nextReq()
		frames := []proto.Frame{
			{T: "head", ID: f.ID, Status: respStatus, Header: map[string]string{"Content-Type": respCT}},
		}
		if len(respBody) > 0 {
			frames = append(frames, proto.Frame{T: "body", ID: f.ID, Body: respBody})
		}
		frames = append(frames, proto.Frame{T: "end", ID: f.ID})
		conn.send(frames...)
		return recv(t, ch)
	}

	// 1. Image generation (2 images in JSON, no engine tokens -> 2 images, 3000 eq tokens).
	if res := doCall("/v1/images/generations", "application/json",
		[]byte(`{"model":"z-image-turbo","prompt":"sunset","n":2}`),
		200, "application/json", []byte(`{"created":1,"data":[{"b64_json":"AA=="},{"b64_json":"BB=="}]}`)); res.status != 200 {
		t.Fatalf("image call failed: %d %s", res.status, res.body)
	}

	// 2. A base64 JSON answer past MaxBody (1 MiB) that delivers 1 of the 3 images asked records 1 image.
	largeImg := append([]byte(`{"created":1,"data":[{"b64_json":"`), bytes.Repeat([]byte("A"), MaxBody+64)...)
	largeImg = append(largeImg, []byte(`"}]}`)...)
	if res := doCall("/v1/images/generations", "application/json",
		[]byte(`{"model":"z-image-turbo","prompt":"large","n":3}`),
		200, "application/json", largeImg); res.status != 200 {
		t.Fatalf("large image call failed: %d", res.status)
	}

	// 3. Empty data:[] JSON image response within MaxBody credits 0 images (does not fall back to n).
	if res := doCall("/v1/images/generations", "application/json",
		[]byte(`{"model":"z-image-turbo","prompt":"empty","n":3}`),
		200, "application/json", []byte(`{"created":1,"data":[]}`)); res.status != 200 {
		t.Fatalf("empty data image call failed: %d", res.status)
	}

	// 4. Failed 500 and empty-body 200 image calls record no media units or equivalent tokens.
	if res := doCall("/v1/images/generations", "application/json",
		[]byte(`{"model":"z-image-turbo","prompt":"fail","n":2}`),
		500, "application/json", []byte(`{"error":{"message":"oom"}}`)); res.status != 500 {
		t.Fatalf("500 image call: %d", res.status)
	}
	if res := doCall("/v1/images/generations", "application/json",
		[]byte(`{"model":"z-image-turbo","prompt":"zero"}`),
		200, "image/png", nil); res.status != 200 {
		t.Fatalf("empty 200 image call: %d", res.status)
	}

	// 5. Kokoro speech returning 2.0 s WAV -> 2.0 s audio, 60 eq tokens.
	wav2s := makeTestWAV(24000, 1, 16, 2000)
	if res := doCall("/v1/audio/speech", "application/json",
		[]byte(`{"model":"kokoro-82m","input":"Hello Vancouver!"}`),
		200, "audio/wav", wav2s); res.status != 200 {
		t.Fatalf("wav speech failed: %d", res.status)
	}

	// 6. Speech returning non-WAV MP3 -> fallback to 16 UTF-8 characters, 4 eq tokens.
	if res := doCall("/v1/audio/speech", "application/json",
		[]byte(`{"model":"kokoro-82m","input":"Hello Vancouver!","response_format":"mp3"}`),
		200, "audio/mpeg", []byte("ID3\x04\x00fake-mp3-audio")); res.status != 200 {
		t.Fatalf("mp3 speech failed: %d", res.status)
	}

	// 7. Whisper transcription of a 3.0 s WAV upload returning SRT plain text -> 3.0 s audio, 90 eq tokens.
	wav3s := makeTestWAV(16000, 1, 16, 3000)
	formCT, formBody := makeTranscriptionForm(t, "whisper-large-v3", wav3s)
	if res := doCall("/v1/audio/transcriptions", formCT, formBody,
		200, "application/x-subrip", []byte("1\n00:00:00,000 --> 00:00:03,000\nHello world\n")); res.status != 200 {
		t.Fatalf("whisper srt failed: %d %s", res.status, res.body)
	}

	// 8. Whisper returning JSON with explicit engine usage -> stores the engine tokens, keeps equivalent_tokens nil.
	if res := doCall("/v1/audio/transcriptions", formCT, formBody,
		200, "application/json", []byte(`{"text":"hello","duration":4.5,"usage":{"input_tokens":120,"output_tokens":15}}`)); res.status != 200 {
		t.Fatalf("whisper json with usage failed: %d %s", res.status, res.body)
	}

	// Inspect /api/ledger for disclosed formula, per-row measurements, and totals.
	r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/ledger?limit=20", nil)
	r.Host = "communitytokens.org"
	var resp struct {
		EquivalentFormula store.EquivalentFormula `json:"equivalent_formula"`
		Rows              []ledgerRowView         `json:"rows"`
		Totals            struct {
			All   totalsView   `json:"all"`
			Boxes []totalsView `json:"boxes"`
		} `json:"totals"`
	}
	e.serve(r).want(t, 200).decode(t, &resp)

	if resp.EquivalentFormula.Version != store.EquivalentFormulaVersion ||
		resp.EquivalentFormula.ImageTokens != store.EqTokensPerImage ||
		resp.EquivalentFormula.VideoTokens != store.EqTokensPerVideo ||
		resp.EquivalentFormula.AudioSecondTokens != store.EqTokensPerAudioSecond ||
		resp.EquivalentFormula.SpeechCharsPerToken != store.EqCharsPerToken {
		t.Fatalf("unexpected equivalent_formula: %+v", resp.EquivalentFormula)
	}
	if len(resp.Rows) != 9 {
		t.Fatalf("got %d ledger rows, want 9", len(resp.Rows))
	}

	// Newest row is #8 (whisper with engine usage).
	r8 := resp.Rows[0]
	if r8.PromptTokens == nil || *r8.PromptTokens != 120 || r8.CompletionTokens == nil || *r8.CompletionTokens != 15 {
		t.Fatalf("whisper with engine usage tokens: %+v", r8)
	}
	if r8.EquivalentTokens != nil {
		t.Fatalf("whisper with engine usage must not also set equivalent_tokens: %d", *r8.EquivalentTokens)
	}
	if r8.MediaQty == nil || *r8.MediaQty != 3 || r8.MediaUnit != store.MediaUnitSecond {
		t.Fatalf("whisper json duration: the 3.0 s upload the gateway measured, whatever the engine says: %+v", r8)
	}

	// Check totals: 8 2xx requests, 120 prompt, 15 completion, 3 images (2 + 1 large; 0 for empty data/500/empty body),
	// 8.0 audio seconds (2.0 + 3.0 + 3.0), equivalent tokens = 3000 + 1500 + 60 + 4 + 90 = 4654.
	all := resp.Totals.All
	if all.Requests != 8 || all.PromptTokens != 120 || all.CompletionTokens != 15 || all.Tokens != 135 ||
		all.Images != 3 || all.AudioSeconds != 8 || all.EquivalentTokens != 4654 {
		t.Fatalf("unexpected ledger totals.all: %+v", all)
	}
	// The MP3 speech call's 16 characters have a total of their own, in all and in the box's row.
	if all.SpeechCharacters != 16 || len(resp.Totals.Boxes) != 1 || resp.Totals.Boxes[0].SpeechCharacters != 16 {
		t.Fatalf("speech characters: all %d, boxes %+v; want 16", all.SpeechCharacters, resp.Totals.Boxes)
	}
	if !strings.Contains(string(e.serve(httptest.NewRequestWithContext(t.Context(), http.MethodGet,
		"http://communitytokens.org/api/ledger?limit=20", nil)).body), `"speech_characters":16`) {
		t.Fatal(`/api/ledger lacks "speech_characters":16`)
	}

	// Verify zero prompt/speech/transcript text leaked anywhere in the ledger JSON.
	raw := e.serve(httptest.NewRequestWithContext(t.Context(), http.MethodGet, "http://communitytokens.org/api/ledger?limit=20", nil)).body
	for _, secret := range []string{"sunset", "Hello Vancouver", "Hello world"} {
		if strings.Contains(string(raw), secret) {
			t.Fatalf("ledger leaked content %q", secret)
		}
	}
}
