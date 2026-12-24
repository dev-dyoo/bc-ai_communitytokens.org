package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"time"

	"github.com/past5/communitytokens.org/internal/badges"
	"github.com/past5/communitytokens.org/internal/proto"
	"github.com/past5/communitytokens.org/internal/store"
)

// Rule badges are decided in one place, checkBadges, from what the gateway records: the ledger,
// the box's card and enrollments, and its connection history. It runs when one of those changes
// for a box: after a served call (the proxy), when a card arrives and when a connection closes
// (the hub), after Confirm (enrollment), and for every box in the sweep, once when the gateway
// starts and every 10 minutes after. An award carries the time its rule was first met as far as
// the records show, else the time it was found. Admin badges are granted only over SSH (Admin).

// badgeSweepEvery is how often the sweep checks every box: an open connection's time online grows
// with nothing else to check it at.
const badgeSweepEvery = 10 * time.Minute

// rule reports whether box b meets a rule badge's rule, given the badge's parameters p, and since
// when. now is the hub's clock.
type rule func(ctx context.Context, g *Gateway, b *ruleBox, p map[string]int, now time.Time) (time.Time, bool, error)

// ruleBox is the box one check is about, with what its rules have read so far, so that several
// rules asking the same thing read it once. sweep says the sweep is checking.
type ruleBox struct {
	store.Box
	sweep   bool
	tally   *callTally
	friends *friendCalls
}

// friendCalls is when each activated friend's first counted call finished, in order. pending says a
// friend's calls are not all read yet, so the order may still change.
type friendCalls struct {
	firsts  []time.Time
	pending bool
}

// calls is b's tally, brought up to date once a check.
func (b *ruleBox) calls(ctx context.Context, g *Gateway) (*callTally, error) {
	if b.tally == nil {
		t, err := g.tallies.read(ctx, g.st, b.Box, b.sweep)
		if err != nil {
			return nil, err
		}
		b.tally = &t
	}
	return b.tally, nil
}

// friendFirsts reads the friends b brought in and when each first answered a counted call, from the
// tallies their own checks keep.
func (b *ruleBox) friendFirsts(ctx context.Context, g *Gateway) (*friendCalls, error) {
	if b.friends != nil {
		return b.friends, nil
	}
	friends, err := g.st.Friends(ctx, b.Name)
	if err != nil {
		return nil, err
	}
	f := &friendCalls{}
	for _, fr := range friends {
		t, ok := g.tallies.known(fr.Name, fr.CreatedAt)
		if !ok {
			f.pending = true
			continue
		}
		if at, ok := t.nth(1); ok {
			f.firsts = append(f.firsts, at)
		}
	}
	slices.SortFunc(f.firsts, time.Time.Compare)
	b.friends = f
	return f, nil
}

// rules holds the rule of every rule badge in the manifest, by badge id.
var rules = map[string]rule{
	"compute-provider":    callsRule,
	"genesis-member":      genesisRule,
	"gpu-contributor":     gpuRule,
	"network-node":        onlineRule,
	"public-ai-supporter": callsRule,
	"friend-bringer":      referralRule,
	"ai-worker":           callsRule,
	"image-generator":     mediaRule(store.MediaKindImage),
	"video-generator":     mediaRule(store.MediaKindVideo),
	"voice-generator":     mediaRule(store.MediaKindSpeech),
	"transcribe-bot":      mediaRule(store.MediaKindTranscription),
	"cuda-runner":         hardwareRule(func(h proto.Hardware, _ map[string]int) bool { return hasNVIDIA(workingGPUs(h)) }),
	"multi-gpu-operator": hardwareRule(func(h proto.Hardware, p map[string]int) bool {
		n, _ := countHardwareGPUs(workingGPUs(h))
		return n >= p["gpus"]
	}),
	"memory-contributor": hardwareRule(hasMemory),
	"seed-recruiter":     referralRule,
	"network-weaver":     referralRule,
	"growth-ambassador":  referralRule,
	"speed-tuner":        ledgerRule(func(a perfAwards) int64 { return a.speed }),
	"clean-streak":       ledgerRule(func(a perfAwards) int64 { return a.streak }),
	"uptime-hero":        uptimeRule,
}

