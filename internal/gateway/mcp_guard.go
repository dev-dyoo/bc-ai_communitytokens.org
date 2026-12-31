package gateway

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log"
	"mime"
	"net/http"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/past5/communitytokens.org/internal/store"
)

const (
	// mcpAnonPerMinute bounds the requests one client address may send to /mcp in a minute.
	mcpAnonPerMinute = 60
	// mcpKeyPerMinute bounds the requests one key may send to /mcp in a minute.
	mcpKeyPerMinute = 300

	// mcpUnknownTool is the name a count takes when the call names no directory tool.
	mcpUnknownTool = "(unknown)"
)

// mcpCaller says who sent a /mcp request: the key it carried, if any, and its client address.
type mcpCaller struct {
	key   store.Key
	keyed bool
	addr  string
}

type mcpCallerCtx struct{}

// mcpCallerOf returns the caller the guard set on ctx, and the zero value when it set none.
func mcpCallerOf(ctx context.Context) mcpCaller {
	c, _ := ctx.Value(mcpCallerCtx{}).(mcpCaller)
	return c
}

// guardMCP runs the checks in front of /mcp: media type, origin, key and request window. A method
// other than POST goes to the SDK, which answers 405.
func (g *Gateway) guardMCP(next http.Handler) http.Handler {
	anon, keyed := newRateWindow(time.Minute), newRateWindow(time.Minute)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			next.ServeHTTP(w, r)
			return
		}
		if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/json" {
			writeError(w, http.StatusUnsupportedMediaType, "Content-Type must be application/json")
			return
		}
		if o := r.Header.Get("Origin"); o != "" && o != g.baseURL() {
			writeError(w, http.StatusForbidden, "cross-site requests are refused")
			return
		}
		c := mcpCaller{addr: g.clientNetwork(r)}
		window, id, perMinute := anon, c.addr, mcpAnonPerMinute
		if r.Header.Get("Authorization") != "" {
			k, err := g.proxy.key(r)
			switch {
			case errors.Is(err, store.ErrNoRows), errors.Is(err, errKeyExpired):
				// A bad or expired key spends the address's window, so a flood of them meets 429.
				if !anon.allow(c.addr, g.now(), mcpAnonPerMinute, 0) {
					w.Header().Set("Retry-After", "60")
					writeError(w, http.StatusTooManyRequests, "rate limit exceeded")
					return
				}
				if errors.Is(err, errKeyExpired) {
					writeError(w, http.StatusUnauthorized, errMsgSessionEnded)
					return
				}
				writeError(w, http.StatusUnauthorized, "invalid key")
				return
			case err != nil:
				log.Printf("mcp key lookup: %v", err)
				writeError(w, http.StatusInternalServerError, "internal error")
				return
			}
			c.key, c.keyed = k, true
			window, id, perMinute = keyed, k.ID, mcpKeyPerMinute
		}
		if !window.allow(id, g.now(), perMinute, 0) {
			w.Header().Set("Retry-After", "60")
			writeError(w, http.StatusTooManyRequests, "rate limit exceeded")
			return
		}
		if batch, err := startsBatch(r); err != nil {
			writeError(w, http.StatusBadRequest, "unreadable body")
			return
		} else if batch {
			writeError(w, http.StatusBadRequest, "batch requests are refused")
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), mcpCallerCtx{}, c)))
	})
}

// startsBatch reports whether the body is a JSON array, which the SDK reads as a batch of calls
// that the request window would count once. It reads at most maxJSONBody+1 bytes and puts them
// back in front of the rest, so an oversized body still reaches the SDK's own limit.
func startsBatch(r *http.Request) (bool, error) {
	head, err := io.ReadAll(io.LimitReader(r.Body, maxJSONBody+1))
	if err != nil {
		return false, err
	}
	r.Body = struct {
		io.Reader
		io.Closer
	}{io.MultiReader(bytes.NewReader(head), r.Body), r.Body}
	return bytes.HasPrefix(bytes.TrimLeft(head, " \t\r\n"), []byte("[")), nil
}

// countMCP is a receiving middleware that adds one to the day's count for each tools/call, under
// the tool's name when it is a directory tool and under (unknown) otherwise. A call to one of
// plugins, the plugin tools on this server, is left out: its ledger row in tool_calls records it.
func (g *Gateway) countMCP(keyed bool, plugins map[string]bool) mcp.Middleware {
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if method == "tools/call" {
				g.countToolCall(ctx, req, keyed, plugins)
			}
			return next(ctx, method, req)
		}
	}
}

// directoryToolNames are the names of the eight directory tools, the names countMCP counts under.
var directoryToolNames = map[string]bool{
	"ct_network_stats": true, "ct_list_boxes": true, "ct_get_box": true, "ct_recent_ledger": true,
	"ct_leaderboard": true, "ct_check_vouches": true, "ct_list_browser_nodes": true, "ct_list_gateways": true,
}

func (g *Gateway) countToolCall(ctx context.Context, req mcp.Request, keyed bool, plugins map[string]bool) {
	tool := mcpUnknownTool
	if p, ok := req.GetParams().(*mcp.CallToolParamsRaw); ok {
		if plugins[p.Name] {
			return
		}
		if directoryToolNames[p.Name] {
			tool = p.Name
		}
	}
	day := g.now().UTC().Format("2006-01-02")
	if err := g.st.CountMCP(context.WithoutCancel(ctx), day, tool, keyed); err != nil {
		log.Printf("mcp count: %v", err)
	}
}
