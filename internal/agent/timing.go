package agent

import (
	"context"
	"io"
	"net/http"
	"sync"
	"time"

	"github.com/past5/communitytokens.org/internal/agent/event"
	"github.com/past5/communitytokens.org/internal/proto"
)

// callRecord is the agent's record of one relayed call, on this computer's clock. It takes the
// marks the end frame carries: when the req frame arrived, when the request went to the engine,
// and when the first byte of the engine's answer body came. It also keeps what the call line of
// run --events json says: the model, the status and the last frame sent back, whether the engine
// answered, and the engine's token counts. The engine client's transport (timedTransport) finds
// it in the request's context. It holds times, counts and names, never a byte of the request or
// the answer.
type callRecord struct {
	arrived time.Time

	mu          sync.Mutex
	sent, first time.Time
	answered    time.Time // when an engine call of the request last got an answer; zero for none
	lost        time.Time // when one last got none, while the request went on; zero for none
	model       string
	status      int    // the head frame's status; 0 before one went out
	last        string // the end or error frame that closed the call; "" before one went out
	failed      string // the error frame's reason
	ended       time.Time
	tokens      *[2]int // the engine's prompt and completion token counts, when it reported them
}

type timerKey struct{}

// timed starts a record for a req frame that has arrived now. It returns ctx carrying the record,
// send noting each frame on it and putting its marks on the request's end frame (proto.Timing),
// and the record. A request answered without an engine call, such as a refusal, ends with no
// timing.
func timed(ctx context.Context, send func(proto.Frame) error) (context.Context, func(proto.Frame) error, *callRecord) {
	tm := &callRecord{arrived: time.Now()}
	return context.WithValue(ctx, timerKey{}, tm), func(f proto.Frame) error {
		tm.note(f)
		if f.T == "end" {
			f.Timing = tm.timing()
		}
		return send(f)
	}, tm
}

// callOf is the record in ctx, or nil for a request without one; its setters take nil.
func callOf(ctx context.Context) *callRecord {
	tm, _ := ctx.Value(timerKey{}).(*callRecord)
	return tm
}

// closed reports whether an end or error frame went out for the call.
func (tm *callRecord) closed() bool {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	return tm.last != ""
}

// note keeps what f says of the call: the head's status, and the end or error that closed it.
func (tm *callRecord) note(f proto.Frame) {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	switch f.T {
	case "head":
		tm.status = f.Status
	case "end", "error":
		if tm.last == "" {
			tm.last, tm.failed, tm.ended = f.T, f.Err, time.Now()
		}
	}
}

func (tm *callRecord) setModel(model string) {
	if tm != nil {
		tm.mu.Lock()
		tm.model = model
		tm.mu.Unlock()
	}
}

func (tm *callRecord) setTokens(prompt, completion int) {
	if tm != nil {
		tm.mu.Lock()
		tm.tokens = &[2]int{prompt, completion}
		tm.mu.Unlock()
	}
}

// lostEngine is when a request of the call last failed to reach the engine, or zero when none did.
func (tm *callRecord) lostEngine() time.Time {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	return tm.lost
}

// reachedEngine is when the engine last answered the call, or zero when it did not.
func (tm *callRecord) reachedEngine() time.Time {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	return tm.answered
}

// call is the call line for the record of a call to endpoint.
func (tm *callRecord) call(endpoint string) *event.Call {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	end := tm.ended
	if end.IsZero() {
		end = time.Now()
	}
	c := &event.Call{Endpoint: endpoint, Model: tm.model, Status: tm.status, DurationMS: end.Sub(tm.arrived).Milliseconds()}
	switch {
	case tm.last == "error":
		c.Outcome, c.Error = event.OutcomeFailed, tm.failed
	case tm.last == "end" && !tm.sent.IsZero():
		c.Outcome = event.OutcomeCompleted
	case tm.last == "end":
		c.Outcome = event.OutcomeRefused
	default:
		c.Outcome = event.OutcomeCancelled
	}
	if tm.tokens != nil {
		c.TokensIn, c.TokensOut = &tm.tokens[0], &tm.tokens[1]
	}
	return c
}

// mark sets *at to now unless it is set already, so only the first engine call of a request counts.
func (tm *callRecord) mark(at *time.Time) {
	now := time.Now()
	tm.mu.Lock()
	if at.IsZero() {
		*at = now
	}
	tm.mu.Unlock()
}

// timing is the timer's marks in whole milliseconds from the req frame's arrival, or nil when the
// request never went to the engine.
func (tm *callRecord) timing() *proto.Timing {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	if tm.sent.IsZero() {
		return nil
	}
	ms := func(t time.Time) *int {
		v := int(t.Sub(tm.arrived).Milliseconds())
		return &v
	}
	t := &proto.Timing{EngineSentMS: ms(tm.sent)}
	if !tm.first.IsZero() {
		t.EngineFirstByteMS = ms(tm.first)
	}
	return t
}

// timedTransport marks, on the record in a request's context, when the request went to the engine,
// when the first byte of the engine's answer body came, and whether the engine answered. The
// body's first byte counts, since an engine may send its head before it has read the prompt. A
// request without a record passes as it is.
type timedTransport struct{ rt http.RoundTripper }

func (t timedTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	tm := callOf(req.Context())
	if tm == nil {
		return t.rt.RoundTrip(req)
	}
	tm.mark(&tm.sent)
	resp, err := t.rt.RoundTrip(req)
	tm.mu.Lock()
	if err == nil {
		tm.answered = time.Now()
	} else if req.Context().Err() == nil {
		tm.lost = time.Now()
	}
	tm.mu.Unlock()
	if err == nil {
		resp.Body = &firstByteBody{ReadCloser: resp.Body, tm: tm}
	}
	return resp, err
}

// firstByteBody is an engine's answer body that marks its first byte on tm.
type firstByteBody struct {
	io.ReadCloser
	tm   *callRecord
	seen bool
}

func (b *firstByteBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if n > 0 && !b.seen {
		b.seen = true
		b.tm.mark(&b.tm.first)
	}
	return n, err
}
