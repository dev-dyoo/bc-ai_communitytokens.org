package gateway

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/past5/communitytokens.org/internal/badges"
	"github.com/past5/communitytokens.org/internal/proto"
	"github.com/past5/communitytokens.org/internal/store"
)

// firstSet is the badges of issue #407: those the rules award from April's sheets.
var firstSet = []string{"ai-worker", "image-generator", "video-generator", "voice-generator", "transcribe-bot",
	"cuda-runner", "multi-gpu-operator", "memory-contributor", "seed-recruiter", "network-weaver", "growth-ambassador"}

// mediaRow writes one usage row of a media kind, "" for a chat.
func (e *gwEnv) mediaRow(id, box, keyID, kind string, ts time.Time, status int, test bool) {
	e.t.Helper()
	if err := e.st.InsertUsage(e.t.Context(), store.Usage{ID: id, TS: ts, Box: box, KeyID: keyID, DurationMS: 250, Status: status, Test: test, MediaKind: kind}); err != nil {
		e.t.Fatal(err)
	}
}

// TestAIWorker: AI Worker comes with the 1,000th counted call, at the moment it finished. At 999 it
// is not held, whatever the owner, test rows and refused calls add.
func TestAIWorker(t *testing.T) {
	fc := newFakeClock()
	e := newGatewayEnv(t, fc, quietHub)
	t0 := fc.Now()
	e.enrollAt("studio", noGPU("studio-host"), t0)
	for i := range 999 {
		e.ledgerRow(fmt.Sprintf("c%d", i), "studio", "k-consumer", t0.Add(time.Duration(i+1)*time.Second), 250, 200, false)
	}
	for i := range 5 {
		e.ledgerRow(fmt.Sprintf("own%d", i), "studio", "owner-studio", t0.Add(time.Second), 250, 200, false)
		e.ledgerRow(fmt.Sprintf("test%d", i), "studio", "k-consumer", t0.Add(time.Second), 250, 200, true)
		e.ledgerRow(fmt.Sprintf("busy%d", i), "studio", "k-consumer", t0.Add(time.Second), 250, 429, false)
	}
	e.hub.sweepBadges(t.Context())
	wantHeld(t, e, "studio", "compute-provider", "public-ai-supporter")
	e.ledgerRow("last", "studio", "k-consumer", t0.Add(2000*time.Second), 250, 200, false)
	e.hub.sweepBadges(t.Context())
	wantHeld(t, e, "studio", "compute-provider", "public-ai-supporter", "ai-worker")
	wantAt(t, e, "studio", "ai-worker", t0.Add(2000*time.Second+250*time.Millisecond))
}

// TestMediaBadges: each media badge comes with the first counted call of its own kind, dated when
// that call finished. A chat, the owner's call, a test row, a refused call and a call of another
// kind bring none of them.
func TestMediaBadges(t *testing.T) {
	media := []struct{ badge, kind string }{{"image-generator", store.MediaKindImage}, {"video-generator", store.MediaKindVideo},
		{"voice-generator", store.MediaKindSpeech}, {"transcribe-bot", store.MediaKindTranscription}}
	fc := newFakeClock()
	e := newGatewayEnv(t, fc, quietHub)
	t0 := fc.Now()
	for i, m := range media {
		box := "box-" + m.badge
		e.enrollAt(box, noGPU("host"), t0)
		e.mediaRow(box+"-chat", box, "k-consumer", "", t0.Add(time.Second), 200, false)
		e.mediaRow(box+"-own", box, "owner-"+box, m.kind, t0.Add(2*time.Second), 200, false)
		e.mediaRow(box+"-test", box, "k-consumer", m.kind, t0.Add(3*time.Second), 200, true)
		e.mediaRow(box+"-busy", box, "k-consumer", m.kind, t0.Add(4*time.Second), 503, false)
		e.hub.sweepBadges(t.Context())
		wantHeld(t, e, box, "compute-provider")

		at := t0.Add(time.Duration(10+i) * time.Second)
		e.mediaRow(box+"-first", box, "k-consumer", m.kind, at, 200, false)
		e.mediaRow(box+"-second", box, "k-consumer", m.kind, at.Add(time.Minute), 200, false)
		e.hub.sweepBadges(t.Context())
		wantHeld(t, e, box, "compute-provider", m.badge)
		wantAt(t, e, box, m.badge, at.Add(250*time.Millisecond))
	}
}

// hardwareCard is a card with the hardware h.
func hardwareCard(h proto.Hardware) proto.Card {
	c := noGPU("host")
	c.Hardware = h
	return c
}

