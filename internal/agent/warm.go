package agent

// Keeping the box's first shared model loaded, and telling the gateway which models are loaded.
//
// A chat that reaches an unloaded model waits for the load: a median 10.2 s for a 64k-context
// Qwen4 on a producer's laptop, measured on 2026-12-18, against a 3-second target for the first
// answer word. So on Ollama, once the gateway has welcomed it, run loads the box's first shared
// model with the call a refresh sends (keepalive.go), and refreshes that model before each
// keep-alive ends while Ollama lists it as loaded, also when no call comes. It loads no other
// model. Once Ollama has unloaded this one, run loads it again only on a later connection whose
// first read of /api/ps finds no model loaded at all: Ollama unloads a model to make room for
// another one's call, and loading it back would push that one out. A call that loads it again gets
// its refresh at once. Producers order their list; --no-preload turns this off, since a large model
// holds the computer's memory while it stays loaded.
//
// While connected, run also reads Ollama's GET /api/ps every 10 s and after each call, and sends
// the gateway a "loaded" frame with the shared models Ollama lists whenever that list changes. The
// gateway routes "auto" by it and shows it on no page (ADR 0034).

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/past5/communitytokens.org/internal/proto"
)

const (
	// loadedEvery is how often run reads Ollama's loaded models while connected. With a keep-alive
	// under 40 s the reads come every quarter keep-alive, at least 1 s apart, so a refresh lands
	// before the keep-alive ends.
	loadedEvery = 10 * time.Second
	// psWait is how long a read of /api/ps may take.
	psWait = 5 * time.Second
	// preloadWait is how long the preload may take: Ollama answers once the model is loaded, which
	// takes seconds for a large model and longer from a slow disk.
	preloadWait = 5 * time.Minute
)

// loadedModels reads Ollama's GET /api/ps and returns the models of shared it lists, in shared's
// order, and how many models it lists in all, shared or not. ok is false when the read fails or
// Ollama answers something it cannot read.
func (rl *relay) loadedModels(ctx context.Context, shared []string) (loaded []string, all int, ok bool) {
	ctx, cancel := context.WithTimeout(ctx, psWait)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rl.base+"/api/ps", nil)
	if err != nil {
		return nil, 0, false
	}
	resp, err := rl.client.Do(req)
	if err != nil {
		return nil, 0, false
	}
	defer func() { _ = resp.Body.Close() }()
	var ps struct {
		Models []struct {
			Name  string `json:"name"`
			Model string `json:"model"`
		} `json:"models"`
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, maxEngineJSON)).Decode(&ps) != nil {
		return nil, 0, false
	}
	listed := map[string]bool{}
	for _, m := range ps.Models {
		listed[m.Name], listed[m.Model] = true, true
	}
	for _, name := range shared {
		if listed[name] {
			loaded = append(loaded, name)
		}
	}
	return loaded, len(ps.Models), true
}

// warm runs beside the heartbeat while a connection is open and the box is inside its sharing hours,
// until ctx ends, on Ollama only. It sends the
// preload when one is due, then reports the loaded models to the gateway at once, after each call
// (poke) and every loadedEvery, and refreshes the preloaded model while Ollama lists it.
//
// The run's first warm preloads at once. A later one, on a new connection or as the hours begin
// again, preloads when its first read of /api/ps lists no model at all, as after a sleep that
// outlasted the keep-alive: then the load pushes no other model out.
func (r *runner) warm(ctx context.Context, send func(proto.Frame) error, poke <-chan struct{}) {
	rl := r.relay
	if !rl.ollama {
		return
	}
	var wg sync.WaitGroup
	defer wg.Wait()
	preloaded := make(chan struct{}, 1)
	loading := "" // the model a preload is loading: /api/ps lists it once the load ends
	preload := func(model string) {
		loading = model
		rl.noteKept(model) // the preload carries the keep-alive: no refresh in its window
		wg.Add(1)
		go func() {
			defer wg.Done()
			if rl.ask(ctx, model, rl.keepAlive, preloadWait, "load it ahead of calls",
				"asked Ollama to load it ahead of calls and keep it loaded for "+spoken(rl.keepAlive)) {
				rl.noteKept(model) // Ollama keeps it for the keep-alive from the load's end
				r.preload = ""     // sent; one cut short goes again on the next connection
			}
			preloaded <- struct{}{} // read the loaded models again: the preload changed them
		}()
	}
	if r.preload != "" {
		preload(r.preload)
	}
	shared := modelNames(r.currentCard().Models) // rescan may replace the card's models meanwhile
	every := loadedEvery
	if rl.warm != "" {
		every = min(every, max(rl.keepAlive/4, time.Second))
	}
	var last []string
	reported, first := false, true
	check := func() {
		loaded, all, ok := rl.loadedModels(ctx, shared)
		if !ok {
			return
		}
		if rl.warm != "" && loading != rl.warm && !slices.Contains(loaded, rl.warm) {
			// Ollama unloaded it. A call that loads it again gets its refresh at once, and so
			// does the next read that finds it loaded.
			rl.forget(rl.warm)
			if first && all == 0 {
				preload(rl.warm)
			}
		}
		first = false
		if !reported || !slices.Equal(loaded, last) {
			if send(proto.Frame{T: "loaded", Loaded: loaded}) != nil {
				return
			}
			last, reported = loaded, true
		}
		if rl.warm != "" && slices.Contains(loaded, rl.warm) && rl.refreshDue(rl.warm) {
			rl.refresh(ctx, rl.warm)
		}
	}
	check()
	next := r.env.WarmAfter(every)
	for {
		select {
		case <-ctx.Done():
			return
		case <-poke:
			check()
		case <-preloaded:
			loading = ""
			check()
		case <-next:
			check()
			next = r.env.WarmAfter(every)
		}
	}
}
