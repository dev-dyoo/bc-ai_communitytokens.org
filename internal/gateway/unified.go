package gateway

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"mime"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/past5/communitytokens.org/internal/proto"
	"github.com/past5/communitytokens.org/internal/store"
)

const (
	unifiedModelAuto       = "auto"
	videoJobTTL            = 2 * time.Hour
	maxTrackedVideos       = 1024
	browserPrefix          = "browser:"
	wasmPrefix             = "wasm:"
	headerNodeKind         = "X-CT-Node-Kind"
	headerExposeList       = "X-CT-Box, X-CT-Model, X-CT-Node-Kind, Retry-After"
	unifiedOwnedBy         = "communitytokens"
	nodeKindAny            = "any"
	visionFailCooldown     = 2 * time.Minute // cooldown when a replica rejects an image_url chat call with 400/422
	unsupportedCapCooldown = 5 * time.Minute // cooldown when a replica rejects a capability endpoint with 404/405/415
	replicaFailCooldown    = 30 * time.Second
	retryAfterMax          = 30 * time.Minute // the longest rest a box's Retry-After sets in the pool (#298)
	failoverErrBodyLimit   = 8 << 10          // max error body bytes buffered from a failed replica during failover
	refusedBodyLimit       = 1 << 20          // the same for a 400 kept back as the caller's answer
	maxCooldownEntries     = 512
)

type replicaCooldownKey struct {
	box    string
	model  string
	cap    string
	vision bool
}

type replicaHealthState struct {
	mu        sync.Mutex
	cooldowns map[replicaCooldownKey]time.Time
}

func (rh *replicaHealthState) recordFailure(box, model, reqCap string, visionOnly, capUnsupported bool, now time.Time) {
	ttl := replicaFailCooldown
	key := replicaCooldownKey{box: box, model: model}
	switch {
	case capUnsupported && reqCap != "":
		ttl = unsupportedCapCooldown
		key.cap = reqCap
	case visionOnly:
		ttl = visionFailCooldown
		key.vision = true
	}
	rh.mu.Lock()
	defer rh.mu.Unlock()
	if rh.cooldowns == nil {
		rh.cooldowns = map[replicaCooldownKey]time.Time{}
	}
	if len(rh.cooldowns) >= maxCooldownEntries {
		for k, exp := range rh.cooldowns {
			if !now.Before(exp) {
				delete(rh.cooldowns, k)
			}
		}
	}
	if until := now.Add(ttl); until.After(rh.cooldowns[key]) { // a longer rest, as a Retry-After sets, stays
		rh.cooldowns[key] = until
	}
}

// rest keeps box and model out of the pool until now plus d, or later when a cooldown already runs
// past that: the rest a 503's or 429's Retry-After asks for (#298).
func (rh *replicaHealthState) rest(box, model string, d time.Duration, now time.Time) {
	key := replicaCooldownKey{box: box, model: model}
	rh.mu.Lock()
	defer rh.mu.Unlock()
	if rh.cooldowns == nil {
		rh.cooldowns = map[replicaCooldownKey]time.Time{}
	}
	if until := now.Add(d); until.After(rh.cooldowns[key]) {
		rh.cooldowns[key] = until
	}
}

// retryAfterRest is the rest a Retry-After of whole seconds sets in the pool, held between
// replicaFailCooldown and retryAfterMax.
func retryAfterRest(seconds string) time.Duration {
	n, err := strconv.Atoi(seconds)
	if err != nil || n > int(retryAfterMax/time.Second) {
		return retryAfterMax
	}
	return max(time.Duration(n)*time.Second, replicaFailCooldown)
}

func (rh *replicaHealthState) clear(box, model, reqCap string, hasImages bool) {
	rh.mu.Lock()
	defer rh.mu.Unlock()
	if rh.cooldowns == nil {
		return
	}
	delete(rh.cooldowns, replicaCooldownKey{box: box, model: model})
	if reqCap != "" {
		delete(rh.cooldowns, replicaCooldownKey{box: box, model: model, cap: reqCap})
	}
	if hasImages {
		delete(rh.cooldowns, replicaCooldownKey{box: box, model: model, vision: true})
	}
}

// clearBox ends every rest and cooldown of box: it has said that it takes calls again.
func (rh *replicaHealthState) clearBox(box string) {
	rh.mu.Lock()
	defer rh.mu.Unlock()
	maps.DeleteFunc(rh.cooldowns, func(k replicaCooldownKey, _ time.Time) bool { return k.box == box })
}

func (rh *replicaHealthState) inCooldown(box, model, reqCap string, hasImages bool, now time.Time) bool {
	rh.mu.Lock()
	defer rh.mu.Unlock()
	if rh.cooldowns == nil {
		return false
	}
	if exp, ok := rh.cooldowns[replicaCooldownKey{box: box, model: model}]; ok && now.Before(exp) {
		return true
	}
	if reqCap != "" {
		if exp, ok := rh.cooldowns[replicaCooldownKey{box: box, model: model, cap: reqCap}]; ok && now.Before(exp) {
			return true
		}
	}
	if hasImages {
		if exp, ok := rh.cooldowns[replicaCooldownKey{box: box, model: model, vision: true}]; ok && now.Before(exp) {
			return true
		}
	}
	return false
}

var toolCallKeys = []string{"tools", "tool_choice", "functions", "function_call"}

var capModelRE = map[string]*regexp.Regexp{
	"transcriptions": regexp.MustCompile(`(?i)whisper|transcrib|stt|asr|parakeet|moonshine|sensevoice`),
	"speech":         regexp.MustCompile(`(?i)kokoro|tts|speech|piper|bark|chatterbox|orpheus|f5[-_]?tts|cosyvoice|marvis`),
	"images":         regexp.MustCompile(`(?i)flux|sdxl|sd3|stable[-_ ]?diffusion|z[-_]?image|kolors|imagen|dall|pixart|hidream|qwen[-_]?image`),
	"videos":         regexp.MustCompile(`(?i)\bwan\b|wan2|ltx|mochi|hunyuan[-_]?video|cogvideo|veo|sora|video|t2v|i2v`),
}

// embedModelRE matches embedding and reranking models, which answer no chat. "auto" leaves them out
// of chat, where the smallest model would win otherwise (ADR 0034).
var embedModelRE = regexp.MustCompile(`(?i)embed|minilm|\bbge\b|rerank`)

func looksNonChatModel(name string) bool {
	for _, re := range capModelRE {
		if re.MatchString(name) {
			return true
		}
	}
	return false
}

