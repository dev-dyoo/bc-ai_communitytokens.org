package gateway

import (
	"fmt"
	mathrand "math/rand/v2"
	"slices"
	"testing"
	"time"

	"github.com/past5/communitytokens.org/internal/proto"
	"github.com/past5/communitytokens.org/internal/store"
)

// performanceSet is the badges of issue #392: speed, calls without a failure, and time online.
var performanceSet = []string{"speed-tuner", "clean-streak", "uptime-hero"}

var threeKeys = []string{"k1", "k2", "k3"}

// performers is a gateway on a fake clock whose boxes share no hardware a badge asks for.
func performers(t *testing.T, boxes ...string) *gwEnv {
	t.Helper()
	e := newGatewayEnv(t, newFakeClock(), quietHub)
	for _, box := range boxes {
		e.enrollAt(box, noGPU("host-"+box), e.clock.Now())
	}
	return e
}

// ledgerRun writes n rows like u to box, one a second, with the keys in turn, and returns when the last
// of them ended.
func (e *gwEnv) ledgerRun(box string, n int, u store.Usage, keys ...string) time.Time {
	e.t.Helper()
	for i := range n {
		e.clock.Advance(time.Second)
		row := u
		row.ID, row.Box, row.TS, row.KeyID = newID(), box, e.clock.Now(), keys[i%len(keys)]
		if row.Model == "" {
			row.Model = "m1"
		}
		if err := e.st.InsertUsage(e.t.Context(), row); err != nil {
			e.t.Fatal(err)
		}
	}
	return e.clock.Now().Add(time.Duration(u.DurationMS) * time.Millisecond)
}

// wantPerformance reads the ledger, runs a sweep, and checks which of the performance badges box
// then holds.
func (e *gwEnv) wantPerformance(box string, want ...string) {
	e.t.Helper()
	e.readScores()
	e.hub.sweepBadges(e.t.Context())
	got := slices.DeleteFunc(e.held(box), func(id string) bool { return !slices.Contains(performanceSet, id) })
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		e.t.Fatalf("%s holds %q, want %q", box, got, want)
	}
}

// spent is a chat of tokens answer tokens that took ms from its slot, after a minute in the queue,
// streamed or in one body.
func spent(ms, tokens int, streamed bool) store.Usage {
	u, queue, last := fault(200, false), 60_000, 60_000+ms
	u.DurationMS, u.CompletionTokens = last, &tokens
	u.Hops = store.Hops{QueueMS: &queue, LastByteMS: &last, Streamed: &streamed}
	return u
}

// broken is a fault of the box, which keeps Clean Streak out of the Speed Tuner cases.
func (e *gwEnv) broken(box string) {
	e.t.Helper()
	e.ledgerRun(box, 1, fault(502, true), "k1")
}