// checkBadges awards box every rule badge whose rule its records now meet. It skips a badge the box
// has a row for, revoked ones included, so a revoke sticks. A box that no longer exists has none.
// When box was referred by another box, it also checks that referrer's rule badges so Friend
// Bringer lands as soon as the referred box serves its first counted call. sweep says the sweep is
// asking, which reads a long history to its end (callTallies).
func (g *Gateway) checkBadges(ctx context.Context, box string, sweep bool) {
	ref, err := g.awardRules(ctx, box, sweep)
	if err != nil {
		log.Printf("box %s: badges: %v", box, err) //nolint:gosec // G706: box is an enrolled box's name, which passed boxNameRule (lowercase letters, digits and hyphens), or passed validBoxName in the proxy; err comes from the store
		return
	}
	if ref != "" && ref != box {
		if _, err := g.awardRules(ctx, ref, sweep); err != nil {
			log.Printf("box %s: badges: %v", ref, err) //nolint:gosec // G706: ref is an enrolled box's name from boxes.referred_by; err comes from the store
		}
	}
}

func (g *Gateway) awardRules(ctx context.Context, name string, sweep bool) (string, error) {
	b, err := g.st.GetBox(ctx, name)
	if errors.Is(err, store.ErrNoRows) {
		g.tallies.forget(name)
		return "", nil // released since
	}
	if err != nil {
		return "", err
	}
	rows, err := g.st.AwardRows(ctx, name)
	if err != nil {
		return "", err
	}
	held := map[string]bool{}
	for _, a := range rows {
		held[a.Badge] = true
	}
	now, rb := g.now(), &ruleBox{Box: b, sweep: sweep}
	for _, bd := range badges.All() {
		r := rules[bd.ID]
		if bd.Kind != badges.KindRule || r == nil || held[bd.ID] {
			continue
		}
		at, met, err := r(ctx, g, rb, bd.Params, now)
		if err != nil {
			return "", fmt.Errorf("%s: %w", bd.ID, err)
		}
		if !met {
			continue
		}
		added, err := g.st.Award(ctx, store.Award{Box: name, Badge: bd.ID, AwardedAt: at, Source: store.SourceRule})
		if err != nil {
			return "", fmt.Errorf("%s: %w", bd.ID, err)
		}
		if added {
			log.Printf("box %s: earned %s", name, bd.ID) //nolint:gosec // G706: name is an enrolled box's name, which passed boxNameRule (lowercase letters, digits and hyphens); bd.ID is from the compiled-in manifest
		}
	}
	if b.ReferredBy != "" { // its referrer's rules read this box's tally
		if _, err := rb.calls(ctx, g); err != nil {
			return "", err
		}
	}
	return b.ReferredBy, nil
}

// callsRule: the box has answered p["calls"] counted calls, since the moment the last of those
// finished.
func callsRule(ctx context.Context, g *Gateway, b *ruleBox, p map[string]int, _ time.Time) (time.Time, bool, error) {
	t, err := b.calls(ctx, g)
	if err != nil {
		return time.Time{}, false, err
	}
	at, met := t.nth(p["calls"])
	return at, met, nil
}

// genesisRule: the box was enrolled by the end of the date in p, Vancouver time; since it was
// enrolled.
func genesisRule(_ context.Context, _ *Gateway, b *ruleBox, p map[string]int, _ time.Time) (time.Time, bool, error) {
	return b.CreatedAt, b.CreatedAt.Before(dayAfter(p)), nil
}

// dayAfter is the start of the day after the date in p (year, month, day) in Vancouver, as the
// gateway's embedded zone gives it.
func dayAfter(p map[string]int) time.Time {
	return time.Date(p["year"], time.Month(p["month"]), p["day"]+1, 0, 0, 0, 0, vancouver)
}

// mediaRule: the box has answered a counted call of the media kind, as the gateway measured it on
// the ledger row; since the first of those finished.
func mediaRule(kind string) rule {
	return func(ctx context.Context, g *Gateway, b *ruleBox, _ map[string]int, _ time.Time) (time.Time, bool, error) {
		t, err := b.calls(ctx, g)
		if err != nil || !t.walked {
			return time.Time{}, false, err
		}
		at, met := t.media[kind]
		return at, met, nil
	}
}

// gpuRule: the box's card reports a GPU, by name or by its cores; since cardSince.
func gpuRule(ctx context.Context, g *Gateway, b *ruleBox, _ map[string]int, now time.Time) (time.Time, bool, error) {
	return cardSince(ctx, g, b, now, func(h proto.Hardware) bool { return strings.TrimSpace(h.GPU) != "" || h.GPUCores > 0 })
}