// pickAutoModel selects the matching concrete model on a box for model="auto" so dual-model boxes
// (for example kokoro + whisper) route each endpoint to its matching model, and legacy agents with
// empty capabilities serving an image/audio/video model are not selected for chat. Chat also
// passes over embedding and reranking models (embedModelRE).
//
// For chat it takes the fastest chat model to answer (ADR 0034): one the box reports loaded
// (loaded, from the agent's "loaded" frame), so the chat waits for no load; then the one with the
// fewest parameters on the card; then the first in card order, which also decides when no chat
// model's size is known. Producers order their list, and ct-agent preloads the first model.
func pickAutoModel(models []proto.Model, reqCap string, declaredCaps []string, loaded map[string]bool) string {
	if len(models) == 0 {
		return ""
	}
	if reqCap == "chat" {
		best := -1
		for i, m := range models {
			if m.Name != "" && !looksNonChatModel(m.Name) && !embedModelRE.MatchString(m.Name) &&
				(best < 0 || fasterChat(m, models[best], loaded)) {
				best = i
			}
		}
		if best >= 0 {
			return models[best].Name
		}
		if len(proto.NormalizeCapabilities(declaredCaps)) == 0 {
			return ""
		}
		return models[0].Name
	}
	if re, ok := capModelRE[reqCap]; ok {
		for _, m := range models {
			if m.Name != "" && re.MatchString(m.Name) {
				return m.Name
			}
		}
		for _, m := range models {
			if m.Name == "" {
				continue
			}
			matchesOther := false
			for otherCap, otherRE := range capModelRE {
				if otherCap != reqCap && otherRE.MatchString(m.Name) {
					matchesOther = true
					break
				}
			}
			if !matchesOther {
				return m.Name
			}
		}
	}
	return models[0].Name
}

// fasterChat reports whether chat model a should answer "auto" ahead of b, which comes before it
// on the card: a is loaded and b is not; or both or neither are loaded and a has the smaller
// parameter count, a known count counting as smaller than an unknown one. Otherwise b keeps its
// place.
func fasterChat(a, b proto.Model, loaded map[string]bool) bool {
	if loaded[a.Name] != loaded[b.Name] {
		return loaded[a.Name]
	}
	na, okA := parameterCount(a.Parameters)
	nb, okB := parameterCount(b.Parameters)
	if okA && okB {
		return na < nb
	}
	return okA && !okB
}

// parameterCount reads a card's parameter count as engines write it: a number and K, M, B or T,
// such as 56.8B, 494.03M or 135K, with the letter in either case. ok is false for anything else,
// "8x7B" included, and for a count that is not above 0.
func parameterCount(s string) (n float64, ok bool) {
	s = strings.TrimSpace(s)
	if len(s) < 2 {
		return 0, false
	}
	var exp string // the letter as an exponent, so 56.8B parses as 56.8e9 does
	switch s[len(s)-1] {
	case 'K', 'k':
		exp = "e3"
	case 'M', 'm':
		exp = "e6"
	case 'B', 'b':
		exp = "e9"
	case 'T', 't':
		exp = "e12"
	}
	num := s[:len(s)-1]
	if exp == "" || strings.Trim(num, "0123456789.") != "" { // digits and a point: no sign, space, exponent, Inf or NaN
		return 0, false
	}
	v, err := strconv.ParseFloat(num+exp, 64)
	if err != nil || v <= 0 {
		return 0, false
	}
	return v, true
}

// unifiedCORS lets any web app call the pool, with a key and no browser credentials (ADR 0065).
func unifiedCORS(hd http.Header) {
	hd.Set("Access-Control-Allow-Origin", "*")
	hd.Set("Access-Control-Allow-Headers", "Authorization, Content-Type, X-CT-Node-Kind")
	hd.Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
	hd.Set("Access-Control-Expose-Headers", headerExposeList)
}

