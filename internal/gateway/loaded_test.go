package gateway

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/past5/communitytokens.org/internal/proto"
)

// TestAutoPrefersLoadedThenSmallestChatModel: for "auto" on a box, the router takes a chat model
// the box reports loaded; with none loaded, the chat model with the smallest parameter count on the
// card; where no chat model's count is known, the first in card order, as before. A loaded media
// model is no chat model, and the other endpoints pick as they did.
func TestAutoPrefersLoadedThenSmallestChatModel(t *testing.T) {
	m := func(name, params string) proto.Model { return proto.Model{Name: name, Parameters: params} }
	big, small := m("qwen4-64k:latest", "56.8B"), m("qwen3.5:4b", "4.5B")
	tiny, unknownA, unknownB := m("qwen2.5:0.5b", "494.03M"), m("mystery-a", ""), m("mystery-b", "")
	loaded := func(names ...string) map[string]bool {
		out := map[string]bool{}
		for _, n := range names {
			out[n] = true
		}
		return out
	}
	for _, tc := range []struct {
		name   string
		models []proto.Model
		reqCap string
		caps   []string
		loaded map[string]bool
		want   string
	}{
		{"loaded over an unloaded first and smaller model", []proto.Model{small, big}, "chat", nil, loaded("qwen4-64k:latest"), "qwen4-64k:latest"},
		{"loaded over a smaller one listed first, sizes known", []proto.Model{tiny, small, big}, "chat", nil, loaded("qwen3.5:4b"), "qwen3.5:4b"},
		{"the smaller of two loaded", []proto.Model{big, small}, "chat", nil, loaded("qwen4-64k:latest", "qwen3.5:4b"), "qwen3.5:4b"},
		{"smallest when none is loaded", []proto.Model{big, small}, "chat", nil, nil, "qwen3.5:4b"},
		{"smallest across units", []proto.Model{big, small, tiny}, "chat", nil, loaded(), "qwen2.5:0.5b"},
		{"a reported name not on the card", []proto.Model{big, small}, "chat", nil, loaded("llama3.2:3b"), "qwen3.5:4b"},
		{"card order when no size is known", []proto.Model{unknownA, unknownB}, "chat", nil, nil, "mystery-a"},
		{"card order reversed", []proto.Model{unknownB, unknownA}, "chat", nil, nil, "mystery-b"},
		{"a known size before an unknown one", []proto.Model{unknownA, small}, "chat", nil, nil, "qwen3.5:4b"},
		{"loaded with no size known", []proto.Model{unknownA, unknownB}, "chat", nil, loaded("mystery-b"), "mystery-b"},
		{"a loaded media model is no chat model", []proto.Model{m("z-image-turbo", "6B"), big, small}, "chat", nil, loaded("z-image-turbo"), "qwen3.5:4b"},
		{"an embedding model is no chat model", []proto.Model{m("qwen3:8b", "8.2B"), m("nomic-embed-text:latest", "137M")}, "chat", nil, nil, "qwen3:8b"},
		{"a loaded embedding model is no chat model", []proto.Model{m("qwen3:8b", "8.2B"), m("all-minilm:22m", "23M")}, "chat", nil, loaded("all-minilm:22m"), "qwen3:8b"},
		{"bge and a reranker are no chat models", []proto.Model{m("bge-m3:latest", "567M"), m("qwen3:8b", "8.2B"), m("qllama/bge-reranker-v2-m3", "567M")}, "chat", nil, nil, "qwen3:8b"},
		{"images as before", []proto.Model{small, m("z-image-turbo", "6B")}, "images", []string{"chat", "images"}, loaded("qwen3.5:4b"), "z-image-turbo"},
	} {
		if got := pickAutoModel(tc.models, tc.reqCap, tc.caps, tc.loaded); got != tc.want {
			t.Errorf("%s: pickAutoModel = %q, want %q", tc.name, got, tc.want)
		}
	}
	for in, want := range map[string]float64{"56.8B": 56.8e9, "494.03M": 494.03e6, "135K": 135e3, "1.2T": 1.2e12, "7b": 7e9} {
		if got, ok := parameterCount(in); !ok || got != want {
			t.Errorf("parameterCount(%q) = %v, %v; want %v", in, got, ok, want)
		}
	}
	for _, in := range []string{"", "B", "8x7B", "-3B", "0B", "NaNB", "Inf B", "12", "4.5 GB"} {
		if got, ok := parameterCount(in); ok {
			t.Errorf("parameterCount(%q) = %v, want no count", in, got)
		}
	}
}