// hardwareRule: the hardware on the box's card, which the agent detected, passes has, and the box
// has answered a counted call; since the later of cardSince and the first such call.
func hardwareRule(has func(proto.Hardware, map[string]int) bool) rule {
	return func(ctx context.Context, g *Gateway, b *ruleBox, p map[string]int, now time.Time) (time.Time, bool, error) {
		since, met, err := cardSince(ctx, g, b, now, func(h proto.Hardware) bool { return has(h, p) })
		if err != nil || !met {
			return time.Time{}, false, err
		}
		t, err := b.calls(ctx, g)
		if err != nil {
			return time.Time{}, false, err
		}
		first, met := t.nth(1)
		if first.After(since) {
			since = first
		}
		return since, met, nil
	}
}

// cardSince reports whether the hardware on b's card passes has, and since when: the Confirm of the
// first enrollment since the box was created whose card did; else from now, when the card that
// does arrived or a sweep found it.
func cardSince(ctx context.Context, g *Gateway, b *ruleBox, now time.Time, has func(proto.Hardware) bool) (time.Time, bool, error) {
	if !cardHas(b.CardJSON, has) {
		return time.Time{}, false, nil
	}
	es, err := g.st.ConfirmedEnrollments(ctx, b.Name)
	if err != nil {
		return time.Time{}, false, err
	}
	for _, e := range es {
		confirmed := e.ExpiresAt.Add(-enrollTTL) // Confirm opens a box token window of enrollTTL
		if !confirmed.Before(b.CreatedAt) && cardHas(e.MachineJSON, has) {
			return confirmed, true, nil
		}
	}
	return now, true, nil
}

func cardHas(cardJSON string, has func(proto.Hardware) bool) bool {
	var c proto.Card
	return cardJSON != "" && json.Unmarshal([]byte(cardJSON), &c) == nil && has(c.Hardware)
}

// hasMemory reports whether the computer has p["memory_gb"] of memory. Linux keeps some back for its
// kernel and reports the rest, so a Linux card counts from p["linux_memory_gb"].
func hasMemory(h proto.Hardware, p map[string]int) bool {
	mark := p["memory_gb"]
	if osFamily(h.OS) == "Linux" {
		mark = p["linux_memory_gb"]
	}
	return plausibleHardware(h).MemoryGB >= mark
}

// workingGPUs is h without the nvidia-smi errors that agents up to 0.1.21 sent as GPUs
// (proto.NVIDIAError). The GPUs left are counted from their names, since the card's own count
// includes the errors.
func workingGPUs(h proto.Hardware) proto.Hardware {
	names := strings.Split(h.GPU, ",")
	working := slices.DeleteFunc(slices.Clone(names), func(n string) bool {
		return proto.NVIDIAError(gpuCountPrefixRE.ReplaceAllString(strings.TrimSpace(n), ""))
	})
	if len(working) == len(names) {
		return h
	}
	h.GPU, h.GPUCount, h.GPUVRAMGB = strings.Join(working, ","), 0, 0
	return h
}

// hasNVIDIA reports whether the agent detected an NVIDIA GPU. Agents from before the card carried
// gpu_vendor read a GPU on Linux and Windows from nvidia-smi alone, so a name on such a card says
// NVIDIA; on a Mac it says nothing of the kind.
func hasNVIDIA(h proto.Hardware) bool {
	if strings.TrimSpace(h.GPU) == "" {
		return false
	}
	if v := strings.TrimSpace(h.GPUVendor); v != "" {
		return strings.EqualFold(v, "nvidia")
	}
	os := osFamily(h.OS)
	return os == "Linux" || os == "Windows"
}

// onlineRule: the box's connections add up to p["hours"], an open one counted up to now; since the
// moment the total reached it.
func onlineRule(ctx context.Context, g *Gateway, b *ruleBox, p map[string]int, now time.Time) (time.Time, bool, error) {
	_, at, err := g.st.OnlineSeconds(ctx, b.Name, time.Duration(p["hours"])*time.Hour, now)
	if err != nil || at == nil {
		return time.Time{}, false, err
	}
	return *at, true, nil
}

// referralRule: at least p["referrals"] boxes enrolled through b's invite link have answered a
// counted call, since the moment the p["referrals"]-th such box finished its first counted call.
// While a friend's calls are still being read the rule waits, so its date is right.
func referralRule(ctx context.Context, g *Gateway, b *ruleBox, p map[string]int, _ time.Time) (time.Time, bool, error) {
	f, err := b.friendFirsts(ctx, g)
	if n := p["referrals"]; err == nil && !f.pending && n >= 1 && len(f.firsts) >= n {
		return f.firsts[n-1], true, nil
	}
	return time.Time{}, false, err
}