// serveUnified handles the pool-level OpenAI-compatible /v1 API on gateway.<Domain> and <Domain>.
// It keeps per-box endpoints untouched while routing across online dedicated boxes (and opt-in
// vouched BrowserNode.exe tabs when requested explicitly).
func (g *Gateway) serveUnified(w http.ResponseWriter, r *http.Request) {
	p := g.proxy
	sctx := context.WithoutCancel(r.Context())
	start := p.now()

	hd := w.Header()
	unifiedCORS(hd)
	hd.Set("X-Content-Type-Options", "nosniff")
	hd.Set("Cache-Control", "no-store")
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	videoJobID, videoContent, videoJob := proto.ValidVideoJobPath(r.URL.Path)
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
			log.Printf("unified key lookup: %v", err)
		}
		writeError(w, http.StatusUnauthorized, "invalid key")
		return
	}

	if !relayed {
		g.writeUnifiedModels(sctx, w, r, key)
		return
	}

	if isVideoGet {
		g.serveUnifiedVideoGet(sctx, w, r, key, videoJobID, videoContent, start)
		return
	}

	// One rate-limit hit per unified call, regardless of how many boxes failover tries.
	ok, err := p.allow(sctx, key.ID, start)
	if err != nil {
		log.Printf("unified rate limit: %v", err)
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	if !ok {
		writeError(w, http.StatusTooManyRequests, "rate limit")
		return
	}

	limit := int64(MaxBody)
	if r.URL.Path == pathAudioTranscriptions {
		limit = MaxAudioBody
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
	if err != nil {
		bodyFailed(w, err)
		return
	}
	if int64(len(body)) > limit {
		writeError(w, http.StatusRequestEntityTooLarge, "request too large")
		return
	}

	reqModel, hasTools, hasImages, err := extractRequestedModel(r.URL.Path, r.Header.Get("Content-Type"), body)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	nodeKind := strings.ToLower(strings.TrimSpace(r.Header.Get(headerNodeKind)))
	wantBrowserOnly := nodeKind == nodeKindWasmTab
	allowBrowserFallback := nodeKind == nodeKindAny
	browserModel := reqModel
	if m, ok := strings.CutPrefix(reqModel, browserPrefix); ok {
		wantBrowserOnly = true
		browserModel = m
	} else if m, ok := strings.CutPrefix(reqModel, wasmPrefix); ok {
		wantBrowserOnly = true
		browserModel = m
	}

	if wantBrowserOnly {
		if r.URL.Path != pathChatCompletions {
			writeError(w, http.StatusBadRequest, "browser nodes serve /v1/chat/completions only")
			return
		}
		g.serveUnifiedBrowserChat(sctx, w, r, key, browserModel, body)
		return
	}

	reqCap := capabilityForPath(r.URL.Path)
	cands, skippedVouched, skippedTools, err := g.unifiedCandidates(sctx, key, reqCap, reqModel, hasTools, false)
	if err != nil {
		internalError(w, "unified candidates", err)
		return
	}
	if len(cands) == 0 {
		if allowBrowserFallback && r.URL.Path == pathChatCompletions {
			g.serveUnifiedBrowserChat(sctx, w, r, key, reqModel, body)
			return
		}
		if skippedVouched+skippedTools == 0 {
			paused, _, _, err := g.candidatesAmong(sctx, g.hub.snapshots(true), key, reqCap, reqModel, hasTools, false)
			if err != nil {
				internalError(w, "unified paused candidates", err)
				return
			}
			var back time.Time
			for _, c := range paused {
				back = earlier(back, c.snap.until)
			}
			p.setRetryAfter(w, &pausedError{back})
		}
		switch {
		case skippedVouched > 0:
			writeError(w, http.StatusForbidden, notVouched(key.Label))
		case skippedTools > 0:
			writeError(w, http.StatusBadRequest, "tool calls are disabled on boxes serving this model")
		case reqModel == unifiedModelAuto:
			writeError(w, http.StatusServiceUnavailable, "no online box available for "+reqCap)
		default:
			writeError(w, http.StatusServiceUnavailable, "no online box serving model: "+reqModel)
		}
		return
	}

	arm := g.trialArm(reqCap, reqModel, start)
	healthy, cooled := g.orderPool(cands, reqCap, reqModel, hasImages, arm.byWait)
	g.dispatchUnified(w, r, key, reqCap, reqModel, body, healthy, cooled, hasImages, start, arm.name)
}

type unifiedCandidate struct {
	box   string
	model string
	snap  boxSnapshot
	// What orderPool found: whether the model fits an "auto" media call, whether a slot is free, the
	// score with the load counted in, and the candidate's place in the draw.
	fits, free   bool
	trails       bool // it does too badly for the draw: it follows the other free boxes
	score, drawn float64
	alone        float64 // the score before an "auto" chat counts the model's size
	// queueRank is the candidate's place among the boxes a call may queue on: the best loaded score
	// first.
	queueRank int
}

// callerAccess holds one caller's trust across the candidate boxes of one request, so keyTrustOf
// runs once per request.
type callerAccess struct {
	key     store.Key
	trust   keyTrust
	checked bool
}

func (g *Gateway) canCallVouchedBox(ctx context.Context, ca *callerAccess, box string) (bool, error) {
	if ca.key.OwnerBox == box {
		return true, nil
	}
	if !ca.checked {
		trust, err := keyTrustOf(ctx, g.st, ca.key)
		if err != nil {
			return false, err
		}
		ca.trust, ca.checked = trust, true
	}
	return ca.trust != trustNone, nil
}

// outOfServiceBoxes names the boxes the pool sends no call to and lists no model of: those
// disabled and those the steward has switched off, whose agents may stay connected until the next
// heartbeat.
func (g *Gateway) outOfServiceBoxes(ctx context.Context) (map[string]bool, error) {
	boxes, err := g.st.ListBoxes(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[string]bool, len(boxes))
	for _, b := range boxes {
		if b.Disabled || b.SwitchedOff {
			out[b.Name] = true
		}
	}
	return out, nil
}

type unifiedAttribution struct {
	Node     string `json:"node"`
	Model    string `json:"model"`
	NodeKind string `json:"node_kind"`
}

func (g *Gateway) writeUnifiedModels(sctx context.Context, w http.ResponseWriter, r *http.Request, key store.Key) {
	outOfService, err := g.outOfServiceBoxes(sctx)
	if err != nil {
		internalError(w, "unified models", err)
		return
	}
	snaps := g.hub.onlineSnapshots()
	ca := &callerAccess{key: key}

	type agg struct {
		replicas int
		nodes    []string
		caps     map[string]bool
	}
	type unifiedNodeItem struct {
		Name         string   `json:"name"`
		NodeKind     string   `json:"node_kind"`
		Models       []string `json:"models"`
		Capabilities []string `json:"capabilities"`
	}
	byModel := map[string]*agg{}
	fleetCaps := map[string]bool{}
	var fleetNodes []string
	var nodeItems []unifiedNodeItem

	nodeKind := strings.ToLower(strings.TrimSpace(r.Header.Get(headerNodeKind)))
	if nodeKind != nodeKindWasmTab {
		for _, snap := range snaps {
			if outOfService[snap.name] || isTest(snap.name) || len(snap.models) == 0 {
				continue
			}
			if snap.vouchedOnly {
				ok, err := g.canCallVouchedBox(sctx, ca, snap.name)
				if err != nil {
					internalError(w, "unified models vouch", err)
					return
				}
				if !ok {
					continue
				}
			}
			caps := poolCapabilities(snap.capabilities, snap.models)
			if len(caps) == 0 {
				continue
			}
			for _, capName := range caps {
				fleetCaps[capName] = true
			}
			seen := map[string]bool{}
			var nodeModels []string
			for _, m := range snap.models {
				if m.Name == "" || seen[m.Name] {
					continue
				}
				seen[m.Name] = true
				nodeModels = append(nodeModels, m.Name)
				entry := byModel[m.Name]
				if entry == nil {
					entry = &agg{caps: map[string]bool{}}
					byModel[m.Name] = entry
				}
				entry.replicas++
				entry.nodes = append(entry.nodes, snap.name)
				for _, capName := range caps {
					entry.caps[capName] = true
				}
			}
			if len(nodeModels) > 0 {
				fleetNodes = append(fleetNodes, snap.name)
				nodeItems = append(nodeItems, unifiedNodeItem{
					Name:         snap.name,
					NodeKind:     nodeKindDedicated,
					Models:       nodeModels,
					Capabilities: caps,
				})
			}
		}
	}

	if nodeKind == nodeKindWasmTab || nodeKind == nodeKindAny {
		for _, bn := range g.listOnlineBrowserNodes() {
			if bn.model == "" {
				continue
			}
			fleetCaps["chat"] = true
			fleetNodes = append(fleetNodes, bn.id)
			nodeItems = append(nodeItems, unifiedNodeItem{
				Name:         bn.id,
				NodeKind:     nodeKindWasmTab,
				Models:       []string{bn.model},
				Capabilities: []string{"chat"},
			})
			entry := byModel[bn.model]
			if entry == nil {
				entry = &agg{caps: map[string]bool{}}
				byModel[bn.model] = entry
			}
			entry.replicas++
			entry.nodes = append(entry.nodes, bn.id)
			entry.caps["chat"] = true
		}
	}

	slices.Sort(fleetNodes)
	slices.SortFunc(nodeItems, func(a, b unifiedNodeItem) int {
		return strings.Compare(a.Name, b.Name)
	})

	type unifiedModelItem struct {
		ID           string   `json:"id"`
		Object       string   `json:"object"`
		OwnedBy      string   `json:"owned_by"`
		Replicas     int      `json:"replicas"`
		Nodes        []string `json:"nodes"`
		Capabilities []string `json:"capabilities"`
	}
	out := struct {
		Object string             `json:"object"`
		Data   []unifiedModelItem `json:"data"`
		Nodes  []unifiedNodeItem  `json:"nodes"`
	}{Object: "list", Data: []unifiedModelItem{}, Nodes: nodeItems}
	if out.Nodes == nil {
		out.Nodes = []unifiedNodeItem{}
	}

	if len(fleetNodes) > 0 {
		out.Data = append(out.Data, unifiedModelItem{
			ID:           unifiedModelAuto,
			Object:       "model",
			OwnedBy:      unifiedOwnedBy,
			Replicas:     len(fleetNodes),
			Nodes:        fleetNodes,
			Capabilities: sortedCapKeys(fleetCaps),
		})
	}
	for _, id := range slices.Sorted(maps.Keys(byModel)) {
		entry := byModel[id]
		slices.Sort(entry.nodes)
		out.Data = append(out.Data, unifiedModelItem{
			ID:           id,
			Object:       "model",
			OwnedBy:      unifiedOwnedBy,
			Replicas:     entry.replicas,
			Nodes:        entry.nodes,
			Capabilities: sortedCapKeys(entry.caps),
		})
	}
	writeJSON(w, http.StatusOK, out)
}

func sortedCapKeys(m map[string]bool) []string {
	return proto.NormalizeCapabilities(slices.Collect(maps.Keys(m)))
}

// workOfPath is the kind of work an endpoint asks for, the paths of a video job included.
func workOfPath(path string) string {
	if isVideoRelayPath(path) {
		return proto.CapVideos
	}
	return capabilityForPath(path)
}

func capabilityForPath(path string) string {
	switch path {
	case pathChatCompletions:
		return "chat"
	case pathImagesGenerations:
		return "images"
	case pathAudioSpeech:
		return "speech"
	case pathAudioTranscriptions:
		return "transcriptions"
	case pathVideos:
		return "videos"
	default:
		return ""
	}
}

// unifiedCandidates is the boxes that can take key's call for reqCap, each with the model it would
// run, and how many it passed over for want of a vouch or of tools. hideLoaded has "auto" pick a
// box's model as if none were loaded: the loaded report steers calls and shows nowhere (ADR 0034).
func (g *Gateway) unifiedCandidates(sctx context.Context, key store.Key, reqCap, reqModel string, hasTools, hideLoaded bool) ([]unifiedCandidate, int, int, error) {
	return g.candidatesAmong(sctx, g.hub.onlineSnapshots(), key, reqCap, reqModel, hasTools, hideLoaded)
}

// candidatesAmong is unifiedCandidates for the boxes in snaps.
func (g *Gateway) candidatesAmong(sctx context.Context, snaps []boxSnapshot, key store.Key, reqCap, reqModel string, hasTools, hideLoaded bool) ([]unifiedCandidate, int, int, error) {
	outOfService, err := g.outOfServiceBoxes(sctx)
	if err != nil {
		return nil, 0, 0, err
	}
	ca := &callerAccess{key: key}

	var cands []unifiedCandidate
	skippedVouched := 0
	skippedTools := 0

	for _, snap := range snaps {
		if outOfService[snap.name] || isTest(snap.name) || len(snap.models) == 0 {
			continue
		}
		caps := poolCapabilities(snap.capabilities, snap.models)
		if reqCap != "" && !slices.Contains(caps, reqCap) {
			continue
		}
		concrete := ""
		if reqModel == unifiedModelAuto {
			loaded := snap.loaded
			if hideLoaded {
				loaded = nil
			}
			concrete = pickAutoModel(snap.models, reqCap, snap.capabilities, loaded)
		} else {
			for _, m := range snap.models {
				if m.Name == reqModel {
					concrete = m.Name
					break
				}
			}
		}
		if concrete == "" {
			continue
		}
		if hasTools && snap.allowTools != nil && !*snap.allowTools {
			skippedTools++
			continue
		}
		if snap.vouchedOnly {
			ok, err := g.canCallVouchedBox(sctx, ca, snap.name)
			if err != nil {
				return nil, 0, 0, err
			}
			if !ok {
				skippedVouched++
				continue
			}
		}
		cands = append(cands, unifiedCandidate{box: snap.name, model: concrete, snap: snap})
	}

	slices.SortFunc(cands, func(a, b unifiedCandidate) int { return strings.Compare(a.box, b.box) })
	return cands, skippedVouched, skippedTools, nil
}

// orderByLoad is the order while admin health-order is off (ADR 0016): a box whose model fits an
// "auto" media call, then a free slot, then the lowest load, with equal boxes taking turns.
func (g *Gateway) orderByLoad(cands []unifiedCandidate, reqCap string, auto bool) []unifiedCandidate {
	if len(cands) == 0 {
		return cands
	}
	offset := int((g.proxy.rr.Add(1) - 1) % int64(len(cands)))
	cands = slices.Concat(cands[offset:], cands[:offset])
	capRE := capModelRE[reqCap]
	slices.SortStableFunc(cands, func(a, b unifiedCandidate) int {
		if auto && capRE != nil {
			if c := trueFirst(capRE.MatchString(a.model), capRE.MatchString(b.model)); c != 0 {
				return c
			}
		}
		aSlots, bSlots := max(a.snap.slots, 1), max(b.snap.slots, 1)
		return cmp.Or(trueFirst(a.snap.running < aSlots, b.snap.running < bSlots),
			cmp.Compare(a.snap.running+a.snap.queue, b.snap.running+b.snap.queue),
			cmp.Compare(bSlots-b.snap.running, aSlots-a.snap.running))
	})
	for i := range cands {
		cands[i].queueRank = i
	}
	return cands
}

// poolOrder serves GET /api/pool/order?kind=chat to any key the pool takes: the boxes and models an
// "auto" call for that kind of work would try now, in an order drawn as the call's would be. A page
// that asks several boxes at once, as the messenger's quorum does, takes its boxes from it. images=1
// says that the call carries pictures. The model is the one "auto" takes with none loaded, since
// nobody but the router learns what a box has loaded. The answer holds no score, and the request counts against the
// key's limits, so nobody can cheaply work the scores out from many draws.
func (g *Gateway) poolOrder(w http.ResponseWriter, r *http.Request) {
	sctx := context.WithoutCancel(r.Context())
	key, ok := g.authKey(sctx, w, r, "pool order auth")
	if !ok {
		return
	}
	kind := r.URL.Query().Get("kind")
	if _, ok := jobs[kind]; !ok {
		writeError(w, http.StatusBadRequest, "kind takes chat, images, speech, transcriptions or videos")
		return
	}
	ok, err := g.proxy.allow(sctx, key.ID, g.now())
	if err != nil {
		internalError(w, "pool order limit", err)
		return
	}
	if !ok {
		writeError(w, http.StatusTooManyRequests, "rate limit")
		return
	}
	cands, _, _, err := g.unifiedCandidates(sctx, key, kind, unifiedModelAuto, false, true)
	if err != nil {
		internalError(w, "pool order", err)
		return
	}
	type entry struct {
		Box   string `json:"box"`
		Model string `json:"model"`
	}
	out := struct {
		Kind  string  `json:"kind"`
		Boxes []entry `json:"boxes"`
	}{kind, []entry{}}
	healthy, cooled := g.orderPool(cands, kind, unifiedModelAuto, r.URL.Query().Get("images") == "1", false)
	for _, c := range slices.Concat(healthy, cooled) {
		out.Boxes = append(out.Boxes, entry{c.box, c.model})
	}
	writeJSON(w, http.StatusOK, out)
}

// trueFirst compares two answers for a sort that puts true ahead of false.
func trueFirst(a, b bool) int {
	switch {
	case a == b:
		return 0
	case a:
		return -1
	}
	return 1
}

type failedUnifiedAttempt struct {
	status      int
	contentType string
	box         string
	model       string
	body        []byte
}

// normalizedStreamStatus is the status a box's answer goes out with: 200 when the box names none, and
// 502 for one outside 200 to 599 or one whose answer has no body, since every relayed answer has one.
func normalizedStreamStatus(status int) int {
	if status == 0 {
		return http.StatusOK
	}
	if status < 200 || status > 599 || status == http.StatusNoContent || status == http.StatusNotModified {
		return http.StatusBadGateway
	}
	return status
}

func isUnsupportedCapStatus(status int) bool {
	return status == http.StatusNotFound ||
		status == http.StatusMethodNotAllowed ||
		status == http.StatusUnsupportedMediaType
}

// shouldFailoverStatus reports whether a box's status sends the call on to the next box. A 409 to a new
// call is a busy engine, as a 429 is: one that runs a single picture or video job at a time says so
// while a job runs.
func shouldFailoverStatus(status int, hasImages bool) bool {
	if status >= 500 && status <= 599 {
		return true
	}
	if status == http.StatusTooManyRequests || status == http.StatusConflict || isUnsupportedCapStatus(status) {
		return true
	}
	return hasImages && (status == http.StatusBadRequest || status == http.StatusUnprocessableEntity)
}

func captureFailedStream(ctx context.Context, path, box, model string, s *Stream, limit int) *failedUnifiedAttempt {
	defer s.Close()
	status := normalizedStreamStatus(s.Head.Status)
	ct := "application/json"
	for k, v := range s.Head.Header {
		if http.CanonicalHeaderKey(k) == "Content-Type" && allowedResponseType(path, mediaType(v)) {
			ct = v
		}
	}
	var buf bytes.Buffer
	for buf.Len() < limit {
		chunk, err := s.Next(ctx)
		if err != nil {
			break
		}
		remain := limit - buf.Len()
		if len(chunk) > remain {
			chunk = chunk[:remain]
		}
		_, _ = buf.Write(chunk)
	}
	return &failedUnifiedAttempt{
		status:      status,
		contentType: ct,
		box:         box,
		model:       model,
		body:        buf.Bytes(),
	}
}

func writeFailedAttempt(w http.ResponseWriter, f *failedUnifiedAttempt) {
	w.Header().Set("Content-Type", f.contentType)
	w.Header().Set("X-CT-Box", f.box)
	if f.model != "" {
		w.Header().Set("X-CT-Model", f.model)
	}
	w.Header().Set(headerNodeKind, nodeKindDedicated)
	w.WriteHeader(f.status)
	if len(f.body) > 0 {
		_, _ = w.Write(f.body)
	}
}

// dispatchUnified sends the call to the boxes in turn until one answers. arm is the arm of a test it
// belongs to. The one ledger row that tells how the call ended holds it, and the row of each failed try
// before that holds triedArm.
func (g *Gateway) dispatchUnified(w http.ResponseWriter, r *http.Request, key store.Key, reqCap, reqModel string, body []byte, healthy, cooled []unifiedCandidate, hasImages bool, start time.Time, arm string) {
	p := g.proxy
	ctx := r.Context()
	sctx := context.WithoutCancel(ctx)

	type prepared struct {
		cand   unifiedCandidate
		frame  proto.Frame
		model  string
		stream bool
		rm     requestMedia
	}

	prepareFor := func(cand unifiedCandidate) (prepared, error) {
		candBody := body
		candReq := r
		if reqModel == unifiedModelAuto {
			var err error
			if r.URL.Path == pathAudioTranscriptions {
				newCT, newBody, rerr := rewriteMultipartModel(r.Header.Get("Content-Type"), body, cand.model)
				if rerr != nil {
					return prepared{}, rerr
				}
				candBody = newBody
				clone := r.Clone(ctx)
				clone.Header = r.Header.Clone()
				clone.Header.Set("Content-Type", newCT)
				candReq = clone
			} else {
				candBody, err = rewriteJSONModel(body, cand.model)
				if err != nil {
					return prepared{}, err
				}
			}
		}
		frame, model, stream, rm, err := p.prepareRelay(sctx, candReq, cand.box, candBody)
		if err != nil {
			return prepared{}, err
		}
		return prepared{cand: cand, frame: frame, model: model, stream: stream, rm: rm}, nil
	}

	// attempts holds each box's latest error, in the order they came. The last one is the caller's
	// answer, and a pause is only when every box paused.
	type attempt struct {
		err        error
		box, model string
		why        blame // what err says about box
	}
	var attempts []attempt
	var lastFailed *failedUnifiedAttempt
	anyNonUnsupported := false

	// unrecorded is the box and model of the last relay error while that failure is the box's own and
	// has no record. The ledger row holds it when the call ends there. In any other case record notes
	// it for the operator: when another box takes over, or its error becomes the last one.
	var unrecorded *boxModel
	record := func() {
		if unrecorded == nil {
			return
		}
		if err := p.st.RecordRelayFailure(sctx, start, unrecorded.box, unrecorded.model, workOfPath(r.URL.Path)); err != nil {
			log.Printf("box %s: relay failure: %v", unrecorded.box, err)
		}
		unrecorded = nil
	}
	defer record()
	setLast := func(err error, box, model string, req proto.Frame) {
		record()
		why := p.relayBlame(ctx, box, model, req, err)
		if why == blameFault {
			unrecorded = &boxModel{box, model}
		}
		attempts = append(slices.DeleteFunc(attempts, func(a attempt) bool { return a.box == box }), attempt{err, box, model, why})
	}

	// In a test the row of a failed try is the call's end after all when no other row tells it: the
	// caller got that try's answer, a refusal ahead of any other. The deferred call runs after settle.
	ended, refusalRow, tryRow := arm == "", "", ""
	defer func() {
		if id := cmp.Or(refusalRow, tryRow); !ended && id != "" {
			if err := p.st.EndTrialCall(sctx, id); err != nil {
				log.Printf("pool-trial: the end of a call: %v", err)
			}
		}
	}()

	// refused is the first 400 of a box and model that has never served a call, whose engine may be
	// refusing every call. The next box gets the call, and when one answers, each such 400 was the
	// box's failure. When none does, the caller gets this 400, their own request's error, and no box
	// is blamed.
	var refused *failedUnifiedAttempt
	var refusals []boxModel
	// queueAfterRefusal allows queuing on busy boxes after a 400 when every refusal came from a
	// non-matching model on a media endpoint (e.g. a chat LLM rejecting /v1/audio/speech while the
	// real TTS boxes are busy).
	queueAfterRefusal := false
	capRE := capModelRE[reqCap]
	settle := func(answered bool) {
		for _, b := range refusals {
			id := p.ledger(sctx, b.box, key.ID, b.model, r.URL.Path, start, http.StatusBadRequest, nil, faultBlame(answered), triedArm(arm))
			refusalRow = cmp.Or(refusalRow, id)
			if answered {
				g.replicaHealth.recordFailure(b.box, b.model, reqCap, false, reqCap != proto.CapChat, p.now())
			}
		}
		refusals = nil
	}
	defer func() { settle(false) }()

	// handleStream takes s, prep's answer: it relays it and returns true, or returns false for the call
	// to go on. hasMore says that other boxes are left, and tryNow that some are left to try without a
	// wait.
	handleStream := func(prep prepared, s *Stream, hasMore, tryNow bool) bool {
		record()
		status := normalizedStreamStatus(s.Head.Status)
		unmatchedMedia := reqCap != proto.CapChat && capRE != nil && !capRE.MatchString(prep.model)
		if status == http.StatusBadRequest && !hasImages && (tryNow || (unmatchedMedia && hasMore)) && !g.performance.book.Load().of(prep.cand.box, prep.model, reqCap).served {
			f := captureFailedStream(ctx, r.URL.Path, prep.cand.box, prep.model, s, refusedBodyLimit)
			if refused == nil {
				refused = f
				queueAfterRefusal = unmatchedMedia
			} else if !unmatchedMedia {
				queueAfterRefusal = false
			}
			refusals = append(refusals, boxModel{prep.cand.box, prep.model})
			return false
		}
		if refused != nil && status >= 400 {
			hasMore = true // keep this error back: the refusal is the answer when no box serves the call
		}
		settle(status >= 200 && status <= 299)
		if shouldFailoverStatus(status, hasImages) {
			capUnsupported := isUnsupportedCapStatus(status)
			visionOnly := !capUnsupported && hasImages && (status == http.StatusBadRequest || status == http.StatusUnprocessableEntity)
			g.replicaHealth.recordFailure(prep.cand.box, prep.model, reqCap, visionOnly, capUnsupported, p.now())
			if ra := retryAfterOf(status, s.Head.Header); ra != "" {
				g.replicaHealth.rest(prep.cand.box, prep.model, retryAfterRest(ra), p.now())
			}
			if !capUnsupported {
				anyNonUnsupported = true
			}
			if hasMore || (capUnsupported && reqCap != proto.CapChat && !anyNonUnsupported) {
				lastFailed = captureFailedStream(ctx, r.URL.Path, prep.cand.box, prep.model, s, failoverErrBodyLimit)
				tryRow = p.ledger(sctx, prep.cand.box, key.ID, prep.model, r.URL.Path, start, status, nil,
					faultBlame(p.answerFault(prep.cand.box, prep.model, r.URL.Path, status, s.Head.Header)), triedArm(arm))
				return false
			}
		} else if status >= 200 && status <= 299 {
			g.replicaHealth.clear(prep.cand.box, prep.model, reqCap, hasImages)
		}
		ended = true
		g.finishUnifiedStream(sctx, w, r, key, prep.cand.box, prep.model, s, prep.frame, prep.rm, start, arm)
		return true
	}

	tryGroup := func(group []unifiedCandidate, moreAfter bool) (handled, internalErr bool) {
		var busy []prepared
		// Pass 1: try every candidate in this group non-blockingly so saturated or disconnecting
		// boxes fail over immediately.
		for i, cand := range group {
			if ctx.Err() != nil {
				return false, false
			}
			prep, err := prepareFor(cand)
			if err != nil {
				if errors.Is(err, errInternal) {
					return false, true
				}
				setLast(err, cand.box, cand.model, proto.Frame{})
				continue
			}
			s, err := p.hub.TryDo(ctx, cand.box, key.OwnerBox == cand.box, prep.stream, prep.frame)
			if err == nil {
				hasMore := i+1 < len(group) || len(busy) > 0 || moreAfter
				if handleStream(prep, s, hasMore, i+1 < len(group) || moreAfter) {
					return true, false
				}
				continue
			}
			setLast(err, cand.box, prep.model, prep.frame)
			if errors.Is(err, ErrBusy) {
				busy = append(busy, prep)
				continue
			}
			if ctx.Err() != nil {
				return false, false
			}
			if !endedByPause(err) {
				g.replicaHealth.recordFailure(cand.box, prep.model, reqCap, false, false, p.now())
			}
		}

		if refused != nil && !queueAfterRefusal { // the caller has their own 400 coming, and waits in no queue for it
			return false, false
		}

		// Pass 2: every live candidate in this group was busy; queue on the one with the best loaded
		// score (and fail over if it drops or rejects the request).
		slices.SortStableFunc(busy, func(a, b prepared) int { return a.cand.queueRank - b.cand.queueRank })
		for i, prep := range busy {
			if ctx.Err() != nil {
				return false, false
			}
			s, err := p.hub.Do(ctx, prep.cand.box, key.OwnerBox == prep.cand.box, prep.stream, prep.frame)
			if err == nil {
				hasMore := i+1 < len(busy) || moreAfter
				if handleStream(prep, s, hasMore, false) {
					return true, false
				}
				continue
			}
			setLast(err, prep.cand.box, prep.model, prep.frame)
			if ctx.Err() != nil {
				return false, false
			}
			// A queue that ran out of time is a busy box, and it has not failed.
			if !errors.Is(err, ErrBusy) && !endedByPause(err) {
				g.replicaHealth.recordFailure(prep.cand.box, prep.model, reqCap, false, false, p.now())
			}
		}
		return false, false
	}

	if handled, intErr := tryGroup(healthy, len(cooled) > 0); handled {
		return
	} else if intErr {
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	if handled, intErr := tryGroup(cooled, false); handled {
		return
	} else if intErr {
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}

	if ctx.Err() == nil && refused != nil {
		writeFailedAttempt(w, refused)
		return
	}
	if ctx.Err() == nil && lastFailed != nil {
		if !anyNonUnsupported && reqCap != proto.CapChat && isUnsupportedCapStatus(lastFailed.status) {
			writeError(w, http.StatusServiceUnavailable, "no online box currently supports "+reqCap)
			return
		}
		writeFailedAttempt(w, lastFailed)
		return
	}

	if len(attempts) == 0 {
		if ctx.Err() == nil {
			writeError(w, http.StatusServiceUnavailable, "no online box available")
		}
		return
	}
	last, back := attempts[len(attempts)-1], time.Time{}
	for _, a := range attempts {
		var pe *pausedError
		if !errors.As(a.err, &pe) {
			last = a
		} else {
			back = earlier(back, pe.until)
		}
	}
	if errors.Is(last.err, ErrPaused) {
		last.err = &pausedError{back}
	}
	relayed, status := isHubRelayErr(last.err), http.StatusBadRequest
	if relayed {
		status = statusOf(last.err)
	}
	if ctx.Err() == nil {
		p.setRetryAfter(w, last.err)
		writeError(w, status, last.err.Error())
	}
	if relayed {
		if last.why == blameFault && unrecorded == nil {
			last.why = blameNone // that failure has its record already
		}
		ended = true
		p.ledger(sctx, last.box, key.ID, last.model, r.URL.Path, start, status, leftMeter(last.err), last.why, arm)
		unrecorded = nil // the row holds it
	}
}

func isHubRelayErr(err error) bool {
	var ae *AgentError
	return errors.Is(err, ErrBusy) || errors.Is(err, ErrOffline) || errors.Is(err, ErrPaused) || errors.Is(err, ErrWentOffline) ||
		errors.Is(err, ErrTimeout) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) ||
		errors.As(err, &ae) || errors.Is(err, errTooSlow)
}

func (g *Gateway) finishUnifiedStream(sctx context.Context, w http.ResponseWriter, r *http.Request, key store.Key, box, model string, s *Stream, req proto.Frame, rm requestMedia, start time.Time, arm string) {
	uw := newUnifiedResponseWriter(w, box, model, nodeKindDedicated)
	status, m, abort, why := g.proxy.relayStream(uw, r, box, model, s, req, rm, start)
	uw.flushTail()
	if r.URL.Path == pathVideos && status >= 200 && status <= 299 && m != nil && m.jsonBody && len(m.body) > 0 {
		var v struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(m.body, &v) == nil && v.ID != "" {
			g.proxy.rememberVideoJob(v.ID, box, model, key.ID)
		}
	}
	g.proxy.ledger(sctx, box, key.ID, model, r.URL.Path, start, status, m, why, arm)
	if abort {
		panic(http.ErrAbortHandler)
	}
}

type attrMode int

const (
	attrModePass attrMode = iota
	attrModeJSON
	attrModeSSE
)

// maxAttrHold is the most bytes of an answer a unifiedResponseWriter holds back while it looks for
// the place of the attribution: one stream line, or the white space at the start of a JSON answer.
// It is as much as a call may hold for a slow consumer, and twice an agent's largest message, so a
// line with a picture of several megabytes in it fits. A longer line passes through unchanged,
// without the attribution; X-CT-Box, X-CT-Model and X-CT-Node-Kind still name the box.
const maxAttrHold = maxBuffered

// unifiedResponseWriter wraps an http.ResponseWriter for unified /v1 responses to attach
// X-CT-Node-Kind and inject top-level "communitytokens":{node,model,node_kind} attribution into
// 2xx JSON objects and SSE JSON data chunks without buffering full response bodies.
type unifiedResponseWriter struct {
	w         http.ResponseWriter
	nodeKind  string
	attrField []byte // `"communitytokens":{"node":...,"model":...,"node_kind":...}`
	hold      int    // the most bytes held back: maxAttrHold, and less in tests
	mode      attrMode
	wroteHead bool
	seenBrace bool
	prefixBuf []byte
	sseBuf    []byte // the start of an unfinished stream line
	sseLong   bool   // the unfinished stream line went past hold, and its rest passes through
}

func newUnifiedResponseWriter(w http.ResponseWriter, box, model, nodeKind string) *unifiedResponseWriter {
	enc, _ := json.Marshal(unifiedAttribution{Node: box, Model: model, NodeKind: nodeKind})
	return &unifiedResponseWriter{
		w:         w,
		nodeKind:  nodeKind,
		attrField: append([]byte(`"communitytokens":`), enc...),
		hold:      maxAttrHold,
	}
}

func (u *unifiedResponseWriter) Header() http.Header         { return u.w.Header() }
func (u *unifiedResponseWriter) Unwrap() http.ResponseWriter { return u.w }

func (u *unifiedResponseWriter) WriteHeader(status int) {
	if u.wroteHead {
		return
	}
	u.wroteHead = true
	if u.nodeKind != "" {
		u.w.Header().Set(headerNodeKind, u.nodeKind)
	}
	if status >= 200 && status <= 299 {
		switch mediaType(u.w.Header().Get("Content-Type")) {
		case "application/json":
			u.mode = attrModeJSON
		case "text/event-stream":
			u.mode = attrModeSSE
		}
	}
	u.w.WriteHeader(status)
}

func isJSONSpace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\r' || b == '\n'
}

