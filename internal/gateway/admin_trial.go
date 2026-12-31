package gateway

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/past5/communitytokens.org/internal/store"
)

// maxTrialDays is the longest test admin pool-trial start takes.
const maxTrialDays = 60

var errTrialUsage = errors.New("pool-trial takes start aa|ab DAYS, stop [WHY], status or report\n" + AdminUsage)

func trialTime(unix int64) string {
	return time.Unix(unix, 0).UTC().Format("2006-01-02 15:04 UTC")
}

// arms says what the test compares.
func (v *poolTrial) arms() string {
	if v.Kind == trialAA {
		return "A against A"
	}
	return "A against B"
}

func (v *poolTrial) days() float64 { return float64(v.End-v.Start) / 86400 }

// adminTrial runs admin pool-trial. It prints counts and shares for the operator, and no public route
// serves them.
func adminTrial(ctx context.Context, st *store.Store, rest []string, out io.Writer, now time.Time) error {
	raw, err := st.Setting(ctx, settingPoolTrial)
	if err != nil {
		return err
	}
	held, broken := parseTrial(raw)
	if broken != nil && len(rest) > 0 && rest[0] != "start" {
		return fmt.Errorf("the pool_trial setting cannot be read, so the pool keeps today's order: %w; pool-trial start takes its place", broken)
	}
	var b strings.Builder
	switch {
	case len(rest) == 3 && rest[0] == "start":
		err = startTrial(ctx, st, held, raw, rest[1], rest[2], &b, now)
	case len(rest) > 0 && rest[0] == "stop":
		err = stopTrial(ctx, st, held, strings.Join(rest[1:], " "), &b, now)
	case len(rest) == 1 && rest[0] == "status":
		err = trialStatus(ctx, st, held, &b, now)
	case len(rest) == 1 && rest[0] == "report":
		err = trialReport(ctx, st, held, &b, now)
	default:
		return errTrialUsage
	}
	if err != nil {
		return err
	}
	if _, err := io.WriteString(out, b.String()); err != nil {
		return fmt.Errorf("writing the result of pool-trial failed: %w", err)
	}
	return nil
}

// errTrialRace is the answer when another writer changed the test between this command's read and write.
var errTrialRace = errors.New("the test changed while this command ran: look at pool-trial status and try again")

func startTrial(ctx context.Context, st *store.Store, held *poolTrial, was, kind, days string, b *strings.Builder, now time.Time) error {
	n, err := strconv.Atoi(days)
	if err != nil || n < 1 || n > maxTrialDays || (kind != trialAA && kind != trialAB) {
		return fmt.Errorf("%w\nDAYS is a whole number from 1 to %d", errTrialUsage, maxTrialDays)
	}
	if held != nil && now.Unix() < held.until() {
		return fmt.Errorf("a test, %s, runs until %s: pool-trial stop ends it", held.arms(), trialTime(held.End))
	}
	v := &poolTrial{Kind: kind}
	if kind == trialAB {
		switch {
		case held == nil:
		case held.Kind == trialAB:
			v.Proved = held.Proved
		case held.Stopped == 0:
			v.Proved = held.End
		}
		if v.Proved == 0 {
			return errors.New("first run A against A to its end, which proves the test itself: pool-trial start aa 3")
		}
	}
	order, err := st.Setting(ctx, settingHealthOrder)
	if err != nil {
		return err
	}
	if !healthOrderOn(order) {
		return errors.New("health-order is off, so the pool goes by load alone and no call would belong to the test: turn it on first")
	}
	var seed [sha256.Size]byte
	_, _ = rand.Read(seed[:]) // it never fails (crypto/rand)
	v.Seed = hex.EncodeToString(seed[:])
	v.Start = (now.Unix() + trialLead + trialPair - 1) / trialPair * trialPair
	v.End = v.Start + int64(n)*86400
	if done, err := v.put(ctx, st, was); err != nil {
		return err
	} else if !done {
		return errTrialRace
	}
	fmt.Fprintf(b, "%s runs from %s to %s. pool-trial status shows how far it is, and pool-trial stop ends it.\n", v.arms(), trialTime(v.Start), trialTime(v.End))
	return nil
}

