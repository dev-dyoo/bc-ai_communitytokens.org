package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
)

// wsConn is the connection core Hub and NodeHub share: one peer's websocket, why the hub closed
// it, when the peer was last heard and whether the hub's close has returned. agentConn and
// nodeConn embed it and add their own routing.
type wsConn struct {
	ws          *websocket.Conn
	peer        string        // "agent" or "node", for the close line
	label       string        // "box <name>" or "node <name>", for log lines
	limit       int64         // the read limit, for the close line
	done        chan struct{} // closed when the connection has ended
	pongPending atomic.Bool

	wmu    sync.Mutex
	opened time.Time
	seen   time.Time
	why    string // why the hub closed the connection, for the close line; "" while open or when the peer ended it
	shut   bool   // the hub's CloseNow has returned, so no later write reaches the peer
}

// newWSConn wraps ws, accepted from peer, and sets its read limit.
func newWSConn(ws *websocket.Conn, peer, label string, limit int64) *wsConn {
	ws.SetReadLimit(limit)
	return &wsConn{ws: ws, peer: peer, label: label, limit: limit, done: make(chan struct{})}
}

// connSet is a hub's accepted connections and the goroutines under way on it (handlers,
// heartbeats, the badge sweep), so the hub's Close can end every connection and wait for them.
type connSet struct {
	mu     sync.Mutex
	conns  map[*wsConn]struct{} // every accepted connection, before and after hello
	closed bool
	wg     sync.WaitGroup
}

// enter counts one goroutine under way, or reports false once the set is closed. A goroutine that
// entered calls s.wg.Done when it returns.
func (s *connSet) enter() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return false
	}
	s.wg.Add(1)
	return true
}

// accept upgrades r to peer's websocket and registers it, for a handler that has entered. It
// reports false when the upgrade failed, which Accept has answered, or the set closed meanwhile.
// The caller defers end, which deregisters the connection and closes its socket.
func (s *connSet) accept(w http.ResponseWriter, r *http.Request, peer, label string, limit int64) (c *wsConn, end func(), ok bool) {
	ws, err := websocket.Accept(w, r, nil)
	if err != nil {
		return nil, nil, false
	}
	c = newWSConn(ws, peer, label, limit)
	s.mu.Lock()
	if s.closed { // Close ran after enter
		s.mu.Unlock()
		_ = ws.CloseNow()
		return nil, nil, false
	}
	if s.conns == nil {
		s.conns = map[*wsConn]struct{}{}
	}
	s.conns[c] = struct{}{}
	s.mu.Unlock()
	return c, func() {
		s.mu.Lock()
		delete(s.conns, c)
		s.mu.Unlock()
		_ = ws.CloseNow()
	}, true
}

// shut closes the set to new connections and goroutines, and closes every connection it holds
// with the shutdown reason. first reports whether this call closed the set. The hub then waits on
// s.wg.
func (s *connSet) shut() (first bool) {
	s.mu.Lock()
	first = !s.closed
	s.closed = true
	conns := make([]*wsConn, 0, len(s.conns))
	for c := range s.conns {
		conns = append(conns, c)
	}
	s.mu.Unlock()
	for _, c := range conns {
		c.closeWith("the gateway is shutting down")
	}
	return first
}

// shutting reports whether shut has closed the set.
func (s *connSet) shutting() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}

// closeWith closes the connection, with why as the reason the close line gives unless an earlier
// close gave one.
func (c *wsConn) closeWith(why string) {
	c.wmu.Lock()
	if c.why == "" {
		c.why = why
	}
	c.wmu.Unlock()
	c.shutNow()
}

// shutNow closes the socket and then records that it is closed.
func (c *wsConn) shutNow() {
	_ = c.ws.CloseNow()
	c.wmu.Lock()
	c.shut = true
	c.wmu.Unlock()
}

// ended reports whether the hub's CloseNow had returned, so a write that starts now sends no
// byte. A finished reader alone does not count: the socket can still be open.
func (c *wsConn) ended() bool {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	return c.shut
}

// closeReason is why the connection ended: the reason the hub closed it with, or else what ended
// the reader, err. It names no text the peer sent: a close frame's reason and a decode error's
// detail stay out of the log.
func (c *wsConn) closeReason(err error) string {
	c.wmu.Lock()
	why := c.why
	c.wmu.Unlock()
	if why != "" {
		return why
	}
	var ce websocket.CloseError
	var se *json.SyntaxError
	var te *json.UnmarshalTypeError
	switch {
	case errors.As(err, &ce):
		return fmt.Sprintf("the %s closed it with status %v", c.peer, ce.Code)
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return "the connection ended without a close frame"
	case errors.Is(err, websocket.ErrMessageTooBig):
		return fmt.Sprintf("the %s sent a frame over the %d MiB limit", c.peer, c.limit>>20)
	case errors.As(err, &se), errors.As(err, &te):
		return "the " + c.peer + " sent a frame the gateway cannot read"
	case err == nil:
		return "the reader ended"
	}
	return "reading from the " + c.peer + " failed"
}

