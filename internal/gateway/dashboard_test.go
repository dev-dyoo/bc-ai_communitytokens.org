package gateway

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/past5/communitytokens.org/internal/proto"
	"github.com/past5/communitytokens.org/internal/store"
)

// demoNow is Wednesday 16 December 2026, 20:30:20 in Vancouver. British Columbia keeps UTC-7 all
// year from 1 November 2026 (tzdata 2026f), so "today" there began at 07:00 UTC on the 16th, while
// the UTC day began at 00:00 on the 17th.
var (
	demoNow  = time.Date(2026, 12, 17, 3, 30, 20, 0, time.UTC)
	demoDay  = time.Date(2026, 12, 16, 7, 0, 0, 0, time.UTC)
	quietHub = func(g *Gateway) { g.hub.PingEvery = 0 }
)

func clockAt(t time.Time) *fakeClock { return &fakeClock{t: t} }

// fetch sends one request on the test's context.
func fetch(t *testing.T, method, url string, body io.Reader) (*http.Response, error) {
	req, err := http.NewRequestWithContext(t.Context(), method, url, body)
	if err != nil {
		return nil, err
	}
	return http.DefaultClient.Do(req)
}

// usage writes a ledger row with a chosen start, duration and figures.
func (e *gwEnv) usage(id, box string, ts time.Time, durMS, status int, prompt, completion, ttft *int) {
	e.t.Helper()
	u := store.Usage{ID: id, TS: ts, Box: box, KeyID: "k-dash", Model: "qwen4:35b-a3b", PromptTokens: prompt,
		CompletionTokens: completion, TTFTMS: ttft, DurationMS: durMS, Status: status, Test: strings.HasPrefix(box, "test-")}
	if err := e.st.InsertUsage(e.t.Context(), u); err != nil {
		e.t.Fatal(err)
	}
}

func cardWith(host string, memGB, cores int, models ...string) proto.Card {
	c := testCard(host)
	c.Hardware.MemoryGB, c.Hardware.GPUCores = memGB, cores
	c.Models = nil
	for _, m := range models {
		c.Models = append(c.Models, proto.Model{Name: m})
	}
	return c
}

// online enrolls box and connects its agent.
func (e *gwEnv) online(box string, card proto.Card) *fakeAgent {
	e.t.Helper()
	en := e.enroll(box, card, "")
	return e.connectCard(box, en.token, true, &card)
}

// enrollLoc runs a whole enrollment whose start declares loc (nil sends no location field),
// presenting boxToken at redeem when the name is taken.
func (e *gwEnv) enrollLoc(box string, card proto.Card, loc *string, boxToken string) enrolled {
	e.t.Helper()
	var en enrolled
	en.invite = e.invite()
	body := map[string]any{"invite": en.invite, "box": box}
	if loc != nil {
		body["location"] = *loc
	}
	e.do("POST", "/api/enroll/start", body).want(e.t, 200).decode(e.t, &en.started)
	en.code, en.browser = en.started.Code, en.started.BrowserSecret
	var rd struct {
		RedeemSecret string `json:"redeem_secret"`
	}
	e.redeemWith(en.code, &card, boxToken).want(e.t, 200).decode(e.t, &rd)
	e.confirm(en.code, en.browser).want(e.t, 200).decode(e.t, &en.confirmed)
	en.ownerKey = en.confirmed.OwnerKey
	var tk tokenJSON
	e.token(en.code, rd.RedeemSecret).want(e.t, 200).decode(e.t, &tk)
	en.token = tk.Token
	return en
}

func strp(s string) *string { return &s }

func jsonKeys(t *testing.T, b []byte) []string {
	t.Helper()
	var m map[string]json.RawMessage
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("decoding %s: %v", b, err)
	}
	var out []string
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

type statsJSON struct {
	BoxesOnline     int      `json:"boxes_online"`
	BoxesTotal      int      `json:"boxes_total"`
	TabsOnline      int      `json:"browser_tabs_online"`
	TabsAll         int      `json:"browser_tabs_all"`
	MemoryGBShared  int      `json:"memory_gb_shared"`
	MemoryGBTotal   int      `json:"memory_gb_total"`
	GPUsShared      int      `json:"gpus_shared"`
	GPUsTotal       int      `json:"gpus_total"`
	GPUVRAMGBShared int      `json:"gpu_vram_gb_shared"`
	GPUVRAMGBTotal  int      `json:"gpu_vram_gb_total"`
	GPUCoresShared  int      `json:"gpu_cores_shared"`
	GPUCoresTotal   int      `json:"gpu_cores_total"`
	ModelsShared    int      `json:"models_shared"`
	KeysToday       int      `json:"keys_today"`
	KeysAll         int      `json:"keys_all"`
	CallsToday      int      `json:"calls_today"`
	CallsAll        int      `json:"calls_all"`
	TokensToday     int64    `json:"tokens_today"`
	TokensAll       int64    `json:"tokens_all"`
	EqTokensToday   int64    `json:"equivalent_tokens_today"`
	EqTokensAll     *int64   `json:"equivalent_tokens_all"`
	ImagesAll       *int64   `json:"images_created_all"`
	VideosAll       *int64   `json:"videos_created_all"`
	TranscribedAll  *float64 `json:"seconds_transcribed_all"`
	Throughput      []struct {
		Minute           time.Time `json:"minute"`
		CompletionTokens int64     `json:"completion_tokens"`
		Calls            int       `json:"calls"`
	} `json:"throughput"`
}

// TestHardwareFiguresPlausible: memory and GPU cores a card reports count only within a range a
// computer can have; outside it the card shows none (0, which the pages show blank) and the
// shared totals leave it out. A modified agent cannot put a billion gigabytes, or a negative
// figure, on the projected dashboard.
func TestHardwareFiguresPlausible(t *testing.T) {
	fc := clockAt(demoNow)
	e := newGatewayEnv(t, fc, quietHub)
	e.online("sevslaptop", cardWith("sevs-mbp", 48, 40, "qwen4:35b-a3b"))
	e.online("boaster", cardWith("boast-host", 1_000_000_000, 1<<40, "m1"))
	e.online("sinker", cardWith("sink-host", -64, -40, "m2"))
	e.enroll("offboast", cardWith("off-boast", 1_000_000_000, 1<<40, "m3"), "")
	var s statsJSON
	e.do("GET", "/api/stats", nil).want(t, 200).decode(t, &s)
	if s.MemoryGBShared != 48 || s.GPUCoresShared != 40 || s.MemoryGBTotal != 48 || s.GPUCoresTotal != 40 {
		t.Errorf("shared memory %d/%d GB, %d/%d GPU cores; want 48/48 and 40/40",
			s.MemoryGBShared, s.MemoryGBTotal, s.GPUCoresShared, s.GPUCoresTotal)
	}
	for box, want := range map[string][2]int{"sevslaptop": {48, 40}, "boaster": {0, 0}, "sinker": {0, 0}} {
		var c cardJSON
		e.do("GET", "/api/boxes/"+box, nil).want(t, 200).decode(t, &c)
		if got := [2]int{c.Hardware.MemoryGB, c.Hardware.GPUCores}; got != want {
			t.Errorf("%s: card memory and cores %v, want %v", box, got, want)
		}
		b, err := e.st.GetBox(t.Context(), box)
		if err != nil {
			t.Fatal(err)
		}
		var stored proto.Card
		if err := json.Unmarshal([]byte(b.CardJSON), &stored); err != nil {
			t.Fatal(err)
		}
		if got := [2]int{stored.Hardware.MemoryGB, stored.Hardware.GPUCores}; got != want {
			t.Errorf("%s: stored memory and cores %v, want %v", box, got, want)
		}
	}
}