func stopTrial(ctx context.Context, st *store.Store, held *poolTrial, why string, b *strings.Builder, now time.Time) error {
	if held == nil || now.Unix() >= held.until() {
		return errors.New("the pool runs no test")
	}
	if done, err := held.stop(ctx, st, now, clip(why), false); err != nil {
		return err
	} else if !done {
		return errTrialRace
	}
	fmt.Fprintf(b, "the test is stopped: the pool is back on today's order within %.0f seconds\n", scoreEvery.Seconds())
	return nil
}

// ended says how a test that is over came to its end.
func (v *poolTrial) ended() string {
	switch {
	case v.Rail:
		return "The rail ended it on " + trialTime(v.Stopped) + ": " + v.Why + "."
	case v.Stopped != 0:
		return "It was stopped on " + trialTime(v.Stopped) + ": " + cmp.Or(v.Why, "no reason given") + "."
	}
	return "It ran to its end on " + trialTime(v.End) + "."
}

// trialStatus tells how far the test is and leaves out how it stands, so nobody stops on a good day.
func trialStatus(ctx context.Context, st *store.Store, v *poolTrial, b *strings.Builder, now time.Time) error {
	order, err := st.Setting(ctx, settingHealthOrder)
	if err != nil {
		return err
	}
	if v == nil {
		b.WriteString("The pool has run no test and goes by today's order.\n")
		return nil
	}
	at := now.Unix()
	switch {
	case v.until() <= v.Start:
		fmt.Fprintf(b, "%s was stopped before it began. The pool goes by today's order.\n", v.arms())
		return nil
	case at >= v.until():
		fmt.Fprintf(b, "%s, begun %s, is over. %s The pool goes by today's order.\n", v.arms(), trialTime(v.Start), v.ended())
	case at < v.Start:
		fmt.Fprintf(b, "%s begins %s and ends %s.\n", v.arms(), trialTime(v.Start), trialTime(v.End))
	default:
		fmt.Fprintf(b, "%s runs, day %.1f of %.0f, until %s. The rail has not acted.\n", v.arms(), float64(at-v.Start)/86400, v.days(), trialTime(v.End))
		if !healthOrderOn(order) {
			b.WriteString("health-order is off: the pool goes by load alone, and no call belongs to the test.\n")
		}
	}
	until := min(at, v.until())
	rows, err := trialRows(ctx, st, v, until)
	if err != nil {
		return err
	}
	pairs, _ := v.tally(rows, until, func(store.TrialCall) float64 { return 0 }, "")
	t := pairs.total()
	fmt.Fprintf(b, "Counted so far: %.0f calls in A, %.0f in B.\n", t[0].calls, t[1].calls)
	return nil
}

// trialMeasures are what the report compares, each for a counted call.
var trialMeasures = []struct {
	name string
	of   func(trialSums) float64
	show func(v float64, sign string) string // sign is "+" for a difference
}{
	{"calls answered", answeredOf, func(v float64, sign string) string {
		if sign == "" {
			return fmt.Sprintf("%.1f%%", 100*v)
		}
		return fmt.Sprintf("%+.1f", 100*v)
	}},
	{"worth per call", func(s trialSums) float64 { return s.worth }, func(v float64, sign string) string {
		return fmt.Sprintf("%"+sign+".1f", 100*v)
	}},
	{"wasted s per call", func(s trialSums) float64 { return s.wasted }, func(v float64, sign string) string {
		return fmt.Sprintf("%"+sign+".2f", v)
	}},
}