// open records t as the time the connection came online and the peer was last heard.
func (c *wsConn) open(t time.Time) {
	c.wmu.Lock()
	c.opened, c.seen = t, t
	c.wmu.Unlock()
}

func (c *wsConn) touch(t time.Time) {
	c.wmu.Lock()
	c.seen = t
	c.wmu.Unlock()
}

func (c *wsConn) lastSeen() time.Time {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	return c.seen
}

// closedLine is the hub's line for the ended connection: how long it was up at now and why it
// ended, readErr being what ended the reader.
func (c *wsConn) closedLine(now time.Time, readErr error) string {
	c.wmu.Lock()
	opened := c.opened
	c.wmu.Unlock()
	return fmt.Sprintf("%s: connection closed after %v: %s", c.label, now.Sub(opened).Round(time.Second), c.closeReason(readErr))
}

// send runs write, which writes one frame of type typ, with its own deadline, so a caller going
// away never interrupts a write (an interrupted write closes the websocket) and a stalled peer
// cannot block senders for long: write gets ctx's values and none of its cancellation. The
// deadline is send's own timer rather than a context deadline: coder/websocket closes the socket
// the moment a write's context expires, and the reader, woken by that close, would write the close
// line before send could record why. The timer records the reason first and then closes. A write
// that fails closes the connection, with the failure as the reason the close line gives; one on a
// connection already closed leaves the reason to whatever closed it, and a frame that cannot be
// encoded never reached the socket, so the connection stays.
func (c *wsConn) send(ctx context.Context, timeout time.Duration, typ string, write func(context.Context) error) error {
	slow := fmt.Sprintf("a %s frame took longer than the %v send timeout", typ, timeout)
	timer := time.AfterFunc(timeout, func() { c.closeWith(slow) })
	err := write(context.WithoutCancel(ctx))
	if !timer.Stop() { // the timer closed the socket under write
		err = errors.Join(context.DeadlineExceeded, err)
	}
	var badType *json.UnsupportedTypeError
	var badValue *json.UnsupportedValueError
	var badMarshal *json.MarshalerError
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		c.closeWith(slow) // the timer's close may still run: this one returns with the socket shut
	case err == nil, errors.Is(err, net.ErrClosed):
	case errors.As(err, &badType), errors.As(err, &badValue), errors.As(err, &badMarshal):
		log.Printf("%s: encoding a %s frame failed", c.label, typ)
	default:
		c.closeWith(fmt.Sprintf("sending a %s frame failed", typ))
	}
	return err
}

// pong answers the peer's ping with send, one answer at a time: a ping that arrives while the
// last pong is being written gets none. A failed write closes the websocket, which ends the reader.
func (c *wsConn) pong(send func() error) {
	if c.pongPending.CompareAndSwap(false, true) {
		go func() {
			_ = send()
			c.pongPending.Store(false)
		}()
	}
}

// pulse is a hub's heartbeat: its interval, the silence after which a peer is offline, and the
// hub's clock.
type pulse struct {
	every, offline time.Duration
	now            func() time.Time
	after          func(time.Duration) <-chan time.Time
}

// heartbeat pings the peer every p.every and closes the connection once nothing has arrived for
// p.offline. At each ping it first runs recheck, which reads the peer's row: a non-empty answer
// closes the connection with that reason. ping returns an error when its send has closed the
// connection. heartbeat returns when the connection ends or it closes it.
func (c *wsConn) heartbeat(p pulse, recheck func() string, ping func() error) {
	lastPing := p.now()
	for {
		wait := p.every
		if left := c.lastSeen().Add(p.offline).Sub(p.now()); left < wait {
			wait = left
		}
		select {
		case <-c.done:
			return
		case <-p.after(wait):
		}
		now := p.now()
		if now.Sub(c.lastSeen()) >= p.offline {
			c.closeWith(fmt.Sprintf("no heartbeat: no frame from the %s for %v", c.peer, p.offline))
			return
		}
		if now.Sub(lastPing) < p.every {
			continue
		}
		lastPing = now
		if why := recheck(); why != "" {
			c.closeWith(why)
			return
		}
		if ping() != nil {
			return
		}
	}
}

// startHeartbeat runs heartbeat in its own goroutine, counted in wg, when p.every is above 0. The
// caller holds a count in wg, so a hub's Close cannot be past Wait.
func (c *wsConn) startHeartbeat(wg *sync.WaitGroup, p pulse, recheck func() string, ping func() error) {
	if p.every <= 0 {
		return
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		c.heartbeat(p, recheck, ping)
	}()
}
