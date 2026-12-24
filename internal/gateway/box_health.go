package gateway

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"text/tabwriter"
	"time"

	"github.com/past5/communitytokens.org/internal/proto"
	"github.com/past5/communitytokens.org/internal/store"
)

// The lines a box and model's record is held to (ADR 0054, which gives the reason for each). Past
// any one the pool tries the pair after every ordinary candidate.
const (
	healthWindow     = 24 * time.Hour   // results older than this count for nothing: the way back
	healthMinCalls   = 6                // fewer judged calls, or fewer timed chats, give no verdict
	healthFaultOneIn = 3                // more than one judged call in this many failed through the box
	healthWordLine   = 15 * time.Second // the median first answer word, from the slot, comes later than this
	healthBadOneIn   = 2                // more than one judged call in this many failed or was abandoned
	healthWaitLine   = 60 * time.Second // the wait, from the slot, that makes leaving a chat in one body abandonment; a stream's is healthWordLine
	healthEvery      = 15 * time.Second // the pool reads the record and the switch at most once in this time
)

type boxModel struct{ box, model string }

// healthState is the pool's copy of which boxes go last. One call in healthEvery reads the ledger
// for it; the calls that arrive during the read order by the copy before it.
type healthState struct {
	mu    sync.Mutex
	at    time.Time           // when the last read began; zero before the first
	last  map[boxModel]string // why each goes last; replaced whole by each read, and never changed once stored
	order poolOrder           // what that read found
	reads int                 // reads so far, for tests
}

// poolOrder says how the pool orders boxes since the last read of the record.
type poolOrder int

const (
	orderUnknown poolOrder = iota // no read has ended yet, or the last one failed
	orderHealth                   // boxes past a line go last
	orderPlain                    // admin health-order is off: every box gets normal turns
)