// TestCrossVendorGPUStatsAndNullCores verifies #99:
//  1. Undetected GPU cores (such as Linux/NVIDIA cards) serialize as null in /api/boxes instead of 0.
//  2. /api/stats aggregates GPUs and discrete VRAM across both Apple Silicon and multi-GPU NVIDIA
//     boxes while keeping gpu_cores_shared/total for detected Apple cores and rejecting spoofed counts.
func TestCrossVendorGPUStatsAndNullCores(t *testing.T) {
	fc := clockAt(demoNow)
	e := newGatewayEnv(t, fc, quietHub)

	apple := cardWith("mac-host", 48, 40, "qwen3.5:35b")
	apple.Hardware.GPU = "Apple M4 Max"
	e.online("kk-macbook", apple)

	aprCard := cardWith("apr-host", 8, 0, "qwen3.5:4b")
	aprCard.Hardware.GPU = "NVIDIA GeForce RTX 5050 Laptop GPU (8 GB)"
	e.online("apr", aprCard)

	wardenCard := cardWith("warden-host", 63, 0, "bc-ai")
	wardenCard.Hardware.GPU = "2× Tesla V100-SXM2-16GB (16 GB), Quadro M2000 (4 GB)"
	e.online("warden", wardenCard)

	offlineCard := cardWith("krug-host", 64, 0, "qwen2.5:7b")
	offlineCard.Hardware.GPU = "NVIDIA GeForce RTX 3090 (24 GB)"
	e.enroll("krugpalace", offlineCard, "")

	spoofCard := cardWith("spoof-host", 32, 0, "m1")
	spoofCard.Hardware.GPU = "999× Fake GPU (99999 GB)"
	e.online("spoof", spoofCard)

	// 1. /api/boxes/{name} emits null for undetected gpu_cores on NVIDIA boxes and 40 on Apple.
	var rawNV, rawApple struct {
		Hardware map[string]json.RawMessage `json:"hardware"`
	}
	e.do("GET", "/api/boxes/warden", nil).want(t, 200).decode(t, &rawNV)
	if got := string(rawNV.Hardware["gpu_cores"]); got != "null" {
		t.Fatalf("warden hardware.gpu_cores = %s, want null", got)
	}
	e.do("GET", "/api/boxes/kk-macbook", nil).want(t, 200).decode(t, &rawApple)
	if got := string(rawApple.Hardware["gpu_cores"]); got != "40" {
		t.Fatalf("kk-macbook hardware.gpu_cores = %s, want 40", got)
	}

	// 2. /api/stats sums GPUs and VRAM across Apple + NVIDIA (online: 1+1+3=5 GPUs, 8+36=44 GB VRAM;
	// total including offline RTX 3090: 6 GPUs, 68 GB VRAM; spoofed card contributes 0).
	var s statsJSON
	e.do("GET", "/api/stats", nil).want(t, 200).decode(t, &s)
	if s.GPUsShared != 5 || s.GPUsTotal != 6 {
		t.Fatalf("gpus shared/total = %d/%d, want 5/6", s.GPUsShared, s.GPUsTotal)
	}
	if s.GPUVRAMGBShared != 44 || s.GPUVRAMGBTotal != 68 {
		t.Fatalf("gpu_vram_gb shared/total = %d/%d, want 44/68", s.GPUVRAMGBShared, s.GPUVRAMGBTotal)
	}
	if s.GPUCoresShared != 40 || s.GPUCoresTotal != 40 {
		t.Fatalf("gpu_cores shared/total = %d/%d, want 40/40", s.GPUCoresShared, s.GPUCoresTotal)
	}
}

// TestStats: every figure is counted from the database and the hub: boxes and what their cards
// detected, keys issued and calls served today in Vancouver, tokens the engines reported for 2xx
// calls, and the last 60 minutes by the minute each call finished. Test boxes and disabled boxes
// are left out of all of it.
func TestStats(t *testing.T) {
	fc := clockAt(demoNow)
	e := newGatewayEnv(t, fc, quietHub)
	e.online("sevslaptop", cardWith("sevs-mbp", 48, 40, "qwen4:35b-a3b"))
	e.online("studio", cardWith("studio-host", 64, 0, "qwen4:35b-a3b", "qwen2.5:0.5b"))
	e.enroll("offbox", cardWith("off-host", 16, 10, "llama3:8b"), "")
	e.online("test-e2e", cardWith("ci-runner", 512, 80, "test-model"))
	e.online("bad-box", cardWith("bad-host", 256, 60, "bad-model"))
	e.mustAdmin("disable-box", "bad-box") // still connected: the heartbeat is off

	e.do("POST", "/api/keys", map[string]any{"accept": true}).want(t, 200)
	e.do("POST", "/api/keys", map[string]any{"accept": true}).want(t, 200)
	if ok, err := e.st.InsertKeyLimited(t.Context(), store.Key{ID: "k-old", Label: "oldkey", Hash: "h-old", CreatedAt: demoDay.Add(-time.Second),
		IP: "198.51.100.1"}, demoDay.Add(-time.Hour), 5); !ok || err != nil {
		t.Fatalf("yesterday's key: %v %v", ok, err)
	}

	at := func(h, m, s int) time.Time { return time.Date(2026, 12, 17, h, m, s, 0, time.UTC) }
	e.usage("y", "sevslaptop", demoDay.Add(-10*time.Second), 900, 200, intp(1000), intp(2000), nil)     // yesterday in Vancouver
	e.usage("a", "sevslaptop", demoDay.Add(time.Hour), 900, 200, intp(10), intp(20), nil)               // 01:00 in Vancouver, before the UTC day
	e.usage("h", "sevslaptop", demoDay.Add(30*time.Minute), 900, 200, intp(2), intp(2), nil)            // 00:30 at UTC-7; 23:30 the day before at PST
	e.usage("b", "sevslaptop", demoNow.Add(-90*time.Second), 30000, 200, intp(5), intp(100), intp(800)) // finished 03:29:20
	e.usage("c", "studio", demoNow.Add(-10*time.Second), 4000, 200, nil, nil, nil)                      // no usage report; finished 03:30:14
	e.usage("x", "sevslaptop", at(2, 20, 5), 660000, 200, nil, intp(7), nil)                            // started before the window, finished 02:31:05
	e.usage("z", "sevslaptop", at(2, 30, 0), 59000, 200, nil, intp(3), nil)                             // finished 02:30:59, before the window
	e.usage("g", "gone", demoDay.Add(2*time.Hour), 500, 200, intp(1), intp(2), nil)                     // a released name: it was served
	e.usage("r1", "sevslaptop", demoNow.Add(-5*time.Second), 10, 429, nil, nil, nil)
	e.usage("r2", "sevslaptop", demoNow.Add(-4*time.Second), 10, 503, nil, nil, nil)
	e.usage("t", "test-e2e", demoNow.Add(-3*time.Second), 10, 200, intp(9000), intp(9000), nil)
	e.usage("d", "bad-box", demoNow.Add(-2*time.Second), 10, 200, intp(8000), intp(8000), nil)

	r := e.do("GET", "/api/stats", nil).want(t, 200)
	if cc := r.hdr.Get("Cache-Control"); cc != "no-store" {
		t.Errorf("Cache-Control %q", cc)
	}
	want := []string{"boxes_online", "boxes_paused", "boxes_total", "browser_tabs_all", "browser_tabs_online", "calls_all", "calls_today", "equivalent_tokens_all", "gpu_cores_shared", "gpu_cores_total", "gpu_vram_gb_shared", "gpu_vram_gb_total", "gpus_shared", "gpus_total",
		"images_created_all", "keys_all", "keys_today", "memory_gb_shared", "memory_gb_total", "models_shared",
		"seconds_transcribed_all", "throughput", "tokens_all", "tokens_today", "videos_created_all"}
	if got := jsonKeys(t, r.body); !slices.Equal(got, want) {
		t.Fatalf("fields %q, want %q", got, want)
	}
	var s statsJSON
	r.decode(t, &s)
	got := []int64{int64(s.BoxesOnline), int64(s.BoxesTotal), int64(s.MemoryGBShared), int64(s.MemoryGBTotal),
		int64(s.GPUCoresShared), int64(s.GPUCoresTotal), int64(s.ModelsShared),
		int64(s.KeysToday), int64(s.KeysAll), int64(s.CallsToday), int64(s.CallsAll), s.TokensToday, s.TokensAll}
	if wantN := []int64{2, 3, 112, 128, 40, 50, 2, 2, 3, 7, 8, 152, 3152}; !slices.Equal(got, wantN) {
		t.Fatalf("online, total, memory shared/total, cores shared/total, models, keys today/all, calls today/all, tokens today/all:\n got %v\nwant %v", got, wantN)
	}
	if len(s.Throughput) != 60 {
		t.Fatalf("%d minutes, want 60", len(s.Throughput))
	}
	var m map[string][]json.RawMessage
	_ = json.Unmarshal(r.body, &m)
	if got := jsonKeys(t, m["throughput"][0]); !slices.Equal(got, []string{"calls", "completion_tokens", "minute"}) {
		t.Fatalf("minute fields %q", got)
	}
	first := at(2, 31, 0)
	busy := map[time.Time][2]int64{first: {7, 1}, at(3, 29, 0): {100, 1}, at(3, 30, 0): {0, 1}}
	for i, mn := range s.Throughput {
		if want := first.Add(time.Duration(i) * time.Minute); !mn.Minute.Equal(want) {
			t.Fatalf("minute %d is %v, want %v", i, mn.Minute, want)
		}
		if w := busy[mn.Minute]; mn.CompletionTokens != w[0] || int64(mn.Calls) != w[1] {
			t.Errorf("%v: %d tokens in %d calls, want %d in %d", mn.Minute, mn.CompletionTokens, mn.Calls, w[0], w[1])
		}
	}

	var cards []map[string]any
	e.do("GET", "/api/boxes", nil).want(t, 200).decode(t, &cards)
	if len(cards) == 0 || cards[0]["slots"] != 2.0 || cards[0]["in_flight"] != 0.0 {
		t.Fatalf("a card names its slots, so Compute Load reads in_flight of slots: %v", cards)
	}
	e.do("POST", "/api/stats", map[string]any{}).want(t, 404)
}

