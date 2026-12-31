package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/past5/communitytokens.org/internal/store"
)

const (
	defaultMCPLedgerLimit = 25
	maxMCPLedgerLimit     = 100
)

// errMCPInternal is what a tool returns when the store or an encoder fails: the caller sees
// "internal error" and no detail.
var errMCPInternal = errors.New("internal error")

// directoryTool is one of the read-only directory tools: its definition and the function that runs
// it. call gets the raw arguments, which are never empty.
type directoryTool struct {
	def  *mcp.Tool
	call func(ctx context.Context, args json.RawMessage) (*mcp.CallToolResult, error)
}

func mcpReadOnlyHints() *mcp.ToolAnnotations {
	return &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true, DestructiveHint: new(false), OpenWorldHint: new(false)}
}

// mcpText is a tool result holding one text block.
func mcpText(text string, isError bool) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}, IsError: isError}
}

// mcpJSON is a tool result holding v as indented JSON text and as structured content.
func mcpJSON(v any) *mcp.CallToolResult {
	b, _ := json.MarshalIndent(v, "", "  ")
	res := mcpText(string(b), false)
	res.StructuredContent = v
	return res
}

// mcpCard is a card as the tools give it: without its owner's own status, which an owner shares with
// people on the site (ADR 0070).
func mcpCard(c cardView) cardView {
	c.OwnerStatus = ""
	return c
}

