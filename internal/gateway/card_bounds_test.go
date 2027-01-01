package gateway

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"mime/multipart"
	"reflect"
	"strings"
	"testing"

	"github.com/past5/communitytokens.org/internal/proto"
)

// TestBoundCard: a card inside the bounds comes back as it was, with no word on a cut.
func TestBoundCard(t *testing.T) {
	t.Parallel()
	for _, c := range []proto.Card{testCard("den"), {Hostname: "den"}} {
		held, cut := boundCard(c)
		if cut != "" || !reflect.DeepEqual(held, c) {
			t.Errorf("boundCard(%+v) = %+v, %q", c, held, cut)
		}
	}
	held, cut := boundCard(wideCard("den"))
	if want := fmt.Sprintf("%d of 3003 models left off, long texts cut", 3003-len(held.Models)); cut != want {
		t.Errorf("cut = %q, want %q", cut, want)
	}
	// Every character of the texts takes the most bytes JSON gives one.
	odd := strings.Repeat("\u2028", 5000)
	c := proto.Card{Hostname: odd, AgentVersion: odd, Engine: proto.EngineInfo{Name: odd, Version: odd, BaseURL: odd},
		Hardware: proto.Hardware{Chip: odd, GPU: odd, OS: odd, Arch: odd, MemoryArchitecture: odd, GPUVendor: odd}}
	for i := range 300 {
		c.Models = append(c.Models, proto.Model{Name: fmt.Sprint(i) + odd[:190*3], Parameters: odd, Quantization: odd, ContextLabel: odd, ThinkSwitch: odd})
	}
	held, _ = boundCard(c)
	b, err := json.Marshal(held)
	if err != nil || len(b) > maxCardJSON || len(held.Models) < 10 {
		t.Errorf("the widest card has %d bytes and %d models, %v", len(b), len(held.Models), err)
	}
}

// TestLongModelNameInAForm: a transcription names its model in a form, and the bound holds there too, on a
// box and in the pool.
func TestLongModelNameInAForm(t *testing.T) {
	t.Parallel()
	for name, want := range map[string]error{strings.Repeat("é", 200): nil, strings.Repeat("é", 201): errModelName} {
		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		if err := mw.WriteField("model", name); err != nil {
			t.Fatal(err)
		}
		f, err := mw.CreateFormFile("file", "a.wav")
		if err != nil {
			t.Fatal(err)
		}
		_, _ = f.Write([]byte("RIFF"))
		if err := mw.Close(); err != nil {
			t.Fatal(err)
		}
		ct := mw.FormDataContentType()
		if _, err := CheckTranscriptionRequest(ct, body.Bytes(), []proto.Model{{Name: name}}); !errors.Is(err, want) {
			t.Errorf("a box and a name of %d bytes: %v, want %v", len(name), err, want)
		}
		if _, _, _, err := extractRequestedModel(pathAudioTranscriptions, ct, body.Bytes()); !errors.Is(err, want) {
			t.Errorf("the pool and a name of %d bytes: %v, want %v", len(name), err, want)
		}
	}
}
