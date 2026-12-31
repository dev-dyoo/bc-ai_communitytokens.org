package gateway

import (
	"bytes"
	"crypto/sha256"
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"

	"github.com/past5/communitytokens.org/web"
)

// The large public answers of the API go out under gzip to a client that asks for it (ADR 0109). A route is packed
// when Gateway's list of routes wraps it in packs, and the rest stay as they are. An answer that holds a secret or
// takes a key stays off that list: its size under gzip would tell whoever listens something about what is in it.
const (
	minPacked  = 1400 // bytes; a smaller answer fills one packet either way
	packedKept = 32   // answers that packedShelf remembers, a few KB each
)

// packs lets answer, which reads no key and gives no secret, go out under gzip. Whoever asks for a part of an answer
// gets it as it is, as the site's files do.
func (g *Gateway) packs(answer http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Vary", "Accept-Encoding")
		if !web.TakesGzip(r) || r.Header.Get("Range") != "" {
			answer.ServeHTTP(w, r) // answer(w, r) would look to gosec like the caller of every handler, and it would check none
			return
		}
		whole := wholeAnswer{header: h, status: http.StatusOK}
		answer.ServeHTTP(&whole, r)
		body := whole.body.Bytes()
		if whole.status == http.StatusOK && len(body) >= minPacked {
			if small := g.packedAnswers.pack(body); small != nil {
				body = small
				h.Set("Content-Encoding", "gzip")
			}
		}
		h.Set("Content-Length", strconv.Itoa(len(body)))
		w.WriteHeader(whole.status)
		if r.Method != http.MethodHead {
			_, _ = w.Write(body)
		}
	}
}

// wholeAnswer keeps an answer until it is complete. Its headers are those of the answer itself.
type wholeAnswer struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func (a *wholeAnswer) Header() http.Header         { return a.header }
func (a *wholeAnswer) WriteHeader(status int)      { a.status = status }
func (a *wholeAnswer) Write(p []byte) (int, error) { return a.body.Write(p) }

// packedShelf remembers the last packedKept answers under gzip, by the SHA-256 of what is in them. It spares work for
// answers that stand still for a while, as the stats and the leaderboard do, and for whoever asks at the same moment.
// /api/boxes changes with every last_seen, so a repeat is often packed again: about 0.2 ms for 60 KB on a laptop, once
// for an ask at most, and the calls of an address (ADR 0102) bound the asks. Whoever asks while the same answer is being
// packed waits for it; another answer holds up nobody. The zero value is ready.
type packedShelf struct {
	mu       sync.Mutex
	by       map[[sha256.Size]byte]func() []byte
	order    [packedKept][sha256.Size]byte // the keys of by, where the next one takes the place of the oldest
	next     int
	packings atomic.Int64 // so far, for tests
}

// pack is body under gzip, nil when that fails. The caller leaves both slices as they are.
func (s *packedShelf) pack(body []byte) []byte {
	key := sha256.Sum256(body)
	s.mu.Lock()
	small, ok := s.by[key]
	if !ok {
		small = sync.OnceValue(func() []byte {
			s.packings.Add(1)
			b, err := packed(body)
			if err != nil {
				return nil // a buffer takes every write
			}
			return b
		})
		if s.by == nil {
			s.by = make(map[[sha256.Size]byte]func() []byte, packedKept)
		}
		delete(s.by, s.order[s.next])
		s.by[key], s.order[s.next] = small, key
		s.next = (s.next + 1) % packedKept
	}
	s.mu.Unlock()
	return small()
}
