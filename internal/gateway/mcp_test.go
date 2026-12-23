package gateway

import (
	"encoding/json"
	"flag"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/past5/communitytokens.org/internal/proto"
	"github.com/past5/communitytokens.org/internal/store"
)

// seedMCPEnv starts a gateway on a fake clock with the boxes, key, usage rows and vouch the
// directory tools read: sev online with chat, kkrig offline with images, test-hidden, key alice1.
func seedMCPEnv(t *testing.T) *gwEnv {
	t.Helper()
	fc := newFakeClock()
	e := newGatewayEnv(t, fc)

	chatCard := testCard("sev-mac")
	chatCard.AgentVersion = "0.1.11"
	chatCard.AllowTools = true
	chatCard.Capabilities = []string{proto.CapChat}
	chatCard.Models = []proto.Model{{Name: "qwen4:35b-a3b"}}

	imgCard := testCard("kk-rig")
	imgCard.AgentVersion = "0.1.11"
	imgCard.Capabilities = []string{proto.CapImages}
	imgCard.Models = []proto.Model{{Name: "flux-schnell"}}

	sev := e.enroll("sev", chatCard, "Sev MacBook")
	e.enroll("kkrig", imgCard, "KK Studio")
	e.enroll("test-hidden", testCard("test-host"), "Hidden Test Box")
	if err := e.st.InsertKey(t.Context(), store.Key{
		ID: "key_alice", Hash: hashSecret("ctk_alice"), Label: "alice1", CreatedAt: fc.Now(),
	}); err != nil {
		t.Fatal(err)
	}

	// Bring sev online, leave kk offline to test status filtering.
	e.connectCard("sev", sev.token, true, &chatCard)

	// Record one 200 chat call and one 503 error call for ledger filtering.
	pt, ct := 120, 45
	if err := e.st.InsertUsage(t.Context(), store.Usage{
		ID: "u1", TS: fc.Now(), Box: "sev", KeyID: "key_alice", Model: "qwen4:35b-a3b",
		PromptTokens: &pt, CompletionTokens: &ct, DurationMS: 820, Status: http.StatusOK,
	}); err != nil {
		t.Fatal(err)
	}
	if err := e.st.InsertUsage(t.Context(), store.Usage{
		ID: "u2", TS: fc.Now(), Box: "kkrig", KeyID: "key_alice", Model: "flux-schnell",
		DurationMS: 12, Status: http.StatusServiceUnavailable,
	}); err != nil {
		t.Fatal(err)
	}
	if err := e.st.AddVouch(t.Context(), store.VouchSubjectKey, "key_alice", "sev", fc.Now()); err != nil {
		t.Fatal(err)
	}
	return e
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type testToolResult struct {
	Content []struct {
		Text string `json:"text"`
	} `json:"content"`
	IsError bool `json:"isError"`
}

func TestMCPProtocolAndReadOnlyTools(t *testing.T) {
	e := seedMCPEnv(t)

	callMCP := func(body string) apiResp {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/mcp", strings.NewReader(body))
		r.Host = "communitytokens.org"
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Accept", "application/json, text/event-stream")
		return e.serve(r)
	}

	// GET /mcp answers 405 with Allow: POST.
	getReq := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/mcp", nil)
	getReq.Host = "communitytokens.org"
	getRes := e.serve(getReq).want(t, http.StatusMethodNotAllowed)
	if allow := getRes.hdr.Get("Allow"); allow != "POST" {
		t.Errorf("GET /mcp Allow = %q, want POST", allow)
	}

	// initialize negotiates protocol and returns Cache-Control: no-store.
	initRes := callMCP(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`).want(t, http.StatusOK)
	if cc := initRes.hdr.Get("Cache-Control"); cc != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", cc)
	}
	var rpcResp struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Result  json.RawMessage `json:"result"`
		Error   *rpcError       `json:"error"`
	}
	initRes.decode(t, &rpcResp)
	if rpcResp.Error != nil || rpcResp.JSONRPC != "2.0" {
		t.Fatalf("initialize error: %+v", rpcResp)
	}
	if !strings.Contains(string(rpcResp.Result), `"protocolVersion":"2025-03-26"`) {
		t.Fatalf("initialize result = %s", rpcResp.Result)
	}

	// Notification without id gets 202 Accepted and no body.
	notif := callMCP(`{"jsonrpc":"2.0","method":"notifications/initialized"}`).want(t, http.StatusAccepted)
	if len(notif.body) != 0 {
		t.Errorf("notification body = %q, want empty", notif.body)
	}

	// ping returns {}.
	callMCP(`{"jsonrpc":"2.0","id":"p1","method":"ping"}`).want(t, http.StatusOK)

	// Protocol error cases: bad JSON, unknown methods, unknown tool, oversized body.
	callMCP(`{bad`).want(t, http.StatusBadRequest)
	var emptyList struct {
		Result struct {
			Resources []json.RawMessage `json:"resources"`
		} `json:"result"`
	}
	callMCP(`{"jsonrpc":"2.0","id":9,"method":"resources/list"}`).want(t, http.StatusOK).decode(t, &emptyList)
	if len(emptyList.Result.Resources) != 0 {
		t.Errorf("resources/list = %v, want empty", emptyList.Result.Resources)
	}
	// The SDK answers an unknown method with 400 and a plain-text message.
	if res := callMCP(`{"jsonrpc":"2.0","id":9,"method":"nope/nope"}`).want(t, http.StatusBadRequest); !strings.Contains(string(res.body), "nope/nope") {
		t.Errorf("method nope/nope answered %q", res.body)
	}
	var errWrap struct {
		Error *rpcError `json:"error"`
	}
	callMCP(`{"jsonrpc":"2.0","id":10,"method":"tools/call","params":{"name":"nope"}}`).want(t, http.StatusOK).decode(t, &errWrap)
	if errWrap.Error == nil || errWrap.Error.Code != -32602 {
		t.Errorf("unknown tool error = %+v, want -32602", errWrap.Error)
	}
	callMCP(strings.Repeat("x", maxJSONBody+10)).want(t, http.StatusRequestEntityTooLarge)
}

var updateMCPGolden = flag.Bool("update", false, "write the MCP golden files")

// mcpPost sends one JSON-RPC request through the gateway and decodes the result member.
func mcpPost(t *testing.T, e *gwEnv, body string) json.RawMessage {
	t.Helper()
	r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/mcp", strings.NewReader(body))
	r.Host = "communitytokens.org"
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json, text/event-stream")
	res := e.serve(r).want(t, http.StatusOK)
	var wrap struct {
		Result json.RawMessage `json:"result"`
		Error  json.RawMessage `json:"error"`
	}
	res.decode(t, &wrap)
	if wrap.Error != nil {
		t.Fatalf("rpc error for %s: %s", body, wrap.Error)
	}
	return wrap.Result
}

// checkMCPGolden compares got with the golden file as decoded JSON, or writes the file under -update.
func checkMCPGolden(t *testing.T, name string, got any) {
	t.Helper()
	path := filepath.Join("testdata", "mcp", name)
	if *updateMCPGolden {
		b, err := json.MarshalIndent(got, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, append(b, 0x0a), 0o600); err != nil {
			t.Fatal(err)
		}
		return
	}
	raw, err := os.ReadFile(path) //nolint:gosec // path joins a constant directory and a golden file name from this test
	if err != nil {
		t.Fatalf("reading %s: %v (run with -update to write it)", path, err)
	}
	var want any
	if err := json.Unmarshal(raw, &want); err != nil {
		t.Fatalf("decoding %s: %v", path, err)
	}
	// Round-trip got so both sides hold plain decoded JSON.
	gb, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	var gotAny any
	if err := json.Unmarshal(gb, &gotAny); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(gotAny, want) {
		gotPretty, _ := json.MarshalIndent(gotAny, "", "  ")
		t.Errorf("%s differs from the golden file; got:\n%s", name, gotPretty)
	}
}

// TestMCPDirectoryToolsGolden pins the seven directory tools: the tool list and one result per
// tool, plus two error results, so a change of handler keeps names, schemas, annotations and answers.
func TestMCPDirectoryToolsGolden(t *testing.T) {
	e := seedMCPEnv(t)

	var list struct {
		Tools []json.RawMessage `json:"tools"`
	}
	if err := json.Unmarshal(mcpPost(t, e, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Tools) != 8 {
		t.Fatalf("tools/list holds %d tools, want 8", len(list.Tools))
	}
	checkMCPGolden(t, "tools.golden.json", list.Tools)

	calls := []struct{ label, name, args string }{
		{"ct_network_stats", "ct_network_stats", `{}`},
		{"ct_list_boxes", "ct_list_boxes", `{"status":"online","allow_tools_only":true}`},
		{"ct_list_boxes_images", "ct_list_boxes", `{"capability":"images"}`},
		{"ct_get_box", "ct_get_box", `{"name":"sev"}`},
		{"ct_recent_ledger", "ct_recent_ledger", `{"errors_only":true,"limit":10}`},
		{"ct_leaderboard", "ct_leaderboard", `{}`},
		{"ct_check_vouches", "ct_check_vouches", `{"subject_type":"key","subject_id":"alice1"}`},
		{"ct_list_browser_nodes", "ct_list_browser_nodes", `{}`},
		{"ct_list_gateways", "ct_list_gateways", `{}`},
		{"ct_get_box_hidden", "ct_get_box", `{"name":"test-hidden"}`},
		{"ct_check_vouches_unknown_box", "ct_check_vouches", `{"subject_type":"box","subject_id":"nobody"}`},
	}
	// An error result holds its text alone. A success holds structuredContent, and its text is the
	// same value as JSON, so the golden file keeps the decoded value once.
	type goldenCall struct {
		Text              string `json:"text,omitempty"`
		StructuredContent any    `json:"structuredContent,omitempty"`
		IsError           bool   `json:"isError"`
	}
	got := map[string]goldenCall{}
	for _, c := range calls {
		body := `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"` + c.name + `","arguments":` + c.args + `}}`
		var res struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
			StructuredContent any  `json:"structuredContent"`
			IsError           bool `json:"isError"`
		}
		if err := json.Unmarshal(mcpPost(t, e, body), &res); err != nil {
			t.Fatalf("%s: %v", c.label, err)
		}
		if len(res.Content) == 0 {
			t.Fatalf("%s: empty content", c.label)
		}
		if res.IsError {
			got[c.label] = goldenCall{Text: res.Content[0].Text, StructuredContent: res.StructuredContent, IsError: true}
			continue
		}
		var text any
		if err := json.Unmarshal([]byte(res.Content[0].Text), &text); err != nil || !reflect.DeepEqual(text, res.StructuredContent) {
			t.Fatalf("%s: text %q is not structuredContent as JSON (%v)", c.label, res.Content[0].Text, err)
		}
		got[c.label] = goldenCall{StructuredContent: res.StructuredContent}
	}
	checkMCPGolden(t, "calls.golden.json", got)
}

// mcpRaw posts body to the gateway on a loopback server with the given headers, as a caller does.
func mcpRaw(t *testing.T, e *gwEnv, body string, hdr ...string) apiResp {
	t.Helper()
	return e.do(http.MethodPost, "/mcp", json.RawMessage(body), hdr...)
}

func TestMCPViaSDKClient(t *testing.T) {
	e := seedMCPEnv(t)
	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "0"}, nil)
	sess, err := client.Connect(t.Context(), &mcp.StreamableClientTransport{Endpoint: e.srv.URL + "/mcp", DisableStandaloneSSE: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sess.Close() })
	tools, err := sess.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(tools.Tools) != 8 {
		t.Fatalf("listed %d tools, want 8", len(tools.Tools))
	}
	res, err := sess.CallTool(t.Context(), &mcp.CallToolParams{Name: "ct_get_box", Arguments: map[string]any{"name": "sev"}})
	if err != nil {
		t.Fatal(err)
	}
	tc, ok := res.Content[0].(*mcp.TextContent)
	if !ok || !strings.Contains(tc.Text, `"qwen4:35b-a3b"`) {
		t.Fatalf("ct_get_box sev = %+v", res.Content)
	}
}

func TestMCPLegacyAccept(t *testing.T) {
	e := seedMCPEnv(t)
	const list = `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`
	for name, hdr := range map[string][]string{
		"json only": {"Accept", "application/json"},
		"no accept": {"Accept", ""},
	} {
		t.Run(name, func(t *testing.T) {
			res := mcpRaw(t, e, list, hdr...).want(t, http.StatusOK)
			if !strings.Contains(string(res.body), `"ct_get_box"`) {
				t.Fatalf("tools/list = %s", res.body)
			}
		})
	}
}

func TestMCPBehindProxyHost(t *testing.T) {
	e := seedMCPEnv(t)
	res := mcpRaw(t, e, `{"jsonrpc":"2.0","id":1,"method":"ping"}`, "Host", "communitytokens.org").want(t, http.StatusOK)
	if !strings.Contains(string(res.body), `"result"`) {
		t.Fatalf("ping = %s", res.body)
	}
}

func TestMCPProtocolVersions(t *testing.T) {
	e := seedMCPEnv(t)
	for _, ver := range []string{"2024-11-05", "2025-03-26"} {
		body := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"` + ver + `","capabilities":{},"clientInfo":{"name":"t","version":"0"}}}`
		var out struct {
			Result struct {
				ProtocolVersion string         `json:"protocolVersion"`
				Capabilities    map[string]any `json:"capabilities"`
				ServerInfo      struct {
					Name    string `json:"name"`
					Version string `json:"version"`
				} `json:"serverInfo"`
			} `json:"result"`
		}
		mcpRaw(t, e, body, "Accept", "application/json").want(t, http.StatusOK).decode(t, &out)
		if out.Result.ProtocolVersion != ver {
			t.Errorf("initialize %s echoed %q", ver, out.Result.ProtocolVersion)
		}
		if out.Result.ServerInfo.Name != "communitytokens-gateway" || out.Result.ServerInfo.Version != "0.2.0" {
			t.Errorf("serverInfo = %+v", out.Result.ServerInfo)
		}
		if _, ok := out.Result.Capabilities["tools"]; !ok {
			t.Errorf("capabilities lack tools: %v", out.Result.Capabilities)
		}
		if _, ok := out.Result.Capabilities["logging"]; ok {
			t.Errorf("capabilities hold logging: %v", out.Result.Capabilities)
		}
	}
}

