package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"sync"
	"time"

	"github.com/past5/communitytokens.org/internal/proto"
	"github.com/past5/communitytokens.org/internal/store"
)

// The reads of video jobs, GET /v1/videos/{id} and /content, on a box's address and on the pool's
// (ADR 0111).
const (
	// videoStatusPerMinute is how many status reads a key has in any minute, beside its call limit: ten
	// jobs asked about once a second, or twenty at the messenger's pace of one read in 2 seconds.
	videoStatusPerMinute = 600
	// videoFilesPerMinute is the same for downloads, which each move a whole file.
	videoFilesPerMinute = 60
	// videoFilesPerDay is how many downloads a key has in any 24 hours: each may write a ledger row, which
	// stays.
	videoFilesPerDay = 1000
	// videoReadsAtOnce is how many of a key's reads run at once. Up to Hub.MaxWaiting more wait up to
	// Hub.QueueWait for one of them to end.
	videoReadsAtOnce = 4

	errMsgNoVideoJob = "unknown video job"
)

// keepVideoJob records the job that a video call's answer names, so that its maker can read it. An
// answer with the video itself names none.
func (p *Proxy) keepVideoJob(ctx context.Context, path string, status int, m *meter, box, model, keyID string) {
	if path != pathVideos || status < 200 || status > 299 || m == nil || !m.jsonBody {
		return
	}
	id := jobIDOf(m.body)
	if id == "" {
		return
	}
	if err := p.st.AddVideoJob(ctx, store.VideoJob{ID: id, Box: box, Model: model, KeyID: keyID, CreatedAt: p.now()}); err != nil {
		log.Printf("box %s: recording a video job: %v", box, err) //nolint:gosec // G706: box passed validBoxName: lowercase letters, digits and hyphens
	}
}

// jobIDOf is the job id at the top of a video call's JSON answer, a text or a number, and "" when it
// names none that a job's path can carry.
func jobIDOf(body []byte) string {
	var v struct {
		ID json.RawMessage `json:"id"`
	}
	if json.Unmarshal(body, &v) != nil {
		return ""
	}
	var id string
	if json.Unmarshal(v.ID, &id) != nil {
		id = string(v.ID)
	}
	if got, isContent, ok := proto.ValidVideoJobPath(pathVideos + "/" + id); !ok || isContent || got != id {
		return ""
	}
	return id
}

// serveVideoRead answers a read of the job jobID, its status or its file, for its maker and for the
// owner of its box. box is the box whose address was called, "" for the pool's. The read spends the
// key's allowance of reads and none of its calls. Only a download that the box answered or failed
// writes a ledger row, and of a job's failed ones the first alone.
func (p *Proxy) serveVideoRead(w http.ResponseWriter, r *http.Request, key store.Key, box, jobID string, isContent bool, start time.Time) {
	sctx := context.WithoutCancel(r.Context()) // store calls run to the end (Proxy.st)
	window, perMinute, perDay := p.videoStatus, videoStatusPerMinute, 0
	if isContent {
		window, perMinute, perDay = p.videoFiles, videoFilesPerMinute, videoFilesPerDay
	}
	if tooMany(w, window.wait(key.ID, start, perMinute, perDay), "too many video reads: wait before the next one") {
		p.logReadLimit(key)
		return
	}
	leave, err := p.videoReads.enter(r.Context(), key.ID, p.hub)
	if err != nil {
		if errors.Is(err, ErrBusy) {
			tooMany(w, time.Second, "too many video reads at once: wait for one to end")
			p.logReadLimit(key)
		}
		return // or the caller has left
	}
	defer leave()

	job, err := p.st.VideoJobFor(sctx, jobID, box, key, p.now())
	if errors.Is(err, store.ErrNoRows) {
		writeError(w, http.StatusNotFound, errMsgNoVideoJob)
		return
	}
	if err != nil {
		internalError(w, "video job", err)
		return
	}
	b, err := p.st.GetBox(sctx, job.Box)
	if err != nil && !errors.Is(err, store.ErrNoRows) {
		internalError(w, "video job's box", err)
		return
	}
	if err != nil || b.Disabled {
		writeError(w, http.StatusServiceUnavailable, ErrOffline.Error())
		return
	}
	if p.hub.vouchedOnly(job.Box) {
		ok, err := p.callerVouched(sctx, job.Box, key)
		if err != nil {
			internalError(w, "video job's vouch", err)
			return
		}
		if !ok {
			writeError(w, http.StatusForbidden, notVouched(key.Label))
			return
		}
	}
	if b.SwitchedOff || !p.hub.Online(job.Box) { // switched off counts as offline before the heartbeat drops the agent
		writeError(w, http.StatusServiceUnavailable, ErrOffline.Error())
		return
	}

	out, flush := w, func() {}
	if box == "" {
		uw := newUnifiedResponseWriter(w, job.Box, job.Model, nodeKindDedicated)
		out, flush = uw, uw.flushTail
	}
	req := proto.Frame{Method: r.Method, Path: r.URL.Path}
	status, m, abort, why := p.relay(out, r, job.Box, job.Model, key.OwnerBox == job.Box, false, req, requestMedia{path: r.URL.Path}, start)
	flush()
	// No meter and no fault: the box was full or gone and took no read. Retry-After: it answered that
	// it takes none for now, as one that shuts down does.
	taken := (m != nil || why == blameFault) && w.Header().Get("Retry-After") == ""
	if isContent && taken && (why != blameFault || p.firstFault(sctx, job)) {
		p.ledger(sctx, job.Box, key.ID, job.Model, r.URL.Path, start, status, m, why, "")
	}
	if abort {
		panic(http.ErrAbortHandler)
	}
}

