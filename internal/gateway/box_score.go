package gateway

import (
	"cmp"
	"context"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/past5/communitytokens.org/internal/proto"
	"github.com/past5/communitytokens.org/internal/recommend"
	"github.com/past5/communitytokens.org/internal/store"
)

// The performance score of a box and model (ADR 0058, which gives the reason for each figure). The
// pool draws its order from it, and the owner's page and the operator's commands show it.
const (
	scorePrior     = 5.0            // made-up calls a record starts with, served in the kind's half-marks time
	scorePriorGood = 4.5            // of which served
	scoreHalfLife  = 48 * time.Hour // the time in which a call's part in the record halves
	scoreFade      = 1 - 1.0/50     // what each counted call leaves of the record before it
	scorePower     = 3              // a box's weight in the draw is its score to this power
	scoreTrails    = 0.01           // a free box under this part of the best free weight follows the others
	scoreEvery     = 15 * time.Second

	sizeFull    = 90.0 // the size part that leaves a chat score as it is
	sizeUnknown = 70.0 // the part of a model whose size its card, its name and the catalog do not give
	sizeLeast   = 10.0
)

// job is one kind of work's standard job: a call with size units in it, with start units of overhead
// added to every call. half is the seconds for a standard job that earn half marks.
type job struct{ start, size, half float64 }

// Video has no size: its calls return before the work is done, so it is scored on the share of
// calls served alone.
var jobs = map[string]job{
	proto.CapChat:           {start: 150, size: 300, half: 10}, // answer tokens
	proto.CapImages:         {size: 1, half: 60},               // images
	proto.CapSpeech:         {size: 300, half: 3},              // characters
	proto.CapTranscriptions: {start: 10, size: 10, half: 5},    // seconds of audio
	proto.CapVideos:         {half: 60},
}

// speechCharsPerSecond turns an audio answer metered in seconds into the characters it speaks.
const speechCharsPerSecond = 15

var mediaCaps = map[string]string{store.MediaKindImage: proto.CapImages, store.MediaKindSpeech: proto.CapSpeech,
	store.MediaKindTranscription: proto.CapTranscriptions, store.MediaKindVideo: proto.CapVideos}

// workKey names a record: a box and model does each kind of work with a record of its own.
type workKey struct {
	boxModel
	kind string
}

// kindOf is the kind of work c asked for. An older row does not say, and goes by its media kind, then
// by its model's name.
func kindOf(c store.PerfCall) string {
	return cmp.Or(c.Work, mediaCaps[c.MediaKind], kindOfModel(c.Model), proto.CapChat)
}

// kindOfModel is the kind of work a model's name shows, "" for an embedding or reranking model.
func kindOfModel(name string) string {
	for _, kind := range []string{proto.CapTranscriptions, proto.CapSpeech, proto.CapImages, proto.CapVideos} {
		if capModelRE[kind].MatchString(name) {
			return kind
		}
	}
	if embedModelRE.MatchString(name) {
		return ""
	}
	return proto.CapChat
}

// scoreRecord is the running evidence on one box, model and kind of work, faded to the moment at. The counts
// under it do not fade; a reset clears both.
type scoreRecord struct {
	at        int64   // Unix ms
	work      float64 // standard jobs served
	took      float64 // seconds they took
	wrote     float64 // answer tokens of the chats whose writing was timed
	writing   float64 // seconds they were written in
	lost      float64 // seconds callers waited on chats they abandoned
	good, bad float64 // calls served, and calls failed

	served       int
	failed       int
	abandoned    int
	waited       float64 // seconds callers waited on the abandoned chats
	tokens       int64   // answer tokens, and the seconds they took, for tokens a second
	tokenSeconds float64
	timed        int // served calls whose size the ledger holds
	written      int // chats whose writing was timed
}

func fadeOver(ms int64) float64 {
	return math.Exp2(-float64(ms) / float64(scoreHalfLife/time.Millisecond))
}