func (u *unifiedResponseWriter) writeRaw(b []byte) (int, error) {
	return u.w.Write(b) //nolint:gosec // G705: Content-Type is restricted by allowedResponseType to non-executable types with X-Content-Type-Options: nosniff
}

func (u *unifiedResponseWriter) Write(p []byte) (int, error) {
	if !u.wroteHead {
		u.WriteHeader(http.StatusOK)
	}
	if len(p) == 0 {
		return 0, nil
	}
	switch u.mode {
	case attrModeJSON:
		return u.writeJSON(p)
	case attrModeSSE:
		return u.writeSSE(p)
	case attrModePass:
		return u.writeRaw(p)
	}
	return u.writeRaw(p)
}

// passPrefix sends the held start of a JSON answer and then rest, and what follows passes through.
func (u *unifiedResponseWriter) passPrefix(rest []byte) error {
	u.mode = attrModePass
	held := u.prefixBuf
	u.prefixBuf = nil
	for _, b := range [][]byte{held, rest} {
		if len(b) == 0 {
			continue
		}
		if _, err := u.writeRaw(b); err != nil {
			return err
		}
	}
	return nil
}

func (u *unifiedResponseWriter) writeJSON(p []byte) (int, error) {
	origLen := len(p)
	i := 0
	if !u.seenBrace {
		for i < len(p) && isJSONSpace(p[i]) {
			u.prefixBuf = append(u.prefixBuf, p[i])
			i++
		}
		if len(u.prefixBuf) > u.hold || (i < len(p) && p[i] != '{') {
			if err := u.passPrefix(p[i:]); err != nil {
				return 0, err
			}
			return origLen, nil
		}
		if i == len(p) {
			return origLen, nil
		}
		u.seenBrace = true
		u.prefixBuf = append(u.prefixBuf, '{')
		i++
	}
	for i < len(p) && isJSONSpace(p[i]) {
		u.prefixBuf = append(u.prefixBuf, p[i])
		i++
	}
	if len(u.prefixBuf) > u.hold {
		if err := u.passPrefix(p[i:]); err != nil {
			return 0, err
		}
		return origLen, nil
	}
	if i == len(p) {
		return origLen, nil
	}
	u.mode = attrModePass
	var out bytes.Buffer
	out.Grow(len(u.prefixBuf) + len(u.attrField) + 1 + len(p) - i)
	out.Write(u.prefixBuf)
	out.Write(u.attrField)
	if p[i] != '}' {
		out.WriteByte(',')
	}
	out.Write(p[i:])
	u.prefixBuf = nil
	if _, err := u.writeRaw(out.Bytes()); err != nil {
		return 0, err
	}
	return origLen, nil
}