func TestMCPListIsPublicWithoutKey(t *testing.T) {
	e := seedMCPEnv(t)
	res := mcpRaw(t, e, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, "Accept", "application/json").want(t, http.StatusOK)
	if !strings.Contains(string(res.body), `"cacheScope":"public"`) {
		t.Fatalf("tools/list = %s", res.body)
	}
}

func TestMCPDirectoryRedactsVersions(t *testing.T) {
	fc := newFakeClock()
	e := newGatewayEnv(t, fc)
	card := testCard("ubuntu-rig")
	card.Hardware.OS = "Ubuntu 24.04.5 LTS"
	card.Engine = proto.EngineInfo{Name: "vLLM", Version: "0.35.0"}
	card.AgentVersion = "0.1.11"
	rig := e.enroll("rig", card, "Ubuntu Rig")
	e.connectCard("rig", rig.token, true, &card)

	for _, body := range []string{
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"ct_list_boxes","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"ct_get_box","arguments":{"name":"rig"}}}`,
	} {
		raw := string(mcpPost(t, e, body))
		for _, leak := range []string{"Ubuntu 24.04", "24.04.5", "0.35.0", "agent_version", "0.1.11"} {
			if strings.Contains(raw, leak) {
				t.Fatalf("MCP response leaked %q: %s", leak, raw)
			}
		}
		if !strings.Contains(raw, `"Linux"`) || !strings.Contains(raw, `"vLLM"`) {
			t.Fatalf("MCP response missing coarse OS/engine name: %s", raw)
		}
	}
}
