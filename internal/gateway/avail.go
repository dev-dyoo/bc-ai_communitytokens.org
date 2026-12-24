package gateway

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/past5/communitytokens.org/internal/proto"
)

// ErrPaused is the error of a call to a box that is connected and takes no new work.
var ErrPaused = errors.New("box paused")

// pausedError is ErrPaused with the time the box is back, zero when it gave none.
type pausedError struct{ until time.Time }

func (e *pausedError) Error() string { return ErrPaused.Error() }
func (e *pausedError) Unwrap() error { return ErrPaused }

const (
	availPerMinute = 10                 // an agent sends a few avail frames a day; more in a minute ends the connection
	availAhead     = 8 * 24 * time.Hour // a week's schedule changes within 7 days, and clocks differ
)

// tooManyAvailsReason is why the hub closes a connection that sends more than availPerMinute.
var tooManyAvailsReason = fmt.Sprintf("the agent sent more than %d avail frames in a minute", availPerMinute)

// The states of a box, as Hub.state gives them and the API shows them.
const (
	statusOnline  = "online"  // connected, and it takes calls
	statusPaused  = "paused"  // connected, and it takes no new work
	statusOffline = "offline" // not connected
)

// availability is what a connection's agent last said about new work. The zero value serves.
type availability struct {
	paused bool
	until  time.Time // when that changes, zero when unknown
}

// availabilityOf reads a at now. ok is false when a is missing or gives a state this gateway does not
// know, and the box then keeps the state it has. A time that is past or more than availAhead away is
// dropped.
func availabilityOf(a *proto.Avail, now time.Time) (v availability, ok bool) {
	if a == nil || a.State != proto.StateServing && a.State != proto.StatePaused {
		return availability{}, false
	}
	v.paused = a.State == proto.StatePaused
	if a.Until != nil && a.Until.After(now) && a.Until.Sub(now) <= availAhead {
		v.until = a.Until.UTC()
	}
	return v, true
}

// Serving reports whether box is connected and takes new work.
func (h *Hub) Serving(box string) bool {
	status, _ := h.state(box)
	return status == statusOnline
}

// state is box's status, and when the agent says it changes next: nil when offline, when it gave no
// time, and when that time has passed.
func (h *Hub) state(box string) (status string, next *time.Time) {
	now := h.now()
	h.mu.Lock()
	defer h.mu.Unlock()
	b := h.boxes[box]
	if b == nil || b.conn == nil {
		return statusOffline, nil
	}
	status = statusOnline
	if b.conn.avail.paused {
		status = statusPaused
	}
	if until := b.conn.avail.until; until.After(now) {
		next = &until
	}
	return status, next
}

// turnAway ends the wait of every call queued for b, which has paused, but for the reads of a video
// job. The caller holds h.mu.
func (b *boxState) turnAway() {
	err := &pausedError{b.conn.avail.until}
	b.waiting = slices.DeleteFunc(b.waiting, func(w *waiter) bool {
		if w.jobRead {
			return false
		}
		w.err = err
		close(w.ready)
		return true
	})
}

// setAvail applies an avail frame from ac to its box. The connection rows count the time a box
// serves, so a pause closes ac's row and a resume opens one. A frame from a connection the box no
// longer uses counts for nothing. Only ac's reader calls it.
func (h *Hub) setAvail(ctx context.Context, ac *agentConn, a *proto.Avail) {
	v, ok := availabilityOf(a, h.now())
	if !ok {
		return
	}
	h.mu.Lock()
	b := h.boxes[ac.box]
	if b == nil || b.conn != ac {
		h.mu.Unlock()
		return
	}
	was := ac.avail.paused
	if was && !v.paused && h.resumed != nil {
		h.resumed(ac.box) // before a call can reach the box again
	}
	ac.avail = v
	if v.paused {
		b.loaded = nil
		b.turnAway()
	}
	h.mu.Unlock()
	switch {
	case v.paused && !was:
		h.logf("box %s: paused", ac.box)
		h.closeRow(ctx, ac)
		h.checkBox(ctx, ac.box) // the time online may have passed a threshold
	case !v.paused && was:
		h.logf("box %s: serving again", ac.box)
		h.openRow(ctx, ac)
	}
}

// tooManyAvails counts one avail frame from ac at now, and reports whether that makes more than
// availPerMinute in the last minute. Only ac's reader calls it.
func (ac *agentConn) tooManyAvails(now time.Time) bool {
	ac.availAt = append(slices.DeleteFunc(ac.availAt, func(t time.Time) bool { return now.Sub(t) >= time.Minute }), now)
	return len(ac.availAt) > availPerMinute
}

// openRow opens ac's connection row, and closeRow closes it when it is open. The row is ac's own, so
// a connection that ends leaves the one that replaced it alone. Only ac's handler calls them.
func (h *Hub) openRow(ctx context.Context, ac *agentConn) {
	id, err := h.st.OpenConnection(ctx, ac.box, h.now())
	if err != nil {
		log.Printf("box %s: recording connect: %v", ac.box, err)
		return
	}
	ac.row = id
}

func (h *Hub) closeRow(ctx context.Context, ac *agentConn) {
	if ac.row == 0 {
		return
	}
	if err := h.st.CloseConnection(ctx, ac.row, h.now()); err != nil {
		log.Printf("box %s: recording disconnect: %v", ac.box, err)
	}
	ac.row = 0
}

// slotAsk is what a call asks of acquire.
type slotAsk struct {
	owner   bool // the box's owner: ahead of every consumer in the queue
	wait    bool // join the queue when every slot is busy
	jobRead bool // a read of a video job, which a paused box still answers
}

// isJobRead reports whether req reads a video job the box has taken: its status or its file.
func isJobRead(req proto.Frame) bool {
	_, _, ok := proto.ValidVideoJobPath(req.Path)
	return ok && req.Method == http.MethodGet
}

// setRetryAfter puts the whole seconds until a paused box is back on the answer to a call that ended
// with err, at least 1. It sets nothing for any other error, and when the box gave no time.
func (p *Proxy) setRetryAfter(w http.ResponseWriter, err error) {
	var pe *pausedError
	if !errors.As(err, &pe) || pe.until.IsZero() {
		return
	}
	left := pe.until.Sub(p.now())
	w.Header().Set("Retry-After", strconv.Itoa(max(1, int((left+time.Second-1)/time.Second))))
}