// firstFault reports whether a failed download of job is the first to count against its box. Callers ask
// again after a failure, and one file that a box cannot give is one fault.
func (p *Proxy) firstFault(ctx context.Context, job store.VideoJob) bool {
	first, err := p.st.CountVideoJobFault(ctx, job)
	if err != nil {
		log.Printf("box %s: counting a failed download: %v", job.Box, err)
	}
	return first
}

// logReadLimit notes that key met a limit on its video reads, once in any minute.
func (p *Proxy) logReadLimit(key store.Key) {
	if p.videoLimitLog.allow(key.ID, p.now(), 1, 0) {
		log.Printf("key %s met the limit on its video reads", key.Label)
	}
}

// openReads holds each key's reads of video jobs, those that run and those that wait to.
type openReads struct {
	mu   sync.Mutex
	keys map[string]*keyReads // a key with no read open has none
}

type keyReads struct {
	n      int           // the key's reads, waiting ones too
	places chan struct{} // holds one value for each read that runs
}

// enter takes one of the key's videoReadsAtOnce places, waiting as a call waits for a box's slot, and
// returns the func that gives it back. It returns ErrBusy when too many reads wait or the wait was too
// long, and ctx's error when the caller left.
func (o *openReads) enter(ctx context.Context, keyID string, h *Hub) (leave func(), err error) {
	o.mu.Lock()
	k := o.keys[keyID]
	if k == nil {
		k = &keyReads{places: make(chan struct{}, videoReadsAtOnce)}
		if o.keys == nil {
			o.keys = map[string]*keyReads{}
		}
		o.keys[keyID] = k
	}
	if k.n >= videoReadsAtOnce+h.MaxWaiting {
		o.mu.Unlock()
		return nil, ErrBusy
	}
	k.n++
	leave = func() { <-k.places; o.leave(keyID) }
	select {
	case k.places <- struct{}{}:
		o.mu.Unlock()
		return leave, nil
	default:
	}
	timeout := h.After(h.QueueWait) // registered before open can count this read
	o.mu.Unlock()
	select {
	case k.places <- struct{}{}:
		return leave, nil
	case <-timeout:
		err = ErrBusy
	case <-ctx.Done():
		err = ctx.Err()
	}
	o.leave(keyID)
	return nil, err
}

// leave counts one of the key's reads out.
func (o *openReads) leave(keyID string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	k := o.keys[keyID]
	if k.n--; k.n == 0 {
		delete(o.keys, keyID)
	}
}

// open is how many reads the key has, waiting ones too.
func (o *openReads) open(keyID string) int {
	o.mu.Lock()
	defer o.mu.Unlock()
	if k := o.keys[keyID]; k != nil {
		return k.n
	}
	return 0
}