// add counts call c. What c adds, by ADR 0058's table: a served call its work and its time, an
// abandoned chat the wait, a failure one failure.
func (r *scoreRecord) add(c store.PerfCall) {
	secs := float64(c.SpentMS) / 1000
	part := scoreRecord{}
	switch c.Outcome {
	case store.OutcomeServed:
		part.good = 1
		r.served++
		if work, ok := workOf(c); ok {
			part.work, part.took = work, secs
			r.timed++
		}
		if c.Tokens != nil && c.MediaKind == "" {
			r.tokens += int64(*c.Tokens)
			r.tokenSeconds += secs
			if ms := writingMS(c); ms > 0 {
				part.wrote, part.writing = float64(*c.Tokens), float64(ms)/1000
				r.written++
			}
		}
	case store.OutcomeFault:
		part.bad = 1
		r.failed++
	default: // abandoned, or an older cancel after as long a wait
		if kindOfModel(c.Model) != proto.CapChat {
			return
		}
		part.lost = secs
		r.abandoned++
		r.waited += secs
	}
	keep, count := scoreFade, 1.0
	if c.EndMS >= r.at {
		keep *= fadeOver(c.EndMS - r.at)
		r.at = c.EndMS
	} else { // it ended before a call already counted: it has faded since
		count = fadeOver(r.at - c.EndMS)
	}
	r.work = r.work*keep + part.work*count
	r.took = r.took*keep + part.took*count
	r.lost = r.lost*keep + part.lost*count
	r.good = r.good*keep + part.good*count
	r.bad = r.bad*keep + part.bad*count
	// Calls that tell no speed leave the evidence on it as it is, so one odd answer after many short
	// ones weighs what one answer should.
	if part.writing == 0 {
		keep /= scoreFade
	}
	r.wrote = r.wrote*keep + part.wrote*count
	r.writing = r.writing*keep + part.writing*count
}

// measured is the seconds the box took for a standard job, by its own calls alone. ok is false for
// fewer than perfMinShare timed ones. The fade weighs both sums alike, so a quiet box's time stays.
func (r *scoreRecord) measured() (seconds float64, ok bool) {
	return r.took / r.work, r.timed >= perfMinShare
}

const (
	leastWritingMS = 1000 // the least time of writing that tells a speed
	leastWritten   = 128  // and the least answer tokens: of shorter answers, a fast box passes that time with its stalled ones alone
	longAnswer     = 2000 // the answer tokens from which the whole call's time stands in for the writing
)

// writingMS is the time the box took to write served chat c's answer, 0 when the ledger cannot say. A
// chat in one body, or one of tool calls alone, shows no first word, so its time holds the prompt
// too: it counts when its answer is long enough to outweigh that.
func writingMS(c store.PerfCall) int {
	switch {
	case c.WriteMS >= leastWritingMS && *c.Tokens >= leastWritten:
		return c.WriteMS
	case *c.Tokens >= longAnswer:
		return c.SpentMS
	}
	return 0
}

// speed is the answer tokens a second the box writes, once a chat's first word is out. It is 0
// before perfMinShare chats have shown it, and again when they are so old that the fade has worn both
// sums down to rounding errors.
func (r *scoreRecord) speed() float64 {
	if r.written < perfMinShare || r.writing < 1e-100 {
		return 0
	}
	return r.wrote / r.writing
}

// workOf is a served call's work in standard jobs. ok is false when the ledger holds no size for it.
func workOf(c store.PerfCall) (work float64, ok bool) {
	kind, size := mediaCaps[c.MediaKind], 0.0
	switch {
	case c.MediaKind == "" && c.Tokens != nil:
		kind, size = proto.CapChat, float64(*c.Tokens)
	case kind == "" || kind == proto.CapVideos || c.MediaQty == nil:
		return 0, false
	default:
		size = *c.MediaQty
		if kind == proto.CapSpeech && c.MediaUnit == store.MediaUnitSecond {
			size *= speechCharsPerSecond
		}
	}
	j := jobs[kind]
	return (j.start + size) / (j.start + j.size), true
}

// waitLeast is the seconds from which a caller who left counts on a waitClock. Under it a cheap call
// could wipe a good record.
const waitLeast = 8

