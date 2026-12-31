package agent

// Keeping a model loaded after a call through Ollama's OpenAI-compatible API.
//
// Ollama's /v1 endpoints take no keep-alive, so a model that only /v1 calls loaded stops 5 minutes
// after its last call, Ollama's own default, and the next call waits for it to load again: a
// median 10.2 s for a 64k-context Qwen4 on a producer's laptop, measured on 2026-12-18. A call
// that names no keep-alive leaves a loaded model's keep-alive as it is. So once a /v1 call's answer
// has gone out, the agent sends Ollama one call of its own, POST /api/generate with the model and
// the keep-alive and no prompt. While the model is loaded, Ollama answers it at once with
// done_reason "load" and keeps the model for the keep-alive. It sends no options, so Ollama keeps
// the model as it is loaded. A native chat carries the keep-alive itself (serveNative).
//
// The same call loads a model that Ollama has unloaded: a full load nobody asked for, after which
// Ollama keeps the model for the keep-alive. The refresh goes out as the answer ends, while the
// model is still loaded, so Ollama most often finds it loaded. A box that shares two models too
// large to load together, with 2 slots, can see the other case. A call for the other model waits
// for this model's memory; once this answer ends, Ollama unloads this model, starts the other's
// load and then takes the refresh. The refresh makes Ollama unload the other model when its call
// ends and load this one again. Reading /api/ps first misses this, since the model is still listed
// when the refresh goes out, and so does a shorter refreshWait, since Ollama takes the refresh
// about a second later.

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"slices"
	"time"
)

// refreshWait is how long a refresh may take. Ollama answers one for a loaded model at once. Its
// scheduler holds every call while it waits for a model to unload, so a refresh may wait behind
// another model's call.
const refreshWait = 30 * time.Second

// refreshRequest is the body of a refresh: the model and the keep-alive as a Go duration string,
// which /api/generate parses with time.ParseDuration, and nothing else.
type refreshRequest struct {
	Model     string `json:"model"`
	KeepAlive string `json:"keep_alive"`
}

// noteKept records that Ollama took model's keep-alive with a native chat or the preload.
func (rl *relay) noteKept(model string) {
	rl.keptMu.Lock()
	defer rl.keptMu.Unlock()
	rl.keptAt[model] = rl.now()
}

// forget drops model's last refresh, native chat or preload, once Ollama no longer lists the model
// as loaded (warm.go). A call through /v1 that loads it again then gets its refresh at once.
func (rl *relay) forget(model string) {
	rl.keptMu.Lock()
	defer rl.keptMu.Unlock()
	delete(rl.keptAt, model)
}

// refreshDue reports whether a call through /v1 for model is due a refresh: the engine is Ollama,
// the keep-alive is above 0, the box is not paused, and the model's last refresh or
// native chat is at least half the keep-alive old. A refresh that is due counts from now, so calls
// that end together send one. forwardMethod asks before the call's end frame.
func (rl *relay) refreshDue(model string) bool {
	if !rl.ollama || rl.keepAlive <= 0 || rl.resting.Load() {
		return false
	}
	rl.keptMu.Lock()
	defer rl.keptMu.Unlock()
	now := rl.now()
	if last, ok := rl.keptAt[model]; ok && now.Sub(last) < rl.keepAlive/2 {
		return false
	}
	rl.keptAt[model] = now
	return true
}

// refresh asks Ollama to keep model loaded for the keep-alive. forwardMethod calls it after the end
// frame of a call through /v1 whose answer went out whole, when refreshDue let it, and warm calls it
// while the preloaded model sits idle (warm.go). A refresh that fails prints one status line and
// changes nothing else; one that a stop or a dropped connection cuts short prints none.
func (rl *relay) refresh(ctx context.Context, model string) {
	rl.ask(ctx, model, rl.keepAlive, refreshWait, "keep it loaded", "asked Ollama to keep it loaded for "+spoken(rl.keepAlive))
}

// dropExpired forgets each model whose keep-alive from the agent has run out, as a pause begins. A call
// within half a keep-alive of the last one the agent sent goes without (refreshDue) and restarts it at
// Ollama, so one can last a keep-alive and a half. A model loaded after that is another program's, and
// stays.
func (rl *relay) dropExpired() {
	rl.keptMu.Lock()
	defer rl.keptMu.Unlock()
	maps.DeleteFunc(rl.keptAt, func(_ string, at time.Time) bool { return rl.now().Sub(at) >= rl.keepAlive*3/2 })
}

// unloadKept asks Ollama to unload each model that was loaded for the agent's own keep-alive when the
// pause began (dropExpired), or that a call since has had it keep. The calls in flight then may have
// run for longer than the keep-alive, and Ollama starts it again as each one ends.
func (rl *relay) unloadKept(ctx context.Context) {
	rl.keptMu.Lock()
	models := slices.Collect(maps.Keys(rl.keptAt))
	rl.keptMu.Unlock()
	slices.Sort(models)
	for _, m := range models {
		if rl.ask(ctx, m, 0, refreshWait, "unload it", "asked Ollama to unload it until the box shares again") {
			rl.forget(m)
		}
	}
}

// ask sends Ollama POST /api/generate with model, the keep-alive keep and no prompt, within wait,
// and prints one line with the model's name: done when Ollama answers 200, else that asking it to
// do what failed. It reports false, and prints nothing, when ctx ended first: a stop, a dropped
// connection or a change of the box's state cut the call short. A model a rescan withdrew gets no
// such call, an unload included: Ollama may pass it on to another computer now (ADR 0103).
func (rl *relay) ask(ctx context.Context, model string, keep, wait time.Duration, what, done string) bool {
	if !rl.isShared(model) {
		return false
	}
	status, err := rl.askToKeep(ctx, model, keep, wait)
	switch {
	case err != nil && ctx.Err() != nil:
		return false
	case err != nil:
		rl.say("%s: asking Ollama to %s got no answer %s", model, what, noAnswer(err, wait))
	case status != http.StatusOK:
		rl.say("%s: asking Ollama to %s failed: Ollama answered %d", model, what, status)
	default:
		rl.say("%s: %s", model, done)
	}
	return true
}

// askToKeep sends the call ask describes and returns Ollama's status. Ollama loads the model
// when it is not loaded, answers once it is, and keeps it for keep. With 0 it unloads the model.
func (rl *relay) askToKeep(ctx context.Context, model string, keep, wait time.Duration) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	b, _ := json.Marshal(refreshRequest{Model: model, KeepAlive: keep.String()})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, rl.base+"/api/generate", bytes.NewReader(b))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := rl.client.Do(req)
	if err != nil {
		return 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxAPIBody))
	return resp.StatusCode, nil
}