func (u *unifiedResponseWriter) injectSSELine(line []byte) []byte {
	trimmed := bytes.TrimSuffix(line, []byte("\r"))
	rest, ok := bytes.CutPrefix(trimmed, []byte("data:"))
	if !ok {
		return line
	}
	payload := bytes.TrimSpace(rest)
	if len(payload) < 2 || payload[0] != '{' {
		return line
	}
	// Find first non-whitespace byte after '{'.
	j := 1
	for j < len(payload) && isJSONSpace(payload[j]) {
		j++
	}
	if j >= len(payload) {
		return line
	}
	var out bytes.Buffer
	out.Grow(len(line) + len(u.attrField) + 2)
	out.WriteString("data: {")
	out.Write(u.attrField)
	if payload[j] != '}' {
		out.WriteByte(',')
	}
	out.Write(payload[j:])
	if bytes.HasSuffix(line, []byte("\r")) {
		out.WriteByte('\r')
	}
	return out.Bytes()
}

func (u *unifiedResponseWriter) writeSSE(p []byte) (int, error) {
	var out bytes.Buffer
	for rest := p; len(rest) > 0; {
		part, after, ended := bytes.Cut(rest, []byte("\n")) // the held bytes have no line end in them
		rest = after
		switch {
		case u.sseLong:
			out.Write(part)
		case len(u.sseBuf)+len(part) > u.hold:
			out.Write(u.sseBuf)
			out.Write(part)
			u.sseBuf, u.sseLong = nil, true
		case !ended:
			u.sseBuf = append(u.sseBuf, part...)
		case len(u.sseBuf) == 0:
			out.Write(u.injectSSELine(part))
		default:
			out.Write(u.injectSSELine(append(u.sseBuf, part...)))
			u.sseBuf = nil
		}
		if ended {
			out.WriteByte('\n')
			u.sseLong = false
		}
	}
	if out.Len() > 0 {
		if _, err := u.writeRaw(out.Bytes()); err != nil {
			return 0, err
		}
	}
	return len(p), nil
}