// TestLoadedFrameCost: the hub's work for a "loaded" frame grows with the names the frame carries.
// It keeps the set of the card's names from one frame to the next, so twenty empty frames from a
// box whose card lists 20000 models allocate under 256 KiB in all, where building that set for each
// frame would take megabytes. A later report still counts the card's names, and a frame from a
// connection the box no longer uses still counts for nothing.
func TestLoadedFrameCost(t *testing.T) {
	fc := newFakeClock()
	e := newGatewayEnv(t, fc, func(g *Gateway) { g.hub.PingEvery = 0 })
	card := unifiedCard("sevs-mbp", nil, []string{proto.CapChat})
	card.Models = []proto.Model{{Name: "qwen3.5:4b", Parameters: "4.5B"}}
	en := e.enroll("sev", card, "Sev's laptop")
	e.connectCard("sev", en.token, true, &card)
	waitFor(t, "online", func() bool { return e.hub.Online("sev") })
	h := e.hub
	h.mu.Lock()
	b := h.boxes["sev"]
	ac := b.conn
	big := *b.card
	big.Models = make([]proto.Model, 20000)
	for i := range big.Models {
		big.Models[i] = proto.Model{Name: fmt.Sprintf("model-%05d:latest", i)}
	}
	b.card = &big
	h.mu.Unlock()

	h.setLoaded(ac, nil) // the first frame on this card may build the set
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	for range 20 {
		h.setLoaded(ac, nil)
	}
	runtime.ReadMemStats(&after)
	if n := after.TotalAlloc - before.TotalAlloc; n > 256<<10 {
		t.Errorf("20 empty loaded frames on a card of 20000 models allocated %d bytes", n)
	}

	h.setLoaded(ac, []string{"model-00007:latest", "off-the-card"})
	if s := snapshotOf(t, h, "sev"); !maps.Equal(s.loaded, map[string]bool{"model-00007:latest": true}) {
		t.Fatalf("loaded %v, want model-00007:latest alone", s.loaded)
	}
	h.setLoaded(&agentConn{box: "sev"}, []string{"model-00008:latest"})
	if s := snapshotOf(t, h, "sev"); !maps.Equal(s.loaded, map[string]bool{"model-00007:latest": true}) {
		t.Fatalf("loaded %v after a frame from another connection, want model-00007:latest alone", s.loaded)
	}
}

// snapshotOf is the hub's snapshot of the online box name.
func snapshotOf(t *testing.T, h *Hub, name string) boxSnapshot {
	t.Helper()
	for _, s := range h.onlineSnapshots() {
		if s.name == name {
			return s
		}
	}
	t.Fatalf("%s is not online", name)
	return boxSnapshot{}
}

// loadKeyRE is a JSON key that would name a model's load state, as the issue's scan of the card
// used, with Ollama's size_vram for "vram": the stats' gpu_vram_gb figures are the hardware's.
var loadKeyRE = regexp.MustCompile(`"[a-z_]*(load|expir|warm|size_vram|resident|keep)[a-z_]*"\s*:`)