// trialReport prints the result of the last test, once its last calls have ended.
func trialReport(ctx context.Context, st *store.Store, v *poolTrial, b *strings.Builder, now time.Time) error {
	if v == nil {
		return errors.New("the pool has run no test")
	}
	until := v.until()
	if until <= v.Start {
		return errors.New("the last test was stopped before it began")
	}
	if ready := time.Unix(until, 0).Add(trialSettle); now.Before(ready) {
		return fmt.Errorf("report waits until %s, when the test and its last calls have ended; pool-trial status shows how far it is", trialTime(ready.Unix()))
	}
	rows, err := trialRows(ctx, st, v, until)
	if err != nil {
		return err
	}
	boxes, err := st.ListBoxes(ctx)
	if err != nil {
		return err
	}
	worth := trialWorth(boxes)
	pairs, wrong := v.tally(rows, until, worth, "")
	total := pairs.total()
	fmt.Fprintf(b, "%s, %.0f days, from %s. %s\n"+
		"Counted: %.0f calls in A and %.0f in B, which ended in an answer, a caller who left, a full queue or an error of the box or gateway.\n"+
		"WORTH is 100 for an answer of a model from about 30B up, less for a smaller one, and 0 for no answer. WASTED is a box's seconds on calls that ended with no answer.\n\n",
		v.arms(), v.days(), trialTime(v.Start), v.ended(), total[0].calls, total[1].calls)

	key, share := busiestKey(rows, v, until)
	enough := pairs.enough()
	table(b, "MEASURE\tA\tB\tB LESS A\t95% RANGE", func(row func(...string)) {
		for _, m := range trialMeasures {
			row(m.name, measured(pairs.effect(m.of), m.show, enough))
		}
		rest, _ := v.tally(rows, until, worth, key)
		row("answered, without the busiest key", measured(rest.effect(answeredOf), trialMeasures[0].show, rest.enough()))
	})
	fmt.Fprintf(b, "The busiest key made %.0f%% of the counted calls.\n\n", 100*share)
	verdict(b, v, pairs, wrong, enough)

	unmarked := 0
	for _, c := range rows {
		if c.Arm == "" {
			unmarked++
		}
	}
	fmt.Fprintf(b, "\nmarks that differ from the plan: %d\nchats with no mark: %d\n"+
		"A chat that names a model or goes to a box's own address has no mark. An \"auto\" chat has none from a restart to the gateway's first read, or while health-order is off.\n\n", wrong, unmarked)
	trialByBox(b, v, rows, until, total)
	b.WriteString("\n")
	trialByModel(b, v, rows, until)
	return nil
}

// table writes a table whose head and rows are cells set apart by tabs.
func table(b *strings.Builder, head string, fill func(row func(cells ...string))) {
	tw := tabwriter.NewWriter(b, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, head)
	fill(func(cells ...string) { _, _ = fmt.Fprintln(tw, strings.Join(cells, "\t")) })
	_ = tw.Flush() // into b, which takes every write
}

// measured is a measure's cells: each arm, the difference and its range, a dash for a range that too few
// calls carry.
func measured(e trialEffect, show func(float64, string) string, enough bool) string {
	ranged := "-"
	if low, high := e.ends(); enough {
		ranged = show(low, "+") + " to " + show(high, "+")
	}
	return strings.Join([]string{show(e.a, ""), show(e.b, ""), show(e.diff(), "+"), ranged}, "\t")
}

// verdict judges a test that ran to its end with marks that all fit the plan and enough calls. An A/B
// passes by three marks, set in ADR 0106 before the first one ran.
func verdict(b *strings.Builder, v *poolTrial, pairs trialPairs, wrong int, enough bool) {
	yes := map[bool]string{true: "yes", false: "no"}
	answered := pairs.effect(answeredOf)
	switch {
	case v.Stopped != 0:
		b.WriteString("The test ended early, so there is no verdict. Today's order stays.\n")
	case wrong > 0:
		b.WriteString("Some rows hold a mark that the plan does not give, which is a fault in the gateway, so there is no verdict. Today's order stays.\n")
	case !enough:
		fmt.Fprintf(b, "Too little data for a verdict: it takes %d counted calls in each arm and %d pairs of blocks with calls, and %d pairs have some. Today's order stays.\n",
			trialLeastCalls, trialLeastPairs, pairs.held())
	case v.Kind == trialAA:
		var outside []string
		for _, m := range trialMeasures {
			if low, high := pairs.effect(m.of).ends(); low > 0 || high < 0 {
				outside = append(outside, m.name)
			}
		}
		if len(outside) == 0 {
			b.WriteString("The three differences lie in their ranges, as equal arms should: each range holds 0.\n")
		} else {
			fmt.Fprintf(b, "Outside its range: %s. One in 20 falls outside by chance: look for a fault, then run A against A again.\n", strings.Join(outside, ", "))
		}
		fmt.Fprintf(b, "The spread of the calls answered is %.1f points. Above 3.5 points over 3 days, 14 days of A against B cannot show a gain of 4 points: decide on the length first.\n", 100*answered.spread)
	default:
		low, _ := answered.ends()
		worth, wasted := pairs.effect(trialMeasures[1].of), pairs.effect(trialMeasures[2].of)
		one, two, three := answered.diff() >= trialGain && low > 0, worth.diff() >= 0, wasted.diff() <= 0
		fmt.Fprintf(b, "1. B answers at least %.0f points more of its calls, and the range lies above 0: %s\n"+
			"2. B's worth per call is no lower: %s\n3. B wastes no more seconds per call: %s\n", 100*trialGain, yes[one], yes[two], yes[three])
		if one && two && three {
			b.WriteString("B passes: all three hold. Read the models' shares below beside their test scores before B becomes the rule.\n")
		} else {
			b.WriteString("B does not pass: today's order stays.\n")
		}
	}
}