// TestStatsMedia: images created and seconds transcribed, all time, are summed from the media rows
// the gateway recorded, over the rows tokens_all counts: served (2xx) calls, a released name's
// included, test boxes and disabled boxes left out. Seconds of speech are not transcription. Before
// any media call both figures are 0, and the fields are there.
func TestStatsMedia(t *testing.T) {
	fc := clockAt(demoNow)
	e := newGatewayEnv(t, fc, quietHub)
	e.online("sevslaptop", cardWith("sevs-mbp", 48, 40, "z-image-turbo"))
	e.online("test-e2e", cardWith("ci-runner", 512, 80, "z-image-turbo"))
	e.online("bad-box", cardWith("bad-host", 256, 60, "z-image-turbo"))
	e.mustAdmin("disable-box", "bad-box")

	var s statsJSON
	e.do("GET", "/api/stats", nil).want(t, 200).decode(t, &s)
	if s.ImagesAll == nil || *s.ImagesAll != 0 || s.TranscribedAll == nil || *s.TranscribedAll != 0 || s.EqTokensAll == nil || *s.EqTokensAll != 0 {
		t.Fatalf("before any media call: images %v, seconds %v, eq %v; want 0, 0 and 0", s.ImagesAll, s.TranscribedAll, s.EqTokensAll)
	}

	media := func(id, box string, ts time.Time, status int, kind, unit string, qty float64) {
		t.Helper()
		u := store.Usage{ID: id, TS: ts, Box: box, KeyID: "k-dash", Model: "z-image-turbo", DurationMS: 900, Status: status,
			Test: strings.HasPrefix(box, "test-"), MediaKind: kind, MediaUnit: unit, MediaQty: &qty,
			EquivalentTokens: store.EquivalentTokensFor(unit, qty)}
		if err := e.st.InsertUsage(t.Context(), u); err != nil {
			t.Fatal(err)
		}
	}
	media("i1", "sevslaptop", demoNow.Add(-time.Minute), 200, store.MediaKindImage, store.MediaUnitImage, 2)
	media("i2", "sevslaptop", demoDay.Add(-time.Hour), 200, store.MediaKindImage, store.MediaUnitImage, 1) // yesterday: all time counts it
	media("i3", "sevslaptop", demoNow.Add(-50*time.Second), 503, store.MediaKindImage, store.MediaUnitImage, 3)
	media("i4", "gone", demoDay.Add(time.Hour), 200, store.MediaKindImage, store.MediaUnitImage, 1) // a released name: it was served
	media("i5", "test-e2e", demoNow.Add(-40*time.Second), 200, store.MediaKindImage, store.MediaUnitImage, 4)
	media("i6", "bad-box", demoNow.Add(-30*time.Second), 200, store.MediaKindImage, store.MediaUnitImage, 4)
	media("s1", "sevslaptop", demoNow.Add(-20*time.Second), 200, store.MediaKindTranscription, store.MediaUnitSecond, 4.5)
	media("s2", "sevslaptop", demoDay.Add(-2*time.Hour), 200, store.MediaKindTranscription, store.MediaUnitSecond, 1.3)
	media("s3", "sevslaptop", demoNow.Add(-10*time.Second), 200, store.MediaKindSpeech, store.MediaUnitSecond, 3.2)
	media("s4", "sevslaptop", demoNow.Add(-9*time.Second), 200, store.MediaKindSpeech, store.MediaUnitCharacter, 1000)
	media("s5", "test-e2e", demoNow.Add(-8*time.Second), 200, store.MediaKindTranscription, store.MediaUnitSecond, 60)
	media("s6", "bad-box", demoNow.Add(-7*time.Second), 200, store.MediaKindTranscription, store.MediaUnitSecond, 60)
	media("s7", "sevslaptop", demoNow.Add(-6*time.Second), 500, store.MediaKindTranscription, store.MediaUnitSecond, 60)

	fc.Advance(statsTTL)
	s = statsJSON{}
	e.do("GET", "/api/stats", nil).want(t, 200).decode(t, &s)
	if s.ImagesAll == nil || *s.ImagesAll != 4 || s.TranscribedAll == nil || *s.TranscribedAll != 5.8 {
		t.Fatalf("images %v, seconds transcribed %v; want 4 and 5.8", deref(s.ImagesAll), deref(s.TranscribedAll))
	}
	if s.TokensToday != 0 || s.TokensAll != 0 || s.EqTokensToday != 4981 || s.EqTokensAll == nil || *s.EqTokensAll != 6520 {
		t.Fatalf("tokens today/all=%d/%d eq today/all=%d/%v; want 0/0 and 4981/6520",
			s.TokensToday, s.TokensAll, s.EqTokensToday, deref(s.EqTokensAll))
	}
}

// deref is *p, or nil when p is nil, for a message.
func deref[T any](p *T) any {
	if p == nil {
		return nil
	}
	return *p
}

// statsComputations reads how many times the stats were computed.
func (g *Gateway) statsComputations() int {
	g.stats.mu.Lock()
	defer g.stats.mu.Unlock()
	return g.stats.computed
}

// TestStatsCache: the stats are computed at most once every 2 seconds, however many requests
// arrive at once.
func TestStatsCache(t *testing.T) {
	fc := clockAt(demoNow)
	e := newGatewayEnv(t, fc, quietHub)
	get := func() statsJSON {
		t.Helper()
		var s statsJSON
		e.do("GET", "/api/stats", nil).want(t, 200).decode(t, &s)
		return s
	}
	if s := get(); s.CallsToday != 0 {
		t.Fatalf("empty ledger: %+v", s)
	}
	e.usage("u1", "sevslaptop", demoNow, 100, 200, intp(1), intp(2), nil)
	if s := get(); s.CallsToday != 0 {
		t.Fatal("computed again within 2 s")
	}
	fc.Advance(1999 * time.Millisecond)
	if s := get(); s.CallsToday != 0 {
		t.Fatal("computed again at 1.999 s")
	}
	fc.Advance(time.Millisecond)
	if s := get(); s.CallsToday != 1 || s.TokensToday != 3 {
		t.Fatalf("not computed again at 2 s: %+v", s)
	}

	fc.Advance(2 * time.Second)
	before := e.gw.statsComputations()
	const n = 40
	bodies := make([][]byte, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			resp, err := fetch(t, http.MethodGet, e.srv.URL+"/api/stats", nil)
			if err != nil {
				errs[i] = err
				return
			}
			defer func() { _ = resp.Body.Close() }()
			bodies[i], errs[i] = io.ReadAll(resp.Body)
		}()
	}
	wg.Wait()
	for i := range bodies {
		if errs[i] != nil || !bytes.Equal(bodies[i], bodies[0]) {
			t.Fatalf("request %d: %v %s", i, errs[i], bodies[i])
		}
	}
	if got := e.gw.statsComputations() - before; got != 1 {
		t.Fatalf("%d computations for %d concurrent requests, want 1", got, n)
	}
}