// TestHardwareBadges: which hardware badges a box's detected card brings it, one short of each mark
// and at it. An agent from before the maker was reported names a Linux or Windows GPU from
// nvidia-smi alone, so that name says NVIDIA. An Apple chip, a Mac's Intel or AMD graphics and an
// AMD card earn no CUDA Runner, and an nvidia-smi error in place of a name is no GPU. Linux keeps
// some memory back, so a Linux box counts as 64 GB from 62 on its card.
func TestHardwareBadges(t *testing.T) {
	const cuda, multi, memory = "cuda-runner", "multi-gpu-operator", "memory-contributor"
	for name, tc := range map[string]struct {
		h    proto.Hardware
		want []string
	}{
		"nvidia":        {proto.Hardware{GPU: "NVIDIA GeForce RTX 3090 (24 GB)", GPUVendor: "nvidia", GPUCount: 1, GPUVRAMGB: 24, OS: "Ubuntu 26.04", MemoryGB: 32}, []string{cuda}},
		"older-linux":   {proto.Hardware{GPU: "2× Tesla V100-SXM2-16GB (16 GB), Quadro M2000 (4 GB)", OS: "Ubuntu 26.04", MemoryGB: 63}, []string{cuda, multi, memory}},
		"older-windows": {proto.Hardware{GPU: "NVIDIA GeForce RTX 5050 (8 GB)", OS: "Windows 11 (build 26100)", MemoryGB: 64}, []string{cuda, memory}},
		"apple":         {proto.Hardware{Chip: "Apple M4 Max", GPU: "Apple M4 Max", GPUCores: 40, GPUVendor: "apple", GPUCount: 1, OS: "macOS 26.1", MemoryGB: 128}, []string{memory}},
		"older-apple":   {proto.Hardware{Chip: "Apple M4 Max", GPU: "Apple M4 Max", GPUCores: 40, OS: "macOS 26.1", MemoryGB: 48}, nil},
		"intel-mac":     {proto.Hardware{Chip: "Intel(R) Core(TM) i9", GPU: "AMD Radeon Pro 5500M", GPUCount: 2, OS: "macOS 15.7", MemoryGB: 32}, []string{multi}},
		"amd":           {proto.Hardware{GPU: "AMD Radeon RX 9070", GPUVendor: "amd", GPUCount: 1, OS: "Ubuntu 26.04", MemoryGB: 32}, nil},
		// What nvidia-smi says in place of a list, as agents up to 0.1.21 read it: each line a GPU.
		"smi-mismatch":  {proto.Hardware{GPU: "Failed to initialize NVML: Driver/library version mismatch, NVML library version: 550.120", GPUVendor: "nvidia", GPUCount: 2, OS: "Ubuntu 26.04", MemoryGB: 32}, nil},
		"smi-older":     {proto.Hardware{GPU: "2× Failed to initialize NVML: Unknown Error", OS: "Ubuntu 26.04", MemoryGB: 32}, nil},
		"smi-none":      {proto.Hardware{GPU: "No devices were found", GPUVendor: "nvidia", GPUCount: 1, OS: "Ubuntu 26.04", MemoryGB: 32}, nil},
		"smi-failed":    {proto.Hardware{GPU: "NVIDIA-SMI has failed because it couldn't communicate with the NVIDIA driver. Make sure that the latest NVIDIA driver is installed and running.", GPUVendor: "nvidia", GPUCount: 1, OS: "Ubuntu 26.04", MemoryGB: 32}, nil},
		"smi-one-lost":  {proto.Hardware{GPU: "NVIDIA GeForce RTX 3090 (24 GB), Unable to determine the device handle for GPU 0000:01:00.0: Unknown Error", GPUVendor: "nvidia", GPUCount: 2, GPUVRAMGB: 24, OS: "Ubuntu 26.04", MemoryGB: 32}, []string{cuda}},
		"linux-61":      {proto.Hardware{OS: "Ubuntu 26.04", MemoryGB: 61}, nil},
		"linux-62":      {proto.Hardware{OS: "Ubuntu 26.04", MemoryGB: 62}, []string{memory}},
		"mac-63":        {proto.Hardware{OS: "macOS 26.1", MemoryGB: 63}, nil},
		"windows-63":    {proto.Hardware{OS: "Windows 11 (build 26100)", MemoryGB: 63}, nil},
		"no-gpu":        {proto.Hardware{Chip: "AMD Ryzen 9 5950X", OS: "Ubuntu 26.04", MemoryGB: 48}, nil},
		"no-gpu-nvidia": {proto.Hardware{GPUVendor: "nvidia", OS: "Ubuntu 26.04", MemoryGB: 16}, nil},
		"made-up":       {proto.Hardware{GPU: "99× NVIDIA Big (24 GB)", GPUVendor: "apple", OS: "Ubuntu 26.04", MemoryGB: 99999999}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			fc := newFakeClock()
			e := newGatewayEnv(t, fc, quietHub)
			t0 := fc.Now()
			e.enrollAt("studio", hardwareCard(tc.h), t0)
			has := func() []string {
				return slices.DeleteFunc(e.held("studio"), func(id string) bool { return !slices.Contains([]string{cuda, multi, memory}, id) })
			}
			// The hardware alone, or with the owner's, a test's and a refused call, brings no badge.
			e.ledgerRow("own", "studio", "owner-studio", t0.Add(time.Minute), 250, 200, false)
			e.ledgerRow("test", "studio", "k-consumer", t0.Add(time.Minute), 250, 200, true)
			e.ledgerRow("busy", "studio", "k-consumer", t0.Add(time.Minute), 250, 503, false)
			e.hub.sweepBadges(t.Context())
			if got := has(); len(got) != 0 {
				t.Fatalf("before a counted call the box holds %q", got)
			}
			e.ledgerRow("first", "studio", "k-consumer", t0.Add(time.Hour), 250, 200, false)
			fc.Advance(48 * time.Hour)
			e.hub.sweepBadges(t.Context())
			got := has()
			slices.Sort(got)
			want := slices.Sorted(slices.Values(tc.want))
			if !slices.Equal(got, want) {
				t.Fatalf("holds %q, want %q", got, want)
			}
			for _, id := range got {
				wantAt(t, e, "studio", id, t0.Add(time.Hour+250*time.Millisecond))
			}
		})
	}
}