// waitClock is arm B's evidence on one box and model in a test of the pool's order (ADR 0106): how long
// its "auto" chats take for a whole answer, with the callers who gave up counted in. It fades as a
// scoreRecord does, and stands beside it, so today's scores stay as they are.
type waitClock struct {
	created int64 // the box's, so a name's next holder starts afresh
	since   int64 // the box-health-reset it starts after, in Unix seconds; 0 for none
	at      int64 // Unix ms
	took    float64
	answers float64
}

// add counts call c: an answer adds one and its seconds from the slot, and a caller who left with no word
// after waitLeast adds the seconds alone. Any other call adds nothing.
func (w *waitClock) add(c store.PerfCall) {
	secs, answer := float64(c.SpentMS)/1000, 0.0
	switch {
	case !c.Slot: // it waited in a queue, and SpentMS is the whole call
		return
	case c.Outcome == store.OutcomeServed:
		answer = 1
	case (c.Outcome == store.OutcomeAbandoned || c.Outcome == store.OutcomeCancel) && secs >= waitLeast:
	default:
		return
	}
	keep, count := scoreFade, 1.0
	if c.EndMS >= w.at {
		keep *= fadeOver(c.EndMS - w.at)
		w.at = c.EndMS
	} else {
		count = fadeOver(w.at - c.EndMS)
	}
	w.took = w.took*keep + secs*count
	w.answers = w.answers*keep + answer*count
}

// seconds is what a caller waits for an answer at now, with the prior's: 10 for a clock that heard
// nothing.
func (w *waitClock) seconds(now time.Time) float64 {
	f := 1.0
	if ms := now.UnixMilli(); ms > w.at {
		f = fadeOver(ms - w.at)
	}
	return (scorePrior*jobs[proto.CapChat].half + w.took*f) / (scorePrior + w.answers*f)
}

// boxScore is one box and model's score at the moment of a read. It never changes once made.
type boxScore struct {
	kind        string
	reliability float64 // the share of calls served, with the prior's
	standard    float64 // seconds for a standard job, with the prior's
	served      bool    // it has served a call since its record began
	counted     int     // calls the record rests on
	speed       float64 // answer tokens a second (scoreRecord.speed)
}

// scoreOf is r's score at now, as kind work.
func (r *scoreRecord) scoreOf(kind string, now time.Time) boxScore {
	f := 1.0
	if ms := now.UnixMilli(); ms > r.at {
		f = fadeOver(ms - r.at)
	}
	return boxScore{kind: kind, served: r.served > 0, counted: r.served + r.failed + r.abandoned, speed: r.speed(),
		reliability: (scorePriorGood + r.good*f) / (scorePrior + (r.good+r.bad)*f),
		standard:    (scorePrior*jobs[kind].half + (r.took+r.lost)*f) / (scorePrior + r.work*f)}
}

// value is the score, 0 to 100, for a box with load calls running or waiting for each of its slots.
func (s boxScore) value(load float64) float64 {
	half := jobs[s.kind].half
	return 100 * s.reliability * half / (half + s.standard*(1+load))
}

// newScore is the score of a box and model with no record: 45.
func newScore(kind string) boxScore { return (&scoreRecord{}).scoreOf(kind, time.Time{}) }

// scoreBook is what one read of the ledger found, for every box, model and kind of work. The pool reads it with no
// lock and no store call, and it never changes once stored.
type scoreBook struct {
	at       time.Time
	loadOnly bool // admin health-order is off: the pool orders by load alone
	scores   map[workKey]boxScore
	lists    map[string][]rankedModel // by kind of work, the models that rank, best first
	models   map[workKey]rankedModel  // every enabled box's shared models outside the tests
	awards   map[string]perfAwards    // by box, when it met the rules of the performance badges
	trial    *poolTrial               // the test of the pool's order the setting holds, nil for none (pool_trial.go)
	waits    map[boxModel]float64     // arm B's seconds for an answer to an "auto" chat (waitClock)
}

// of is the score of a box and model for kind, the starting one when no read has met it. A nil book
// is the one before the first read.
func (b *scoreBook) of(box, model, kind string) boxScore {
	if b != nil {
		if s, ok := b.scores[workKey{boxModel{box, model}, kind}]; ok {
			return s
		}
	}
	return newScore(kind)
}