func (u *unifiedResponseWriter) flushTail() {
	if len(u.prefixBuf) > 0 {
		_, _ = u.writeRaw(u.prefixBuf)
		u.prefixBuf = nil
	}
	if len(u.sseBuf) > 0 {
		_, _ = u.writeRaw(u.injectSSELine(u.sseBuf))
		u.sseBuf = nil
	}
}

func (p *Proxy) rememberVideoJob(jobID, box, model, keyID string) {
	now := p.now()
	p.videoJobsMu.Lock()
	defer p.videoJobsMu.Unlock()
	if p.videoJobs == nil {
		p.videoJobs = map[string]videoJobRoute{}
	}
	for id, entry := range p.videoJobs {
		if now.Sub(entry.createdAt) > videoJobTTL {
			delete(p.videoJobs, id)
		}
	}
	if len(p.videoJobs) >= maxTrackedVideos {
		var oldestID string
		var oldestAt time.Time
		for id, entry := range p.videoJobs {
			if oldestID == "" || entry.createdAt.Before(oldestAt) {
				oldestID, oldestAt = id, entry.createdAt
			}
		}
		if oldestID != "" {
			delete(p.videoJobs, oldestID)
		}
	}
	p.videoJobs[jobID] = videoJobRoute{box: box, model: model, keyID: keyID, createdAt: now}
}

