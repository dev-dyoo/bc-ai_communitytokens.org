package gateway

import (
	"context"
	"slices"
	"time"

	"github.com/past5/communitytokens.org/internal/badges"
	"github.com/past5/communitytokens.org/internal/proto"
	"github.com/past5/communitytokens.org/internal/store"
)

// The badges for speed, for calls without a failure and for time online (ADR 0059). The first two
// follow each box along the reader the scores come from (perfLedger), so the ledger is walked once.
// The third reads the box's connections. Each gives the moment its rule was met, and no figure
// leaves this file.

var (
	speedTuner  = paramsOf("speed-tuner")
	cleanStreak = paramsOf("clean-streak")
)

func paramsOf(badge string) map[string]int {
	b, _ := badges.Get(badge)
	return b.Params
}

// lastCall is a served call a badge looks back on: the key that made it, and whether it was quick.
type lastCall struct {
	key   string
	quick bool
}

// lastCalls is the newest calls that count toward a badge, at most as many as its rule asks for.
type lastCalls []lastCall

func (l *lastCalls) add(c lastCall, most int) {
	*l = append(*l, c)
	if len(*l) > most {
		*l = (*l)[1:]
	}
}

// met reports whether there are p["calls"] calls, p["quick"] of them quick, from p["keys"] keys.
func (l lastCalls) met(p map[string]int) bool {
	if len(l) < p["calls"] {
		return false
	}
	slow, most := 0, len(l)-p["quick"]
	for _, c := range l {
		if !c.quick {
			slow++
		}
	}
	if slow > most {
		return false
	}
	var keys []string
	for _, c := range l {
		if !slices.Contains(keys, c.key) {
			keys = append(keys, c.key)
		}
	}
	return len(keys) >= p["keys"]
}

// perfAwards is when a box met the two rules that rest on its calls, in Unix ms; 0 for not yet.
type perfAwards struct {
	created int64 // the box's, so a name's next holder starts afresh
	speed   int64
	streak  int64
}

// perfBadges is one box's way to them, call by call in the ledger's order.
type perfBadges struct {
	perfAwards
	chats   lastCalls // served chats with a token count
	unended lastCalls // served calls since the last failure
}

func (p *perfBadges) add(c store.PerfCall) {
	if p.streak == 0 {
		switch {
		case !c.Judged || c.Outcome == store.OutcomeFault:
			p.unended = nil
		case c.Outcome == store.OutcomeServed:
			p.unended.add(lastCall{key: c.Key}, cleanStreak["calls"])
			if p.unended.met(cleanStreak) {
				p.streak, p.unended = c.EndMS, nil
			}
		}
	}
	if p.speed == 0 && c.Outcome == store.OutcomeServed && c.MediaKind == "" && c.Tokens != nil && kindOf(c) == proto.CapChat {
		work, _ := workOf(c) // a chat with its tokens always has one
		p.chats.add(lastCall{c.Key, float64(c.SpentMS) <= 1000*float64(speedTuner["seconds"])*work}, speedTuner["calls"])
		if p.chats.met(speedTuner) {
			p.speed, p.chats = c.EndMS, nil
		}
	}
}

// ledgerRule: the box met the rule at names, as far as the last read of the ledger shows. A check
// after a call reads nothing itself, and the sweep reads the ledger when no read has ended yet, so
// an award comes with a later check when the read is behind, dated by the call that met the rule.
func ledgerRule(at func(perfAwards) int64) rule {
	return func(ctx context.Context, g *Gateway, b *ruleBox, _ map[string]int, _ time.Time) (time.Time, bool, error) {
		if g.performance.book.Load() == nil && b.sweep {
			if err := g.readScores(ctx); err != nil {
				return time.Time{}, false, err
			}
		}
		book := g.performance.book.Load()
		if book == nil {
			return time.Time{}, false, nil
		}
		a := book.awards[b.Name]
		if a.created != b.CreatedAt.Unix() || at(a) == 0 {
			return time.Time{}, false, nil
		}
		return time.UnixMilli(at(a)).UTC(), true, nil
	}
}

// uptimeRule: the box was connected for p["percent"] of p["days"] days in a row, all of them since
// it was enrolled; since the end of the first such stretch. The sweep alone asks: the answer changes
// with time, and a check after each call would read the box's connections for it.
func uptimeRule(ctx context.Context, g *Gateway, b *ruleBox, p map[string]int, now time.Time) (time.Time, bool, error) {
	if !b.sweep {
		return time.Time{}, false, nil
	}
	spans, err := g.st.OnlineSpans(ctx, b.Name, now)
	if err != nil {
		return time.Time{}, false, err
	}
	stretch := time.Duration(p["days"]) * 24 * time.Hour
	at, met := firstStretch(spans, b.CreatedAt, now, stretch, stretch*time.Duration(p["percent"])/100)
	return at, met, nil
}

// firstStretch is the end of the first stretch of time between from and to that holds need of
// connected time. spans are apart and in order.
func firstStretch(spans []store.Span, from, to time.Time, stretch, need time.Duration) (time.Time, bool) {
	first := from.Add(stretch)
	if first.After(to) {
		return time.Time{}, false
	}
	before := make([]time.Duration, len(spans)+1) // the connected time ahead of each span
	// The connected time in the stretch that ends at t changes its slope only where t, or the
	// stretch's start, passes the edge of a span.
	ends := []time.Time{first, to}
	for i, s := range spans {
		before[i+1] = before[i] + s.To.Sub(s.From)
		for _, t := range []time.Time{s.From, s.To, s.From.Add(stretch), s.To.Add(stretch)} {
			if t.After(first) && t.Before(to) {
				ends = append(ends, t)
			}
		}
	}
	slices.SortFunc(ends, time.Time.Compare)
	upTo := func(t time.Time) time.Duration { // the connected time before t
		n, _ := slices.BinarySearchFunc(spans, t, func(s store.Span, t time.Time) int { return s.From.Compare(t) })
		if n == 0 {
			return 0
		}
		return before[n] - max(spans[n-1].To.Sub(t), 0)
	}
	var last time.Duration
	for i, t := range ends {
		have := upTo(t) - upTo(t.Add(-stretch))
		if have >= need {
			if i > 0 { // it rose a second a second since the edge before
				t = ends[i-1].Add(need - last)
			}
			return t, true
		}
		last = have
	}
	return time.Time{}, false
}
