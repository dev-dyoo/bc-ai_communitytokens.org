package gateway

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"math"
	"net"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/past5/communitytokens.org/internal/proto"
	"github.com/past5/communitytokens.org/internal/store"
)

const (
	MaxBody          = 1 << 20  // JSON request body limit
	MaxAudioBody     = 10 << 20 // multipart audio upload limit for transcriptions
	MaxImageN        = 4        // maximum images per /v1/images/generations call
	DefaultMaxTokens = 4096     // the answer cap (max_tokens) until admin max-tokens sets one
	maxTokensCeiling = 32768    // the highest answer cap admin max-tokens takes
	DefaultPerMinute = 120      // requests per key per rolling minute until admin rate-limit sets one
	DefaultPerDay    = 2000     // requests per key per rolling 24 hours until admin rate-limit sets one
	perMinuteCeiling = 10000    // highest per-minute limit admin rate-limit takes
	perDayCeiling    = 1000000  // highest per-day limit admin rate-limit takes

	capTTL = 2 * time.Second // the token limits are read from the database at most once in this time

	pathModels              = "/v1/models"
	pathChatCompletions     = "/v1/chat/completions"
	pathImagesGenerations   = "/v1/images/generations"
	pathAudioSpeech         = "/v1/audio/speech"
	pathAudioTranscriptions = "/v1/audio/transcriptions"
	pathVideos              = "/v1/videos"
)

// ErrTooLarge is ShapeRequest's error for a body over MaxBody.
var ErrTooLarge = errors.New("request too large")