// directoryTools lists the seven read-only tools in catalogue order.
func (g *Gateway) directoryTools() []directoryTool {
	return []directoryTool{
		{
			def: &mcp.Tool{
				Name:        "ct_network_stats",
				Description: "Live Community Tokens network statistics: online/total boxes, shared memory and GPU cores, calls, tokens, equivalent media tokens, and recent throughput.",
				InputSchema: map[string]any{
					"type":                 "object",
					"properties":           map[string]any{},
					"additionalProperties": false,
				},
				Annotations: mcpReadOnlyHints(),
			},
			call: func(ctx context.Context, rawArgs json.RawMessage) (*mcp.CallToolResult, error) {
				b, err := g.statsBody(ctx)
				if err != nil {
					return nil, errMCPInternal
				}
				var stats statsView
				if err := json.Unmarshal(b, &stats); err != nil {
					return nil, errMCPInternal
				}
				return mcpJSON(stats), nil
			},
		},
		{
			def: &mcp.Tool{
				Name:        "ct_list_boxes",
				Description: "List enrolled community compute boxes with status, hardware, engine, shared models, capabilities (chat, images, speech, transcriptions, videos), allow_tools, vouched_only, vouches, and usage totals.",
				InputSchema: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"status": map[string]any{
							"type":        "string",
							"enum":        []string{"online", "paused", "offline", "all"},
							"description": "Filter boxes by status: online serves calls, paused is connected and takes no new work for now (default: all).",
						},
						"capability": map[string]any{
							"type":        "string",
							"enum":        []string{"chat", "images", "speech", "transcriptions", "videos"},
							"description": "Return only boxes advertising this capability.",
						},
						"allow_tools_only": map[string]any{
							"type":        "boolean",
							"description": "When true, return only boxes whose producer opted into client-side tool calls (--allow-tools).",
						},
					},
					"additionalProperties": false,
				},
				Annotations: mcpReadOnlyHints(),
			},
			call: func(ctx context.Context, rawArgs json.RawMessage) (*mcp.CallToolResult, error) {
				var args struct {
					Status         string `json:"status"`
					Capability     string `json:"capability"`
					AllowToolsOnly bool   `json:"allow_tools_only"`
				}
				if json.Unmarshal(rawArgs, &args) != nil {
					return mcpBadArguments("ct_list_boxes")
				}
				status := strings.ToLower(strings.TrimSpace(args.Status))
				if status == "all" {
					status = ""
				}
				if status != "" && !slices.Contains([]string{statusOnline, statusPaused, statusOffline}, status) {
					return mcpText(`status must be "online", "paused", "offline", or "all"`, true), nil
				}
				capFilter := strings.ToLower(strings.TrimSpace(args.Capability))
				if capFilter != "" && !slices.Contains([]string{"chat", "images", "speech", "transcriptions", "videos"}, capFilter) {
					return mcpText(`capability must be "chat", "images", "speech", "transcriptions", or "videos"`, true), nil
				}
				cs, err := g.cards(ctx, func(b store.Box) bool { return !isTest(b.Name) })
				if err != nil {
					return nil, errMCPInternal
				}
				filtered := make([]cardView, 0, len(cs))
				for _, c := range cs {
					if status != "" && c.Status != status {
						continue
					}
					if capFilter != "" && !slices.Contains(c.Capabilities, capFilter) {
						continue
					}
					if args.AllowToolsOnly && (c.AllowTools == nil || !*c.AllowTools) {
						continue
					}
					filtered = append(filtered, mcpCard(c))
				}
				return mcpJSON(map[string]any{
					"count": len(filtered),
					"boxes": filtered,
				}), nil
			},
		},
		{
			def: &mcp.Tool{
				Name:        "ct_get_box",
				Description: "Get the full public card for one enrolled box by name, including models, context lengths, capabilities, queue state, badges, and usage totals.",
				InputSchema: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"name": map[string]any{
							"type":        "string",
							"description": "The box name (3 to 32 lowercase letters, digits, or hyphens).",
						},
					},
					"required":             []string{"name"},
					"additionalProperties": false,
				},
				Annotations: mcpReadOnlyHints(),
			},
			call: func(ctx context.Context, rawArgs json.RawMessage) (*mcp.CallToolResult, error) {
				var args struct {
					Name string `json:"name"`
				}
				if json.Unmarshal(rawArgs, &args) != nil {
					return mcpBadArguments("ct_get_box")
				}
				boxName := strings.ToLower(strings.TrimSpace(args.Name))
				if !validBoxName(boxName) {
					return mcpText("invalid box name", true), nil
				}
				b, err := g.st.GetBox(ctx, boxName)
				if errors.Is(err, store.ErrNoRows) || (err == nil && (b.Disabled || isTest(b.Name))) {
					return mcpText("unknown box: "+boxName, true), nil
				}
				if err != nil {
					return nil, errMCPInternal
				}
				agg, err := g.cardAgg(ctx, b.Name)
				if err != nil {
					return nil, errMCPInternal
				}
				return mcpJSON(mcpCard(g.card(b, agg))), nil
			},
		},
		{
			def: &mcp.Tool{
				Name:        "ct_recent_ledger",
				Description: "Recent sanitized call rows (timings, status codes, token and media counts; never prompt or answer text) plus per-box and network totals.",
				InputSchema: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"limit": map[string]any{
							"type":        "integer",
							"minimum":     1,
							"maximum":     maxMCPLedgerLimit,
							"description": "Maximum number of recent rows to return (1 to 100, default 25).",
						},
						"box": map[string]any{
							"type":        "string",
							"description": "Optional box name filter.",
						},
						"errors_only": map[string]any{
							"type":        "boolean",
							"description": "When true, return only non-2xx call rows.",
						},
					},
					"additionalProperties": false,
				},
				Annotations: mcpReadOnlyHints(),
			},
			call: func(ctx context.Context, rawArgs json.RawMessage) (*mcp.CallToolResult, error) {
				var args struct {
					Limit      int    `json:"limit"`
					Box        string `json:"box"`
					ErrorsOnly bool   `json:"errors_only"`
				}
				if json.Unmarshal(rawArgs, &args) != nil {
					return mcpBadArguments("ct_recent_ledger")
				}
				limit := defaultMCPLedgerLimit
				if args.Limit > 0 {
					limit = min(args.Limit, maxMCPLedgerLimit)
				}
				boxFilter := strings.ToLower(strings.TrimSpace(args.Box))
				if boxFilter != "" && !validBoxName(boxFilter) {
					return mcpText("invalid box name", true), nil
				}
				fetchLimit := limit
				if boxFilter != "" || args.ErrorsOnly {
					fetchLimit = maxLedgerLimit
				}
				rows, err := g.st.LedgerRows(ctx, fetchLimit, false)
				if err != nil {
					return nil, errMCPInternal
				}
				totals, err := g.ledgerTotals(ctx, false)
				if err != nil {
					return nil, errMCPInternal
				}
				outRows := make([]ledgerRowView, 0, limit)
				for _, u := range rows {
					if boxFilter != "" && u.Box != boxFilter {
						continue
					}
					if args.ErrorsOnly && u.Status >= 200 && u.Status <= 299 {
						continue
					}
					outRows = append(outRows, ledgerRowView{
						ID: u.ID, TS: u.TS, Box: u.Box, Model: u.Model, Key: u.KeyLabel,
						PromptTokens: u.PromptTokens, CompletionTokens: u.CompletionTokens, TTFTMS: u.TTFTMS,
						DurationMS: u.DurationMS, Status: u.Status, Test: u.Test,
						MediaKind: u.MediaKind, MediaUnit: u.MediaUnit, MediaQty: u.MediaQty, EquivalentTokens: u.EquivalentTokens,
					})
					if len(outRows) >= limit {
						break
					}
				}
				boxTotals := make([]totalsView, 0, len(totals))
				var all store.Totals
				for _, t := range totals {
					boxTotals = append(boxTotals, totalsOf(t))
					all.Requests += t.Requests
					all.PromptTokens += t.PromptTokens
					all.CompletionTokens += t.CompletionTokens
					all.Images += t.Images
					all.AudioSeconds += t.AudioSeconds
					all.SpeechCharacters += t.SpeechCharacters
					all.EquivalentTokens += t.EquivalentTokens
				}
				return mcpJSON(map[string]any{
					"count": len(outRows),
					"rows":  outRows,
					"totals": map[string]any{
						"all":   totalsOf(all),
						"boxes": boxTotals,
					},
				}), nil
			},
		},
		{
			def: &mcp.Tool{
				Name:        "ct_leaderboard",
				Description: "Community Leaderboard: Hall of Fame founding members and Top Contributors ranked by served calls and tokens.",
				InputSchema: map[string]any{
					"type":                 "object",
					"properties":           map[string]any{},
					"additionalProperties": false,
				},
				Annotations: mcpReadOnlyHints(),
			},
			call: func(ctx context.Context, rawArgs json.RawMessage) (*mcp.CallToolResult, error) {
				b, err := g.leaderboardBody(ctx)
				if err != nil {
					return nil, errMCPInternal
				}
				var board leaderboardView
				if err := json.Unmarshal(b, &board); err != nil {
					return nil, errMCPInternal
				}
				return mcpJSON(board), nil
			},
		},
		{
			def: &mcp.Tool{
				Name:        "ct_check_vouches",
				Description: "Check active peer vouches for a box name or a consumer key's 6-character ledger label.",
				InputSchema: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"subject_type": map[string]any{
							"type":        "string",
							"enum":        []string{"box", "key"},
							"description": "Whether subject_id names a box or a consumer key.",
						},
						"subject_id": map[string]any{
							"type":        "string",
							"description": "Box name or consumer key ledger label.",
						},
					},
					"required":             []string{"subject_type", "subject_id"},
					"additionalProperties": false,
				},
				Annotations: mcpReadOnlyHints(),
			},
			call: func(ctx context.Context, rawArgs json.RawMessage) (*mcp.CallToolResult, error) {
				var args struct {
					SubjectType string `json:"subject_type"`
					SubjectID   string `json:"subject_id"`
				}
				if json.Unmarshal(rawArgs, &args) != nil {
					return mcpBadArguments("ct_check_vouches")
				}
				stType := strings.ToLower(strings.TrimSpace(args.SubjectType))
				rawID := strings.TrimSpace(args.SubjectID)
				var canonicalID string
				switch stType {
				case store.VouchSubjectBox:
					if !validBoxName(rawID) {
						return mcpText("invalid box name", true), nil
					}
					b, err := g.st.GetBox(ctx, rawID)
					if errors.Is(err, store.ErrNoRows) || (err == nil && (b.Disabled || isTest(b.Name))) {
						return mcpText("unknown box", true), nil
					}
					if err != nil {
						return nil, errMCPInternal
					}
					canonicalID = b.Name
				case store.VouchSubjectKey:
					if rawID == "" || len(rawID) > 64 {
						return mcpText("key label is required", true), nil
					}
					k, err := g.st.ResolveKeyRef(ctx, rawID)
					if errors.Is(err, store.ErrNoRows) || (err == nil && k.Disabled) {
						return mcpText("unknown key", true), nil
					}
					if errors.Is(err, store.ErrAmbiguousKey) {
						return mcpText("ambiguous key label", true), nil
					}
					if err != nil {
						return nil, errMCPInternal
					}
					canonicalID = k.ID
				default:
					return mcpText(`subject_type must be "box" or "key"`, true), nil
				}
				vouchers, err := g.st.ActiveVouchers(ctx, stType, canonicalID)
				if err != nil {
					return nil, errMCPInternal
				}
				if vouchers == nil {
					vouchers = []string{}
				}
				return mcpJSON(vouchResp{
					SubjectType: stType,
					SubjectID:   shownSubject(stType, canonicalID, rawID),
					Count:       len(vouchers),
					Vouchers:    vouchers,
				}), nil
			},
		},
		{
			def: &mcp.Tool{
				Name:        "ct_list_browser_nodes",
				Description: "List currently online vouched WebAssembly/WebGPU browser tabs (node_kind: wasm-tab) with their trust label, voucher boxes, model, engine, GPU, busy state, and opt-in chat endpoint.",
				InputSchema: map[string]any{
					"type":                 "object",
					"properties":           map[string]any{},
					"additionalProperties": false,
				},
				Annotations: mcpReadOnlyHints(),
			},
			call: func(ctx context.Context, rawArgs json.RawMessage) (*mcp.CallToolResult, error) {
				nodes := g.listBrowserNodeViews()
				return mcpJSON(map[string]any{
					"count": len(nodes),
					"nodes": nodes,
				}), nil
			},
		},
		{
			def: &mcp.Tool{
				Name:        "ct_list_gateways",
				Description: "List the Constellation of opted-in community gateways enrolled at this hub, with status, declared place and coordinates, online box counts, capabilities, shared models, and public URLs.",
				InputSchema: map[string]any{
					"type":                 "object",
					"properties":           map[string]any{},
					"additionalProperties": false,
				},
				Annotations: mcpReadOnlyHints(),
			},
			call: func(ctx context.Context, rawArgs json.RawMessage) (*mcp.CallToolResult, error) {
				view, err := g.constellationView(ctx)
				if err != nil {
					return nil, errMCPInternal
				}
				return mcpJSON(view), nil
			},
		},
	}
}

// mcpBadArguments is the tool error for arguments that do not decode.
func mcpBadArguments(tool string) (*mcp.CallToolResult, error) {
	return mcpText("invalid arguments for "+tool, true), nil
}