func (p *Proxy) lookupVideoJob(jobID string) (videoJobRoute, bool) {
	now := p.now()
	p.videoJobsMu.Lock()
	defer p.videoJobsMu.Unlock()
	entry, ok := p.videoJobs[jobID]
	if !ok {
		return videoJobRoute{}, false
	}
	if now.Sub(entry.createdAt) > videoJobTTL {
		delete(p.videoJobs, jobID)
		return videoJobRoute{}, false
	}
	return entry, true
}

func (g *Gateway) serveUnifiedVideoGet(sctx context.Context, w http.ResponseWriter, r *http.Request, key store.Key, jobID string, isContent bool, start time.Time) {
	p := g.proxy
	route, ok := p.lookupVideoJob(jobID)
	if !ok || (route.keyID != "" && route.keyID != key.ID && key.OwnerBox != route.box) {
		writeError(w, http.StatusNotFound, "unknown video job")
		return
	}
	b, err := p.st.GetBox(sctx, route.box)
	if errors.Is(err, store.ErrNoRows) || (err == nil && b.Disabled) {
		writeError(w, http.StatusServiceUnavailable, ErrOffline.Error())
		return
	}
	if err != nil {
		internalError(w, "unified video box", err)
		return
	}
	if p.hub.vouchedOnly(route.box) {
		allowed, verr := p.callerVouched(sctx, route.box, key)
		if verr != nil {
			internalError(w, "unified video vouch", verr)
			return
		}
		if !allowed {
			writeError(w, http.StatusForbidden, notVouched(key.Label))
			return
		}
	}
	if b.SwitchedOff || !p.hub.Online(route.box) { // switched off counts as offline before the heartbeat drops the agent
		writeError(w, http.StatusServiceUnavailable, ErrOffline.Error())
		if isContent {
			p.ledger(sctx, route.box, key.ID, route.model, r.URL.Path, start, http.StatusServiceUnavailable, nil, blameNone, "")
		}
		return
	}
	frame := proto.Frame{Method: r.Method, Path: r.URL.Path}
	uw := newUnifiedResponseWriter(w, route.box, route.model, nodeKindDedicated)
	status, m, abort, why := p.relay(uw, r, route.box, route.model, key.OwnerBox == route.box, false, frame, requestMedia{path: r.URL.Path}, start)
	uw.flushTail()
	if isContent {
		p.ledger(sctx, route.box, key.ID, route.model, r.URL.Path, start, status, m, why, "")
	}
	if abort {
		panic(http.ErrAbortHandler)
	}
}

