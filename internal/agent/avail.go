package agent

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"github.com/past5/communitytokens.org/internal/proto"
)

// The box's state (#229, ADR 0026): an agent tells the gateway with an avail frame when it stops
// taking new calls while its connection stays open. One goroutine per connection sends the state, and
// calls are refused only after it is out, so the gateway hears why before the first refusal.

// drainRetryAfter is the Retry-After on a call refused during a drain. A drain has no known end; most
// are a restart for an update, which has the box back within it.
const drainRetryAfter = 30 * time.Second

// sayDraining tells the gateway that the box takes no new call. ctx ends the wait on a connection
// that takes no frames.
func (r *runner) sayDraining(ctx context.Context, codec *proto.Codec) {
	ctx, cancel := context.WithTimeout(ctx, sendTimeout)
	defer cancel()
	err := codec.Send(ctx, proto.Frame{T: "avail", Avail: &proto.Avail{State: proto.StatePaused, Reason: proto.ReasonDrain}})
	if err != nil {
		r.say("telling the gateway about the drain failed: %v", err)
	}
}

// refuseDraining answers a call that arrives during a drain.
func refuseDraining(send func(proto.Frame) error, id uint64) {
	replyWith(send, id, http.StatusServiceUnavailable, "box is shutting down",
		map[string]string{"Retry-After": strconv.Itoa(int(drainRetryAfter / time.Second))})
}