// TestSpeedTuner (#392): 90 of a box's last 100 chats at 10 seconds or less for a standard answer,
// from 3 keys. The time runs from the slot and goes by the answer's length. Chats with no token
// count, pictures, transcripts that report tokens, the box's own calls and test calls are no part of
// the 100. The badge dates from the end of the call that met the rule.
func TestSpeedTuner(t *testing.T) {
	quick, slow := spent(10_000, 300, false), spent(10_001, 300, false)
	for _, tc := range []struct {
		name  string
		short func(e *gwEnv, box string)           // leaves the box one short of the mark
		last  func(e *gwEnv, box string) time.Time // the call that meets it
	}{
		{"100-calls", func(e *gwEnv, box string) {
			e.ledgerRun(box, 50, quick, threeKeys...)
			e.broken(box)
			e.ledgerRun(box, 49, quick, threeKeys...)
		}, nil},
		{"90-quick", func(e *gwEnv, box string) {
			e.ledgerRun(box, 11, slow, threeKeys...)
			e.broken(box)
			e.ledgerRun(box, 89, quick, threeKeys...)
		}, nil},
		{"slow-ones-late", func(e *gwEnv, box string) {
			e.ledgerRun(box, 80, quick, threeKeys...)
			e.ledgerRun(box, 11, slow, threeKeys...)
			e.broken(box)
			e.ledgerRun(box, 89, quick, threeKeys...)
		}, nil},
		{"three-keys", func(e *gwEnv, box string) {
			e.ledgerRun(box, 60, quick, "k1", "k2")
			e.broken(box)
			e.ledgerRun(box, 60, quick, "k1", "k2")
		},
			func(e *gwEnv, box string) time.Time { return e.ledgerRun(box, 1, quick, "k3") }},
		{"by-length", func(e *gwEnv, box string) {
			e.ledgerRun(box, 11, spent(5_001, 75, true), threeKeys...) // half a standard answer
			e.broken(box)
			e.ledgerRun(box, 89, spent(30_000, 1200, true), threeKeys...) // three of them
		}, func(e *gwEnv, box string) time.Time { return e.ledgerRun(box, 1, spent(5_000, 75, true), "k1") }},
		{"what-counts", func(e *gwEnv, box string) {
			e.ledgerRun(box, 50, quick, threeKeys...)
			e.broken(box)
			e.ledgerRun(box, 49, quick, threeKeys...)
			e.ledgerRun(box, 20, quick, "owner-"+box)
			test := quick
			test.Test = true
			e.ledgerRun(box, 20, test, threeKeys...)
			e.ledgerRun(box, 20, fault(200, false), threeKeys...) // no token count
			e.ledgerRun(box, 20, drawn(1), threeKeys...)
			e.broken(box)
			transcript := quick
			transcript.Work = proto.CapTranscriptions
			e.ledgerRun(box, 20, transcript, threeKeys...)
		}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := performers(t, tc.name)
			tc.short(e, tc.name)
			e.wantPerformance(tc.name)
			if tc.last == nil {
				tc.last = func(e *gwEnv, box string) time.Time { return e.ledgerRun(box, 1, quick, "k1") }
			}
			at := tc.last(e, tc.name)
			e.ledgerRun(tc.name, 1, fault(502, true), "k1")
			e.ledgerRun(tc.name, 30, slow, threeKeys...) // it stays earned
			e.wantPerformance(tc.name, "speed-tuner")
			wantAt(t, e, tc.name, "speed-tuner", at)
		})
	}
}

// TestCleanStreak (#392): 100 calls in a row served, from 3 keys. The box's own failure ends the
// streak, one the pool covered included, and so does a row from before failures were recorded. A
// call its caller left, a full box's 429 and a caller's bad request neither end nor extend it. The
// box's own calls and test calls are no part of it. A box that makes pictures alone can earn it.
func TestCleanStreak(t *testing.T) {
	ok := fault(200, false)
	ok.DurationMS = 700
	picture := drawn(90)
	row := func(u store.Usage, keys ...string) func(e *gwEnv, box string) {
		return func(e *gwEnv, box string) { e.t.Helper(); e.ledgerRun(box, 1, u, keys...) }
	}
	test := fault(502, true)
	test.Test = true
	for _, tc := range []struct {
		name   string
		call   store.Usage
		inside func(e *gwEnv, box string) // after the first 60 calls
		ends   bool                       // whether that ends the streak
	}{
		{"unbroken", ok, nil, false},
		{"pictures", picture, nil, false},
		{"fault", ok, row(fault(502, true), "k1"), true},
		{"covered", ok, func(e *gwEnv, box string) {
			if err := e.st.RecordRelayFailure(e.t.Context(), e.clock.Now(), box, "m1", "chat"); err != nil {
				e.t.Fatal(err)
			}
		}, true},
		{"unjudged", ok, row(store.Usage{Status: 200}, "k1"), true},
		{"cancelled", ok, row(fault(499, false), "k1"), false},
		{"abandoned", ok, row(abandoned(), "k1"), false},
		{"full", ok, row(fault(429, false), "k1"), false},
		{"bad-request", ok, row(fault(400, false), "k1"), false},
		{"own-key", ok, func(e *gwEnv, box string) {
			e.ledgerRun(box, 30, ok, "owner-"+box)
			e.ledgerRun(box, 1, fault(502, true), "owner-"+box)
		}, false},
		{"test-call", ok, row(test, "k1"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := performers(t, tc.name)
			e.ledgerRun(tc.name, 60, tc.call, threeKeys...)
			if tc.inside != nil {
				tc.inside(e, tc.name)
			}
			rest := 39
			if tc.ends {
				rest = 99
			}
			e.ledgerRun(tc.name, rest, tc.call, threeKeys...)
			e.wantPerformance(tc.name)
			at := e.ledgerRun(tc.name, 1, tc.call, "k1")
			e.broken(tc.name) // it stays earned
			e.wantPerformance(tc.name, "clean-streak")
			wantAt(t, e, tc.name, "clean-streak", at)
		})
	}

	t.Run("three-keys", func(t *testing.T) {
		e := performers(t, "two-keys")
		e.ledgerRun("two-keys", 1, ok, "k3")
		e.broken("two-keys")
		e.ledgerRun("two-keys", 120, ok, "k1", "k2")
		e.wantPerformance("two-keys")
		at := e.ledgerRun("two-keys", 1, ok, "k3")
		e.wantPerformance("two-keys", "clean-streak")
		wantAt(t, e, "two-keys", "clean-streak", at)
	})
}