// wait is arm B's seconds for a box and model's answer, the starting ones when its clock heard nothing.
func (b *scoreBook) wait(box, model string) float64 {
	if b != nil {
		if s, ok := b.waits[boxModel{box, model}]; ok {
			return s
		}
	}
	return (&waitClock{}).seconds(time.Time{})
}

// sizeInName finds a model's size in its name: 7b in qwen2.5:7b, 35b in qwen4-35b-a3b, e4b in
// gemma-4-e4b-it, 8x7b.
var sizeInName = regexp.MustCompile(`(?i)(?:^|[^a-z0-9.])(?:e|([0-9]+)x)?([0-9]+(?:\.[0-9]+)?)([bm])(?:$|[^a-z0-9])`)

// sizeByName is the parameters of the model catalog's chat models, by each name it lists for one, in
// the form of plainName.
var sizeByName = sync.OnceValue(func() map[string]float64 {
	out := map[string]float64{}
	cat, err := recommend.DefaultCatalog()
	if err != nil {
		return out // the catalog is compiled in, and its own tests read it
	}
	for _, m := range cat.Models {
		if !slices.Contains(m.Modalities, proto.CapChat) || m.ParamsTotalB <= 0 {
			continue
		}
		for _, name := range m.AAMatchNames {
			out[plainName(name)] = m.ParamsTotalB * 1e9
		}
	}
	return out
})

// plainName is a model's name in small letters and digits alone, with no publisher ahead of it and no
// "latest" tag: museglimmer15 for meta/Muse-Glimmer-1.5.
func plainName(name string) string {
	name = strings.ToLower(name[strings.LastIndex(name, "/")+1:])
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return r
		}
		return -1
	}, strings.TrimSuffix(name, ":latest"))
}

// parametersOf is a model's number of parameters: from the card, then from the name, then from the
// catalog when it lists that exact name. ok is false when none gives it.
func parametersOf(m proto.Model) (n float64, ok bool) {
	if n, ok = parameterCount(m.Parameters); ok {
		return n, true
	}
	if s := sizeInName.FindStringSubmatch(m.Name); s != nil {
		if n, ok = parameterCount(s[2] + s[3]); ok {
			if times, err := strconv.ParseFloat(s[1], 64); err == nil && times > 0 {
				n *= times
			}
			return n, true
		}
	}
	n, ok = sizeByName()[plainName(m.Name)]
	return n, ok
}

// sizePart is what a chat model's size is worth in "auto": 39 + 10.4 x log2 of its billions of
// parameters, from sizeLeast to sizeFull.
func sizePart(m proto.Model) float64 {
	n, ok := parametersOf(m)
	if !ok {
		return sizeUnknown
	}
	return min(max(39+10.4*math.Log2(n/1e9), sizeLeast), sizeFull)
}

// poolCapabilities is the kinds of work the pool sends a box: those its card lists. A card that
// lists none is an older agent's, and counts as chat when a model on it has a chat model's name.
func poolCapabilities(caps []string, models []proto.Model) []string {
	if norm := proto.NormalizeCapabilities(caps); len(norm) > 0 {
		return norm
	}
	if slices.ContainsFunc(models, func(m proto.Model) bool { return m.Name != "" && kindOfModel(m.Name) == proto.CapChat }) {
		return []string{proto.CapChat}
	}
	return nil
}

// orderPool puts a call's candidates in the order the pool tries them, those that rest in a cooldown
// apart. A box whose model fits an "auto" media call goes first. Then come the boxes with a free
// slot, in an order drawn at random where a box's weight is its score to scorePower, its load
// counted in. A free box whose weight is under scoreTrails of the best one's takes no part in that
// draw and follows, so it gets a call when the better ones are full or fail. Full boxes come last,
// best score first, and that is also the order a call queues in (queueRank). For "auto" chat the score counts the model's
// size. byWait is arm B of a test (trialArm), whose score takes its seconds from the waitClock. While
// admin health-order is off, load alone orders them.
func (g *Gateway) orderPool(cands []unifiedCandidate, reqCap, reqModel string, hasImages, byWait bool) (healthy, cooled []unifiedCandidate) {
	auto := reqModel == unifiedModelAuto
	book := g.performance.book.Load()
	loadOnly := book != nil && book.loadOnly
	if loadOnly {
		cands = g.orderByLoad(cands, reqCap, auto)
	}
	weigh(cands, book, reqCap, auto, byWait)
	now := g.proxy.now()
	for _, c := range cands {
		if g.replicaHealth.inCooldown(c.box, c.model, reqCap, hasImages, now) {
			cooled = append(cooled, c)
		} else {
			healthy = append(healthy, c)
		}
	}
	if !loadOnly {
		g.drawOrder(healthy)
		g.drawOrder(cooled)
	}
	return healthy, cooled
}

