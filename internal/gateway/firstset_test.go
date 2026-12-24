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

// holds reports whether box holds badge.
func (e *gwEnv) holds(box, badge string) bool {
	e.t.Helper()
	return slices.Contains(e.held(box), badge)
}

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
// AMD card earn no CUDA Runner.
func TestHardwareBadges(t *testing.T) {
	const cuda, multi, memory = "cuda-runner", "multi-gpu-operator", "memory-contributor"
	for name, tc := range map[string]struct {
		h    proto.Hardware
		want []string
	}{
		"nvidia":        {proto.Hardware{GPU: "NVIDIA GeForce RTX 3090 (24 GB)", GPUVendor: "nvidia", GPUCount: 1, GPUVRAMGB: 24, OS: "Ubuntu 26.04", MemoryGB: 32}, []string{cuda}},
		"older-linux":   {proto.Hardware{GPU: "2× Tesla V100-SXM2-16GB (16 GB), Quadro M2000 (4 GB)", OS: "Ubuntu 26.04", MemoryGB: 63}, []string{cuda, multi}},
		"older-windows": {proto.Hardware{GPU: "NVIDIA GeForce RTX 5050 (8 GB)", OS: "Windows 11 (build 26100)", MemoryGB: 64}, []string{cuda, memory}},
		"apple":         {proto.Hardware{Chip: "Apple M4 Max", GPU: "Apple M4 Max", GPUCores: 40, GPUVendor: "apple", GPUCount: 1, OS: "macOS 26.1", MemoryGB: 128}, []string{memory}},
		"older-apple":   {proto.Hardware{Chip: "Apple M4 Max", GPU: "Apple M4 Max", GPUCores: 40, OS: "macOS 26.1", MemoryGB: 48}, nil},
		"intel-mac":     {proto.Hardware{Chip: "Intel(R) Core(TM) i9", GPU: "AMD Radeon Pro 5500M", GPUCount: 2, OS: "macOS 15.7", MemoryGB: 32}, []string{multi}},
		"amd":           {proto.Hardware{GPU: "AMD Radeon RX 9070", GPUVendor: "amd", GPUCount: 1, OS: "Ubuntu 26.04", MemoryGB: 32}, nil},
		"no-gpu":        {proto.Hardware{Chip: "AMD Ryzen 9 5950X", OS: "Ubuntu 26.04", MemoryGB: 63}, nil},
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
	wantHeld(t, e, "warden", append(old, "cuda-runner", "multi-gpu-operator", "ai-worker")...)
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

// TestCallsCountedOnce: once a rule has counted a box's calls, a later rule of the same check that
// needs more than there are gets its answer with no second read of the ledger: here the store is
// closed after the first count, so a second read would fail.
func TestCallsCountedOnce(t *testing.T) {
	fc := newFakeClock()
	e := newGatewayEnv(t, fc, quietHub)
	e.enrollAt("studio", noGPU("host"), fc.Now())
	e.ledgerRow("c1", "studio", "k-consumer", fc.Now(), 250, 200, false)
	st, err := store.Open(t.Context(), e.dbPath)
	if err != nil {
		t.Fatal(err)
	}
	g, b := &Gateway{st: st}, &ruleBox{Box: store.Box{Name: "studio"}}
	if at, err := b.nthCall(t.Context(), g, 1); err != nil || at == nil {
		t.Fatalf("the first call: %v %v", at, err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	if at, err := b.nthCall(t.Context(), g, 1000); err != nil || at != nil {
		t.Errorf("the 1,000th call of one: %v %v, want none and no read", at, err)
	}
}