// TestLoadedReportStaysPrivate: the models a box reports loaded steer "auto" and show nowhere else.
// Once the agent's "loaded" frame names the larger model, an "auto" chat runs it, where before it
// ran the smaller one; every public view of the box answers byte for byte as it did before the
// report, and none carries a key for load state. A report from a connection that has ended counts
// for nothing.
func TestLoadedReportStaysPrivate(t *testing.T) {
	fc := newFakeClock()
	e := newGatewayEnv(t, fc, func(g *Gateway) {
		g.hub.PingEvery = 0
		g.Chat = echoChat
	})
	card := unifiedCard("sevs-mbp", nil, []string{proto.CapChat})
	card.Models = []proto.Model{{Name: "qwen4-64k:latest", Parameters: "56.8B", Quantization: "nvfp4"},
		{Name: "qwen3.5:4b", Parameters: "4.5B", Quantization: "nvfp4"}}
	en := e.enroll("sev", card, "Sev's laptop")
	a := e.connectCard("sev", en.token, true, &card)
	serveFakeAgent(t, a, func(req proto.Frame) (int, map[string]string, [][]byte) {
		var body struct{ Model string }
		_ = json.Unmarshal(req.Body, &body)
		return 200, map[string]string{"Content-Type": "application/json"},
			[][]byte{[]byte(`{"model":"` + body.Model + `","choices":[{"message":{"content":"hi"}}],"usage":{"prompt_tokens":2,"completion_tokens":2}}`)}
	})
	key := issueConsumerKey(t, e)
	serve := func(method, host, path, body string) apiResp {
		t.Helper()
		r := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body))
		r.Host = host
		if body != "" {
			r.Header.Set("Content-Type", "application/json")
		}
		if strings.HasPrefix(path, "/v1/") || strings.HasPrefix(path, "/api/pool/") {
			r.Header.Set("Authorization", "Bearer "+key)
		}
		if path == "/mcp" {
			r.Header.Set("Accept", "application/json, text/event-stream")
		}
		return e.serve(r)
	}
	auto := func() string {
		t.Helper()
		got := serve("POST", "gateway.communitytokens.org", "/v1/chat/completions", `{"model":"auto","messages":[{"role":"user","content":"hi"}]}`)
		if got.status != 200 {
			t.Fatalf("auto: %d %s", got.status, got.body)
		}
		return got.hdr.Get("X-CT-Model")
	}
	if got := auto(); got != "qwen3.5:4b" {
		t.Fatalf("auto ran %q with nothing reported loaded, want the smaller qwen3.5:4b", got)
	}

	const apex, boxHost, gwHost = "communitytokens.org", "sev.communitytokens.org", "gateway.communitytokens.org"
	mcpCall := func(tool, args string) string {
		return `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"` + tool + `","arguments":` + args + `}}`
	}
	views := []struct{ method, host, path, body string }{
		{"GET", apex, "/api/boxes", ""},
		{"GET", apex, "/api/boxes?include_test=1", ""},
		{"GET", apex, "/api/boxes/sev", ""},
		{"GET", apex, "/api/stats", ""},
		{"GET", apex, "/api/leaderboard", ""},
		{"GET", apex, "/api/activity", ""},
		{"GET", apex, "/api/ledger", ""},
		{"GET", apex, "/api/pool/order?kind=chat", ""},
		{"GET", boxHost, "/_/status", ""},
		{"GET", boxHost, "/v1/models", ""},
		{"GET", gwHost, "/v1/models", ""},
		{"GET", apex, "/v1/models", ""},
		{"POST", apex, "/mcp", mcpCall("ct_list_boxes", `{}`)},
		{"POST", apex, "/mcp", mcpCall("ct_get_box", `{"name":"sev"}`)},
		{"POST", apex, "/mcp", mcpCall("ct_network_stats", `{}`)},
		{"POST", apex, "/mcp", mcpCall("ct_leaderboard", `{}`)},
		{"POST", apex, "/mcp", mcpCall("ct_recent_ledger", `{}`)},
	}
	read := func() [][]byte {
		t.Helper()
		out := make([][]byte, len(views))
		for i, v := range views {
			got := serve(v.method, v.host, v.path, v.body)
			if got.status != http.StatusOK {
				t.Fatalf("%s %s%s: %d %s", v.method, v.host, v.path, got.status, got.body)
			}
			out[i] = got.body
		}
		return out
	}
	before := read()

	a.send(proto.Frame{T: "loaded", Loaded: []string{"qwen4-64k:latest", "llama3.2:3b"}})
	waitFor(t, "the hub to hold the loaded report", func() bool {
		for _, s := range e.hub.onlineSnapshots() {
			if s.name == "sev" && s.loaded["qwen4-64k:latest"] {
				return !s.loaded["llama3.2:3b"] // a name off the card is dropped
			}
		}
		return false
	})
	fc.Advance(3 * time.Second) // past the 2 s caches of the stats and the leaderboard (statsTTL), so they are read again
	after := read()
	for i, v := range views {
		if !bytes.Equal(before[i], after[i]) {
			t.Errorf("%s %s%s changed with the loaded report:\nbefore %s\nafter  %s", v.method, v.host, v.path, before[i], after[i])
		}
		if k := loadKeyRE.Find(after[i]); k != nil {
			t.Errorf("%s %s%s carries %s: %s", v.method, v.host, v.path, k, after[i])
		}
	}
	if got := auto(); got != "qwen4-64k:latest" {
		t.Fatalf("auto ran %q, want qwen4-64k:latest, which the box reports loaded", got)
	}

	// The agent reconnects: the new connection has reported nothing yet, and the old one's report
	// is gone with it.
	_ = a.ws.CloseNow()
	waitFor(t, "offline", func() bool { return !e.hub.Online("sev") })
	b := e.connectCard("sev", en.token, true, &card)
	serveFakeAgent(t, b, func(req proto.Frame) (int, map[string]string, [][]byte) {
		var body struct{ Model string }
		_ = json.Unmarshal(req.Body, &body)
		return 200, map[string]string{"Content-Type": "application/json"},
			[][]byte{[]byte(`{"model":"` + body.Model + `","choices":[{"message":{"content":"hi"}}]}`)}
	})
	if got := auto(); got != "qwen3.5:4b" {
		t.Fatalf("auto ran %q after the reconnect, want qwen3.5:4b: the old connection's report outlived it", got)
	}
}
