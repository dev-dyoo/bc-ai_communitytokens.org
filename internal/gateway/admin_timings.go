package gateway

import (
	"context"
	"fmt"
	"io"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/past5/communitytokens.org/internal/store"
)

// firstContentWithin is the 3-second rule's line for the first answer word, in milliseconds
// (ADR 0035, which names the latency design note on docs/chat-latency-budget).
const firstContentWithin = 3000

// maxTimingHours is the longest window admin timings and box-health take: a year.
const maxTimingHours = 8760

// timingMarks are the marks admin timings reports, in the order it prints them.
var timingMarks = []struct {
	label string
	of    func(store.Hops) *int
}{
	{"queue (slot granted)", func(h store.Hops) *int { return h.QueueMS }},
	{"frame sent", func(h store.Hops) *int { return h.SentMS }},
	{"first byte", func(h store.Hops) *int { return h.FirstByteMS }},
	{"first reasoning", func(h store.Hops) *int { return h.FirstReasoningMS }},
	{"first content", func(h store.Hops) *int { return h.FirstContentMS }},
	{"last byte", func(h store.Hops) *int { return h.LastByteMS }},
	{"agent: engine request", func(h store.Hops) *int { return h.AgentEngineSentMS }},
	{"agent: engine first byte", func(h store.Hops) *int { return h.AgentEngineFirstByteMS }},
}

// adminTimings runs admin timings [HOURS]: for the 2xx calls of the last HOURS hours (24 by
// default), test rows left out, it prints per box and model how many calls there were and how many
// streamed, the share whose first content came within 3 s, and each mark's count, p50 and p90 by
// nearest rank. It reads counts alone and changes nothing; the figures are for the operator, and
// no public route serves them.
func adminTimings(ctx context.Context, st *store.Store, rest []string, out io.Writer, now time.Time) error {
	hours, err := hoursArg("timings", rest)
	if err != nil {
		return err
	}
	since := now.Add(-time.Duration(hours) * time.Hour)
	rows, err := st.HopTimings(ctx, since)
	if err != nil {
		return err
	}
	type group struct {
		box, model string
		rows       []store.Hops
	}
	var groups []*group
	byKey := map[[2]string]*group{}
	for _, r := range rows {
		g := byKey[[2]string{r.Box, r.Model}]
		if g == nil {
			g = &group{box: r.Box, model: r.Model}
			byKey[[2]string{r.Box, r.Model}] = g
			groups = append(groups, g)
		}
		g.rows = append(g.rows, r.Hops)
	}
	slices.SortFunc(groups, func(a, b *group) int {
		if c := strings.Compare(a.box, b.box); c != 0 {
			return c
		}
		return strings.Compare(a.model, b.model)
	})

	var b strings.Builder
	fmt.Fprintf(&b, "%d calls answered 2xx since %s (%d hours), test boxes left out. Marks are ms from the call's "+
		"arrival at the gateway; agent marks are ms from the agent's receipt of the call.\n",
		len(rows), since.UTC().Format("2006-01-02 15:04 UTC"), hours)
	for _, g := range groups {
		streamed, content, within := 0, 0, 0
		for _, h := range g.rows {
			if h.Streamed != nil && *h.Streamed {
				streamed++
			}
			if h.FirstContentMS != nil {
				content++
				if *h.FirstContentMS <= firstContentWithin {
					within++
				}
			}
		}
		share := "-"
		if content > 0 {
			share = fmt.Sprintf("%d of %d (%d%%)", within, content, int(math.Round(100*float64(within)/float64(content))))
		}
		calls := "calls"
		if len(g.rows) == 1 {
			calls = "call"
		}
		fmt.Fprintf(&b, "%s %s: %d %s, %d streamed; first content within 3 s: %s\n", g.box, g.model, len(g.rows), calls, streamed, share)
		fmt.Fprintf(&b, "  %-26s %5s %8s %8s\n", "MARK", "CALLS", "P50 MS", "P90 MS")
		for _, mk := range timingMarks {
			var vals []int
			for _, h := range g.rows {
				if v := mk.of(h); v != nil {
					vals = append(vals, *v)
				}
			}
			p50, p90 := "-", "-"
			if len(vals) > 0 {
				slices.Sort(vals)
				p50, p90 = strconv.Itoa(nearestRank(vals, 50)), strconv.Itoa(nearestRank(vals, 90))
			}
			fmt.Fprintf(&b, "  %-26s %5d %8s %8s\n", mk.label, len(vals), p50, p90)
		}
	}
	if _, err := io.WriteString(out, b.String()); err != nil {
		return fmt.Errorf("writing the timings failed: %w", err)
	}
	return nil
}

// hoursArg reads cmd's optional HOURS argument: 1 to maxTimingHours, 24 when it is left out.
func hoursArg(cmd string, rest []string) (int, error) {
	switch len(rest) {
	case 0:
		return 24, nil
	case 1:
		n, err := strconv.Atoi(strings.TrimSpace(rest[0]))
		if err != nil || n < 1 || n > maxTimingHours {
			return 0, fmt.Errorf("%s takes a whole number of hours from 1 to %d\n%s", cmd, maxTimingHours, AdminUsage)
		}
		return n, nil
	}
	return 0, fmt.Errorf("%s takes at most one argument, HOURS\n%s", cmd, AdminUsage)
}

// nearestRank is the p-th percentile of sorted, which holds at least one value: the value at rank
// ceil(p/100 × n), so it is always one of the values.
func nearestRank(sorted []int, p int) int {
	return sorted[max((p*len(sorted)+99)/100, 1)-1]
}