// cardReads reads how many times a box's ledger totals and connection history were read for
// GET /api/boxes/{name}.
func (g *Gateway) cardReads() int {
	g.cardAggs.mu.Lock()
	defer g.cardAggs.mu.Unlock()
	return g.cardAggs.computed
}

// TestCardCache: GET /api/boxes/{name} reads the one box it names. The figures read from whole
// tables, its ledger totals and its connection history, are read at most once every 2 seconds
// however many phones on /messenger ask at once; the rest of the card (status, calls in flight
// and waiting, the declared fields, the models) is fresh on every request.
func TestCardCache(t *testing.T) {
	fc := clockAt(demoNow)
	e := newGatewayEnv(t, fc, quietHub)
	card := cardWith("sevs-mbp", 48, 40, "qwen4:35b-a3b")
	sev := e.enrollLoc("sevslaptop", card, strp("Vancouver"), "")
	agent := e.connectCard("sevslaptop", sev.token, true, &card)
	studioCard := cardWith("studio-host", 64, 0, "qwen2.5:0.5b")
	studio := e.enroll("studio", studioCard, "")
	e.enroll("bad-box", cardWith("bad-host", 8, 0, "m"), "")
	e.mustAdmin("disable-box", "bad-box")
	e.addKey("key_consumer", "ctk_consumer", "", false)
	e.usage("u1", "sevslaptop", demoNow, 900, 200, intp(1), intp(2), nil) // a card counts rows since the box was created

	get := func(name string) cardView {
		t.Helper()
		var c cardView
		e.do("GET", "/api/boxes/"+name, nil).want(t, 200).decode(t, &c)
		return c
	}
	reads := e.gw.cardReads()
	if c := get("sevslaptop"); c.Usage.Requests != 1 || c.Status != "online" || c.InFlight != 0 || c.Location != "Vancouver" {
		t.Fatalf("first read %+v", c)
	}
	if n := e.gw.cardReads() - reads; n != 1 {
		t.Fatalf("%d reads for the first request, want 1", n)
	}

	// Within 2 s: the totals read stand; a call in flight, and the agent leaving, show at once.
	e.usage("u2", "sevslaptop", demoNow, 900, 200, intp(10), intp(20), nil)
	res := e.postAsync("sevslaptop", "ctk_consumer", chatBody("qwen4:35b-a3b", "hello", true))
	id := agent.nextReq().ID
	fc.Advance(1999 * time.Millisecond)
	if c := get("sevslaptop"); c.Usage.Requests != 1 || c.Status != "online" || c.InFlight != 1 || c.Slots != 2 {
		t.Fatalf("a call in flight, within 2 s: %+v", c)
	}
	agent.answer(id, "hi")
	if r := recv(t, res); r.status != 200 {
		t.Fatalf("call %d %s", r.status, r.body)
	}
	_ = agent.ws.CloseNow()
	waitFor(t, "sevslaptop offline", func() bool { return !e.hub.Online("sevslaptop") })
	// Last seen: the heartbeat the hub had when the totals were read, until the disconnect is read.
	if c := get("sevslaptop"); c.Usage.Requests != 1 || c.Status != "offline" || c.InFlight != 0 || c.LastSeen == nil ||
		!c.LastSeen.Equal(demoNow) {
		t.Fatalf("the agent gone, within 2 s: %+v", c)
	}
	if n := e.gw.cardReads() - reads; n != 1 {
		t.Fatalf("%d reads within 2 s, want 1", n)
	}
	fc.Advance(time.Millisecond)
	if c := get("sevslaptop"); c.Usage.Requests != 3 || c.Usage.Tokens != 33 || c.Status != "offline" || c.LastSeen == nil {
		t.Fatalf("read again at 2 s: %+v", c)
	}

	// Another box is its own read; its declared location is fresh when it is enrolled again.
	if c := get("studio"); c.Location != "" || c.Status != "offline" || len(c.Models) != 1 || c.Models[0].Name != "qwen2.5:0.5b" {
		t.Fatalf("studio %+v", c)
	}
	if n := e.gw.cardReads() - reads; n != 3 {
		t.Fatalf("%d reads after studio's first, want 3", n)
	}
	e.enrollLoc("studio", studioCard, strp("Burnaby"), studio.token)
	if c := get("studio"); c.Location != "Burnaby" {
		t.Fatalf("studio enrolled again within 2 s: %+v", c)
	}
	// An unknown or disabled box reads nothing.
	e.do("GET", "/api/boxes/nobody", nil).wantError(t, 404, "unknown box")
	e.do("GET", "/api/boxes/bad-box", nil).wantError(t, 404, "unknown box")
	if n := e.gw.cardReads() - reads; n != 3 {
		t.Fatalf("%d reads, want 3: studio within 2 s, an unknown box and a disabled one read nothing", n)
	}

	// A room of phones: 40 requests at once read once.
	fc.Advance(2 * time.Second)
	before := e.gw.cardReads()
	const n = 40
	bodies := make([][]byte, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			resp, err := fetch(t, http.MethodGet, e.srv.URL+"/api/boxes/sevslaptop", nil)
			if err != nil {
				errs[i] = err
				return
			}
			defer func() { _ = resp.Body.Close() }()
			if resp.StatusCode != 200 {
				errs[i] = errors.New(resp.Status)
			}
			bodies[i], _ = io.ReadAll(resp.Body)
		}()
	}
	wg.Wait()
	for i := range bodies {
		if errs[i] != nil || !bytes.Equal(bodies[i], bodies[0]) {
			t.Fatalf("request %d: %v %s", i, errs[i], bodies[i])
		}
	}
	if got := e.gw.cardReads() - before; got != 1 {
		t.Fatalf("%d reads for %d concurrent requests, want 1", got, n)
	}
}

// listReads reads how many times every box's ledger totals and connection history were read
// together for GET /api/boxes.
func (g *Gateway) listReads() int {
	g.cardAggs.mu.Lock()
	defer g.cardAggs.mu.Unlock()
	return g.cardAggs.allReads
}