// fits says whether c is one of the test's own chats, with the mark the plan gives.
func (v *poolTrial) fits(c store.TrialCall, until int64) bool {
	return c.Arm != "" && c.TS < until && c.Arm == v.arm(c.TS)
}

// busiestKey is the key with the most counted calls, and its share of them.
func busiestKey(rows []store.TrialCall, v *poolTrial, until int64) (key string, share float64) {
	calls, all := map[string]int{}, 0
	for _, c := range rows {
		if v.fits(c, until) && trialCounts(c.Status) {
			calls[c.KeyID]++
			all++
		}
	}
	for _, k := range slices.Sorted(maps.Keys(calls)) {
		if calls[k] > calls[key] {
			key = k
		}
	}
	return key, float64(calls[key]) / float64(max(all, 1))
}

// armIndex is the place of an arm in a pair.
func armIndex(arm string) int {
	if arm == armB {
		return 1
	}
	return 0
}

// trialByBox prints each box and model's calls, the callers who left and the box's seconds, by arm.
func trialByBox(b *strings.Builder, v *poolTrial, rows []store.TrialCall, until int64, total [2]trialSums) {
	type tally struct {
		calls, left int
		seconds     float64
	}
	by := map[boxModel]*[2]tally{}
	for _, c := range rows {
		if !v.fits(c, until) || !trialCounts(c.Status) {
			continue
		}
		k := boxModel{c.Box, c.Model}
		if by[k] == nil {
			by[k] = &[2]tally{}
		}
		t := &by[k][armIndex(c.Arm)]
		t.calls++
		t.seconds += float64(c.BoxMS) / 1000
		if c.Status == 499 {
			t.left++
		}
	}
	b.WriteString("BOX S is the box's own seconds on its calls, from the slot on. S A CALL is those seconds for each counted call of the arm, whichever box took it.\n")
	table(b, "BOX\tMODEL\tA CALLS\tA LEFT\tA BOX S\tA S A CALL\tB CALLS\tB LEFT\tB BOX S\tB S A CALL", func(row func(...string)) {
		for _, k := range slices.SortedFunc(maps.Keys(by), func(x, y boxModel) int {
			return cmp.Or(strings.Compare(x.box, y.box), strings.Compare(x.model, y.model))
		}) {
			cells := []string{k.box, k.model}
			for i, t := range by[k] {
				cells = append(cells, strconv.Itoa(t.calls), strconv.Itoa(t.left), fmt.Sprintf("%.0f", t.seconds), fmt.Sprintf("%.2f", t.seconds/max(total[i].calls, 1)))
			}
			row(cells...)
		}
	})
}

// trialByModel prints each model's share of the answers and its median answer, by arm: the figures to
// read beside the models' known test scores.
func trialByModel(b *strings.Builder, v *poolTrial, rows []store.TrialCall, until int64) {
	type tally struct {
		answers int
		tokens  []int
	}
	by, all := map[string]*[2]tally{}, [2]int{}
	for _, c := range rows {
		if !v.fits(c, until) || !servedStatus(c.Status) {
			continue
		}
		if by[c.Model] == nil {
			by[c.Model] = &[2]tally{}
		}
		i := armIndex(c.Arm)
		t := &by[c.Model][i]
		t.answers++
		all[i]++
		if c.Tokens != nil {
			t.tokens = append(t.tokens, *c.Tokens)
		}
	}
	b.WriteString("SHARE is a model's part of the arm's answers, and TOKENS its median answer.\n")
	table(b, "MODEL\tA SHARE\tA TOKENS\tB SHARE\tB TOKENS", func(row func(...string)) {
		for _, model := range slices.Sorted(maps.Keys(by)) {
			cells := []string{model}
			for i, t := range by[model] {
				median := "-"
				if len(t.tokens) >= perfMinShare {
					slices.Sort(t.tokens)
					median = strconv.Itoa(nearestRank(t.tokens, 50))
				}
				cells = append(cells, fmt.Sprintf("%.1f%%", 100*float64(t.answers)/float64(max(all[i], 1))), median)
			}
			row(cells...)
		}
	})
}