// TestHardwareBadgeDates: a hardware badge dates from the moment both of its facts were on record:
// the hardware and a counted call. A box that enrolled again with a new card dates from that
// Confirm; one whose agent reported new hardware later dates from the check that found it.
func TestHardwareBadgeDates(t *testing.T) {
	fc := newFakeClock()
	e := newGatewayEnv(t, fc, quietHub)
	t0 := fc.Now()
	nvidia := hardwareCard(proto.Hardware{GPU: "NVIDIA GeForce RTX 3090 (24 GB)", GPUVendor: "nvidia", GPUCount: 1, GPUVRAMGB: 24, OS: "Ubuntu 26.04"})
	plain := noGPU("host")
	en := e.enroll("again", plain, "")
	later := e.enroll("later", plain, "")
	e.ledgerRow("a1", "again", "k-consumer", t0.Add(time.Minute), 250, 200, false)
	e.ledgerRow("l1", "later", "k-consumer", t0.Add(time.Minute), 250, 200, false)
	fc.Advance(time.Hour)
	e.enrollWith("again", nvidia, "", proof{ownerKey: en.ownerKey})
	wantAt(t, e, "again", "cuda-runner", t0.Add(time.Hour))
	fc.Advance(time.Hour)
	e.connectCard("later", later.token, true, &nvidia)
	wantAt(t, e, "later", "cuda-runner", t0.Add(2*time.Hour))
}

// TestRecruiterBadges: Seed Recruiter, Network Weaver and Growth Ambassador come with the 3rd, 10th
// and 15th friend whose box answered a counted call, as Friend Bringer counts friends, each at the
// moment that friend's first counted call finished. A friend who joined and answered nobody, or
// answered its own owner alone, does not count.
func TestRecruiterBadges(t *testing.T) {
	fc := newFakeClock()
	e := newGatewayEnv(t, fc, quietHub)
	ctx := t.Context()
	t0 := fc.Now()
	e.enrollAt("host-box", noGPU("host"), t0)
	marks := map[int]string{1: "friend-bringer", 3: "seed-recruiter", 10: "network-weaver", 15: "growth-ambassador"}
	friend := func(name string) {
		t.Helper()
		if err := e.st.InsertBox(ctx, store.Box{Name: name, OwnerKeyID: "owner-" + name, CreatedAt: t0, ReferredBy: "host-box"}); err != nil {
			t.Fatal(err)
		}
	}
	friend("idle-pal")
	friend("self-pal")
	e.ledgerRow("self", "self-pal", "owner-self-pal", t0.Add(time.Second), 250, 200, false)
	want := []string{}
	for i := 1; i <= 15; i++ {
		name := fmt.Sprintf("pal-%02d", i)
		friend(name)
		e.hub.sweepBadges(ctx)
		wantHeld(t, e, "host-box", want...)
		at := t0.Add(time.Duration(i) * time.Hour)
		e.ledgerRow("first-"+name, name, "k-consumer", at, 250, 200, false)
		e.hub.sweepBadges(ctx)
		if id := marks[i]; id != "" {
			want = append(want, id)
			wantAt(t, e, "host-box", id, at.Add(250*time.Millisecond))
		}
		wantHeld(t, e, "host-box", want...)
	}
}