// TestCardListCache: GET /api/boxes reads every box's ledger totals and connection history
// together, at most once every 2 seconds however many dashboards ask at once; the boxes' rows
// (what was declared, disabled) and the hub's figures (status, calls in flight and waiting) are
// fresh on every request.
func TestCardListCache(t *testing.T) {
	fc := clockAt(demoNow)
	e := newGatewayEnv(t, fc, quietHub)
	card := cardWith("sevs-mbp", 48, 40, "qwen4:35b-a3b")
	sev := e.enrollLoc("sevslaptop", card, strp("Vancouver"), "")
	agent := e.connectCard("sevslaptop", sev.token, true, &card)
	studioCard := cardWith("studio-host", 64, 0, "qwen2.5:0.5b")
	studio := e.enroll("studio", studioCard, "")
	e.online("test-e2e", cardWith("ci-runner", 8, 0, "m"))
	e.addKey("key_consumer", "ctk_consumer", "", false)
	e.usage("u1", "sevslaptop", demoNow, 900, 200, intp(1), intp(2), nil)

	list := func(query string) map[string]cardView {
		t.Helper()
		var cs []cardView
		e.do("GET", "/api/boxes"+query, nil).want(t, 200).decode(t, &cs)
		out := map[string]cardView{}
		for _, c := range cs {
			out[c.Name] = c
		}
		return out
	}
	reads := e.gw.listReads()
	cs := list("")
	if c := cs["sevslaptop"]; len(cs) != 2 || c.Usage.Requests != 1 || c.Status != "online" || c.InFlight != 0 || c.Location != "Vancouver" {
		t.Fatalf("first list %+v", cs)
	}
	if n := e.gw.listReads() - reads; n != 1 {
		t.Fatalf("%d reads for the first list, want 1", n)
	}

	// Within 2 s: the totals read stand; a call in flight, a new location, a disabled box and the
	// agent leaving show at once, and the list with test boxes shares the read.
	e.usage("u2", "sevslaptop", demoNow, 900, 200, intp(10), intp(20), nil)
	res := e.postAsync("sevslaptop", "ctk_consumer", chatBody("qwen4:35b-a3b", "hello", true))
	id := agent.nextReq().ID
	fc.Advance(1999 * time.Millisecond)
	if c := list("")["sevslaptop"]; c.Usage.Requests != 1 || c.Status != "online" || c.InFlight != 1 {
		t.Fatalf("a call in flight, within 2 s: %+v", c)
	}
	agent.answer(id, "hi")
	if r := recv(t, res); r.status != 200 {
		t.Fatalf("call %d %s", r.status, r.body)
	}
	e.enrollLoc("studio", studioCard, strp("Burnaby"), studio.token)
	if c := list("")["studio"]; c.Location != "Burnaby" {
		t.Fatalf("studio enrolled again within 2 s: %+v", c)
	}
	if cs := list("?include_test=1"); len(cs) != 3 || !cs["test-e2e"].Test {
		t.Fatalf("with test boxes %+v", cs)
	}
	e.mustAdmin("disable-box", "studio")
	if cs := list(""); len(cs) != 1 {
		t.Fatalf("studio disabled within 2 s: %+v", cs)
	}
	_ = agent.ws.CloseNow()
	waitFor(t, "sevslaptop offline", func() bool { return !e.hub.Online("sevslaptop") })
	if c := list("")["sevslaptop"]; c.Usage.Requests != 1 || c.Status != "offline" || c.LastSeen == nil || !c.LastSeen.Equal(demoNow) {
		t.Fatalf("the agent gone, within 2 s: %+v", c)
	}
	if n := e.gw.listReads() - reads; n != 1 {
		t.Fatalf("%d reads within 2 s, want 1", n)
	}
	fc.Advance(time.Millisecond)
	if c := list("")["sevslaptop"]; c.Usage.Requests != 3 || c.Usage.Tokens != 33 || c.Status != "offline" || c.LastSeen == nil {
		t.Fatalf("read again at 2 s: %+v", c)
	}

	// A room of dashboards: 40 requests at once read once.
	fc.Advance(2 * time.Second)
	before := e.gw.listReads()
	const n = 40
	bodies := make([][]byte, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			resp, err := fetch(t, http.MethodGet, e.srv.URL+"/api/boxes", nil)
			if err != nil {
				errs[i] = err
				return
			}
			defer func() { _ = resp.Body.Close() }()
			if resp.StatusCode != 200 {
				errs[i] = errors.New(resp.Status)
			}
			bodies[i], _ = io.ReadAll(resp.Body)
		}()
	}
	wg.Wait()
	for i := range bodies {
		if errs[i] != nil || !bytes.Equal(bodies[i], bodies[0]) {
			t.Fatalf("request %d: %v %s", i, errs[i], bodies[i])
		}
	}
	if got := e.gw.listReads() - before; got != 1 {
		t.Fatalf("%d reads for %d concurrent requests, want 1", got, n)
	}
}

type activityJSON struct {
	Events    []map[string]any `json:"events"`
	NextAfter int64            `json:"next_after"`
}

func (e *gwEnv) activity(query string) (activityJSON, []byte) {
	e.t.Helper()
	r := e.do("GET", "/api/activity"+query, nil).want(e.t, 200)
	if cc := r.hdr.Get("Cache-Control"); cc != "no-store" {
		e.t.Errorf("Cache-Control %q", cc)
	}
	var a activityJSON
	r.decode(e.t, &a)
	// No response carries a key event: its place among exactly timed neighbours, or its arrival on
	// the next poll, would tie the key to the person seen taking one.
	if bytes.Contains(r.body, []byte("key_issued")) {
		e.t.Errorf("activity%s serves a key event: %s", query, r.body)
	}
	return a, r.body
}

func evID(ev map[string]any) int64 {
	id, _ := ev["id"].(float64) // JSON numbers decode as float64
	return int64(id)
}

func evKinds(evs []map[string]any) []string {
	var out []string
	for _, ev := range evs {
		k, _ := ev["kind"].(string)
		if b, ok := ev["box"].(string); ok {
			k += " " + b
		}
		out = append(out, k)
	}
	return out
}