// goLast is the boxes and models the pool tries last, with the reason for each (pastLine). It is
// empty while admin health-order is off, and after a read that failed, which leaves the order to
// load alone; the poolOrder tells the three apart.
func (g *Gateway) goLast(ctx context.Context) (map[boxModel]string, poolOrder) {
	h, now := &g.health, g.now()
	h.mu.Lock()
	if age := now.Sub(h.at); !h.at.IsZero() && age >= 0 && age < healthEvery {
		defer h.mu.Unlock()
		return h.last, h.order
	}
	h.at = now // the calls behind this one take the copy at hand
	h.reads++
	h.mu.Unlock()

	last, order, err := readGoLast(ctx, g.st, now)
	if err != nil {
		g.hub.logf("box health: %v; the pool orders by load alone", err)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.last, h.order = last, order
	return last, order
}

func readGoLast(ctx context.Context, st *store.Store, now time.Time) (map[boxModel]string, poolOrder, error) {
	v, err := st.Setting(ctx, settingHealthOrder)
	if err != nil {
		return nil, orderUnknown, err
	}
	if !healthOrderOn(v) {
		return nil, orderPlain, nil
	}
	tallies, err := st.BoxHealth(ctx, now.Add(-healthWindow))
	if err != nil {
		return nil, orderUnknown, err
	}
	last := map[boxModel]string{}
	for _, t := range tallies {
		if why := pastLine(t); why != "" {
			last[boxModel{t.Box, t.Model}] = why
		}
	}
	return last, orderHealth, nil
}

// healthOrderOn reads a health_order setting: on for anything but "0", unset included.
func healthOrderOn(v string) bool { return v != "0" }

// pastLine says why a box and model with record t goes last, or "" when it is ordinary. Other
// cancels and the calls that say nothing about the box (store.HealthTally.Other) count on neither
// side. The fault line leaves abandoned calls out of its total, so they cannot hide a fault rate
// past it; the second line counts the two together.
func pastLine(t store.HealthTally) string {
	if n := t.Served + t.Faults; n >= healthMinCalls && t.Faults*healthFaultOneIn > n {
		return fmt.Sprintf("%d of %d calls failed through the box", t.Faults, n)
	}
	if n := t.Served + t.Faults + t.Abandoned; n >= healthMinCalls && (t.Faults+t.Abandoned)*healthBadOneIn > n {
		return fmt.Sprintf("%d failed and %d abandoned of %d calls", t.Faults, t.Abandoned, n)
	}
	if len(t.WordMS) >= healthMinCalls {
		if p50 := nearestRank(t.WordMS, 50); p50 > int(healthWordLine/time.Millisecond) {
			return fmt.Sprintf("the usual first answer word took %.1f s, past %.0f s", float64(p50)/1000, healthWordLine.Seconds())
		}
	}
	return ""
}

// blame is what a call's end says about its box, for the box's record alone.
type blame int

const (
	blameNone      blame = iota // it says nothing against the box
	blameFault                  // the call failed through the box (answerFault, relayFault)
	blameAbandoned              // the caller left a chat after a long wait with no answer (leftBlame)
)

// faultBlame is blameFault when fault is true, and otherwise blameNone.
func faultBlame(fault bool) blame {
	if fault {
		return blameFault
	}
	return blameNone
}

// relayBlame is what err, which ended req on box before an answer began, says about the box.
func (p *Proxy) relayBlame(ctx context.Context, box, model string, req proto.Frame, err error) blame {
	var left *leftError
	if errors.As(err, &left) {
		return p.leftBlame(box, model, req, left.slotAt, false)
	}
	return faultBlame(p.relayFault(ctx, box, err))
}

// leftBlame is what a caller who left req says about the box, which granted the call's slot at
// slotAt. They abandoned a chat when no answer had begun, no word and no tool call, after
// healthWordLine for a stream or healthWaitLine for an answer in one body, which shows nothing until
// it ends. Reasoning alone is no answer. A media call never counts, nor does a chat sent to a model
// that is no chat model.
func (p *Proxy) leftBlame(box, model string, req proto.Frame, slotAt time.Time, answered bool) blame {
	if answered || req.Path != pathChatCompletions || !advertises(p.hub.capabilities(box), model, proto.CapChat) {
		return blameNone
	}
	line := healthWaitLine
	if streamed(req.Body) {
		line = healthWordLine
	}
	if p.now().Sub(slotAt) < line {
		return blameNone
	}
	return blameAbandoned
}

// answerFault reports whether an answer's status is the box's failure: a 5xx, or a 404 or 405 for a
// model and endpoint it advertised. A 503 with Retry-After is a planned rest (#298), which the pool
// honours, and no failure. A 415 is no verdict on any endpoint: the caller's content can cause it,
// such as an audio file a Whisper server cannot decode or an image in a chat, and image, speech and
// video bodies reach the engine as the caller wrote them.
func (p *Proxy) answerFault(box, model, path string, status int, header map[string]string) bool {
	if status == http.StatusNotFound || status == http.StatusMethodNotAllowed {
		return advertises(p.hub.capabilities(box), model, capabilityForPath(path))
	}
	return status >= 500 && retryAfterOf(status, header) == ""
}

// relayFault reports whether err, which ended a relayed call, is the box's failure. A full box, an
// offline one and one switched off took no call; a caller who left or read too slowly, the steward
// who switched the box off during the call and a gateway that shuts down ended it themselves.
func (p *Proxy) relayFault(ctx context.Context, box string, err error) bool {
	var ae *AgentError
	if errors.Is(err, ErrWentOffline) {
		return !p.hub.conns.shutting() && !p.hub.outOfService(context.WithoutCancel(ctx), box)
	}
	return errors.Is(err, ErrTimeout) || errors.As(err, &ae)
}

// advertises reports whether a card with these capabilities offers reqCap for model. A card lists
// its endpoints and its models apart, so a chat sent to the image model of a box that serves both
// is the caller's mistake: the model's name must fit the endpoint, or the endpoint must be the
// card's only one.
func advertises(caps []string, model, reqCap string) bool {
	eff := effectiveCapabilities(caps)
	if !slices.Contains(eff, reqCap) {
		return false
	}
	if reqCap == proto.CapChat {
		return !looksNonChatModel(model) && !embedModelRE.MatchString(model)
	}
	return len(eff) == 1 || capModelRE[reqCap].MatchString(model)
}

// shareOf prints k of n with its share, a dash when n is under healthMinCalls.
func shareOf(k, n int) string {
	if n < healthMinCalls {
		return fmt.Sprintf("%d of %d (-)", k, n)
	}
	return fmt.Sprintf("%d of %d (%d%%)", k, n, int(math.Round(100*float64(k)/float64(n))))
}

// adminBoxHealth runs admin box-health [HOURS]: per box and model over the last HOURS hours (24 by
// default), test rows left out, how the calls ended, the time to the first answer word, and why the
// pool tries the box last. The reason comes from the pool's own window, healthWindow, whatever
// HOURS is. The figures are for the operator, and no public route serves them (ADR 0035).
func adminBoxHealth(ctx context.Context, st *store.Store, rest []string, out io.Writer, now time.Time) error {
	hours, err := hoursArg("box-health", rest)
	if err != nil {
		return err
	}
	since := now.Add(-time.Duration(hours) * time.Hour)
	shown, err := st.BoxHealth(ctx, since)
	if err != nil {
		return err
	}
	judged, err := st.BoxHealth(ctx, now.Add(-healthWindow))
	if err != nil {
		return err
	}
	v, err := st.Setting(ctx, settingHealthOrder)
	if err != nil {
		return err
	}
	listed := map[boxModel]bool{}
	for _, t := range shown {
		listed[boxModel{t.Box, t.Model}] = true
	}
	why := map[boxModel]string{}
	for _, t := range judged {
		k := boxModel{t.Box, t.Model}
		if why[k] = pastLine(t); why[k] != "" && !listed[k] { // quiet for HOURS and still last
			shown = append(shown, store.HealthTally{Box: t.Box, Model: t.Model})
		}
	}
	slices.SortStableFunc(shown, func(a, b store.HealthTally) int {
		return strings.Compare(a.Box+"\x00"+a.Model, b.Box+"\x00"+b.Model)
	})

	var b strings.Builder
	fmt.Fprintf(&b, "Calls since %s (%d hours), or since the box's last box-health-reset, test boxes left out. Times run from "+
		"the call's slot on the box to the first answer word of a streamed chat.\nABANDONED is chats the caller left with no answer "+
		"after %.0f s streamed or %.0f s in one body. A dash stands for fewer than %d calls. GOES LAST reads the last %.0f hours.\n",
		since.UTC().Format("2006-01-02 15:04 UTC"), hours, healthWordLine.Seconds(), healthWaitLine.Seconds(), healthMinCalls, healthWindow.Hours())
	if !healthOrderOn(v) {
		b.WriteString("health-order is off: the pool gives every box normal turns, and GOES LAST says what on would do.\n")
	}
	tw := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "BOX\tMODEL\tCALLS\tFAULTS\tABANDONED\tCANCELS\tOTHER\tCHATS\tP50 MS\tP90 MS\tGOES LAST")
	for _, t := range shown {
		n := t.Served + t.Faults
		p50, p90, reason := "-", "-", why[boxModel{t.Box, t.Model}]
		if len(t.WordMS) >= healthMinCalls {
			p50, p90 = strconv.Itoa(nearestRank(t.WordMS, 50)), strconv.Itoa(nearestRank(t.WordMS, 90))
		}
		if reason == "" {
			reason = "-"
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%d\t%s\t%s\t%d\t%d\t%d\t%s\t%s\t%s\n", t.Box, t.Model, n+t.Abandoned+t.Cancels+t.Other,
			shareOf(t.Faults, n), shareOf(t.Abandoned, n+t.Abandoned), t.Cancels, t.Other, len(t.WordMS), p50, p90, reason)
	}
	_ = tw.Flush() // into b, which takes every write
	if _, err := io.WriteString(out, b.String()); err != nil {
		return fmt.Errorf("writing the box health failed: %w", err)
	}
	return nil
}