// TestFirstSetLeavesOthersAlone: a box that held every older rule badge before this set existed
// keeps each one with its date and note when the first sweep adds the new ones, and an admin
// cannot grant a badge of the set by hand.
func TestFirstSetLeavesOthersAlone(t *testing.T) {
	fc := newFakeClock()
	e := newGatewayEnv(t, fc, quietHub)
	ctx := t.Context()
	t0 := time.Date(2026, 12, 12, 18, 0, 0, 0, time.UTC)
	e.enrollAt("warden", hardwareCard(proto.Hardware{GPU: "2× Tesla V100-SXM2-16GB (16 GB)", OS: "Ubuntu 26.04", MemoryGB: 63}), t0)
	old := []string{"genesis-member", "gpu-contributor", "network-node", "compute-provider", "public-ai-supporter", "friend-bringer"}
	for i, id := range old {
		if ok, err := e.st.Award(ctx, store.Award{Box: "warden", Badge: id, AwardedAt: t0.Add(time.Duration(i) * time.Hour), Source: store.SourceRule, Note: "n"}); err != nil || !ok {
			t.Fatal(ok, err)
		}
	}
	for i := range 1000 {
		e.ledgerRow(fmt.Sprintf("c%d", i), "warden", "k-consumer", t0.Add(24*time.Hour+time.Duration(i)*time.Second), 250, 200, false)
	}
	before, err := e.st.AwardRows(ctx, "warden")
	if err != nil {
		t.Fatal(err)
	}
	e.hub.sweepBadges(ctx)
	after, err := e.st.AwardRows(ctx, "warden")
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(after[:len(before)]) != fmt.Sprint(before) {
		t.Errorf("the older awards read %+v, want %+v", after[:len(before)], before)
	}
	wantHeld(t, e, "warden", append(old, "cuda-runner", "multi-gpu-operator", "memory-contributor", "ai-worker")...)
	wantAt(t, e, "warden", "ai-worker", t0.Add(24*time.Hour+999*time.Second+250*time.Millisecond))
	for _, id := range firstSet {
		if b, ok := badges.Get(id); !ok || b.Kind != badges.KindRule {
			t.Errorf("%s is %+v, want a rule badge", id, b)
		}
		if _, err := e.admin("award", "warden", id); err == nil {
			t.Errorf("an admin granted %s by hand", id)
		}
	}
}

// TestCallHistoryIsReadOnce: a check walks a box's history once, and after that reads the calls
// written since, so a box short of a mark costs little however long its history is. Here the
// history leaves the journal after the first check, and the 1,000th call still lands AI Worker.
func TestCallHistoryIsReadOnce(t *testing.T) {
	fc := newFakeClock()
	e := newGatewayEnv(t, fc, quietHub)
	t0 := fc.Now()
	e.enrollAt("studio", noGPU("host"), t0)
	for i := range 999 {
		e.ledgerRow(fmt.Sprintf("c%d", i), "studio", "k-consumer", t0.Add(time.Duration(i)*time.Second), 250, 200, false)
	}
	e.hub.checkBox(t.Context(), "studio")
	wantHeld(t, e, "studio", "compute-provider", "public-ai-supporter")
	e.exec(`DELETE FROM events WHERE kind='call' AND id<(SELECT MAX(id) FROM events)`)
	last := t0.Add(time.Hour)
	e.ledgerRow("last", "studio", "k-consumer", last, 250, 200, false)
	e.hub.checkBox(t.Context(), "studio")
	wantHeld(t, e, "studio", "compute-provider", "public-ai-supporter", "ai-worker")
	wantAt(t, e, "studio", "ai-worker", last.Add(250*time.Millisecond))
}

