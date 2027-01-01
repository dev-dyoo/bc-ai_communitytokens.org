package gateway

import (
	"net/http"
	"sync"
	"time"
)

// The disk reserve (ADR 0110). The last space on the database's volume belongs to what the gateway cannot
// do without: the ledger, keys, admin commands, and the copy of the database that a deploy and each night
// make. Pages, pictures and enrollments stop before it.
const (
	diskReserveMost = 2 << 30 // three times a database with every showcase page the totals allow, which the nightly copy needs, and room beside it
	diskEvery       = 5 * time.Second
)

// diskReserve is how much of a volume of size bytes stays free: a tenth of it, up to diskReserveMost.
func diskReserve(size int64) int64 { return min(size/10, diskReserveMost) }

// diskWatch reads the free space at most once in diskEvery.
type diskWatch struct {
	read func() (free, size int64, err error) // Store.Disk; tests replace it

	mu    sync.Mutex
	at    time.Time // when it was read; zero before the first read
	short bool
	said  string // the last trouble that the journal got a line on
}

// diskHasRoom reports whether a large write may go ahead, and otherwise answers 507 and says what the
// gateway takes for now: takesNo is "no new entry" or the like.
func (g *Gateway) diskHasRoom(w http.ResponseWriter, takesNo string) bool {
	if !g.diskIsShort() {
		return true
	}
	w.Header().Set("Retry-After", "3600")
	writeError(w, http.StatusInsufficientStorage, "this gateway is short of disk space and takes "+takesNo+" for now: calls, keys and what is published go on. "+
		"Its steward has to make room, so try again later")
	return false
}

// diskIsShort reports whether less than the reserve is free. A volume whose space cannot be read has
// room, so a system that does not tell keeps every function. The journal gets a line when that changes.
func (g *Gateway) diskIsShort() bool {
	d := &g.disk
	d.mu.Lock()
	defer d.mu.Unlock()
	now := g.now()
	if !d.at.IsZero() && now.Sub(d.at) < diskEvery {
		return d.short
	}
	free, size, err := d.read()
	reserve := diskReserve(size)
	d.at, d.short = now, err == nil && free < reserve
	said := ""
	switch {
	case err != nil:
		said = "the free space on the database's volume cannot be read, so large writes go ahead: " + err.Error()
	case d.short:
		said = "the database's volume is short of space: no page, entry or enrollment is taken until more of it is free"
	}
	if said != "" && said != d.said {
		g.hub.logf("%s (%d MiB free, %d MiB kept)", said, free>>20, reserve>>20)
	}
	d.said = said
	return d.short
}