func (g *Gateway) serveUnifiedBrowserChat(sctx context.Context, w http.ResponseWriter, r *http.Request, callerKey store.Key, wantModel string, body []byte) {
	nodes := g.listOnlineBrowserNodes()
	var chosen *browserNode
	var vouchers []string
	unread := false // the database could not say whether a tab still has its vouch
	for _, node := range nodes {
		if wantModel != "" && wantModel != unifiedModelAuto && node.model != wantModel {
			continue
		}
		vs, vStatus := g.recheckBrowserNode(sctx, node)
		if vStatus != http.StatusOK {
			unread = unread || vStatus == http.StatusInternalServerError
			continue
		}
		if node.isBusy() {
			continue
		}
		chosen = node
		vouchers = vs
		break
	}
	if chosen == nil && unread {
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	if chosen == nil {
		writeError(w, http.StatusServiceUnavailable, "no online browser node available")
		return
	}
	rewritten, err := rewriteJSONModel(body, chosen.model)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	g.serveBrowserNodeChat(w, r, chosen, callerKey, vouchers, rewritten)
}

func chatMessagesHaveImages(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return false
	}
	var msgs []struct {
		Content json.RawMessage `json:"content"`
	}
	if json.Unmarshal(raw, &msgs) != nil {
		return false
	}
	for _, m := range msgs {
		var parts []struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(m.Content, &parts) != nil {
			continue
		}
		for _, p := range parts {
			if p.Type == "image_url" || p.Type == "input_image" {
				return true
			}
		}
	}
	return false
}

func extractRequestedModel(path, contentType string, body []byte) (string, bool, bool, error) {
	if path == pathAudioTranscriptions {
		model, err := proto.MultipartModel(contentType, body)
		if err == nil {
			err = checkModelName(model)
		}
		return model, false, false, err
	}
	var req map[string]json.RawMessage
	if err := json.Unmarshal(body, &req); err != nil || req == nil {
		return "", false, false, errors.New("request body must be a JSON object")
	}
	if !proto.ModelKeyOnce(body) {
		return "", false, false, errors.New(`request must name the model once, as "model"`)
	}
	hasTools := false
	hasImages := false
	for _, k := range slices.Sorted(maps.Keys(req)) {
		if path == pathChatCompletions {
			for _, b := range blockedIntegrationKeys {
				if strings.EqualFold(k, b) {
					return "", false, false, fmt.Errorf("key %q is not permitted: server-side tool integrations are disabled", k)
				}
			}
			for _, tk := range toolCallKeys {
				if strings.EqualFold(k, tk) && !bytes.Equal(bytes.TrimSpace(req[k]), []byte("null")) {
					hasTools = true
				}
			}
		}
	}
	if path == pathChatCompletions {
		hasImages = chatMessagesHaveImages(req["messages"])
	}
	var model string
	if json.Unmarshal(req["model"], &model) != nil || model == "" {
		return "", false, false, errors.New("model is required")
	}
	return model, hasTools, hasImages, checkModelName(model)
}

func rewriteJSONModel(body []byte, model string) ([]byte, error) {
	var req map[string]json.RawMessage
	if err := json.Unmarshal(body, &req); err != nil || req == nil {
		return nil, errors.New("request body must be a JSON object")
	}
	encoded, err := json.Marshal(model)
	if err != nil {
		return nil, err
	}
	req["model"] = encoded
	return json.Marshal(req)
}

func rewriteMultipartModel(contentType string, body []byte, model string) (string, []byte, error) {
	mt, params, err := mime.ParseMediaType(contentType)
	if err != nil || mt != "multipart/form-data" || params["boundary"] == "" {
		return "", nil, errors.New("content type must be multipart/form-data")
	}
	mr := multipart.NewReader(bytes.NewReader(body), params["boundary"])
	var out bytes.Buffer
	mw := multipart.NewWriter(&out)
	for {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", nil, errors.New("invalid multipart form data")
		}
		name := part.FormName()
		data, rerr := io.ReadAll(part)
		_ = part.Close()
		if rerr != nil {
			return "", nil, errors.New("invalid multipart form data")
		}
		if name == "model" {
			if err := mw.WriteField("model", model); err != nil {
				return "", nil, err
			}
			continue
		}
		hdr := make(textproto.MIMEHeader, len(part.Header))
		maps.Copy(hdr, part.Header)
		pw, err := mw.CreatePart(hdr)
		if err != nil {
			return "", nil, err
		}
		if _, err := pw.Write(data); err != nil {
			return "", nil, err
		}
	}
	if err := mw.Close(); err != nil {
		return "", nil, err
	}
	return mw.FormDataContentType(), out.Bytes(), nil
}
