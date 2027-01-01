package gateway

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"time"
	_ "time/tzdata" // the zones' names, on a host that has none

	"github.com/past5/communitytokens.org/internal/proto"
	"github.com/past5/communitytokens.org/internal/schedule"
)

// ErrPaused is the error of a call to a box that is connected and takes no new work.
var ErrPaused = errors.New("box paused")

// pausedError is ErrPaused with the time the box is back, zero when it gave none.
type pausedError struct{ until time.Time }

func (e *pausedError) Error() string { return ErrPaused.Error() }
func (e *pausedError) Unwrap() error { return ErrPaused }

const (
	availPerMinute = 10 // an agent sends a few avail frames a day; more in a minute ends the connection
	// availAhead is how far off a change may be. Daylight saving can skip the one gap of a week's
	// schedule, and the next is then almost 14 days away; clocks differ.
	availAhead = 15 * 24 * time.Hour
)

var (
	// zoneNameRE is the form of an IANA zone's name.
	zoneNameRE = regexp.MustCompile(`^[A-Za-z0-9_+/-]{1,64}$`)
	// zoneOffsetRE is an offset from UTC as an agent with no zone name writes it; +14:00 is the furthest.
	zoneOffsetRE = regexp.MustCompile(`^[+-](0[0-9]|1[0-4]):[0-5][0-9]$`)
)

// knownZone reports whether zone names a time zone, or is an offset from UTC. The card is public, so
// other text an agent sends there stays off it (#553). "Local" loads too, as this host's own zone.
func knownZone(zone string) bool {
	if zoneOffsetRE.MatchString(zone) {
		return true
	}
	if zone == "Local" || !zoneNameRE.MatchString(zone) {
		return false
	}
	_, err := time.LoadLocation(zone)
	return err == nil
}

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

// scheduleOf is the sharing hours a gives, normalized, for the box's public card: nil when it gives
// none, when they leave no gap, when the hours do not read, and when the zone is unknown. The state a gives applies
// all the same.
func scheduleOf(a *proto.Avail) *proto.ScheduleInfo {
	if a == nil || a.Schedule == nil || !knownZone(a.Schedule.Zone) {
		return nil
	}
	s, err := schedule.Parse(a.Schedule.Spec)
	if err != nil || s.Always() {
		return nil
	}
	return &proto.ScheduleInfo{Spec: s.String(), Zone: a.Schedule.Zone}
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

// turnAway ends the wait of every call queued for b, which has paused. The reads of its video jobs
// wait on. The caller holds h.mu.
func (b *boxState) turnAway() {
	err := &pausedError{b.conn.avail.until}
	for _, w := range b.waiting {
		w.err = err
		close(w.ready)
	}
	b.waiting = nil
}

// setAvail applies an avail frame from ac to its box: its state, and its sharing hours, which go on the
// card at once. The connection rows count the time a box serves, so a pause closes ac's row and a
// resume opens one. A frame from a connection the box no longer uses counts for nothing. Only ac's
// reader calls it.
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
	h.resumeIf(ac.box, b, v.paused)
	ac.avail = v
	if v.paused {
		b.loaded = nil
		b.turnAway()
	}
	var card *proto.Card // the card to save, when the hours on it changed
	if hours := scheduleOf(a); b.card != nil && !sameSchedule(b.card.Schedule, hours) {
		c := *b.card // a stored card is never changed
		c.Schedule = hours
		b.card, card = &c, &c
	}
	h.mu.Unlock()
	if card != nil {
		if err := h.saveCard(ctx, ac.box, card); err != nil {
			log.Printf("box %s: saving its hours: %v", ac.box, err)
		}
	}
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

func sameSchedule(a, b *proto.ScheduleInfo) bool {
	return a == b || a != nil && b != nil && *a == *b
}

// resumeIf notes on b, which is box, whether it is paused, and ends its rests in the pool when it was
// and no longer is, before a call can reach it. The caller holds h.mu.
func (h *Hub) resumeIf(box string, b *boxState, paused bool) {
	if b.paused && !paused && h.resumed != nil {
		h.resumed(box)
	}
	b.paused = paused
}

// tooManyAvails counts one avail frame from ac at now, and reports whether that makes more than
// availPerMinute in the last minute. Only ac's reader calls it.
func (ac *agentConn) tooManyAvails(now time.Time) bool {
	ac.availAt = append(slices.DeleteFunc(ac.availAt, func(t time.Time) bool { return now.Sub(t) >= time.Minute }), now)
	return len(ac.availAt) > availPerMinute
}

// openRow opens ac's connection row, and closeRow closes it when it is open. The row is ac's own, so
// a connection that ends leaves the one that replaced it alone. A close that fails is tried again at
// the next change, with the time of the first try. Only ac's handler calls them.
func (h *Hub) openRow(ctx context.Context, ac *agentConn) {
	if h.closeRow(ctx, ac); ac.row != 0 {
		return // a second open row would count the time twice
	}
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
	if ac.rowEnd.IsZero() {
		ac.rowEnd = h.now()
	}
	if err := h.st.CloseConnection(ctx, ac.row, ac.rowEnd); err != nil {
		log.Printf("box %s: recording disconnect: %v", ac.box, err)
		return
	}
	ac.row, ac.rowEnd = 0, time.Time{}
}

// slotAsk is what a call asks of acquire.
type slotAsk struct {
	owner   bool           // the box's owner: ahead of every consumer in the queue
	wait    *time.Duration // how long the call may still wait in queues; acquire takes off what it waits, and nil is no wait
	jobRead bool           // a read of a video job, which a paused box still answers
}

// setRetryAfter puts the whole seconds until a paused box is back on the answer to a call that ended
// with err. It sets nothing for any other error, and when the box gave no time or that time has passed.
func (p *Proxy) setRetryAfter(w http.ResponseWriter, err error) {
	var pe *pausedError
	if !errors.As(err, &pe) {
		return
	}
	if left := pe.until.Sub(p.now()); left > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(int((left+time.Second-1)/time.Second)))
	}
}

// endedByPause reports whether err is a box's pause: it took no call, or its agent ended one for it.
// The box has not failed.
func endedByPause(err error) bool {
	var ae *AgentError
	return errors.Is(err, ErrPaused) || errors.As(err, &ae) && ae.Reason != ""
}

// earlier is the first of two times, where zero is unknown.
func earlier(a, b time.Time) time.Time {
	if a.IsZero() || !b.IsZero() && b.Before(a) {
		return b
	}
	return a
}