// TestLongHistoryWaitsForTheSweep: a check after a call reads one page of a box's history, so it
// never holds the store for a long one; the sweep reads on to the end. A referrer's badges wait
// until every friend's history is read, so their dates are right.
func TestLongHistoryWaitsForTheSweep(t *testing.T) {
	fc := newFakeClock()
	e := newGatewayEnv(t, fc, quietHub, func(g *Gateway) { g.tallies.page = 40 })
	ctx := t.Context()
	t0 := fc.Now()
	e.enrollAt("host-box", noGPU("host"), t0)
	if err := e.st.InsertBox(ctx, store.Box{Name: "pal", OwnerKeyID: "owner-pal", CreatedAt: t0, ReferredBy: "host-box"}); err != nil {
		t.Fatal(err)
	}
	for i := range 100 {
		e.ledgerRow(fmt.Sprintf("own%d", i), "pal", "owner-pal", t0.Add(time.Duration(i)*time.Second), 250, 200, false)
	}
	first := t0.Add(200 * time.Second)
	e.ledgerRow("first", "pal", "k-consumer", first, 250, 200, false)
	e.hub.checkBox(ctx, "pal")
	wantHeld(t, e, "pal")
	wantHeld(t, e, "host-box")
	e.hub.sweepBadges(ctx)
	wantHeld(t, e, "pal", "compute-provider")
	wantAt(t, e, "pal", "compute-provider", first.Add(250*time.Millisecond))
	wantHeld(t, e, "host-box", "friend-bringer")
	wantAt(t, e, "host-box", "friend-bringer", first.Add(250*time.Millisecond))
}

// TestTallyStartsAgainForANewBox: a name released and taken again starts with no calls, whatever the
// gateway had counted for the box before it.
func TestTallyStartsAgainForANewBox(t *testing.T) {
	fc := newFakeClock()
	e := newGatewayEnv(t, fc, quietHub)
	e.enroll("studio", noGPU("host"), "")
	for i := range 60 {
		e.ledgerRow(fmt.Sprintf("old%d", i), "studio", "k-consumer", fc.Now(), 250, 200, false)
	}
	e.hub.sweepBadges(t.Context())
	wantHeld(t, e, "studio", "compute-provider")
	fc.Advance(time.Hour)
	e.mustAdmin("release-name", "studio")
	e.enroll("studio", noGPU("host"), "")
	for i := range 60 {
		e.ledgerRow(fmt.Sprintf("new%d", i), "studio", "k-consumer", fc.Now().Add(time.Minute), 250, 200, false)
	}
	e.hub.sweepBadges(t.Context())
	wantHeld(t, e, "studio", "compute-provider") // 120 in all, 60 of them its own
	wantAt(t, e, "studio", "compute-provider", fc.Now().Add(time.Minute+250*time.Millisecond))
}

// TestTranscribeBotFromTheMessenger: a recording as the Messenger sends it, a WebM file with no
// length the gateway can read, answered with text alone, is a transcription on the ledger. Its row
// carries the kind and no quantity, the totals gain no seconds, and the box gets Transcribe Bot.
func TestTranscribeBotFromTheMessenger(t *testing.T) {
	fc := newFakeClock()
	e := newGatewayEnv(t, fc, quietHub)
	card := noGPU("host")
	card.Models = []proto.Model{{Name: "whisper-large-v3"}}
	en := e.enroll("scribe", card, "")
	conn := e.connectCard("scribe", en.token, true, &card)
	e.addKey("key_m1", "ctk_media_caller", "", false)
	ct, form := makeTranscriptionForm(t, "whisper-large-v3", []byte("\x1aE\xdf\xa3fake-webm-audio"))
	ch := make(chan result, 1)
	go func() {
		r, _ := e.postPath("scribe", "/v1/audio/transcriptions", "ctk_media_caller", ct, form)
		ch <- r
	}()
	f := conn.nextReq()
	conn.send(proto.Frame{T: "head", ID: f.ID, Status: 200, Header: map[string]string{"Content-Type": "application/json"}},
		proto.Frame{T: "body", ID: f.ID, Body: []byte(`{"text":"hello"}`)}, proto.Frame{T: "end", ID: f.ID})
	if r := recv(t, ch); r.status != 200 {
		t.Fatalf("the call: %d %s", r.status, r.body)
	}
	waitFor(t, "Transcribe Bot", func() bool { return slices.Contains(e.held("scribe"), "transcribe-bot") })

	var ledger struct {
		Rows   []map[string]any `json:"rows"`
		Totals struct {
			All map[string]any `json:"all"`
		} `json:"totals"`
	}
	e.do("GET", "/api/ledger?limit=5", nil).want(t, 200).decode(t, &ledger)
	if len(ledger.Rows) != 1 || ledger.Rows[0]["media_kind"] != "transcription" {
		t.Fatalf("the ledger's rows %v", ledger.Rows)
	}
	for _, field := range []string{"media_unit", "media_qty", "equivalent_tokens"} {
		if v, has := ledger.Rows[0][field]; has {
			t.Errorf("the row's %s is %v; an unknown length stays out", field, v)
		}
	}
	for _, field := range []string{"audio_seconds", "equivalent_tokens"} {
		if v, has := ledger.Totals.All[field]; has {
			t.Errorf("the totals' %s is %v, want none", field, v)
		}
	}
}