// TestUptimeHero (#392): connected for 159.6 of some 168 hours in a row, all of them since the box
// was enrolled. Connections that overlap count once, a connection counts for the part of it inside
// the 7 days, and the badge dates from the end of the first 7 days that met the rule.
func TestUptimeHero(t *testing.T) {
	const open = -1
	for _, tc := range []struct {
		name  string
		conns [][2]float64 // hours since the box was enrolled
		short float64      // the hours at which the rule is not met yet
		at    float64      // the hour that meets it; 0 for never
	}{
		{"always-on", [][2]float64{{0, open}}, 167.99, 168},
		{"at-the-mark", [][2]float64{{0, 100}, {108.4, open}}, 167.99, 168},
		{"a-gap-too-long", [][2]float64{{0, 100}, {108.5, open}}, 268.09, 268.1}, // when the gap starts to leave the 7 days
		{"late-start", [][2]float64{{20, open}}, 179.59, 179.6},
		{"back-after-day-7", [][2]float64{{20, 170}, {171, open}}, 180.59, 180.6},
		{"overlap", [][2]float64{{0, 80}, {0, 80}, {90, open}}, 249.59, 249.6},
		{"long-ago", [][2]float64{{0, 200}}, 0, 168},
		{"on-and-off", [][2]float64{{0, 50}, {55, 105}, {110, 160}, {165, 215}, {220, 270}, {275, 325}}, 1000, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := performers(t, tc.name)
			t0 := e.clock.Now()
			hour := func(h float64) time.Time { return t0.Add(time.Duration(h * float64(time.Hour)).Round(time.Second)) }
			for _, c := range tc.conns {
				id, err := e.st.OpenConnection(t.Context(), tc.name, hour(c[0]))
				if err != nil {
					t.Fatal(err)
				}
				if c[1] == open {
					continue
				}
				if err := e.st.CloseConnection(t.Context(), id, hour(c[1])); err != nil {
					t.Fatal(err)
				}
			}
			e.clock.set(hour(tc.short))
			e.wantPerformance(tc.name)
			if tc.at == 0 {
				return
			}
			e.clock.set(hour(tc.at + 100))
			e.gw.checkBadges(t.Context(), tc.name, false)
			if at := e.awardedAt(tc.name, "uptime-hero"); !at.IsZero() {
				t.Errorf("a check after a call read the connections and awarded it at %v", at)
			}
			e.wantPerformance(tc.name, "uptime-hero")
			wantAt(t, e, tc.name, "uptime-hero", hour(tc.at))
		})
	}
}

