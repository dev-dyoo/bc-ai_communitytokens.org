package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/past5/communitytokens.org/internal/proto"
	"github.com/past5/communitytokens.org/internal/store"
)

// The waits, from the slot, that make leaving a chat with no answer abandonment (leftBlame).
const (
	healthWordLine = 15 * time.Second // for a stream
	healthWaitLine = 60 * time.Second // for an answer in one body, which shows nothing until it ends
)

type boxModel struct{ box, model string }

// healthOrderOn reads a health_order setting: on for anything but "0", unset included.
func healthOrderOn(v string) bool { return v != "0" }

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
// who switched the box off during the call and a gateway that shuts down ended it themselves. A
// paused box took no call either, and one the agent ended for a pause carries its reason: the box's
// state now would say less, since its connection may have dropped after the call.
func (p *Proxy) relayFault(ctx context.Context, box string, err error) bool {
	var ae *AgentError
	if errors.Is(err, ErrWentOffline) {
		return !p.hub.conns.shutting() && !p.hub.outOfService(context.WithoutCancel(ctx), box)
	}
	return errors.Is(err, ErrTimeout) || errors.As(err, &ae) && ae.Reason == ""
}

// advertises reports whether a card with these capabilities offers reqCap for model. A card lists
// its endpoints and its models apart, so a chat sent to the image model of a box that serves both
// is the caller's mistake: the model's name must fit the endpoint, or the endpoint must be the
// card's only one.
func advertises(caps []string, model, reqCap string) bool {
	eff := poolCapabilities(caps, []proto.Model{{Name: model}})
	if !slices.Contains(eff, reqCap) {
		return false
	}
	if reqCap == proto.CapChat {
		return !looksNonChatModel(model) && !embedModelRE.MatchString(model)
	}
	return len(eff) == 1 || capModelRE[reqCap].MatchString(model)
}

// shareOf prints k of n with its share, a dash when n is under perfMinShare.
func shareOf(k, n int) string {
	if n < perfMinShare {
		return fmt.Sprintf("%d of %d (-)", k, n)
	}
	return fmt.Sprintf("%d of %d (%d%%)", k, n, int(math.Round(100*float64(k)/float64(n))))
}