// weigh gives each candidate for a kind of work its score with its load counted in, and says
// whether it has a free slot and, for an "auto" media call, whether its model fits. byWait puts arm
// B's seconds for an answer in the score.
func weigh(cands []unifiedCandidate, book *scoreBook, reqCap string, auto, byWait bool) {
	for i := range cands {
		c := &cands[i]
		slots := max(c.snap.slots, 1)
		c.fits = !auto || capModelRE[reqCap] == nil || capModelRE[reqCap].MatchString(c.model)
		c.free = c.snap.running < slots && c.snap.queue == 0
		s := book.of(c.box, c.model, reqCap)
		if byWait {
			s.standard = book.wait(c.box, c.model)
		}
		c.score = s.value(float64(c.snap.running+c.snap.queue) / float64(slots))
		c.alone = c.score
		if auto && reqCap == proto.CapChat {
			at := slices.IndexFunc(c.snap.models, func(m proto.Model) bool { return m.Name == c.model })
			c.score *= sizePart(c.snap.models[at]) / sizeFull
		}
	}
}

// drawWeights is each free candidate's weight in the draw, 0 for a full one and for one under
// scoreTrails of the best, which it marks. That line leaves the model's size out, so a box falls out
// of the draw for how it does alone. Those whose model fits are weighed among themselves, since they
// all come first.
func drawWeights(cands []unifiedCandidate) []float64 {
	best := map[bool]float64{}
	out := make([]float64, len(cands))
	for i, c := range cands {
		if c.free {
			out[i] = math.Pow(c.score, scorePower)
			best[c.fits] = max(best[c.fits], math.Pow(c.alone, scorePower))
		}
	}
	for i := range cands {
		c := &cands[i]
		if c.trails = c.free && math.Pow(c.alone, scorePower) < scoreTrails*best[c.fits]; c.trails {
			out[i] = 0
		}
	}
	return out
}

func (g *Gateway) drawOrder(cands []unifiedCandidate) {
	slices.SortStableFunc(cands, func(a, b unifiedCandidate) int {
		return cmp.Or(trueFirst(a.fits, b.fits), cmp.Compare(b.score, a.score), cmp.Compare(a.box, b.box))
	})
	for i, weight := range drawWeights(cands) {
		cands[i].queueRank = i
		if weight > 0 { // the largest log(weight) - log(-log(U)) comes first as often as its share of the weights
			cands[i].drawn = math.Log(weight) - math.Log(-math.Log(g.random()))
		}
	}
	slices.SortStableFunc(cands, func(a, b unifiedCandidate) int {
		return cmp.Or(trueFirst(a.fits, b.fits), trueFirst(a.free, b.free), trueFirst(!a.trails, !b.trails), cmp.Compare(b.drawn, a.drawn), a.queueRank-b.queueRank)
	})
}

// StartScores reads the ledger for the boxes' scores now, in the background, and what is new in it
// every scoreEvery on the hub's clock until Close. Until the first read ends every box holds the
// starting score. ctx gives its values and none of its cancellation.
func (g *Gateway) StartScores(ctx context.Context) {
	if !g.hub.conns.enter() {
		return
	}
	ctx = context.WithoutCancel(ctx)
	go func() {
		defer g.hub.conns.wg.Done()
		failed := false
		for {
			err := g.readScores(ctx)
			if err != nil && !failed {
				g.hub.logf("box scores: %v; the pool keeps the scores it has", err)
			}
			failed = err != nil
			select {
			case <-g.hub.quit:
				return
			case <-g.hub.After(scoreEvery):
			}
		}
	}()
}