// TestFirstStretch (#392): on random histories firstStretch gives the moment a count minute by minute
// gives. Every edge is on a whole minute, so the first moment that meets the rule is on one too.
func TestFirstStretch(t *testing.T) {
	seeded := mathrand.New(mathrand.NewPCG(5, 6)) //nolint:gosec // G404: a test's draw
	t0 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	minute := func(m int) time.Time { return t0.Add(time.Duration(m) * time.Minute) }
	var never, first, later int
	for range 20_000 {
		stretch := 5 + seeded.IntN(20)
		need := 1 + seeded.IntN(stretch)
		from, to := seeded.IntN(5), 10+seeded.IntN(90)
		online := make([]bool, to) // by minute, whether the box was connected in it
		var spans []store.Span
		for at := seeded.IntN(10); at < to; {
			end := min(at+1+seeded.IntN(30), to)
			spans = append(spans, store.Span{From: minute(at), To: minute(end)})
			for m := at; m < end; m++ {
				online[m] = true
			}
			at = end + 1 + seeded.IntN(8)
		}
		var want time.Time
		for end := from + stretch; end <= to && want.IsZero(); end++ {
			n := 0
			for _, on := range online[end-stretch : end] {
				if on {
					n++
				}
			}
			if n >= need {
				want = minute(end)
			}
		}
		switch {
		case want.IsZero():
			never++
		case want.Equal(minute(from + stretch)):
			first++
		default:
			later++
		}
		got, met := firstStretch(spans, minute(from), minute(to), time.Duration(stretch)*time.Minute, time.Duration(need)*time.Minute)
		if !got.Equal(want) || met == want.IsZero() {
			t.Fatalf("%d of %d minutes from %v to %v over %v: got %v, %t, want %v", need, stretch, minute(from), minute(to), spans, got, met, want)
		}
	}
	if min(never, first, later) < 1000 {
		t.Errorf("the draw is lopsided: %d never met it, %d at the first stretch, %d later", never, first, later)
	}
}

// TestPerformanceBadgesOnce (#392): a start reads the whole ledger again and awards what it finds
// once. A check after a call uses the last read and starts none, and a name's next holder starts at
// none.
func TestPerformanceBadgesOnce(t *testing.T) {
	e := performers(t, "studio")
	restart := func() {
		e.gw.performance.ledger = perfLedger{}
		e.gw.performance.book.Store(nil)
	}
	at := e.ledgerRun("studio", 100, answered(3, 300), threeKeys...)
	restart()
	e.gw.checkBadges(t.Context(), "studio", false)
	if e.gw.performance.book.Load() != nil {
		t.Error("a check after a call read the ledger")
	}
	both := []string{"clean-streak", "speed-tuner"}
	for i := range 2 {
		restart()
		e.hub.sweepBadges(t.Context()) // the start sweep may run before the first background read
		for _, badge := range both {
			wantAt(t, e, "studio", badge, at)
		}
		n := 0
		for _, ev := range e.badgeEvents() {
			for _, badge := range both {
				if ev == fmt.Sprintf("studio %s %s", badge, at.UTC().Format(time.RFC3339Nano)) {
					n++
				}
			}
		}
		if n != 2 {
			t.Errorf("after start %d the journal holds %d of the two awards: %q", i+1, n, e.badgeEvents())
		}
	}

	e.ledgerRun("studio", 99, answered(3, 300), threeKeys...)
	e.readScores()
	if err := e.st.ReleaseBox(t.Context(), "studio"); err != nil {
		t.Fatal(err)
	}
	e.clock.Advance(time.Minute)
	if err := e.st.InsertBox(t.Context(), store.Box{Name: "studio", TokenHash: "next", OwnerKeyID: "owner-next", CreatedAt: e.clock.Now()}); err != nil {
		t.Fatal(err)
	}
	e.gw.checkBadges(t.Context(), "studio", false) // before a read has met the new box
	e.wantPerformance("studio")
	e.ledgerRun("studio", 99, answered(3, 300), threeKeys...)
	e.wantPerformance("studio")
	at = e.ledgerRun("studio", 1, answered(3, 300), "k1")
	e.wantPerformance("studio", both...)
	wantAt(t, e, "studio", "clean-streak", at)
}