// adminBoxHealth runs admin box-health [HOURS]: per box and model over the last HOURS hours (24 by
// default), test rows left out, how the calls ended and the time to the first answer word, with the
// score the pool orders by. The score reads the whole ledger, whatever HOURS is. The figures are
// for the operator, and no public route serves them (ADR 0035).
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
	var p perfState
	if err := p.read(ctx, st, now); err != nil {
		return err
	}
	book := p.book.Load()
	shares, err := idleShares(ctx, st, book, false)
	if err != nil {
		return err
	}
	var sharesB map[workKey]float64 // under arm B of a test, while an A/B runs
	if book.trial.covers(now.Unix()) && book.trial.Kind == trialAB && !book.loadOnly {
		if sharesB, err = idleShares(ctx, st, book, true); err != nil {
			return err
		}
	}
	listed := map[boxModel]bool{}
	for _, t := range shown {
		listed[boxModel{t.Box, t.Model}] = true
	}
	for key := range book.models { // quiet for HOURS, and still scored
		if k := key.boxModel; !listed[k] {
			listed[k] = true
			shown = append(shown, store.HealthTally{Box: k.box, Model: k.model})
		}
	}
	slices.SortStableFunc(shown, func(a, b store.HealthTally) int {
		return strings.Compare(a.Box+"\x00"+a.Model, b.Box+"\x00"+b.Model)
	})

	var b strings.Builder
	fmt.Fprintf(&b, "Calls since %s (%d hours), or since the box's last box-health-reset, test boxes left out. Times run from "+
		"the call's slot on the box to the first answer word of a streamed chat.\nABANDONED is chats the caller left with no answer "+
		"after %.0f s streamed or %.0f s in one body. A dash stands for fewer than %d calls. SCORE is what the pool orders by for that WORK, on COUNTED calls\n"+
		"since the box was created or reset, whatever HOURS is. TOK/S is the engine's own token count over the answers' time. AUTO is the share of first tries\n"+
		"for auto a connected box gets while every box is idle.\n",
		since.UTC().Format("2006-01-02 15:04 UTC"), hours, healthWordLine.Seconds(), healthWaitLine.Seconds(), perfMinShare)
	if book.loadOnly {
		b.WriteString("health-order is off: the pool orders by load alone, and SCORE and AUTO say what on would do.\n")
	}
	shareHead := "AUTO"
	if sharesB != nil {
		shareHead = "AUTO\tAUTO B"
		fmt.Fprintf(&b, "A test of the pool's order runs until %s (pool-trial). In half of the ten-minute blocks an auto chat goes by another order: AUTO B is the share there, and SCORE and AUTO hold for the other half.\n", trialTime(book.trial.End))
	}
	tw := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "BOX\tMODEL\tCALLS\tFAULTS\tABANDONED\tCANCELS\tOTHER\tCHATS\tP50 MS\tP90 MS\tWORK\tSCORE\tCOUNTED\tTOK/S\t"+shareHead+"\tNOTE")
	for _, t := range shown {
		n := t.Served + t.Faults
		p50, p90 := "-", "-"
		if len(t.WordMS) >= perfMinShare {
			p50, p90 = strconv.Itoa(nearestRank(t.WordMS, 50)), strconv.Itoa(nearestRank(t.WordMS, 90))
		}
		calls := fmt.Sprintf("%d\t%s\t%s\t%d\t%d\t%d\t%s\t%s", n+t.Abandoned+t.Cancels+t.Other,
			shareOf(t.Faults, n), shareOf(t.Abandoned, n+t.Abandoned), t.Cancels, t.Other, len(t.WordMS), p50, p90)
		scored := false
		for _, work := range workNames { // the calls once, and a line for each kind of work the model has a record for
			k := workKey{boxModel{t.Box, t.Model}, work.kind}
			r, listed := book.models[k]
			score, known := book.scores[k]
			if !listed && !known {
				continue
			}
			speed, note := "-", "its card does not share it now"
			if m := p.ledger.models[k]; m != nil && m.record.tokenSeconds > 0 {
				speed = strconv.FormatFloat(float64(m.record.tokens)/m.record.tokenSeconds, 'f', 1, 64)
			}
			share := shareCell(shares, k)
			if sharesB != nil {
				share += "\t" + shareCell(sharesB, k)
			}
			if listed {
				score, note = r.score, r.note()
			}
			if scored {
				calls = strings.Repeat("-\t", 7) + "-"
			}
			scored = true
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%.1f\t%d\t%s\t%s\t%s\n", t.Box, t.Model, calls, strings.ToLower(work.name), score.value(0), score.counted, speed, share, note)
		}
		if !scored {
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t-\t-\t-\t-\t%s\t-\n", t.Box, t.Model, calls, strings.Repeat("-\t", strings.Count(shareHead, "\t"))+"-")
		}
	}
	_ = tw.Flush() // into b, which takes every write
	if _, err := io.WriteString(out, b.String()); err != nil {
		return fmt.Errorf("writing the box health failed: %w", err)
	}
	return nil
}

// shareCell prints k's share, a dash for a model that "auto" does not pick now.
func shareCell(shares map[workKey]float64, k workKey) string {
	s, ok := shares[k]
	if !ok {
		return "-"
	}
	return strconv.FormatFloat(100*s, 'f', 1, 64) + "%"
}

// idleShares is how often each connected box, on the model "auto" picks there, would be the first
// one tried for each kind of work while every box is idle. byWait gives the shares of a chat in arm B
// of a test.
func idleShares(ctx context.Context, st *store.Store, book *scoreBook, byWait bool) (map[workKey]float64, error) {
	boxes, err := st.ListBoxes(ctx)
	if err != nil {
		return nil, err
	}
	connected, err := st.ConnectedBoxes(ctx)
	if err != nil {
		return nil, err
	}
	out := map[workKey]float64{}
	for _, work := range workNames {
		var cands []unifiedCandidate
		for _, b := range boxes {
			var c proto.Card
			_ = json.Unmarshal([]byte(b.CardJSON), &c)
			caps := capabilitiesForCard(c)
			if b.Disabled || b.SwitchedOff || isTest(b.Name) || !connected[b.Name] || !slices.Contains(poolCapabilities(caps, c.Models), work.kind) {
				continue
			}
			if m := pickAutoModel(c.Models, work.kind, caps, nil); m != "" {
				cands = append(cands, unifiedCandidate{box: b.Name, model: m, snap: boxSnapshot{models: c.Models}})
			}
		}
		weigh(cands, book, work.kind, true, byWait && work.kind == proto.CapChat)
		if slices.ContainsFunc(cands, func(c unifiedCandidate) bool { return c.fits }) {
			cands = slices.DeleteFunc(cands, func(c unifiedCandidate) bool { return !c.fits })
		}
		weights, sum := drawWeights(cands), 0.0
		for _, w := range weights {
			sum += w
		}
		for i, c := range cands {
			out[workKey{boxModel{c.box, c.model}, work.kind}] += weights[i] / sum
		}
	}
	return out, nil
}