func evFields(ev map[string]any) []string {
	var out []string
	for k := range ev {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// TestActivity: events from connections, usage rows, keys and badge awards, in the order they
// happened, with monotonic ids an after cursor pages through; test and disabled boxes hidden;
// counts and timings only, never text, key ids or labels, addresses, hostnames or engine URLs.
func TestActivity(t *testing.T) {
	fc := clockAt(demoNow)
	e := newGatewayEnv(t, fc, quietHub)
	if a, _ := e.activity(""); len(a.Events) != 0 || a.NextAfter != 0 {
		t.Fatalf("empty journal: %+v", a)
	}
	sevCard := cardWith("sevs-mbp", 48, 40, "qwen4:35b-a3b")
	sev := e.enrollLoc("sevslaptop", sevCard, strp("Vancouver"), "")
	agent := e.connectCard("sevslaptop", sev.token, true, &sevCard) // box_online
	fc.Advance(time.Second)
	e.online("test-e2e", cardWith("ci-runner", 8, 0, "m"))
	e.online("bad-box", cardWith("bad-host", 8, 0, "m"))
	var k keyResp
	e.do("POST", "/api/keys", map[string]any{"accept": true, "label": "my phone"}, "X-Forwarded-For", "203.0.113.77").
		want(t, 200).decode(t, &k) // key_issued
	fc.Advance(time.Second)
	res := e.postAsync("sevslaptop", k.Key, chatBody("qwen4:35b-a3b", "secret prompt text", true))
	agent.answer(agent.nextReq().ID, "secret answer text")
	if r := recv(t, res); r.status != 200 { // call, relayed: the fake engine sent no usage report
		t.Fatalf("relayed call: %d %s", r.status, r.body)
	}
	// The consumer's call earns Compute Provider, written just after the call's row.
	waitFor(t, "Compute Provider", func() bool { return slices.Contains(e.held("sevslaptop"), "compute-provider") })
	fc.Advance(time.Second)
	now := fc.Now()
	e.usage("u-fast", "sevslaptop", now.Add(-3*time.Second), 3000, 200, intp(12), intp(100), intp(1000)) // 100 tokens in 2 s
	e.usage("u-test", "test-e2e", now, 10, 200, intp(1), intp(1), intp(1))
	e.usage("u-bad", "bad-box", now, 10, 200, intp(1), intp(1), intp(1))
	e.mustAdmin("disable-box", "bad-box")
	e.usage("u-flat", "sevslaptop", now.Add(-500*time.Millisecond), 500, 200, intp(1), intp(5), intp(500)) // no time after the first token
	e.usage("u-busy", "sevslaptop", now.Add(-90*time.Second), 90000, 429, nil, nil, nil)                   // waited 90 s, then box busy
	fc.Advance(time.Second)
	_ = agent.ws.CloseNow() // box_offline
	waitFor(t, "sevslaptop offline in the journal", func() bool {
		a, _ := e.activity("")
		return len(a.Events) > 0 && a.Events[len(a.Events)-1]["kind"] == "box_offline"
	})

	all, body := e.activity("")
	// The key issued after the box came online is in the journal (keys_today counts it) and in no
	// response. The box earned Genesis Member and GPU Contributor at Confirm.
	want := []string{"badge_awarded sevslaptop", "badge_awarded sevslaptop", "box_online sevslaptop", "call sevslaptop",
		"badge_awarded sevslaptop", "call sevslaptop", "call sevslaptop", "call sevslaptop", "box_offline sevslaptop"}
	if got := evKinds(all.Events); !slices.Equal(got, want) {
		t.Fatalf("events %q, want %q", got, want)
	}
	for i, id := range map[int]string{0: "genesis-member", 1: "gpu-contributor", 4: "compute-provider"} {
		if b := all.Events[i]["badge"]; b != id {
			t.Errorf("event %d awards %v, want %s", i, b, id)
		}
	}
	var lastTS time.Time
	for i, ev := range all.Events {
		stamp, _ := ev["ts"].(string)
		ts, err := time.Parse(time.RFC3339Nano, stamp)
		if err != nil || ts.Before(lastTS) || (i > 0 && evID(ev) <= evID(all.Events[i-1])) {
			t.Fatalf("event %d out of order: %v", i, ev)
		}
		lastTS = ts
	}
	if all.NextAfter != evID(all.Events[8]) {
		t.Fatalf("next_after %d, want the last id %d", all.NextAfter, evID(all.Events[8]))
	}
	// Between the box coming online and its call: test-e2e and bad-box each earn Genesis Member and
	// GPU Contributor at Confirm and come online, then the key.
	if evID(all.Events[3]) != evID(all.Events[2])+8 {
		t.Fatalf("ids %d then %d: want seven hidden events between them", evID(all.Events[2]), evID(all.Events[3]))
	}
	boxFields := []string{"box", "id", "kind", "location", "ts"}
	callFields := []string{"box", "completion_tokens", "id", "kind", "location", "model", "prompt_tokens", "status", "tokens_per_second", "ts"}
	badgeFields := []string{"badge", "box", "id", "kind", "label", "ts"}
	for i, f := range [][]string{badgeFields, badgeFields, boxFields, callFields, badgeFields, callFields, callFields, callFields, boxFields} {
		if got := evFields(all.Events[i]); !slices.Equal(got, f) {
			t.Errorf("event %d (%s) fields %q, want %q", i, all.Events[i]["kind"], got, f)
		}
	}
	if ev := all.Events[2]; ev["location"] != "Vancouver" || ev["ts"] != demoNow.Format(time.RFC3339Nano) {
		t.Errorf("online %v", ev)
	}
	relayed, fast, flat, busy := all.Events[3], all.Events[5], all.Events[6], all.Events[7]
	if relayed["model"] != "qwen4:35b-a3b" || relayed["status"] != 200.0 || relayed["prompt_tokens"] != nil ||
		relayed["completion_tokens"] != nil || relayed["tokens_per_second"] != nil || relayed["location"] != "Vancouver" {
		t.Errorf("relayed call %v", relayed)
	}
	if fast["prompt_tokens"] != 12.0 || fast["completion_tokens"] != 100.0 || fast["tokens_per_second"] != 50.0 {
		t.Errorf("100 completion tokens over 3000 - 1000 ms: %v", fast)
	}
	if flat["tokens_per_second"] != nil || flat["completion_tokens"] != 5.0 {
		t.Errorf("duration equal to time to first token: %v", flat)
	}
	if busy["status"] != 429.0 || busy["completion_tokens"] != nil || busy["tokens_per_second"] != nil {
		t.Errorf("box busy %v", busy)
	}
	// A badge event's label is the manifest's, so "label" alone is no leak: a key's label is checked
	// by its value, and every event's fields are pinned above.
	for _, leak := range []string{k.Key, k.KeyID, k.Label, "my phone", "203.0.113.77", "127.0.0.1", "sevs-mbp", "ci-runner",
		"bad-host", "test-e2e", "bad-box", "secret prompt text", "secret answer text", sev.token, sev.ownerKey, "hostname",
		"key_id", `"key_label"`, "ip"} {
		if bytes.Contains(body, []byte(leak)) {
			t.Errorf("activity carries %q: %s", leak, body)
		}
	}

	ids := func(a activityJSON) []int64 {
		var out []int64
		for _, ev := range a.Events {
			out = append(out, evID(ev))
		}
		return out
	}
	id := func(i int) int64 { return evID(all.Events[i]) }
	q := func(after int64, limit int) string {
		return "?after=" + strconv.FormatInt(after, 10) + "&limit=" + strconv.Itoa(limit)
	}
	a, _ := e.activity(q(id(2), 2)) // the key's id lies between id(2) and id(3)
	if !slices.Equal(ids(a), []int64{id(3), id(4)}) || a.NextAfter != id(4) {
		t.Fatalf("after %d limit 2: %v next %d", id(2), ids(a), a.NextAfter)
	}
	a, _ = e.activity(q(a.NextAfter, 50))
	if !slices.Equal(ids(a), []int64{id(5), id(6), id(7), id(8)}) || a.NextAfter != id(8) {
		t.Fatalf("the rest: %v next %d", ids(a), a.NextAfter)
	}
	a, _ = e.activity("?after=0&limit=2")
	if !slices.Equal(ids(a), []int64{id(0), id(1)}) {
		t.Fatalf("after 0 starts at the oldest: %v", ids(a))
	}
	a, _ = e.activity("?limit=3")
	if !slices.Equal(ids(a), []int64{id(6), id(7), id(8)}) || a.NextAfter != id(8) {
		t.Fatalf("no cursor: the newest 3, oldest first: %v next %d", ids(a), a.NextAfter)
	}
	// Hidden events at the tail, a key's among them: none shown, and the cursor moves past them.
	e.usage("u-test2", "test-e2e", fc.Now(), 10, 200, nil, nil, nil)
	e.usage("u-bad2", "bad-box", fc.Now(), 10, 200, nil, nil, nil)
	e.do("POST", "/api/keys", map[string]any{"accept": true}).want(t, 200)
	a, _ = e.activity(q(id(8), 50))
	if len(a.Events) != 0 || a.NextAfter != id(8)+3 {
		t.Fatalf("after hidden events: %v next %d, want none and %d", ids(a), a.NextAfter, id(8)+3)
	}
	hiddenTail := a.NextAfter
	e.usage("u-new", "sevslaptop", fc.Now(), 10, 200, nil, intp(3), nil)
	e.usage("u-test3", "test-e2e", fc.Now(), 10, 200, nil, nil, nil)
	a, _ = e.activity(q(hiddenTail, 50))
	if len(a.Events) != 1 || evID(a.Events[0]) <= hiddenTail || a.NextAfter <= evID(a.Events[0]) {
		t.Fatalf("a shown event, then a hidden one: %v next %d, want next past both", ids(a), a.NextAfter)
	}
	// A cursor beyond the journal (a database started again) comes back to its end.
	end := a.NextAfter
	a, _ = e.activity(q(1_000_000, 50))
	if len(a.Events) != 0 || a.NextAfter != end {
		t.Fatalf("cursor beyond the end: next %d, want %d", a.NextAfter, end)
	}

	for _, bad := range []string{"?limit=0", "?limit=201", "?limit=-1", "?limit=x", "?limit=1.5", "?after=-1", "?after=x",
		"?after=1.5", "?after=99999999999999999999"} {
		r := e.do("GET", "/api/activity"+bad, nil)
		if r.status != 400 {
			t.Errorf("%s: %d %s", bad, r.status, r.body)
		}
	}
	e.do("GET", "/api/activity?limit=200", nil).want(t, 200)
	e.do("GET", "/api/activity?limit=1&after=", nil).want(t, 200)
	e.do("POST", "/api/activity", map[string]any{}).want(t, 404)
}

// TestActivityPrivacy: a projected console must not tie a key to a person or publish a box's
// schedule. No response carries a key event, at any cursor, live or after the fact; the cursor
// moves past one as past a hidden box's, and keys_today still counts it. box_online, box_offline
// and badge_awarded events older than 24 hours are not served either. Calls stay however old they
// are.
func TestActivityPrivacy(t *testing.T) {
	fc := clockAt(demoNow) // 03:30:20 UTC
	e := newGatewayEnv(t, fc, quietHub)
	card := cardWith("sevs-mbp", 48, 40, "qwen4:35b-a3b")
	en := e.enroll("sevslaptop", card, "")                      // Genesis Member and GPU Contributor at 03:30:20
	agent := e.connectCard("sevslaptop", en.token, true, &card) // box_online at 03:30:20
	waitFor(t, "box_online in the journal", func() bool {
		a, _ := e.activity("")
		return len(a.Events) == 3
	})
	a, _ := e.activity("")
	online := a.NextAfter

	// A key issued while a console polls: the next poll shows nothing, and its cursor moves on.
	fc.Advance(17*time.Second + 345*time.Millisecond)
	e.do("POST", "/api/keys", map[string]any{"accept": true}).want(t, 200) // the journal's key event at 03:30:37.345
	for _, q := range []string{"?after=" + strconv.FormatInt(online, 10), "?after=" + strconv.FormatInt(online, 10) + "&limit=1"} {
		if a, _ = e.activity(q); len(a.Events) != 0 || a.NextAfter != online+1 {
			t.Fatalf("%s after a key: %q next %d, want none and %d", q, evKinds(a.Events), a.NextAfter, online+1)
		}
	}
	var s statsJSON
	e.do("GET", "/api/stats", nil).want(t, 200).decode(t, &s)
	if s.KeysToday != 1 {
		t.Fatalf("keys_today %d, want 1", s.KeysToday)
	}

	fc.Advance(time.Second)
	e.usage("u1", "sevslaptop", fc.Now().Add(-time.Second), 1000, 200, intp(3), intp(4), nil) // call at 03:30:38.345
	fc.Advance(time.Minute)
	_ = agent.ws.CloseNow() // box_offline at 03:31:38.345
	// The disconnect has the gateway check the box's badges: the call counts, so Compute Provider's
	// event, at the call's time, follows the offline event in the journal.
	waitFor(t, "box_offline and Compute Provider in the journal", func() bool {
		a, _ := e.activity("")
		return len(a.Events) == 6
	})
	for _, q := range []string{"", "?after=0", "?after=0&limit=1", "?after=0&limit=2", "?limit=1", "?limit=200",
		"?after=" + strconv.FormatInt(online, 10)} {
		e.activity(q) // each response is checked for key events
	}
	a, _ = e.activity("")
	if got := evKinds(a.Events); !slices.Equal(got, []string{"badge_awarded sevslaptop", "badge_awarded sevslaptop", "box_online sevslaptop",
		"call sevslaptop", "box_offline sevslaptop", "badge_awarded sevslaptop"}) {
		t.Fatalf("events %q", got)
	}
	want := []string{"2026-12-17T03:30:20Z", "2026-12-17T03:30:20Z", "2026-12-17T03:30:20Z", "2026-12-17T03:30:38.345Z",
		"2026-12-17T03:31:38.345Z", "2026-12-17T03:30:38.345Z"}
	for i, ev := range a.Events {
		if ev["ts"] != want[i] {
			t.Errorf("%s at %v, want %s", ev["kind"], ev["ts"], want[i])
		}
	}
	if a.Events[5]["badge"] != "compute-provider" {
		t.Errorf("the last event %v, want Compute Provider", a.Events[5])
	}
	ids := map[string]int64{"gpu": evID(a.Events[1]), "call": evID(a.Events[3]), "box_offline": evID(a.Events[4])}
	end := evID(a.Events[5]) // the journal's end: the Compute Provider event
	if a.NextAfter != end || end != ids["box_offline"]+1 {
		t.Fatalf("next_after %d, want %d, the badge event after the offline one", a.NextAfter, end)
	}
	if a, _ = e.activity("?after=0&limit=2"); len(a.Events) != 2 || a.NextAfter != ids["gpu"] {
		t.Fatalf("after 0, limit 2: %q next %d, want the two badges at Confirm, and the cursor on the second", evKinds(a.Events), a.NextAfter)
	}

	// A day after it came online: the online event and the badges from Confirm are past 24 hours;
	// the offline one is not, and Compute Provider is exactly 24 hours old.
	fc.Advance(24*time.Hour - time.Minute)
	a, _ = e.activity("")
	if got := evKinds(a.Events); !slices.Equal(got, []string{"call sevslaptop", "box_offline sevslaptop", "badge_awarded sevslaptop"}) {
		t.Fatalf("after 24 hours: %q", got)
	}
	if a, _ = e.activity("?after=0&limit=1"); len(a.Events) != 1 || a.Events[0]["kind"] != "call" || a.NextAfter != ids["call"] {
		t.Fatalf("after 0, limit 1: %q next %d, want the call and the cursor on it", evKinds(a.Events), a.NextAfter)
	}
	// Exactly 24 hours after it, the offline event is still served, and Compute Provider, a minute
	// older, is not; a millisecond later the offline event goes too.
	fc.Advance(time.Minute)
	if a, _ = e.activity(""); !slices.Equal(evKinds(a.Events), []string{"call sevslaptop", "box_offline sevslaptop"}) {
		t.Fatalf("at 24 hours: %q", evKinds(a.Events))
	}
	fc.Advance(time.Millisecond)
	a, _ = e.activity("")
	if got := evKinds(a.Events); !slices.Equal(got, []string{"call sevslaptop"}) || a.NextAfter != end {
		t.Fatalf("after 24 hours and more: %q next %d, want the call and the cursor past the offline event", got, a.NextAfter)
	}
	if a, _ = e.activity("?after=" + strconv.FormatInt(ids["call"], 10)); len(a.Events) != 0 || a.NextAfter != end {
		t.Fatalf("after the call: %q next %d", evKinds(a.Events), a.NextAfter)
	}
	if a, _ = e.activity("?limit=1"); len(a.Events) != 1 || a.Events[0]["kind"] != "call" {
		t.Fatalf("newest 1: %q", evKinds(a.Events))
	}

	// The box comes back: its new online event is served.
	e.connectCard("sevslaptop", en.token, true, &card)
	waitFor(t, "box_online again", func() bool {
		a, _ := e.activity("")
		return len(a.Events) == 2 && a.Events[1]["kind"] == "box_online"
	})
}

// TestEnrollLocation: a producer may declare where the box is: at most 40 characters of letters
// (any script but the Hangul fillers, each with up to 4 marks after it), spaces, hyphens,
// apostrophes and periods, and at least one letter. Confirm stores it on the box; cards and events
// show it; a re-enrollment changes it, keeps it when it sends none, and clears it with "".
func TestEnrollLocation(t *testing.T) {
	e := newGatewayEnv(t, nil)
	const rule = "location must be at most 40 characters of letters, spaces, hyphens, apostrophes and periods"
	for _, bad := range []any{"Vancouver, BC", "V6B 1A1", "Vancouver!", "<b>Vancouver</b>", "Van\ncouver", "Van\tcouver",
		"Van\u200bcouver", "\u202eVancouver", "Vancouver \U0001F642", strings.Repeat("a", 41), strings.Repeat("é", 41),
		"https://evil.example", "Vancouver_BC",
		// Punctuation with no letter.
		".", "...", "-", "'", "’", "- . -", "’’",
		// A mark that follows no letter.
		"\u0301", "\u0301Vancouver", "Van \u0301couver", "Vancouver'\u0301", "Vancouver.\u0301", "ि", "- ੈ",
		// More than 4 marks in a row, which stack over the text around them on the network panel.
		"a" + strings.Repeat("\u0301", 5), "a" + strings.Repeat("\u0301", 39), "Van" + strings.Repeat("\u0308", 5) + "couver",
		"Ha" + strings.Repeat("\u0300\u0323", 3) + " Noi",
		// The Hangul fillers: letters that draw nothing.
		"\u3164", "\uffa0", "\u115f", "\u1160", "Van\u3164couver", "Seoul\uffa0", "\u3164\u3164\u3164",
		// Anything that is not a string.
		42, true, false, map[string]any{"name": "Vancouver"}, []any{"Vancouver"}, nil} {
		e.do("POST", "/api/enroll/start", map[string]any{"invite": e.invite(), "box": "sevslaptop", "location": bad}).
			wantError(t, 400, rule)
	}
	if n := e.rows("enrollments"); n != 0 {
		t.Fatalf("%d enrollments after refused locations", n)
	}
	for _, good := range []string{"Vancouver", "North Vancouver", "Saint-Jean-sur-Richelieu", "St. John's", "L’Anse-au-Loup",
		"Montréal", "Zürich", "東京", strings.Repeat("é", 40), "  Squamish  ", "",
		// Four marks after a letter, pointed Hebrew (Jerusalem with its vowel points and shin dot),
		// and Korean (Seoul).
		"a" + strings.Repeat("\u0301", 4), "Ha" + strings.Repeat("\u0300\u0323", 2) + " Noi",
		"יְרוּשָׁלַיִם", "서울",
		// Marks after a letter: Gurmukhi and Devanagari vowel signs, Tamil and Bengali, and a
		// decomposed accent.
		"ਵੈਨਕੂਵਰ", "नई दिल्ली", "e\u0301",
		"Montre\u0301al", "தமிழ்நாடு", "Ha\u0300 No\u0323\u0302i",
		"ভ্যাঙ্কুভার"} {
		e.do("POST", "/api/enroll/start", map[string]any{"invite": e.invite(), "box": "sevslaptop", "location": good}).want(t, 200)
	}

	card := testCard("sevs-mbp")
	sev := e.enrollLoc("sevslaptop", card, strp("  Vancouver "), "")
	e.enroll("studio", testCard("studio-host"), "")
	cardLoc := func(box string) any {
		t.Helper()
		var c map[string]any
		e.do("GET", "/api/boxes/"+box, nil).want(t, 200).decode(t, &c)
		return c["location"]
	}
	if got := cardLoc("sevslaptop"); got != "Vancouver" {
		t.Fatalf("card location %v", got)
	}
	if got := cardLoc("studio"); got != "" {
		t.Fatalf("no location declared: %v", got)
	}
	var cards []map[string]any
	e.do("GET", "/api/boxes", nil).want(t, 200).decode(t, &cards)
	if len(cards) != 2 || cards[0]["location"] != "Vancouver" {
		t.Fatalf("cards %v", cards)
	}

	token := sev.token
	for _, step := range []struct {
		loc  *string
		want string
	}{{nil, "Vancouver"}, {strp("Burnaby"), "Burnaby"}, {strp(""), ""}} {
		en := e.enrollLoc("sevslaptop", card, step.loc, token)
		token = en.token
		if got := cardLoc("sevslaptop"); got != step.want {
			t.Fatalf("re-enrolled with %v: %v, want %q", step.loc, got, step.want)
		}
	}
	en := e.enrollLoc("sevslaptop", card, strp("Burnaby"), token)
	e.connectCard("sevslaptop", en.token, true, &card)
	a, _ := e.activity("")
	if len(a.Events) == 0 || a.Events[len(a.Events)-1]["location"] != "Burnaby" {
		t.Fatalf("events show the box's location: %v", a.Events)
	}
}

// TestDonateURL: serve --donate-url takes a Stripe payment link only; GET /api/site gives it to
// the page, empty when unset, beside the answer cap.
func TestDonateURL(t *testing.T) {
	for _, good := range []string{"https://buy.stripe.com/test_00g5kE0aB1cD2eF3gH", "https://donate.stripe.com/abc123",
		"https://buy.stripe.com/a-b_c/D9"} {
		if err := checkDonateURL(good); err != nil {
			t.Errorf("%q refused: %v", good, err)
		}
	}
	// The gateway takes exactly the links the page shows: the page's DONATE_RE (7d's common.js has
	// the same) with JavaScript's escaped slashes unescaped.
	js, err := os.ReadFile(filepath.Join("..", "..", "web", "chat", "messenger.js"))
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`const DONATE_RE = /(.*)/;`).FindSubmatch(js)
	if m == nil || strings.ReplaceAll(string(m[1]), `\/`, `/`) != donateLink.String() {
		t.Errorf("the page's DONATE_RE %q, the gateway's %q", m, donateLink)
	}
	// Characters a URL path may hold that the page's pattern does not: refused.
	for _, bad := range []string{"https://buy.stripe.com/abc.def", "https://buy.stripe.com/~abc", "https://buy.stripe.com/a+b",
		"https://buy.stripe.com/a%20b", "https://buy.stripe.com/%41bc", "https://buy.stripe.com/a:b", "https://buy.stripe.com/a@b",
		"https://buy.stripe.com/a!b", "https://buy.stripe.com/a$b", "https://buy.stripe.com/a;b", "https://buy.stripe.com/a=b",
		"https://buy.stripe.com/é"} {
		err := checkDonateURL(bad)
		if err == nil {
			t.Errorf("%q accepted", bad)
			continue
		}
		if want := `donate URL "` + bad + `": must be a Stripe payment link, https://buy.stripe.com/... or https://donate.stripe.com/...`; err.Error() != want {
			t.Errorf("%q: %q, want %q", bad, err, want)
		}
	}
	// A query string or fragment could carry anything onto every visitor's link (a prefilled
	// email, a reference): the link goes up as Stripe gives it, with nothing after the path.
	for _, bad := range []string{"https://buy.stripe.com/abc?locale=fr-CA", "https://buy.stripe.com/abc?", "https://buy.stripe.com/abc#",
		"https://buy.stripe.com/abc#x", "https://donate.stripe.com/abc?prefilled_email=a%40b.example#top", "https://buy.stripe.com/abc/?a"} {
		err := checkDonateURL(bad)
		if err == nil {
			t.Errorf("%q accepted", bad)
			continue
		}
		if want := `donate URL "` + bad + `": must have no query string or fragment (nothing from ? or #)`; err.Error() != want {
			t.Errorf("%q: %q, want %q", bad, err, want)
		}
	}
	for _, bad := range []string{"http://buy.stripe.com/abc", "https://buy.stripe.com/", "https://buy.stripe.com",
		"https://stripe.com/abc", "https://evil.example/buy.stripe.com/abc", "https://buy.stripe.com.evil.example/abc",
		"https://user@buy.stripe.com/abc", "https://buy.stripe.com:8443/abc", "https://BUY.STRIPE.COM/abc",
		"javascript:alert(1)", "https://buy.stripe.com/abc#x", "https://checkout.stripe.com/abc", " https://buy.stripe.com/abc",
		"https://buy.stripe.com/a b", "//buy.stripe.com/abc", `https://buy.stripe.com/abc"x`, "https://buy.stripe.com/abc\n"} {
		if err := checkDonateURL(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}

	e := newGatewayEnv(t, nil)
	r := e.do("GET", "/api/site", nil).want(t, 200)
	if got := jsonKeys(t, r.body); !slices.Equal(got, []string{"donate_url", "gateway_name", "max_tokens", "rate_per_day", "rate_per_minute"}) || !bytes.Contains(r.body, []byte(`"donate_url":""`)) ||
		!bytes.Contains(r.body, []byte(`"max_tokens":4096`)) || r.hdr.Get("Cache-Control") != "no-store" {
		t.Fatalf("unset: %s %v", r.body, r.hdr)
	}
	const link = "https://donate.stripe.com/abc123"
	set := newGatewayEnv(t, nil, func(g *Gateway) {
		if err := g.SetDonateURL(link); err != nil {
			t.Fatal(err)
		}
		if err := g.SetDonateURL("https://evil.example/"); err == nil {
			t.Fatal("a bad URL was set")
		}
	})
	var site struct {
		DonateURL string `json:"donate_url"`
	}
	set.do("GET", "/api/site", nil).want(t, 200).decode(t, &site)
	if site.DonateURL != link {
		t.Fatalf("donate_url %q", site.DonateURL)
	}
	set.do("POST", "/api/site", map[string]any{}).want(t, 404)
}

// TestVancouverDay: "today" starts at midnight in Vancouver: PST and PDT until 1 November 2026,
// UTC-7 all year from then (tzdata 2026f), whatever zone files the machine has.
func TestVancouverDay(t *testing.T) {
	utc := func(y int, m time.Month, d, h, min int) time.Time { return time.Date(y, m, d, h, min, 0, 0, time.UTC) }
	for _, tc := range []struct{ now, want time.Time }{
		{demoNow, demoDay},
		{demoDay, demoDay},
		{demoDay.Add(-time.Second), demoDay.Add(-24 * time.Hour)},
		{utc(2025, 12, 17, 3, 30), utc(2025, 12, 16, 8, 0)}, // PST
		{utc(2026, 3, 8, 12, 0), utc(2026, 3, 8, 8, 0)},     // PDT began at 02:00; midnight was PST
		{utc(2026, 7, 1, 6, 30), utc(2026, 6, 30, 7, 0)},    // PDT
		{utc(2026, 11, 1, 12, 0), utc(2026, 11, 1, 7, 0)},   // the day the clocks stayed
		{utc(2027, 1, 15, 10, 0), utc(2027, 1, 15, 7, 0)},
		{utc(2027, 7, 1, 12, 0), utc(2027, 7, 1, 7, 0)},
	} {
		if got := dayStart(tc.now); !got.Equal(tc.want) {
			t.Errorf("dayStart(%v) = %v, want %v", tc.now, got, tc.want)
		}
	}
}