var boxNameRE = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?$`)

func validBoxName(s string) bool { return len(s) >= 3 && len(s) <= 32 && boxNameRE.MatchString(s) }

// Proxy serves each box's OpenAI-compatible API at <box>.<Domain>: it checks the consumer's key
// and limits, shapes or checks the request, relays it through the hub, and writes one ledger row
// per call. GET /v1/models is answered from the box's card; POST /v1/chat/completions,
// /v1/images/generations, /v1/audio/speech, and /v1/audio/transcriptions are relayed to the agent.
type Proxy struct {
	Domain      string // box hosts are <box>.<Domain>
	AllowOrigin string // the landing page, which calls boxes from the browser
	PerMinute   int    // requests per key per minute
	PerDay      int    // requests per key per 24 hours
	// WriteTimeout is the deadline for each write of a relayed response to the consumer: a
	// consumer that stops reading frees the box's slot when one write takes longer.
	WriteTimeout time.Duration

	hub *Hub
	st  *store.Store // takes each request's context without its cancellation, as Gateway.st does
	now func() time.Time

	window *rateWindow // admitted requests per key id within a day

	sights sights                          // the models seen reasoning on calls judged not to think
	speed  func(box, model string) float64 // the answer tokens a second a box writes, 0 while unmeasured; NewGateway sets it

	limMu sync.Mutex // held while the token limits are read, so one read serves every request in capTTL
	limAt time.Time  // when lim was read; zero before the first read
	lim   ChatLimits // the token limits as the settings table gave them at limAt

	rateMu  sync.Mutex // held while rate-limit overrides are read, cached for capTTL
	rateAt  time.Time  // when rateMin/rateDay were read; zero before the first read
	rateMin int        // cached per-minute override (0 means fall back to PerMinute)
	rateDay int        // cached per-day override (0 means fall back to PerDay)
	// rateKeys are the keys' own limits in force at rateAt (admin rate-limit --key), by key id.
	rateKeys  map[string]store.KeyRateLimit
	needVouch bool // admin require-vouch as read at rateAt (vouchRequired)

	rr          atomic.Int64
	videoJobsMu sync.Mutex
	videoJobs   map[string]videoJobRoute
}

type videoJobRoute struct {
	box       string
	model     string
	keyID     string
	createdAt time.Time
}

// maxTokens is the answer cap: admin max-tokens' setting, or DefaultMaxTokens while it is unset or
// holds anything but a whole number from 1 to maxTokensCeiling.
func (p *Proxy) maxTokens(ctx context.Context) (int, error) {
	lim, err := p.chatLimits(ctx)
	return lim.Answer, err
}

// chatLimits is the answer cap and the limit for a call that thinks (admin thinking-tokens). It
// reads the database at most once in capTTL, so a chat completion adds no read of its own, and a
// change applies within capTTL.
func (p *Proxy) chatLimits(ctx context.Context) (ChatLimits, error) {
	p.limMu.Lock()
	defer p.limMu.Unlock()
	now := p.now()
	if age := now.Sub(p.limAt); !p.limAt.IsZero() && age >= 0 && age < capTTL {
		return p.lim, nil
	}
	answer, err := p.st.Setting(ctx, settingMaxTokens)
	if err != nil {
		return ChatLimits{}, err
	}
	thinking, err := p.st.Setting(ctx, settingThinkingTokens)
	if err != nil {
		return ChatLimits{}, err
	}
	n := maxTokensOf(answer)
	limit, set := thinkingTokensOf(thinking, n)
	p.lim, p.limAt = ChatLimits{Answer: n, Thinking: limit, Worked: !set}, now
	return p.lim, nil
}

// maxTokensOf reads a max_tokens setting: a whole number from 1 to maxTokensCeiling, or
// DefaultMaxTokens for anything else, unset included.
func maxTokensOf(v string) int {
	if n, err := strconv.Atoi(v); err == nil && n >= 1 && n <= maxTokensCeiling {
		return n
	}
	return DefaultMaxTokens
}

// rateLimits returns the active per-minute and per-day limits per key: admin rate-limit overrides
// when set in SQLite (cached for capTTL), otherwise p.PerMinute and p.PerDay.
func (p *Proxy) rateLimits(ctx context.Context) (int, int, error) {
	p.rateMu.Lock()
	defer p.rateMu.Unlock()
	if err := p.readCallSettings(ctx); err != nil {
		return 0, 0, err
	}
	perMin, perDay := p.PerMinute, p.PerDay
	if p.rateMin > 0 {
		perMin = p.rateMin
	}
	if p.rateDay > 0 {
		perDay = p.rateDay
	}
	return perMin, perDay, nil
}

// readCallSettings reads what the operator set for calls, at most once in capTTL: the limits for
// every key, the keys' own limits (keyRateLimits) and admin require-vouch (vouchRequired). The
// caller holds rateMu. After a failed read the next call tries again.
func (p *Proxy) readCallSettings(ctx context.Context) error {
	now := p.now()
	if age := now.Sub(p.rateAt); !p.rateAt.IsZero() && age >= 0 && age < capTTL {
		return nil
	}
	vm, err := p.st.Setting(ctx, settingPerMinute)
	if err != nil {
		return err
	}
	vd, err := p.st.Setting(ctx, settingPerDay)
	if err != nil {
		return err
	}
	vouch, err := p.st.Setting(ctx, settingRequireVouch)
	if err != nil {
		return err
	}
	ls, err := p.st.KeyRateLimits(ctx, now)
	if err != nil {
		return err
	}
	p.rateKeys = make(map[string]store.KeyRateLimit, len(ls))
	for _, l := range ls {
		p.rateKeys[l.KeyID] = l
	}
	p.rateMin = boundedSetting(vm, 1, perMinuteCeiling)
	p.rateDay = boundedSetting(vd, 1, perDayCeiling)
	p.needVouch = vouch == "1"
	p.rateAt = now
	return nil
}

// vouchRequired reports whether admin require-vouch is on. A change applies within capTTL. An error
// means that nobody knows, and the caller refuses the call (ADR 0108).
func (p *Proxy) vouchRequired(ctx context.Context) (bool, error) {
	p.rateMu.Lock()
	defer p.rateMu.Unlock()
	if err := p.readCallSettings(ctx); err != nil {
		return false, err
	}
	return p.needVouch, nil
}

// keyRateLimits returns the per-minute and per-day limits for key id at now: the key's own limit
// while its end time is after now (ADR 0048), otherwise the gateway-wide pair (rateLimits). A
// limit set or cleared applies within capTTL; one that ends applies from its end time.
func (p *Proxy) keyRateLimits(ctx context.Context, id string, now time.Time) (int, int, error) {
	perMin, perDay, err := p.rateLimits(ctx)
	if err != nil {
		return 0, 0, err
	}
	p.rateMu.Lock()
	l, ok := p.rateKeys[id]
	p.rateMu.Unlock()
	if ok && now.Before(l.Until) {
		return l.PerMinute, l.PerDay, nil
	}
	return perMin, perDay, nil
}

// boundedSetting parses a whole number in [lo, hi], returning 0 when unset or out of range.
func boundedSetting(v string, lo, hi int) int {
	if n, err := strconv.Atoi(v); err == nil && n >= lo && n <= hi {
		return n
	}
	return 0
}

// NewProxy returns a proxy with the production limits, sharing h's store and clock.
func NewProxy(h *Hub) *Proxy {
	return &Proxy{Domain: "communitytokens.org", AllowOrigin: "https://communitytokens.org",
		PerMinute: DefaultPerMinute, PerDay: DefaultPerDay, WriteTimeout: 30 * time.Second, hub: h, st: h.st, now: h.now, window: newRateWindow(24 * time.Hour),
		speed: func(string, string) float64 { return 0 }}
}

// boxName reads the box from Host (<box>.<Domain> or <box>.gateway.<Domain>). X-CT-Box is
// honoured only when Host is an IP address or localhost, which is how tests and local runs address
// a box.
func (p *Proxy) boxName(r *http.Request) string {
	host := strings.ToLower(r.Host)
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.TrimSuffix(host, ".")
	name := ""
	if sub, ok := strings.CutSuffix(host, ".gateway."+p.Domain); ok {
		name = sub
	} else if sub, ok := strings.CutSuffix(host, "."+p.Domain); ok {
		name = sub
	} else if net.ParseIP(host) != nil || host == "localhost" {
		name = strings.ToLower(r.Header.Get("X-CT-Box"))
	}
	if !validBoxName(name) {
		return ""
	}
	return name
}

func writeError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(append(errorJSON(msg), '\n'))
}

func errorJSON(msg string) []byte {
	var v struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	v.Error.Message = msg
	b, _ := json.Marshal(v)
	return b
}

// statusOf maps a relay error to the status the consumer gets and the ledger records.
func statusOf(err error) int {
	var ae *AgentError
	switch {
	case errors.Is(err, ErrBusy):
		return http.StatusTooManyRequests
	case errors.Is(err, ErrOffline), errors.Is(err, ErrPaused), errors.Is(err, ErrWentOffline):
		return http.StatusServiceUnavailable
	case errors.Is(err, ErrTimeout):
		return http.StatusGatewayTimeout
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return 499 // the consumer went away
	case errors.As(err, &ae), errors.Is(err, errTooSlow):
		return http.StatusBadGateway
	}
	return http.StatusBadGateway
}

// allow counts one request for key id at now, or refuses it past the per-minute or per-day limit
// in force for that key (keyRateLimits). A limit below 1 refuses every request; the window reads a
// per-day cap of 0 as none.
func (p *Proxy) allow(ctx context.Context, id string, now time.Time) (bool, error) {
	perMin, perDay, err := p.keyRateLimits(ctx, id, now)
	if err != nil {
		return false, err
	}
	if perMin < 1 || perDay < 1 {
		return false, nil
	}
	return p.window.allow(id, now, perMin, perDay), nil
}

// preflightMaxAge is for how many seconds a browser may keep the answer to its question before a call (ADR 0109). A
// chat then asks once in ten minutes, and a change to who may call reaches every open page within as long.
const preflightMaxAge = "600"

// answerPreflight ends a browser's question before a call, whose CORS headers are set.
func answerPreflight(w http.ResponseWriter) {
	w.Header().Set("Access-Control-Max-Age", preflightMaxAge)
	w.WriteHeader(http.StatusNoContent)
}

// cors lets the site's own pages call a box from its host.
func (p *Proxy) cors(hd http.Header) {
	hd.Set("Access-Control-Allow-Origin", p.AllowOrigin)
	hd.Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
	hd.Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
	hd.Set("Access-Control-Expose-Headers", "X-CT-Box, X-CT-Model, Retry-After")
}

func (p *Proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	sctx := context.WithoutCancel(r.Context()) // store calls run to the end (Proxy.st)
	start := p.now()
	hd := w.Header()
	p.cors(hd)
	hd.Set("X-Content-Type-Options", "nosniff")
	if r.Method == http.MethodOptions {
		answerPreflight(w)
		return
	}
	box := p.boxName(r)
	if box == "" {
		writeError(w, http.StatusNotFound, "unknown box")
		return
	}
	_, videoContent, videoJob := proto.ValidVideoJobPath(r.URL.Path)
	isVideoGet := r.Method == http.MethodGet && videoJob
	relayed := (r.Method == http.MethodPost && isRelayedPath(r.URL.Path)) || isVideoGet
	if !relayed && (r.Method != http.MethodGet || r.URL.Path != pathModels) {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	key, err := p.key(r)
	if err != nil {
		if errors.Is(err, errKeyExpired) {
			writeError(w, http.StatusUnauthorized, errMsgSessionEnded)
			return
		}
		if !errors.Is(err, store.ErrNoRows) {
			log.Printf("key lookup: %v", err)
		}
		writeError(w, http.StatusUnauthorized, "invalid key")
		return
	}
	// Model lists and async video status/download follow-ups do not burn generation quotas.
	if relayed && !isVideoGet {
		ok, err := p.allow(sctx, key.ID, start)
		if err != nil {
			log.Printf("rate limit: %v", err)
			writeError(w, http.StatusInternalServerError, "internal error")
			return
		}
		if !ok {
			writeError(w, http.StatusTooManyRequests, "rate limit")
			return
		}
	}
	b, err := p.st.GetBox(sctx, box)
	if errors.Is(err, store.ErrNoRows) {
		writeError(w, http.StatusNotFound, "unknown box")
		return
	}
	if err != nil {
		log.Printf("box %s: %v", box, err) //nolint:gosec // G706: box passed validBoxName: lowercase letters, digits and hyphens
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	if b.Disabled {
		writeError(w, http.StatusServiceUnavailable, "box offline")
		return
	}
	if relayed {
		ca := p.accessOf(key)
		ok, verr := ca.mayCall(sctx, box, p.hub.vouchedOnly(box))
		if verr != nil {
			log.Printf("vouch check %s: %v", box, verr) //nolint:gosec // G706: box passed validBoxName: lowercase letters, digits and hyphens
			writeError(w, http.StatusInternalServerError, "internal error")
			return
		}
		if !ok {
			writeError(w, http.StatusForbidden, ca.refusal())
			return
		}
	}

	// Record a ledger row for relayed calls, skipping intermediate async video status polls
	// (GET /v1/videos/{id}) while recording both creation (POST /v1/videos) and delivery (/content).
	recordLedger := relayed && (!isVideoGet || videoContent)
	// Before shaping: an offline box's models may be unknown. A box switched off is offline here
	// from box-off on, before the heartbeat drops its agent.
	if b.SwitchedOff || !p.hub.Online(box) {
		writeError(w, http.StatusServiceUnavailable, ErrOffline.Error())
		if recordLedger {
			p.ledger(sctx, box, key.ID, "", r.URL.Path, start, http.StatusServiceUnavailable, nil, blameNone, "")
		}
		return
	}
	if !relayed {
		p.writeModels(w, box)
		return
	}
	var body []byte
	if r.Method == http.MethodPost {
		limit := int64(MaxBody)
		if r.URL.Path == pathAudioTranscriptions {
			limit = MaxAudioBody
		}
		body, err = io.ReadAll(io.LimitReader(r.Body, limit+1))
		if err != nil {
			bodyFailed(w, err)
			return
		}
	}
	req, model, stream, rm, err := p.prepareRelay(sctx, r, box, body)
	if errors.Is(err, ErrTooLarge) {
		writeError(w, http.StatusRequestEntityTooLarge, "request too large")
		return
	}
	if err != nil {
		if errors.Is(err, errInternal) {
			writeError(w, http.StatusInternalServerError, "internal error")
			return
		}
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	status, m, abort, why := p.relay(w, r, box, model, key.OwnerBox == box, stream, req, rm, start)
	if recordLedger {
		p.ledger(sctx, box, key.ID, model, r.URL.Path, start, status, m, why, "")
	}
	if abort {
		panic(http.ErrAbortHandler) // a JSON body cut short must not look complete
	}
}

var (
	errInternal   = errors.New("internal error")
	errKeyExpired = errors.New("session ended")
)

const errMsgSessionEnded = "session ended: get a new key"

func isRelayedPath(path string) bool {
	switch path {
	case pathChatCompletions, pathImagesGenerations, pathAudioSpeech, pathAudioTranscriptions, pathVideos:
		return true
	}
	return false
}

func (p *Proxy) prepareRelay(sctx context.Context, r *http.Request, box string, body []byte) (proto.Frame, string, bool, requestMedia, error) {
	shared, eng := p.hub.modelsAndEngine(box)
	switch r.URL.Path {
	case pathChatCompletions:
		lim, err := p.chatLimits(sctx)
		if err != nil {
			log.Printf("token limit settings: %v", err)
			return proto.Frame{}, "", false, requestMedia{}, errInternal
		}
		rm := requestMedia{path: r.URL.Path}
		lim.facts = func(m proto.Model) modelFacts {
			rm.stamp = stampOf(m, eng)
			f := p.sights.look(boxModel{box, m.Name}, rm.stamp)
			f.speed = p.speed(box, m.Name)
			return f
		}
		shaped, model, how, err := ShapeRequest(body, shared, eng.Name, lim)
		if err != nil {
			return proto.Frame{}, "", false, requestMedia{}, err
		}
		rm.judged = how
		return proto.Frame{Method: r.Method, Path: r.URL.Path, Body: shaped,
			Header: map[string]string{"Content-Type": "application/json"}}, model, streamed(shaped), rm, nil
	case pathImagesGenerations:
		shaped, model, err := ShapeImageRequest(body, shared)
		if err != nil {
			return proto.Frame{}, "", false, requestMedia{}, err
		}
		return proto.Frame{Method: r.Method, Path: r.URL.Path, Body: shaped,
			Header: map[string]string{"Content-Type": "application/json"}}, model, false, extractRequestMedia(r.URL.Path, "", shaped), nil
	case pathAudioSpeech:
		shaped, model, err := ShapeSpeechRequest(body, shared)
		if err != nil {
			return proto.Frame{}, "", false, requestMedia{}, err
		}
		return proto.Frame{Method: r.Method, Path: r.URL.Path, Body: shaped,
			Header: map[string]string{"Content-Type": "application/json"}}, model, false, extractRequestMedia(r.URL.Path, "", shaped), nil
	case pathAudioTranscriptions:
		ct := r.Header.Get("Content-Type")
		model, err := CheckTranscriptionRequest(ct, body, shared)
		if err != nil {
			return proto.Frame{}, "", false, requestMedia{}, err
		}
		return proto.Frame{Method: r.Method, Path: r.URL.Path, Body: body,
			Header: map[string]string{"Content-Type": ct}}, model, false, extractRequestMedia(r.URL.Path, ct, body), nil
	case pathVideos:
		shaped, model, err := ShapeVideoRequest(body, shared)
		if err != nil {
			return proto.Frame{}, "", false, requestMedia{}, err
		}
		return proto.Frame{Method: r.Method, Path: r.URL.Path, Body: shaped,
			Header: map[string]string{"Content-Type": "application/json"}}, model, false, requestMedia{path: r.URL.Path}, nil
	default:
		if _, _, ok := proto.ValidVideoJobPath(r.URL.Path); ok && r.Method == http.MethodGet {
			return proto.Frame{Method: r.Method, Path: r.URL.Path}, "", false, requestMedia{path: r.URL.Path}, nil
		}
		return proto.Frame{}, "", false, requestMedia{}, errors.New("not found")
	}
}

// writeModels answers GET /v1/models from the box's latest card: the shared models, in OpenAI's
// shape. It sends nothing to the agent and takes no slot.
func (p *Proxy) writeModels(w http.ResponseWriter, box string) {
	type model struct {
		ID      string `json:"id"`
		Object  string `json:"object"`
		OwnedBy string `json:"owned_by"`
	}
	list := struct {
		Object string  `json:"object"`
		Data   []model `json:"data"`
	}{Object: "list", Data: []model{}}
	for _, m := range p.hub.models(box) {
		list.Data = append(list.Data, model{ID: m.Name, Object: "model", OwnedBy: box})
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(list)
}

// ledger writes one usage row: counts and timings only, never prompt or answer text. Token counts
// come from the engine's usage report and stay NULL without one. A call that got an answer head
// also gets its per-hop marks (meter.hops), which admin timings and the box's health record read.
// path is the call's endpoint, which names the kind of work. why is what the call's end says about the
// box, for that record alone, and arm is the label of a test the call belongs to, "" for none
// (trialArm, triedArm). A served call outside the tests then has the gateway check the box's rule
// badges. ledger returns the row's id.
func (p *Proxy) ledger(ctx context.Context, box, keyID, model, path string, start time.Time, status int, m *meter, why blame, arm string) string {
	fault := why == blameFault
	u := store.Usage{ID: newID(), TS: start, Box: box, KeyID: keyID, Model: model,
		DurationMS: int(p.now().Sub(start).Milliseconds()), Status: status, Test: strings.HasPrefix(box, "test-"),
		BoxFault: &fault, Abandoned: why == blameAbandoned, Work: workOfPath(path), Arm: arm}
	if m != nil {
		u.PromptTokens, u.CompletionTokens = m.tokens()
		u.TTFTMS = msSince(start, m.first) // the first delta of any kind, as before the per-hop marks (ADR 0035)
		u.MediaKind, u.MediaUnit, u.MediaQty, u.EquivalentTokens = m.media(status, u.PromptTokens != nil || u.CompletionTokens != nil)
		u.Hops = m.hops(start, status, u.DurationMS)
		u.AnswerBegun = arm != "" && m.begun()
	}
	if err := p.st.InsertUsage(ctx, u); err != nil {
		log.Printf("box %s: ledger: %v", box, err) //nolint:gosec // G706: box passed validBoxName: lowercase letters, digits and hyphens
		return u.ID
	}
	if u.Status >= 200 && u.Status <= 299 && !u.Test {
		p.hub.checkBox(ctx, box)
	}
	return u.ID
}

func (p *Proxy) key(r *http.Request) (store.Key, error) {
	sctx := context.WithoutCancel(r.Context()) // store calls run to the end (Proxy.st)
	tok, ok := bearer(r)
	if !ok {
		return store.Key{}, store.ErrNoRows
	}
	k, err := p.st.KeyByHash(sctx, hashSecret(tok))
	if err != nil {
		return store.Key{}, err
	}
	if k.Disabled {
		return store.Key{}, store.ErrNoRows
	}
	if k.IsExpired(p.now()) {
		return store.Key{}, errKeyExpired
	}
	return k, nil
}

// streamed reports whether a shaped chat completion body asks for a streamed answer, as the engine
// reads it: ShapeRequest has refused any other spelling of "stream".
func streamed(shaped []byte) bool {
	var v struct {
		Stream json.RawMessage `json:"stream"`
	}
	var on bool
	return json.Unmarshal(shaped, &v) == nil && json.Unmarshal(v.Stream, &on) == nil && on
}

// relay sends req through the hub and copies the response to w. stream says the call asked for a
// streamed answer (Hub.Do). It returns the status for the ledger, the meter that watched the body
// (nil when no head arrived, but for a caller who left: leftMeter), whether the handler must abort the connection, and what the call's
// end says about the box.
func (p *Proxy) relay(w http.ResponseWriter, r *http.Request, box, model string, owner, stream bool, req proto.Frame, rm requestMedia, start time.Time) (int, *meter, bool, blame) {
	ctx := r.Context()
	s, err := p.hub.Do(ctx, box, owner, stream, req)
	if err != nil {
		status := statusOf(err)
		if ctx.Err() == nil {
			p.setRetryAfter(w, err)
			writeError(w, status, err.Error())
		}
		return status, leftMeter(err), false, p.relayBlame(ctx, box, model, req, err)
	}
	return p.relayStream(w, r, box, model, s, req, rm, start)
}

// retryAfterOf is the Retry-After in a head frame's header when status is 503 or 429 and the
// value is whole seconds, and "" otherwise (proto.RetryAfter, #298).
func retryAfterOf(status int, header map[string]string) string {
	for k, v := range header {
		if http.CanonicalHeaderKey(k) == "Retry-After" {
			return proto.RetryAfter(status, v)
		}
	}
	return ""
}

func (p *Proxy) relayStream(w http.ResponseWriter, r *http.Request, box, model string, s *Stream, req proto.Frame, rm requestMedia, _ time.Time) (int, *meter, bool, blame) {
	ctx := r.Context()
	defer s.Close()

	status := normalizedStreamStatus(s.Head.Status)
	// The agent may serve only safe non-executable media types for this endpoint; anything else,
	// HTML and SVG included, goes out as JSON, so a modified agent cannot serve a page from the
	// Foundation's domain.
	ct := "application/json"
	for k, v := range s.Head.Header {
		if http.CanonicalHeaderKey(k) == "Content-Type" {
			if allowedResponseType(req.Path, mediaType(v)) {
				ct = v
			}
		}
	}
	w.Header().Set("Content-Type", ct)
	if ra := retryAfterOf(status, s.Head.Header); ra != "" {
		w.Header().Set("Retry-After", ra)
	}
	w.Header().Set("X-CT-Box", box)
	if model != "" {
		w.Header().Set("X-CT-Model", model)
	}
	mt := mediaType(ct)
	m := &meter{
		now:      p.now,
		sse:      mt == "text/event-stream",
		jsonBody: mt == "application/json",
		respType: mt,
		req:      rm,
	}
	defer func() { // runs before the deferred s.Close
		m.marks = s.marks()
		if req.Path == pathChatCompletions {
			p.sights.note(boxModel{box, model}, m)
		}
	}()
	if m.sse {
		w.Header().Set("Cache-Control", "no-cache")
	}
	w.WriteHeader(status)
	out := p.consumerWriter(w) // a failed write ends the call, and the deferred Close frees the slot
	// left is the blame when the caller leaves. An answer in one body has come whole by now, since Do
	// waits for the first body frame; a stream has begun to answer at its first word or tool call.
	left := func() blame { return p.leftBlame(box, model, req, s.slotAt, m.begun()) }
	// unwritten is the blame when a write to the caller fails. A caller who stops reading ends the call
	// themselves, so a failed write says nothing about the box unless the caller had gone before it.
	// gone is read ahead of the write, since net/http cancels the context after a failed one.
	unwritten := func(gone bool) blame {
		if gone {
			return left()
		}
		return blameNone
	}
	gone := ctx.Err() != nil
	if out(nil) != nil {
		return statusOf(context.Canceled), m, false, unwritten(gone)
	}
	for {
		chunk, err := s.Next(ctx)
		if errors.Is(err, io.EOF) {
			return status, m, false, faultBlame(p.answerFault(box, model, req.Path, status, s.Head.Header))
		}
		if err != nil {
			if ctx.Err() != nil {
				return statusOf(ctx.Err()), m, false, left()
			}
			why := faultBlame(p.relayFault(ctx, box, err))
			if !m.sse {
				return statusOf(err), m, true, why
			}
			_ = out([]byte("data: " + string(errorJSON(err.Error())) + "\n\n"))
			return statusOf(err), m, false, why
		}
		m.feed(chunk) // before the consumer can see it, so the first-token time is not late
		gone := ctx.Err() != nil
		if out(chunk) != nil {
			return statusOf(context.Canceled), m, false, unwritten(gone)
		}
	}
}

// consumerWriter returns the write of a relayed answer to its consumer: it writes b and flushes it,
// the head alone when b is nil, each time within WriteTimeout. A consumer that stops reading fails
// the write. The deadline is on the consumer's connection, so it is wall-clock time, never p.now.
func (p *Proxy) consumerWriter(w http.ResponseWriter) func(b []byte) error {
	rc := http.NewResponseController(w)
	return func(b []byte) error {
		if p.WriteTimeout > 0 {
			if err := rc.SetWriteDeadline(time.Now().Add(p.WriteTimeout)); err != nil && !errors.Is(err, http.ErrNotSupported) {
				return err
			}
		}
		if len(b) > 0 {
			// gosec follows at most 32 callers, in an order that changes from run to run, so it reports
			// this write on some runs alone. On the others nolintlint reads the directive as unused.
			if _, err := w.Write(b); err != nil { //nolint:gosec,nolintlint // G705: Content-Type is restricted by allowedResponseType to non-executable types with X-Content-Type-Options: nosniff
				return err
			}
		}
		if err := rc.Flush(); err != nil && !errors.Is(err, http.ErrNotSupported) {
			return err
		}
		return nil
	}
}

// allowedResponseType reports whether mt is an allowed non-executable Content-Type for path.
func allowedResponseType(path, mt string) bool {
	switch path {
	case pathChatCompletions:
		return mt == "application/json" || mt == "text/event-stream"
	case pathImagesGenerations:
		switch mt {
		case "application/json", "text/event-stream", "image/png", "image/jpeg", "image/webp":
			return true
		}
	case pathAudioSpeech:
		switch mt {
		case "application/json", "application/octet-stream",
			"audio/mpeg", "audio/wav", "audio/x-wav", "audio/ogg", "audio/opus",
			"audio/flac", "audio/aac", "audio/mp4", "audio/webm", "audio/pcm":
			return true
		}
	case pathAudioTranscriptions:
		switch mt {
		case "application/json", "text/plain", "text/vtt", "application/x-subrip", "text/srt":
			return true
		}
	case pathVideos:
		switch mt {
		case "application/json", "text/event-stream", "video/mp4", "video/webm", "video/quicktime", "application/octet-stream":
			return true
		}
	default:
		if _, isContent, ok := proto.ValidVideoJobPath(path); ok {
			if isContent {
				switch mt {
				case "video/mp4", "video/webm", "video/quicktime", "application/octet-stream", "application/json":
					return true
				}
			}
			return mt == "application/json" || mt == "text/event-stream"
		}
	}
	return false
}

// mediaType returns a Content-Type's media type, lowercased, without parameters.
func mediaType(v string) string {
	mt, _, _ := strings.Cut(v, ";")
	return strings.ToLower(strings.TrimSpace(mt))
}

const maxLine = MaxBody // longest SSE line or JSON body the meter reads; longer ones are skipped

// meter watches a response for the engine's usage report, first token timing on streams, and
// factual media measurements (image count or WAV audio duration). It never keeps prompt or answer text.
type meter struct {
	sse            bool
	jsonBody       bool
	respType       string
	req            requestMedia
	now            func() time.Time
	first          time.Time // the first delta with content or reasoning: ttft_ms
	firstReasoning time.Time // the first reasoning delta
	firstContent   time.Time // the first content delta: the first answer word
	answered       bool      // a content or tool-call delta came: the stream began to answer
	reasoned       bool      // a reasoning delta held more than white space
	marks          hopMarks  // the hub's marks for the call, taken when the relay ends
	line           []byte    // a partial SSE line
	skip           bool      // the current line or JSON body is too long and is being skipped
	body           []byte    // a JSON response, read for usage/media counts when it ends
	head           []byte    // first wavHeaderLimit bytes of a binary audio response for RIFF/WAVE header parsing
	images         imageKeys
	respBytes      int64
	usage          *usageReport
	left           bool // the caller left before a head arrived: marks.slot is all the call has
}

// leftMeter is the meter of a call whose caller left after its slot came and before an answer: it
// holds the slot's time, from which the box's record counts the wait. It is nil for any other error.
func leftMeter(err error) *meter {
	var left *leftError
	if !errors.As(err, &left) {
		return nil
	}
	return &meter{marks: hopMarks{slot: left.slotAt}, left: true}
}

// begun says whether an answer had begun: a word or a tool call of a stream, or a body in one piece.
// Reasoning alone is no answer.
func (m *meter) begun() bool { return !m.left && (!m.sse || m.answered) }

type usageReport struct {
	PromptTokens     *int     `json:"prompt_tokens"`
	CompletionTokens *int     `json:"completion_tokens"`
	InputTokens      *int     `json:"input_tokens"`
	OutputTokens     *int     `json:"output_tokens"`
	Seconds          *float64 `json:"seconds"`

	Details json.RawMessage `json:"completion_tokens_details"` // raw, so another shape costs the counts nothing
}

type sseChunk struct {
	Choices []struct {
		Delta struct {
			Content          string          `json:"content"`
			ReasoningContent string          `json:"reasoning_content"`
			Reasoning        string          `json:"reasoning"`
			ToolCalls        json.RawMessage `json:"tool_calls"` // raw, so another shape costs the chunk nothing
		} `json:"delta"`
	} `json:"choices"`
	Usage *usageReport `json:"usage"`
}

func (m *meter) feed(b []byte) {
	m.respBytes += int64(len(b))
	if m.req.path == pathImagesGenerations {
		m.images.feed(b, m.sse)
	}
	if !m.sse {
		if m.jsonBody {
			if !m.skip {
				m.body = append(m.body, b...)
				if len(m.body) > maxLine {
					m.body, m.skip = nil, true
				}
			}
		} else if m.req.path == pathAudioSpeech && len(m.head) < wavHeaderLimit {
			need := wavHeaderLimit - len(m.head)
			if len(b) < need {
				need = len(b)
			}
			m.head = append(m.head, b[:need]...)
		}
		return
	}
	at := m.now()
	for len(b) > 0 {
		i := bytes.IndexByte(b, '\n')
		if i < 0 {
			if !m.skip {
				m.line = append(m.line, b...)
				if len(m.line) > maxLine {
					m.line, m.skip = m.line[:0], true
				}
			}
			return
		}
		if !m.skip {
			m.line = append(m.line, b[:i]...)
			m.sseLine(m.line, at)
		}
		m.line, m.skip = m.line[:0], false
		b = b[i+1:]
	}
}

func (m *meter) sseLine(line []byte, at time.Time) {
	data, ok := bytes.CutPrefix(bytes.TrimSuffix(line, []byte("\r")), []byte("data:"))
	if !ok {
		return
	}
	data = bytes.TrimSpace(data)
	if len(data) == 0 || bytes.Equal(data, []byte("[DONE]")) {
		return
	}
	var c sseChunk
	if json.Unmarshal(data, &c) != nil {
		return
	}
	for _, ch := range c.Choices {
		d := ch.Delta
		reasoning := d.ReasoningContent != "" || d.Reasoning != ""
		if m.first.IsZero() && (d.Content != "" || reasoning) {
			m.first = at
		}
		m.reasoned = m.reasoned || strings.TrimSpace(d.ReasoningContent+d.Reasoning) != ""
		if m.firstReasoning.IsZero() && reasoning {
			m.firstReasoning = at
		}
		if m.firstContent.IsZero() && d.Content != "" {
			m.firstContent = at
		}
		tools := string(d.ToolCalls)
		m.answered = m.answered || d.Content != "" || tools != "" && tools != "null" && tools != "[]"
	}
	if c.Usage != nil {
		m.usage = c.Usage
	}
}

// sawReasoning reports whether a chat's answer carried reasoning, as text or as a count in the
// engine's usage report. known is false when too little of the answer came to say.
func (m *meter) sawReasoning() (reasoned, known bool) {
	var usage json.RawMessage
	switch {
	case m.sse:
		reasoned, known = m.reasoned, m.answered
		if m.usage != nil {
			usage = m.usage.Details
		}
	case m.jsonBody && m.body != nil:
		var v struct {
			Choices []struct {
				Message map[string]json.RawMessage `json:"message"`
			} `json:"choices"`
			Usage json.RawMessage `json:"usage"`
		}
		known = json.Unmarshal(m.body, &v) == nil && len(v.Choices) > 0
		for _, c := range v.Choices {
			for _, k := range []string{"reasoning_content", keyReason} {
				var text string
				_ = json.Unmarshal(c.Message[k], &text)
				reasoned = reasoned || strings.TrimSpace(text) != ""
			}
		}
		usage = field(v.Usage, "completion_tokens_details")
	}
	reasoned = reasoned || tokenCount(field(usage, "reasoning_tokens")) > 0
	return reasoned, known || reasoned
}

// msSince is t's time after start in whole milliseconds, or nil when t is zero.
func msSince(start, t time.Time) *int {
	if t.IsZero() {
		return nil
	}
	ms := int(t.Sub(start).Milliseconds())
	return &ms
}

// hops are the call's per-hop marks in milliseconds from start: the hub's (hopMarks), the first
// reasoning and first content deltas, whether the answer came as server-sent events, and the
// agent's own marks. A 2xx answer in one body has no deltas, so its first byte stands in for the
// first reasoning and the first content. An agent mark counts from 0 to the call's duration on the
// gateway's clock; a value outside that is no measure of this call, and the row leaves it empty.
func (m *meter) hops(start time.Time, status, durationMS int) store.Hops {
	if m.left {
		return store.Hops{QueueMS: msSince(start, m.marks.slot)}
	}
	h := store.Hops{QueueMS: msSince(start, m.marks.slot), SentMS: msSince(start, m.marks.sent),
		FirstByteMS: msSince(start, m.marks.firstByte), FirstReasoningMS: msSince(start, m.firstReasoning),
		FirstContentMS: msSince(start, m.firstContent), LastByteMS: msSince(start, m.marks.lastByte)}
	streamed := m.sse
	h.Streamed = &streamed
	if !m.sse && status >= 200 && status <= 299 {
		h.FirstReasoningMS, h.FirstContentMS = h.FirstByteMS, h.FirstByteMS
	}
	if t := m.marks.timing; t != nil {
		h.AgentEngineSentMS = agentMark(t.EngineSentMS, durationMS)
		h.AgentEngineFirstByteMS = agentMark(t.EngineFirstByteMS, durationMS)
	}
	return h
}

// agentMark is the agent's mark ms when it is from 0 to durationMS, otherwise nil.
func agentMark(ms *int, durationMS int) *int {
	if ms == nil || *ms < 0 || *ms > durationMS {
		return nil
	}
	v := *ms
	return &v
}

// maxReportedTokens is the largest token count the ledger takes from an engine's usage report.
// A call is capped at MaxTokens of answer and MaxBody of prompt, so a count past this is no
// engine's: a modified agent or another server on the engine port sent it.
const maxReportedTokens = 10_000_000

// tokens returns the engine's reported counts, nil when it reported none or a count outside 0 to
// maxReportedTokens. Accepts both Chat (prompt_tokens/completion_tokens) and OpenAI media
// (input_tokens/output_tokens) usage shapes.
func (m *meter) tokens() (prompt, completion *int) {
	if m.jsonBody && m.body != nil {
		var v struct {
			Usage *usageReport `json:"usage"`
		}
		if json.Unmarshal(m.body, &v) == nil && v.Usage != nil {
			m.usage = v.Usage
		}
	}
	if m.usage == nil {
		return nil, nil
	}
	p, c := m.usage.PromptTokens, m.usage.CompletionTokens
	if p == nil {
		p = m.usage.InputTokens
	}
	if c == nil {
		c = m.usage.OutputTokens
	}
	return plausibleCount(p), plausibleCount(c)
}

// media returns factual media measurements for successful (2xx) non-text calls and, when the
// engine reported no token counts of its own, the disclosed v1 equivalent token count.
// transcript reports whether a transcription call's answer is a transcript: a JSON answer held in
// the buffer whose top-level text is a string, or a plain text, SubRip or WebVTT answer. A JSON
// answer past the buffer and a stream cannot be checked, so they count as none, as do a chat-only
// box's JSON error, a chat answer and an HTML page.
func (m *meter) transcript() bool {
	switch {
	case m.jsonBody:
		var v struct {
			Text *string `json:"text"`
		}
		return m.body != nil && json.Unmarshal(m.body, &v) == nil && v.Text != nil
	case m.sse:
		return false
	}
	switch m.respType {
	case "text/plain", "text/vtt", "application/x-subrip", "text/srt", "application/srt":
		return true
	}
	return false
}

func (m *meter) media(status int, engineTokens bool) (kind, unit string, qty *float64, eq *int) {
	if status < 200 || status > 299 || m.respBytes <= 0 {
		return "", "", nil, nil
	}
	switch m.req.path {
	case pathImagesGenerations:
		// The images the answer delivered; never the n the consumer asked for.
		count := 0
		switch {
		case m.jsonBody && m.body != nil:
			count = deliveredImages(m.body)
		case strings.HasPrefix(m.respType, "image/"):
			count = 1
		case m.jsonBody || m.sse: // a JSON answer past the buffer, or a stream
			count = m.images.count()
		}
		if count >= 1 && count <= MaxImageN {
			q := float64(count)
			kind, unit, qty = store.MediaKindImage, store.MediaUnitImage, &q
		}
	case pathAudioSpeech:
		// Speech is credited only on an audio answer: a parsed WAV header, or an audio/* type.
		if sec, ok := wavDurationSeconds(m.head, m.respBytes); ok {
			q := max(store.RoundTenth(sec), 0.1)
			kind, unit, qty = store.MediaKindSpeech, store.MediaUnitSecond, &q
		} else if strings.HasPrefix(m.respType, "audio/") && m.req.runes > 0 {
			q := float64(m.req.runes)
			kind, unit, qty = store.MediaKindSpeech, store.MediaUnitCharacter, &q
		}
	case pathAudioTranscriptions:
		// Seconds count only on a transcript (m.transcript). The gateway's measurement of the
		// upload wins; the engine's duration counts only for an upload the gateway cannot measure.
		if !m.transcript() {
			break
		}
		var sec float64
		if plausibleDuration(m.req.audioSec) {
			sec = m.req.audioSec
		} else if m.jsonBody && m.body != nil {
			var v struct {
				Duration *float64     `json:"duration"`
				Usage    *usageReport `json:"usage"`
			}
			if json.Unmarshal(m.body, &v) == nil {
				if v.Duration != nil && plausibleDuration(*v.Duration) {
					sec = *v.Duration
				} else if v.Usage != nil && v.Usage.Seconds != nil && plausibleDuration(*v.Usage.Seconds) {
					sec = *v.Usage.Seconds
				}
			}
		}
		if sec > 0 {
			q := max(store.RoundTenth(sec), 0.1)
			kind, unit, qty = store.MediaKindTranscription, store.MediaUnitSecond, &q
		} else {
			kind = store.MediaKindTranscription // a transcript of unknown length: no unit and no quantity
		}
	case pathVideos:
		if strings.HasPrefix(m.respType, "video/") {
			q := 1.0
			kind, unit, qty = store.MediaKindVideo, store.MediaUnitVideo, &q
		}
	default:
		if _, isContent, ok := proto.ValidVideoJobPath(m.req.path); ok && isContent && strings.HasPrefix(m.respType, "video/") {
			q := 1.0
			kind, unit, qty = store.MediaKindVideo, store.MediaUnitVideo, &q
		}
	}
	if qty != nil && !engineTokens {
		eq = store.EquivalentTokensFor(unit, *qty)
	}
	return kind, unit, qty, eq
}

// plausibleCount is n when it is from 0 to maxReportedTokens, otherwise nil.
func plausibleCount(n *int) *int {
	if n == nil || *n < 0 || *n > maxReportedTokens {
		return nil
	}
	return n
}

func newID() string {
	b := make([]byte, 16)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// shapedKeys are the top-level keys ShapeRequest reads or sets, besides "model".
var shapedKeys = []string{"max_tokens", "max_completion_tokens", "num_predict", "options", "n", "stream",
	"stream_options", keyThink, keyEffort, keyReason, keyTemplate}

// blockedIntegrationKeys are vendor-specific top-level request keys that ask a local engine or
// wrapper to execute MCP servers or server-side tool integrations on the producer's machine.
// Standard client-side "tools" / "tool_choice" stay allowed so API callers can run their own tools.
var blockedIntegrationKeys = []string{"integrations", "mcp_servers"}

// ShapeRequest applies the box limits to a chat completion body: it requires a shared model, named
// once and spelled exactly "model" (the proxy calls it before the queue), refuses any other key it
// sets spelled otherwise, caps max_tokens (and max_completion_tokens) at the answer cap (a body
// without max_tokens gets it), removes Ollama's num_predict (top level or in options) unless it is
// from 1 to the answer cap, forces n to 1, asks a stream for its usage, and puts the caller's choice
// on thinking in the serving engine's form, off when the caller makes none (shapeThinking). A call
// that thinks gets the thinking limit in place of the answer cap (giveRoom). It returns the new body,
// the model and whether the call was judged to think.
func ShapeRequest(body []byte, shared []proto.Model, engineName string, lim ChatLimits) ([]byte, string, judged, error) {
	if len(body) > MaxBody {
		return nil, "", judged{}, ErrTooLarge
	}
	var req map[string]json.RawMessage
	if err := json.Unmarshal(body, &req); err != nil || req == nil {
		return nil, "", judged{}, errors.New("request body must be a JSON object")
	}
	// The map keeps one "model" and carries a case variant along, which Ollama would read.
	if !proto.ModelKeyOnce(body) {
		return nil, "", judged{}, errors.New(`request must name the model once, as "model"`)
	}
	// Ollama decodes keys as Go does: without regard to case, with Unicode folding (the Kelvin sign
	// reads as k, the long s as s), the last one winning. The map is encoded with its keys sorted,
	// which puts a non-ASCII variant after the key set here, so the engine would read the variant.
	for _, k := range slices.Sorted(maps.Keys(req)) {
		for _, b := range blockedIntegrationKeys {
			if strings.EqualFold(k, b) {
				return nil, "", judged{}, fmt.Errorf("key %q is not permitted: server-side tool integrations are disabled", k)
			}
		}
		for _, s := range shapedKeys {
			if k != s && strings.EqualFold(k, s) {
				return nil, "", judged{}, fmt.Errorf("key %q must be spelled %q", k, s)
			}
		}
	}
	var model string
	if json.Unmarshal(req["model"], &model) != nil || model == "" {
		return nil, "", judged{}, errors.New("model is required")
	}
	if err := checkModelName(model); err != nil {
		return nil, "", judged{}, err
	}
	var found *proto.Model
	for i := range shared {
		if shared[i].Name == model {
			found = &shared[i]
			break
		}
	}
	if found == nil {
		return nil, "", judged{}, fmt.Errorf("model not shared: %s", model)
	}
	req["max_tokens"] = capTokens(req["max_tokens"], lim.Answer)
	if raw, ok := req["max_completion_tokens"]; ok {
		req["max_completion_tokens"] = capTokens(raw, lim.Answer)
	}
	if raw, ok := req["num_predict"]; ok && !withinCap(raw, lim.Answer) {
		delete(req, "num_predict")
	}
	var opts map[string]json.RawMessage
	if json.Unmarshal(req["options"], &opts) == nil && opts != nil {
		if raw, ok := opts["num_predict"]; ok && !withinCap(raw, lim.Answer) {
			delete(opts, "num_predict")
			b, _ := json.Marshal(opts)
			req["options"] = b
		}
	}
	if _, ok := req["n"]; ok {
		req["n"] = json.RawMessage("1")
	}
	var stream bool
	if json.Unmarshal(req["stream"], &stream) == nil && stream {
		var opts map[string]json.RawMessage
		_ = json.Unmarshal(req["stream_options"], &opts)
		if opts == nil {
			opts = map[string]json.RawMessage{}
		}
		maps.DeleteFunc(opts, func(k string, _ json.RawMessage) bool { return strings.EqualFold(k, "include_usage") })
		opts["include_usage"] = json.RawMessage("true")
		b, _ := json.Marshal(opts)
		req["stream_options"] = b
	}
	var facts modelFacts
	if lim.facts != nil {
		facts = lim.facts(*found)
	}
	how := shapeThinking(req, *found, engineName)
	how.thinks = how.thinks || facts.reasons && (how.asked || !facts.quiet)
	if how.thinks && lim.Thinking > 0 {
		giveRoom(req, *found, engineName, lim.room(*found, facts.speed), lim.Thinking)
	}
	out, err := json.Marshal(req)
	return out, model, how, err
}

// withinCap reports whether raw is a whole number from 1 to maxTokens. Ollama reads -1 and -2 as
// no limit, so those fall outside it too.
func withinCap(raw json.RawMessage, maxTokens int) bool {
	var n float64
	return json.Unmarshal(raw, &n) == nil && n >= 1 && n <= float64(maxTokens) && n == math.Trunc(n)
}

// capTokens keeps a value within the cap, maxTokens, and replaces anything else with maxTokens.
func capTokens(raw json.RawMessage, maxTokens int) json.RawMessage {
	if withinCap(raw, maxTokens) {
		return raw
	}
	return json.RawMessage(strconv.Itoa(maxTokens))
}

func checkJSONModel(body []byte, shared []proto.Model) (map[string]json.RawMessage, string, error) {
	if len(body) > MaxBody {
		return nil, "", ErrTooLarge
	}
	var req map[string]json.RawMessage
	if err := json.Unmarshal(body, &req); err != nil || req == nil {
		return nil, "", errors.New("request body must be a JSON object")
	}
	if !proto.ModelKeyOnce(body) {
		return nil, "", errors.New(`request must name the model once, as "model"`)
	}
	var model string
	if json.Unmarshal(req["model"], &model) != nil || model == "" {
		return nil, "", errors.New("model is required")
	}
	if err := checkModelName(model); err != nil {
		return nil, "", err
	}
	for i := range shared {
		if shared[i].Name == model {
			return req, model, nil
		}
	}
	return nil, "", fmt.Errorf("model not shared: %s", model)
}

// ShapeImageRequest validates a POST /v1/images/generations body: it requires a shared model
// spelled once as "model", refuses case-folded variants of "n", and checks that an explicit "n"
// is a whole number from 1 to MaxImageN. Valid bodies are returned unchanged.
func ShapeImageRequest(body []byte, shared []proto.Model) ([]byte, string, error) {
	req, model, err := checkJSONModel(body, shared)
	if err != nil {
		return nil, "", err
	}
	for _, k := range slices.Sorted(maps.Keys(req)) {
		if k != "n" && strings.EqualFold(k, "n") {
			return nil, "", fmt.Errorf("key %q must be spelled %q", k, "n")
		}
	}
	if raw, ok := req["n"]; ok && !bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		if !withinCap(raw, MaxImageN) {
			return nil, "", fmt.Errorf("n must be a whole number from 1 to %d", MaxImageN)
		}
	}
	return body, model, nil
}

// ShapeSpeechRequest validates a POST /v1/audio/speech body: it requires a shared model spelled
// once as "model" within MaxBody and returns valid bodies unchanged.
func ShapeSpeechRequest(body []byte, shared []proto.Model) ([]byte, string, error) {
	_, model, err := checkJSONModel(body, shared)
	if err != nil {
		return nil, "", err
	}
	return body, model, nil
}

// ShapeVideoRequest validates a POST /v1/videos body: it requires a shared model spelled once
// as "model" within MaxBody and returns valid bodies unchanged so engine-specific options
// (prompt, seed, preview, duration, size) pass through intact.
func ShapeVideoRequest(body []byte, shared []proto.Model) ([]byte, string, error) {
	_, model, err := checkJSONModel(body, shared)
	if err != nil {
		return nil, "", err
	}
	return body, model, nil
}

// CheckTranscriptionRequest validates a multipart/form-data POST /v1/audio/transcriptions request:
// body length up to MaxAudioBody, single "model" field naming a shared model, and a non-empty
// "file" part.
func CheckTranscriptionRequest(contentType string, body []byte, shared []proto.Model) (string, error) {
	if len(body) > MaxAudioBody {
		return "", ErrTooLarge
	}
	model, err := proto.MultipartModel(contentType, body)
	if err == nil {
		err = checkModelName(model)
	}
	if err != nil {
		return "", err
	}
	for i := range shared {
		if shared[i].Name == model {
			return model, nil
		}
	}
	return "", fmt.Errorf("model not shared: %s", model)
}
