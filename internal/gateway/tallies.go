package gateway

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/past5/communitytokens.org/internal/badges"
	"github.com/past5/communitytokens.org/internal/store"
)

// The badge rules ask when a box's n-th counted call finished, when its first of each media kind
// did, and when each friend's first did. A tally keeps those answers in memory. The gateway walks a
// box's calls once after it starts, a page at a time, and from then on reads only the journal rows
// written since the box's last check. A check after a call reads one page at most, so a long history
// never holds the store's one connection; the sweep, which runs at the start and every 10 minutes,
// reads on to the end and picks up whatever a check missed.

// tallyPage is how many of a box's calls one step of a walk reads: about 4 ms on a laptop.
const tallyPage = 5000

// callTallies holds each box's tally. mu is held through a step's reads.
type callTallies struct {
	mu    sync.Mutex
	boxes map[string]*callTally
	page  int // calls a step reads; tallyPage when 0
}

// callTally is what is known of one box's counted calls. created tells a box from an earlier holder
// of its name.
type callTally struct {
	created time.Time
	pos     store.JournalPos // how far the walk has come
	walked  bool             // the walk reached the end: the tally answers the rules
	upTo    int64            // the journal's last id the tally covers
	times   []time.Time      // when the earliest counted calls finished, in order, mostCalls at most
	media   map[string]time.Time
}

// mostCalls is the highest count a rule asks for; a tally keeps no more times than that.
var mostCalls = func() int {
	most := 1
	for _, b := range badges.All() {
		most = max(most, b.Params["calls"])
	}
	return most
}()

func (t *callTally) add(calls []store.CountedCall) {
	for _, c := range calls {
		if at, ok := t.media[c.MediaKind]; c.MediaKind != "" && (!ok || c.Finished.Before(at)) {
			t.media[c.MediaKind] = c.Finished
		}
		late := len(t.times) > 0 && c.Finished.Before(t.times[len(t.times)-1])
		switch {
		case !late && len(t.times) >= mostCalls:
		case !late:
			t.times = append(t.times, c.Finished)
		default: // it finished before one already read: a long call beside a short one
			i, _ := slices.BinarySearchFunc(t.times, c.Finished, time.Time.Compare)
			t.times = slices.Insert(t.times, i, c.Finished)
			t.times = t.times[:min(len(t.times), mostCalls)]
		}
	}
}

// nth is when the n-th counted call finished, and whether there is one.
func (t *callTally) nth(n int) (time.Time, bool) {
	if !t.walked || n < 1 || len(t.times) < n {
		return time.Time{}, false
	}
	return t.times[n-1], true
}

// read brings b's tally up to the journal's end and returns it as it then stands; with whole it
// walks to the end, and otherwise one page.
func (c *callTallies) read(ctx context.Context, st *store.Store, b store.Box, whole bool) (callTally, error) {
	for {
		t, err := c.step(ctx, st, b)
		if err != nil || t.walked || !whole {
			return t, err
		}
	}
}

func (c *callTallies) step(ctx context.Context, st *store.Store, b store.Box) (callTally, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	last, err := st.LastEventID(ctx)
	if err != nil {
		return callTally{}, err
	}
	t := c.boxes[b.Name]
	if t == nil || !t.created.Equal(b.CreatedAt) {
		t = &callTally{created: b.CreatedAt, upTo: last, media: map[string]time.Time{}}
		if c.boxes == nil {
			c.boxes = map[string]*callTally{}
		}
		c.boxes[b.Name] = t
	}
	if !t.walked {
		page := c.page
		if page == 0 {
			page = tallyPage
		}
		calls, end, more, err := st.CountedPage(ctx, b.Name, t.pos, t.upTo, page)
		if err != nil {
			return callTally{}, err
		}
		t.add(calls)
		t.pos, t.walked = end, !more
	}
	if t.walked && last > t.upTo {
		calls, err := st.CountedSince(ctx, b.Name, t.upTo, last)
		if err != nil {
			return callTally{}, err
		}
		t.add(calls)
		t.upTo = last
	}
	return t.copy(), nil
}

// known is the tally of the box name, created at created, as its own last check left it, with no
// read of the store; ok is false until its walk has reached the end.
func (c *callTallies) known(name string, created time.Time) (t callTally, ok bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	have := c.boxes[name]
	if have == nil || !have.created.Equal(created) || !have.walked {
		return callTally{}, false
	}
	return have.copy(), true
}

// forget drops the tally of a box that is gone.
func (c *callTallies) forget(name string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.boxes, name)
}

func (t *callTally) copy() callTally {
	out := *t
	out.times = slices.Clone(t.times)
	media := make(map[string]time.Time, len(t.media))
	for k, at := range t.media {
		media[k] = at
	}
	out.media = media
	return out
}
