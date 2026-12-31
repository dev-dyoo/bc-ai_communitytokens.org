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
	"math"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/past5/communitytokens.org/internal/store"
)

// maxTrialDays is the longest test admin pool-trial start takes.
const maxTrialDays = 60

var errTrialUsage = errors.New("pool-trial takes start aa|ab DAYS, stop [WHY], status or report [last]\n" + AdminUsage)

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

// length is the planned days in words.
func (v *poolTrial) length() string {
	if v.days() == 1 {
		return "1 day"
	}
	return fmt.Sprintf("%.0f days", v.days())
}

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
	case len(rest) > 1 && rest[0] == "stop" && strings.HasPrefix(rest[1], "-"):
		return errTrialUsage // --help is a slip, and a stopped test cannot go on
	case len(rest) > 0 && rest[0] == "stop":
		err = stopTrial(ctx, st, held, strings.Join(rest[1:], " "), &b, now)
	case len(rest) == 1 && rest[0] == "status":
		err = trialStatus(ctx, st, held, &b, now)
	case len(rest) == 1 && rest[0] == "report":
		err = trialReport(ctx, st, held, &b, now)
	case len(rest) == 2 && rest[0] == "report" && rest[1] == "last":
		if held == nil || held.Last == nil {
			return errors.New("there is no test before this one")
		}
		err = trialReport(ctx, st, held.Last, &b, now)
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
	v := &poolTrial{Kind: kind}
	if held != nil {
		switch ready := held.ready(); {
		case now.Unix() < held.until():
			return fmt.Errorf("a test, %s, runs until %s: pool-trial stop ends it", held.arms(), trialTime(held.End))
		case !held.began():
			v.Last = held.Last
		case now.Before(ready):
			return fmt.Errorf("the last test's last calls are still coming in: start again from %s, and read pool-trial report first", trialTime(ready.Unix()))
		default:
			last := *held
			last.Last = nil
			v.Last = &last
		}
	}
	if kind == trialAB {
		if v.Proved, err = provedBy(ctx, st, held); err != nil {
			return err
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
	fmt.Fprintf(b, "%s begins %s, in %d minutes, and ends %s. pool-trial status shows how far it is, and pool-trial stop ends it.\n",
		v.arms(), trialTime(v.Start), (v.Start-now.Unix()+59)/60, trialTime(v.End))
	if v.Last != nil {
		b.WriteString("The test before it stays readable: pool-trial report last.\n")
	}
	return nil
}

// ready is when a test that has ended can be judged.
func (v *poolTrial) ready() time.Time { return time.Unix(v.until(), 0).Add(trialSettle) }

// provedBy is the end of the A/A that lets an A/B start: held itself when it ran to its end and its report
// finds it sound, or the one that held, an A/B, rests on.
func provedBy(ctx context.Context, st *store.Store, held *poolTrial) (int64, error) {
	switch {
	case held != nil && held.Kind == trialAB:
		return held.Proved, nil
	case held == nil || held.Stopped != 0:
		return 0, errors.New("first run A against A to its end, which tests the test itself: pool-trial start aa 3")
	}
	r, err := trialResultOf(ctx, st, held)
	if err != nil {
		return 0, err
	}
	why := r.flaw()
	if out := r.outside(); why == "" && len(out) > 0 {
		why = "Outside its range: " + strings.Join(out, ", ")
	}
	if why != "" {
		return 0, fmt.Errorf("the A against A before it does not show that the test is sound. %s. Read pool-trial report, look for a fault, and run it again: pool-trial start aa 3", why)
	}
	return held.End, nil
}

// trialResultOf reads and sums up a test that has ended.
func trialResultOf(ctx context.Context, st *store.Store, v *poolTrial) (trialResult, error) {
	rows, err := trialRows(ctx, st, v, v.until())
	if err != nil {
		return trialResult{}, err
	}
	boxes, err := st.ListBoxes(ctx)
	if err != nil {
		return trialResult{}, err
	}
	return v.result(rows, v.until(), trialWorth(boxes)), nil
}

// outside names the measures whose range leaves out 0.
func (r trialResult) outside() (names []string) {
	for _, m := range trialMeasures {
		if low, high := r.all.effect(m.of).ends(); low > 0 || high < 0 {
			names = append(names, m.name)
		}
	}
	return names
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
		return "The safety stop ended it on " + trialTime(v.Stopped) + ": " + v.Why + "."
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
	goes := "The pool goes by today's order."
	if !healthOrderOn(order) {
		goes = "health-order is off, so the pool goes by load alone."
	}
	if v == nil {
		b.WriteString("The pool has run no test. " + goes + "\n")
		return nil
	}
	at := now.Unix()
	switch {
	case !v.began():
		fmt.Fprintf(b, "%s was stopped before it began. %s\n", v.arms(), goes)
		return nil
	case at >= v.until():
		fmt.Fprintf(b, "%s, begun %s, is over. %s %s\n", v.arms(), trialTime(v.Start), v.ended(), goes)
	case at < v.Start:
		fmt.Fprintf(b, "%s begins %s and ends %s.\n", v.arms(), trialTime(v.Start), trialTime(v.End))
	default:
		fmt.Fprintf(b, "%s runs, day %.1f of %.0f, until %s. The safety stop, which ends a test whose arm B answers clearly fewer calls, has not acted.\n",
			v.arms(), float64(at-v.Start)/86400, v.days(), trialTime(v.End))
		if !healthOrderOn(order) {
			b.WriteString("health-order is off: the pool goes by load alone, and no call belongs to the test.\n")
		}
	}
	until := min(at, v.until())
	rows, err := trialRows(ctx, st, v, until)
	if err != nil {
		return err
	}
	t := v.result(rows, until, noWorth).all.total()
	fmt.Fprintf(b, "Counted so far: %.0f calls in A, %.0f in B.\n", t[0].calls, t[1].calls)
	return nil
}

// trialMeasures are what the report compares, each for one call.
var trialMeasures = []struct {
	name string
	unit string // of a difference
	of   func(trialSums) float64
	show func(v float64, sign string) string // sign is "+" for a difference
}{
	{"calls answered", " points", answeredOf, func(v float64, sign string) string {
		if sign == "" {
			return fmt.Sprintf("%.1f%%", 100*v)
		}
		return points(v)
	}},
	{"worth per call", "", func(s trialSums) float64 { return s.worth }, func(v float64, sign string) string {
		return fmt.Sprintf("%"+sign+".1f", 100*v)
	}},
	{"wasted s per call", "", func(s trialSums) float64 { return s.wasted }, func(v float64, sign string) string {
		return fmt.Sprintf("%"+sign+".2f", v)
	}},
}

// trialReport prints the result of the last test, once its last calls have ended.
func trialReport(ctx context.Context, st *store.Store, v *poolTrial, b *strings.Builder, now time.Time) error {
	if v == nil {
		return errors.New("the pool has run no test")
	}
	if !v.began() {
		return errors.New("the last test was stopped before it began")
	}
	if ready := v.ready(); now.Before(ready) {
		return fmt.Errorf("report waits until %s, when the test and its last calls have ended; pool-trial status shows how far it is", trialTime(ready.Unix()))
	}
	r, err := trialResultOf(ctx, st, v)
	if err != nil {
		return err
	}
	total := r.all.total()
	fmt.Fprintf(b, "%s, %s, from %s. %s\n"+
		"Counted: %.0f calls in A and %.0f in B, each once, by how it ended for the caller.\n\n",
		v.arms(), v.length(), trialTime(v.Start), v.ended(), total[0].calls, total[1].calls)
	trialEnds(b, r, total)
	fmt.Fprintf(b, "Failed tries that another box took over: %d in A and %d in B. Their callers lost some time, and the calls count above by how they ended.\n\n", r.tries[0], r.tries[1])

	b.WriteString("WORTH is 100 for an answer of a model from about 30B up, less for a smaller one, and 0 for no answer. WASTED is a box's seconds on calls that ended with no answer.\n")
	enough := r.all.enough()
	table(b, "MEASURE\tA\tB\tB MINUS A\t95% RANGE", func(row func(...string)) {
		for _, m := range trialMeasures {
			row(m.name, measured(r.all.effect(m.of), m.show, m.unit, enough))
		}
		cells := "-\t-\t-\t-"
		if sway := r.withoutSway(v, 1).pairs; sway.enough() {
			cells = measured(sway.effect(answeredOf), trialMeasures[0].show, trialMeasures[0].unit, true)
		}
		row("answered, without the key that helps B most", cells)
	})
	fmt.Fprintf(b, "The busiest key made %.0f%% of the counted calls.\n\n", 100*r.withoutBusiest(v).share)
	verdict(b, v, r)

	unlabelled := 0
	for _, c := range r.rows {
		if c.Arm == "" {
			unlabelled++
		}
	}
	fmt.Fprintf(b, "\nrows whose label differs from the plan: %d\nchats with no label: %d\n"+
		"A row's label is a or b. A chat that names a model or goes to a box's own address has none. An \"auto\" chat has none from a restart to the gateway's first read, or while health-order is off.\n\n", r.wrong, unlabelled)
	trialByBox(b, r.calls, total)
	b.WriteString("\n")
	trialByModel(b, r.calls)
	return nil
}

// trialEnds prints how the calls of each arm ended.
func trialEnds(b *strings.Builder, r trialResult, total [2]trialSums) {
	names := []string{"answered", "caller gave up (499)", "queue full (429)", "failed (5xx)", "refused (other 4xx)"}
	ends := make([][2]int, len(names))
	for _, c := range r.calls {
		at := 4
		switch {
		case servedStatus(c.Status):
			at = 0
		case c.Status == 499:
			at = 1
		case c.Status == 429:
			at = 2
		case c.Status >= 500:
			at = 3
		}
		ends[at][armIndex(c.Arm)]++
	}
	table(b, "HOW THE CALLS ENDED\tA\tB", func(row func(...string)) {
		for i, name := range names {
			cells := []string{name}
			for arm, n := range ends[i] {
				cells = append(cells, fmt.Sprintf("%d (%.1f%%)", n, 100*float64(n)/max(total[arm].calls, 1)))
			}
			row(cells...)
		}
	})
}

// table writes a table whose head and rows are cells set apart by tabs.
func table(b *strings.Builder, head string, fill func(row func(cells ...string))) {
	tw := tabwriter.NewWriter(b, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, head)
	fill(func(cells ...string) { _, _ = fmt.Fprintln(tw, strings.Join(cells, "\t")) })
	_ = tw.Flush() // into b, which takes every write
}

// measured is a measure's cells: each arm, the difference with its unit, and its range, a dash for a range
// that too few calls carry.
func measured(e trialEffect, show func(float64, string) string, unit string, enough bool) string {
	ranged := "-"
	if low, high := e.ends(); enough {
		ranged = show(low, "+") + " to " + show(high, "+")
	}
	return strings.Join([]string{show(e.a, ""), show(e.b, ""), show(e.diff(), "+") + unit, ranged}, "\t")
}

// verdict judges a test that ran to its end with its labels right and enough calls. An A/B passes by four
// marks, set in ADR 0106 before the first one ran.
func verdict(b *strings.Builder, v *poolTrial, r trialResult) {
	answered := r.all.effect(answeredOf)
	switch flaw := r.flaw(); {
	case v.Stopped != 0:
		b.WriteString("The test ended early, so there is no verdict. Today's order stays.\n")
	case flaw != "":
		b.WriteString(flaw + ", so there is no verdict. Today's order stays.\n")
	case v.Kind == trialAA:
		if out := r.outside(); len(out) == 0 {
			b.WriteString("The three differences lie in their ranges, as equal arms should: each range holds 0.\n")
		} else {
			fmt.Fprintf(b, "Outside its range: %s. With equal arms about 1 test in 13 shows one of the three by chance. Look for a fault, then run A against A again: an A against B waits for a sound one.\n", strings.Join(out, ", "))
		}
		fmt.Fprintf(b, "The spread of the calls answered is %.1f points over %s, which makes about %.1f over 14. Above 1.6 over 14 days, A against B is likely to miss a gain of 4 points: decide on the length first.\n",
			100*answered.spread, v.length(), 100*answered.spread*math.Sqrt(v.days()/14))
		if !r.withoutBusiest(v).pairs.enough() {
			fmt.Fprintf(b, "Without the busiest key there are too few calls to judge. B passes only if the other keys bring %d calls in each arm and %d pairs of blocks with calls.\n", trialLeastCalls, trialLeastPairs)
		}
	default:
		yes := map[bool]string{true: "yes", false: "no"}
		low, _ := answered.ends()
		one := answered.diff() >= trialGain && low > 0
		two, three := r.all.effect(trialMeasures[1].of).diff() >= 0, r.all.effect(trialMeasures[2].of).diff() <= 0
		sway := r.withoutSway(v, 1).pairs
		tell := r.withoutBusiest(v).pairs.enough() && sway.enough()
		four, others := tell && sway.effect(answeredOf).diff() >= trialGain, "too few calls to tell"
		if tell {
			others = yes[four]
		}
		fmt.Fprintf(b, "1. B answers at least %.0f points more of its calls, and the range lies above 0: %s\n"+
			"2. B's worth per call is no lower: %s\n3. B wastes no more seconds per call: %s\n"+
			"4. Without any one key, B still answers at least %.0f points more: %s\n", 100*trialGain, yes[one], yes[two], yes[three], 100*trialGain, others)
		if one && two && three && four {
			b.WriteString("B passes: all four hold. Read the models' shares below beside their test scores before B becomes the rule.\n")
		} else {
			b.WriteString("B does not pass: today's order stays.\n")
		}
	}
}

// trialByBox prints each box and model's calls, the callers who left and the box's seconds, by arm.
func trialByBox(b *strings.Builder, calls []store.TrialCall, total [2]trialSums) {
	type tally struct {
		calls, left int
		seconds     float64
	}
	by := map[boxModel]*[2]tally{}
	for _, c := range calls {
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
	b.WriteString("BOX S is the box's own seconds on its calls, from the slot on. S A CALL is those seconds for each call of the arm, whichever box took it.\n")
	table(b, "BOX\tMODEL\tA CALLS\tA GAVE UP\tA BOX S\tA S A CALL\tB CALLS\tB GAVE UP\tB BOX S\tB S A CALL", func(row func(...string)) {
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
func trialByModel(b *strings.Builder, calls []store.TrialCall) {
	type tally struct {
		answers int
		tokens  []int
	}
	by, all := map[string]*[2]tally{}, [2]int{}
	for _, c := range calls {
		if !servedStatus(c.Status) {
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
