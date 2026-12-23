package gateway

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"database/sql" //nolint:depguard // the ledger and the table dump read the database through a connection of their own, as a second process does
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/past5/communitytokens.org/internal/plugin"
	"github.com/past5/communitytokens.org/internal/proto"
	"github.com/past5/communitytokens.org/internal/store"
)

const (
	toolKeyID   = "key_tool"
	toolKey     = "ctk_tooluser"
	toolName    = "echo_tool"
	webToolName = "web_lookup"
	goodArgs    = `{"city":"Vancouver"}`
)

var toolSHA = strings.Repeat("ab", 32)

// toolManifest is a manifest for name with a city argument. outbound adds one host.
func toolManifest(name string, outbound bool) string {
	hosts, requests, response := `[]`, 0, 0
	if outbound {
		hosts, requests, response = `[{"scheme":"https","host":"api.example.org","port":443,"methods":["GET"]}]`, 4, 65536
	}
	return `{"name":"` + name + `","description":"Answers for ` + name + `.",` +
		`"input_schema":{"type":"object","properties":{"city":{"type":"string"}},"additionalProperties":false},` +
		`"sha256":"` + toolSHA + `","hosts":` + hosts + `,"secrets":[],` +
		fmt.Sprintf(`"limits":{"timeout_ms":5000,"memory_mb":64,"max_result_bytes":4096,"max_requests":%d,"max_response_bytes":%d}}`, requests, response)
}

// toolEnv is a gateway on a fake clock with a node hub, the approved plugin echo_tool and the key
// ctk_tooluser, which the steward vouched for.
type toolEnv struct {
	*gwEnv
	nodes *nodeEnv
}

func newToolEnv(t *testing.T) *toolEnv {
	t.Helper()
	fc := newFakeClock()
	logs := &logLines{}
	var nh *NodeHub
	e := newGatewayEnv(t, fc, func(g *Gateway) {
		_, key, err := ed25519.GenerateKey(nil)
		if err != nil {
			t.Fatal(err)
		}
		nh = NewNodeHub(g.st, fc.Now, key, testDomain)
		nh.After, nh.PingEvery, nh.logf = fc.After, 0, logs.logf
		g.SetNodes(nh)
	})
	t.Cleanup(nh.Close) // runs before the servers close, so the node handlers end
	te := &toolEnv{gwEnv: e, nodes: &nodeEnv{t: t, st: e.st, hub: nh, srv: e.srv, clock: fc, logs: logs}}
	te.addKey(toolKeyID, toolKey)
	e.mustAdmin("vouch", "key", toolKeyID)
	e.mustAdmin("approve-plugin", e.manifestFile(toolManifest(toolName, false)))
	return te
}

func (e *toolEnv) addKey(id, secret string) {
	e.t.Helper()
	if err := e.st.InsertKey(e.t.Context(), store.Key{ID: id, Hash: hashSecret(secret), Label: id[len(id)-4:] + "01", CreatedAt: e.clock.Now()}); err != nil {
		e.t.Fatal(err)
	}
}

// node adds, vouches for and connects a node that hosts plugins at module hash sha, each under the
// manifest hash of its approved manifest.
func (e *toolEnv) node(name, sha string, plugins ...string) *fakeNode {
	e.t.Helper()
	tok := e.nodes.addNode(name)
	e.mustAdmin("vouch", "node", name)
	var ps []proto.NodePlugin
	for _, p := range plugins {
		ps = append(ps, proto.NodePlugin{Name: p, SHA256: sha, ManifestSHA256: e.approvedManifestSHA(p)})
	}
	return e.nodes.connect(name, tok, true, card(ps...))
}

// approvedManifestSHA is the manifest hash of the approved manifest of name.
func (e *toolEnv) approvedManifestSHA(name string) string {
	e.t.Helper()
	p, err := e.st.GetPlugin(e.t.Context(), name)
	if err != nil {
		e.t.Fatalf("plugin %s: %v", name, err)
	}
	return plugin.ManifestHash([]byte(p.ManifestJSON))
}

// answerAll answers every call the node receives with text until its connection ends.
func (n *fakeNode) answerAll(text string) {
	go func() {
		for {
			select {
			case f := <-n.calls:
				n.send(proto.ToolFrame{T: "result", ID: f.ID, Text: text})
			case <-n.done:
				return
			}
		}
	}()
}

func toolCallBody(tool, args string) string {
	return `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"` + tool + `","arguments":` + args + `}}`
}

// call sends one tools/call with key (none when "") and returns the response.
func (e *toolEnv) call(key, tool, args string) apiResp {
	e.t.Helper()
	var hdr []string
	if key != "" {
		hdr = []string{"Authorization", "Bearer " + key}
	}
	return mcpFrom(e.t, e.gwEnv, "203.0.113.9", toolCallBody(tool, args), hdr...).want(e.t, http.StatusOK)
}

func (e *toolEnv) callAsync(key, tool, args string) <-chan apiResp {
	ch := make(chan apiResp, 1)
	go func() {
		r := httptestRequest(e.t.Context(), toolCallBody(tool, args), "Authorization", "Bearer "+key)
		ch <- e.serve(r)
	}()
	return ch
}

func httptestRequest(ctx context.Context, body string, hdr ...string) *http.Request {
	r, _ := http.NewRequestWithContext(ctx, http.MethodPost, "http://communitytokens.org/mcp", strings.NewReader(body))
	r.Host = "communitytokens.org"
	r.RemoteAddr = "203.0.113.9:4000"
	r.Header.Set("Content-Type", "application/json")
	for i := 0; i+1 < len(hdr); i += 2 {
		r.Header.Set(hdr[i], hdr[i+1])
	}
	return r
}

func recvResp(t *testing.T, ch <-chan apiResp) apiResp {
	t.Helper()
	select {
	case r := <-ch:
		return r
	case <-time.After(5 * time.Second):
		t.Fatal("the tool call did not answer within 5 s")
	}
	return apiResp{}
}

// toolOutcome decodes a tools/call answer: its text and isError, or the JSON-RPC error.
func toolOutcome(t *testing.T, r apiResp) (string, bool, *rpcError) {
	t.Helper()
	var wrap struct {
		Result *testToolResult `json:"result"`
		Error  *rpcError       `json:"error"`
	}
	r.decode(t, &wrap)
	if wrap.Error != nil {
		return "", false, wrap.Error
	}
	if wrap.Result == nil || len(wrap.Result.Content) != 1 {
		t.Fatalf("tool answer %s, want one text content", r.body)
	}
	return wrap.Result.Content[0].Text, wrap.Result.IsError, nil
}

func wantToolText(t *testing.T, r apiResp, text string, isError bool) {
	t.Helper()
	got, gotErr, rpc := toolOutcome(t, r)
	if rpc != nil || got != text || gotErr != isError {
		t.Fatalf("tool answer %s, want text %q with isError %v", r.body, text, isError)
	}
}

type toolCallRow struct {
	ID, Node, Tool, KeyID, Status string
	TS, DurationMS                int64
}

// toolCallRows reads the ledger through a connection of its own.
func (e *toolEnv) toolCallRows() []toolCallRow {
	e.t.Helper()
	db, err := sql.Open("sqlite", e.dbPath)
	if err != nil {
		e.t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	rows, err := db.QueryContext(e.t.Context(), `SELECT id,ts,node,tool,key_id,duration_ms,status FROM tool_calls ORDER BY ts, rowid`)
	if err != nil {
		e.t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var out []toolCallRow
	for rows.Next() {
		var r toolCallRow
		if err := rows.Scan(&r.ID, &r.TS, &r.Node, &r.Tool, &r.KeyID, &r.DurationMS, &r.Status); err != nil {
			e.t.Fatal(err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		e.t.Fatal(err)
	}
	return out
}

// refusals returns the counted refusals as "key step n" lines.
func (e *toolEnv) refusals() []string {
	e.t.Helper()
	rs, err := e.st.ToolRefusals(e.t.Context())
	if err != nil {
		e.t.Fatal(err)
	}
	out := []string{}
	for _, r := range rs {
		out = append(out, fmt.Sprintf("%s %s %d", r.KeyID, r.Step, r.N))
	}
	return out
}

func (e *toolEnv) wantLastRow(node, status string) toolCallRow {
	e.t.Helper()
	rows := e.toolCallRows()
	if len(rows) == 0 {
		e.t.Fatalf("no ledger row, want one with node %q and status %s", node, status)
	}
	r := rows[len(rows)-1]
	if r.Node != node || r.Status != status || r.Tool != toolName && r.Tool != webToolName {
		e.t.Fatalf("last ledger row %+v, want node %q and status %s", r, node, status)
	}
	return r
}

// TestDecideToolCall: the walk returns the first step whose load fails, or that load's error, and
// runs no load after it.
func TestDecideToolCall(t *testing.T) {
	steps := []chainStep{stepPaused, stepPlugin, stepVouch, stepRate, stepSchema, stepRules, stepNoNode}
	boom := errors.New("store down")
	for failAt := 0; failAt <= len(steps); failAt++ {
		for _, withErr := range []bool{false, true} {
			var ran []chainStep
			checks := make([]chainCheck, 0, len(steps))
			for i, s := range steps {
				checks = append(checks, chainCheck{step: s, load: func() (bool, error) {
					ran = append(ran, s)
					if i == failAt && withErr {
						return false, boom
					}
					return i == failAt, nil
				}})
			}
			got, err := decideToolCall(checks)
			want, wantRan := stepPass, steps
			if failAt < len(steps) {
				want, wantRan = steps[failAt], steps[:failAt+1]
			}
			if got != want || !slices.Equal(ran, wantRan) || (err != nil) != (withErr && failAt < len(steps)) {
				t.Errorf("fail at %d, error %v: step %v err %v ran %v, want step %v ran %v", failAt, withErr, got, err, ran, want, wantRan)
			}
		}
	}
	counted := map[chainStep]string{stepPass: "", stepPaused: "", stepPlugin: "", stepVouch: store.RefusedVouch,
		stepRate: store.RefusedRate, stepSchema: store.RefusedSchema, stepRules: store.RefusedNSFC, stepNoNode: ""}
	for step, want := range counted {
		if got := step.counted(); got != want {
			t.Errorf("step %v counts %q, want %q", step, got, want)
		}
	}
}

// TestToolChainSteps: the chain the gateway walks holds steps 2 to 8, once each, in order.
func TestToolChainSteps(t *testing.T) {
	e := newToolEnv(t)
	var got []chainStep
	for _, c := range e.gw.toolChain(t.Context(), mcpCaller{}, toolName, nil, pluginState{}, &chainCall{}) {
		got = append(got, c.step)
	}
	want := []chainStep{stepPaused, stepPlugin, stepVouch, stepRate, stepSchema, stepRules, stepNoNode}
	if !slices.Equal(got, want) {
		t.Fatalf("chain steps %v, want %v (steps 2 to 8)", got, want)
	}
	if int(stepPaused) != 2 || int(stepNoNode) != 8 {
		t.Fatalf("step numbers %d to %d, want 2 to 8", stepPaused, stepNoNode)
	}
}

func TestPickNodes(t *testing.T) {
	nodes := []nodeFacts{
		{name: "a", vouched: true, bound: true},
		{name: "b", vouched: true},
		{name: "c", disabled: true, vouched: true, bound: true},
		{name: "d", bound: true},
		{name: "e", vouched: true, bound: true},
	}
	cases := []struct {
		outbound bool
		turn     uint64
		want     []string
	}{
		{false, 0, []string{"a", "b", "e"}},
		{false, 1, []string{"b", "e", "a"}},
		{false, 2, []string{"e", "a", "b"}},
		{false, 3, []string{"a", "b", "e"}},
		{true, 0, []string{"a", "e"}},
		{true, 1, []string{"e", "a"}},
	}
	for _, tc := range cases {
		if got := pickNodes(nodes, tc.outbound, tc.turn); !slices.Equal(got, tc.want) {
			t.Errorf("outbound %v turn %d: %v, want %v", tc.outbound, tc.turn, got, tc.want)
		}
	}
	if got := pickNodes(nil, false, 7); len(got) != 0 {
		t.Errorf("no nodes: %v", got)
	}
}

func TestToolListKeyed(t *testing.T) {
	e := newToolEnv(t)
	e.mustAdmin("approve-plugin", e.manifestFile(toolManifest(webToolName, true)))
	e.addKey("key_free", "ctk_free")
	list := func(hdr ...string) (names []string, tools map[string]json.RawMessage, body []byte) {
		t.Helper()
		res := mcpFrom(t, e.gwEnv, "203.0.113.9", mcpListBody, hdr...).want(t, http.StatusOK)
		var out struct {
			Result struct {
				Tools []json.RawMessage `json:"tools"`
			} `json:"result"`
		}
		res.decode(t, &out)
		tools = map[string]json.RawMessage{}
		for _, raw := range out.Result.Tools {
			var d struct{ Name string }
			if err := json.Unmarshal(raw, &d); err != nil {
				t.Fatal(err)
			}
			names = append(names, d.Name)
			tools[d.Name] = raw
		}
		return names, tools, res.body
	}
	keyless, _, body := list()
	if len(keyless) != 8 || slices.Contains(keyless, toolName) {
		t.Fatalf("keyless list %v, want the eight directory tools", keyless)
	}
	if !strings.Contains(string(body), `"cacheScope":"public"`) {
		t.Fatalf("keyless list %s, want cacheScope public", body)
	}
	keyed, tools, body := list("Authorization", "Bearer "+toolKey)
	want := slices.Sorted(slices.Values(append(slices.Clone(keyless), toolName, webToolName)))
	if !slices.Equal(keyed, want) {
		t.Fatalf("keyed list %v, want %v", keyed, want)
	}
	if !strings.Contains(string(body), `"cacheScope":"private"`) {
		t.Fatalf("keyed list %s, want cacheScope private", body)
	}
	for _, name := range []string{toolName, webToolName} {
		var got struct {
			Name        string          `json:"name"`
			Description string          `json:"description"`
			InputSchema json.RawMessage `json:"inputSchema"`
			Annotations struct {
				ReadOnlyHint    *bool `json:"readOnlyHint"`
				DestructiveHint *bool `json:"destructiveHint"`
				OpenWorldHint   *bool `json:"openWorldHint"`
			} `json:"annotations"`
		}
		if err := json.Unmarshal(tools[name], &got); err != nil {
			t.Fatal(err)
		}
		var m struct {
			Description string          `json:"description"`
			InputSchema json.RawMessage `json:"input_schema"`
		}
		if err := json.Unmarshal([]byte(toolManifest(name, name == webToolName)), &m); err != nil {
			t.Fatal(err)
		}
		if got.Description != m.Description || !sameJSON(t, got.InputSchema, m.InputSchema) {
			t.Fatalf("%s listed as %s, want the manifest's description and schema", name, tools[name])
		}
		a := got.Annotations
		if a.ReadOnlyHint != nil && *a.ReadOnlyHint || a.DestructiveHint == nil || *a.DestructiveHint ||
			a.OpenWorldHint == nil || *a.OpenWorldHint != (name == webToolName) {
			t.Fatalf("%s annotations %s, want read-only false, destructive false, open world %v", name, tools[name], name == webToolName)
		}
	}
	unvouched, _, _ := list("Authorization", "Bearer ctk_free")
	if !slices.Equal(unvouched, keyed) {
		t.Fatalf("unvouched key list %v, want %v", unvouched, keyed)
	}

	// A stored manifest that no longer parses is left out of the list, with a log line naming it.
	var logged bytes.Buffer
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	e.exec(`UPDATE plugins SET manifest_json='{"name":"web_lookup"}' WHERE name=?`, webToolName)
	if got, _, _ := list("Authorization", "Bearer "+toolKey); slices.Contains(got, webToolName) || !slices.Contains(got, toolName) {
		t.Fatalf("list with a broken manifest %v, want web_lookup left out and echo_tool kept", got)
	}
	if !strings.Contains(logged.String(), webToolName) {
		t.Fatalf("log %q, want a line naming web_lookup", logged.String())
	}
}

func sameJSON(t *testing.T, a, b json.RawMessage) bool {
	t.Helper()
	var x, y any
	if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return false
	}
	xa, _ := json.Marshal(x)
	ya, _ := json.Marshal(y)
	return bytes.Equal(xa, ya)
}

func TestToolCallHappyPath(t *testing.T) {
	e := newToolEnv(t)
	n := e.node("node-a", toolSHA, toolName)
	ch := e.callAsync(toolKey, toolName, `{"city": "Vancouver"}`)
	f := n.nextCall()
	if string(f.Args) != goodArgs || f.Tool != toolName || f.SHA256 != toolSHA {
		t.Fatalf("node saw %s %s %s, want %s with the approved hash", f.Tool, f.Args, f.SHA256, goodArgs)
	}
	n.send(proto.ToolFrame{T: "result", ID: f.ID, Text: "sunny"})
	wantToolText(t, recvResp(t, ch), "sunny", false)
	rows := e.toolCallRows()
	if len(rows) != 1 {
		t.Fatalf("ledger %+v, want one row", rows)
	}
	r := rows[0]
	if r.Node != "node-a" || r.Tool != toolName || r.KeyID != toolKeyID || r.Status != store.ToolOK || r.DurationMS < 0 || r.ID == "" {
		t.Fatalf("ledger row %+v", r)
	}
	if got := e.refusals(); len(got) != 0 {
		t.Fatalf("refusals %v, want none", got)
	}
	if got := mcpCounts(t, e.gwEnv); len(got) != 0 {
		t.Fatalf("mcp counts %+v, want none for a plugin tool call", got)
	}
}

// chainStage is what one call of walkChain answered and what the store held after it.
type chainStage struct {
	body     []byte
	refusals []string
	rows     []toolCallRow
}

// walkChain makes a call that fails steps 2 to 8 at once, then fixes one step at a time and calls
// again, through the admin commands where they exist.
func walkChain(t *testing.T) (*toolEnv, []chainStage) {
	t.Helper()
	e := newToolEnv(t)
	const key, secret = "key_free", "ctk_free"
	e.addKey(key, secret)
	e.mustAdmin("pause-tools", "on")
	e.mustAdmin("disable-plugin", toolName)
	e.mustAdmin("rate-limit", "1", "1")
	if ok, err := e.gw.proxy.allow(t.Context(), key, e.clock.Now()); err != nil || !ok {
		t.Fatalf("spending the key's one call: %v %v", ok, err)
	}
	args := `{"city":1,"x":"\u0001"}`
	var stages []chainStage
	step := func(fix func()) {
		fix()
		res := e.call(secret, toolName, args)
		stages = append(stages, chainStage{body: res.body, refusals: e.refusals(), rows: e.toolCallRows()})
	}
	step(func() {})
	step(func() { e.mustAdmin("pause-tools", "off") })
	step(func() { e.mustAdmin("enable-plugin", toolName) })
	step(func() { e.mustAdmin("vouch", "key", key) })
	step(func() {
		e.mustAdmin("rate-limit", "--clear")
		e.clock.Advance(capTTL)
	})
	step(func() { args = `{"city":"a\u0001b"}` })
	step(func() { args = goodArgs })
	step(func() { e.node("node-a", toolSHA, toolName).answerAll("sunny") })
	return e, stages
}

func TestChainOrder(t *testing.T) {
	_, stages := walkChain(t)
	wantRefusals := [][]string{
		{},
		{},
		{"key_free vouch 1"},
		{"key_free rate 1", "key_free vouch 1"},
		{"key_free rate 1", "key_free schema 1", "key_free vouch 1"},
		{"key_free nsfc 1", "key_free rate 1", "key_free schema 1", "key_free vouch 1"},
	}
	for i, s := range stages[:6] {
		if !slices.Equal(s.refusals, wantRefusals[i]) || len(s.rows) != 0 {
			t.Fatalf("stage %d (step %d failing first): refusals %v rows %+v, want %v and no row", i, i+2, s.refusals, s.rows, wantRefusals[i])
		}
		if !strings.Contains(string(s.body), toolRefused) {
			t.Fatalf("stage %d answered %s, want the refusal text", i, s.body)
		}
	}
	noNode := stages[6]
	if len(noNode.rows) != 1 || noNode.rows[0].Status != store.ToolNoNode || noNode.rows[0].Node != "" || noNode.rows[0].KeyID != "key_free" ||
		!slices.Equal(noNode.refusals, wantRefusals[5]) || !strings.Contains(string(noNode.body), toolUnavailable) {
		t.Fatalf("step 8: body %s rows %+v refusals %v, want toolUnavailable and one no_node row", noNode.body, noNode.rows, noNode.refusals)
	}
	passed := stages[7]
	if len(passed.rows) != 2 || passed.rows[1].Status != store.ToolOK || !strings.Contains(string(passed.body), `"sunny"`) {
		t.Fatalf("all steps fixed: body %s rows %+v, want sunny and an ok row", passed.body, passed.rows)
	}
}

func TestRefusalsAreIdentical(t *testing.T) {
	_, stages := walkChain(t)
	for i, s := range stages[1:6] {
		if !bytes.Equal(s.body, stages[0].body) {
			t.Fatalf("refusal at step %d answered %s, step 2 answered %s", i+3, s.body, stages[0].body)
		}
	}
	text, isErr, rpc := toolOutcome(t, apiResp{body: stages[0].body})
	if rpc != nil || text != toolRefused || !isErr {
		t.Fatalf("refusal %s, want toolRefused with isError", stages[0].body)
	}
}

func TestKillSwitches(t *testing.T) {
	e := newToolEnv(t)
	e.node("node-a", toolSHA, toolName).answerAll("sunny")
	if res := mcpFrom(t, e.gwEnv, "203.0.113.9", mcpListBody, "Authorization", "Bearer "+toolKey).want(t, http.StatusOK); !strings.Contains(string(res.body), toolName) {
		t.Fatalf("list %s, want echo_tool", res.body)
	}
	wantToolText(t, e.call(toolKey, toolName, goodArgs), "sunny", false)
	cases := []struct {
		name      string
		on, off   []string
		wantText  string
		wantNoRow bool
	}{
		{"pause-tools", []string{"pause-tools", "on"}, []string{"pause-tools", "off"}, toolRefused, true},
		{"disable-plugin", []string{"disable-plugin", toolName}, []string{"enable-plugin", toolName}, toolRefused, true},
		{"disable-node", []string{"disable-node", "node-a"}, []string{"enable-node", "node-a"}, toolUnavailable, false},
		{"revoke vouch", []string{"revoke-vouch", "key", toolKeyID}, []string{"vouch", "key", toolKeyID}, toolRefused, true},
	}
	for _, tc := range cases {
		before := len(e.toolCallRows())
		e.mustAdmin(tc.on...)
		wantToolText(t, e.call(toolKey, toolName, goodArgs), tc.wantText, true)
		rows := e.toolCallRows()
		if tc.wantNoRow && len(rows) != before || !tc.wantNoRow && (len(rows) != before+1 || rows[len(rows)-1].Status != store.ToolNoNode) {
			t.Fatalf("%s: ledger %+v after the refused call", tc.name, rows)
		}
		e.mustAdmin(tc.off...)
		wantToolText(t, e.call(toolKey, toolName, goodArgs), "sunny", false)
	}
}

func TestNodeNeedsVouch(t *testing.T) {
	e := newToolEnv(t)
	tok := e.nodes.addNode("node-a")
	e.nodes.connect("node-a", tok, true, card(proto.NodePlugin{Name: toolName, SHA256: toolSHA, ManifestSHA256: e.approvedManifestSHA(toolName)})).answerAll("sunny")
	wantToolText(t, e.call(toolKey, toolName, goodArgs), toolUnavailable, true)
	e.wantLastRow("", store.ToolNoNode)
	e.mustAdmin("vouch", "node", "node-a")
	wantToolText(t, e.call(toolKey, toolName, goodArgs), "sunny", false)
	e.wantLastRow("node-a", store.ToolOK)
	e.mustAdmin("revoke-vouch", "node", "node-a")
	wantToolText(t, e.call(toolKey, toolName, goodArgs), toolUnavailable, true)
	e.wantLastRow("", store.ToolNoNode)
}

func TestOutboundPluginNeedsBinding(t *testing.T) {
	e := newToolEnv(t)
	e.mustAdmin("approve-plugin", e.manifestFile(toolManifest(webToolName, true)))
	e.node("node-a", toolSHA, webToolName).answerAll("fetched")
	wantToolText(t, e.call(toolKey, webToolName, goodArgs), toolUnavailable, true)
	e.wantLastRow("", store.ToolNoNode)
	e.mustAdmin("bind-plugin", webToolName, "node-a")
	wantToolText(t, e.call(toolKey, webToolName, goodArgs), "fetched", false)
	e.wantLastRow("node-a", store.ToolOK)
	e.mustAdmin("unbind-plugin", webToolName, "node-a")
	wantToolText(t, e.call(toolKey, webToolName, goodArgs), toolUnavailable, true)
}

func TestNodeHashMismatchIsSkipped(t *testing.T) {
	e := newToolEnv(t)
	stale := e.node("node-a", strings.Repeat("cd", 32), toolName)
	wantToolText(t, e.call(toolKey, toolName, goodArgs), toolUnavailable, true)
	e.wantLastRow("", store.ToolNoNode)
	select {
	case f := <-stale.calls:
		t.Fatalf("the node with another hash got call %+v", f)
	default:
	}
	e.node("node-b", toolSHA, toolName).answerAll("sunny")
	wantToolText(t, e.call(toolKey, toolName, goodArgs), "sunny", false)
	e.wantLastRow("node-b", store.ToolOK)
}

// A plugin approved again with the same module and a changed manifest goes to no node that still
// runs it under the old manifest: the steward's latest limits and hosts are what runs.
func TestNodeOldManifestIsSkipped(t *testing.T) {
	e := newToolEnv(t)
	e.node("node-a", toolSHA, toolName).answerAll("under the old manifest")
	e.mustAdmin("approve-plugin", e.manifestFile(strings.Replace(toolManifest(toolName, false), `"timeout_ms":5000`, `"timeout_ms":4000`, 1)))
	wantToolText(t, e.call(toolKey, toolName, goodArgs), toolUnavailable, true)
	e.wantLastRow("", store.ToolNoNode)
	n := e.node("node-b", toolSHA, toolName)
	n.answerAll("sunny")
	wantToolText(t, e.call(toolKey, toolName, goodArgs), "sunny", false)
	e.wantLastRow("node-b", store.ToolOK)
}

func TestBusyNodeFailsOver(t *testing.T) {
	e := newToolEnv(t)
	nodes := map[string]*fakeNode{"node-a": e.node("node-a", toolSHA, toolName), "node-b": e.node("node-b", toolSHA, toolName)}
	firsts := map[string]bool{}
	for range 2 {
		ch := e.callAsync(toolKey, toolName, goodArgs)
		var first string
		select {
		case f := <-nodes["node-a"].calls:
			first = "node-a"
			nodes["node-a"].send(proto.ToolFrame{T: "result", ID: f.ID, Err: proto.ToolErrBusy})
		case f := <-nodes["node-b"].calls:
			first = "node-b"
			nodes["node-b"].send(proto.ToolFrame{T: "result", ID: f.ID, Err: proto.ToolErrBusy})
		case <-time.After(5 * time.Second):
			t.Fatal("no node got the call within 5 s")
		}
		firsts[first] = true
		other := map[string]string{"node-a": "node-b", "node-b": "node-a"}[first]
		f := nodes[other].nextCall()
		nodes[other].send(proto.ToolFrame{T: "result", ID: f.ID, Text: "from " + other})
		wantToolText(t, recvResp(t, ch), "from "+other, false)
		e.wantLastRow(other, store.ToolOK)
	}
	if len(firsts) != 2 {
		t.Fatalf("both calls went first to %v, want the starting node to rotate", firsts)
	}
	if rows := e.toolCallRows(); len(rows) != 2 {
		t.Fatalf("ledger %+v, want one row per call", rows)
	}
}

// TestNodeThatHadTheArgumentsKeepsTheCall: a node that answers unknown_plugin or hash_mismatch, or
// sandbox after a failed receipt write, received the call frame and its arguments, as with
// ErrNodeLost.
func TestNodeThatHadTheArgumentsKeepsTheCall(t *testing.T) {
	for _, code := range []string{proto.ToolErrUnknown, proto.ToolErrHash, proto.ToolErrSandbox} {
		t.Run(code, func(t *testing.T) {
			e := newToolEnv(t)
			nodes := map[string]*fakeNode{"node-a": e.node("node-a", toolSHA, toolName), "node-b": e.node("node-b", toolSHA, toolName)}
			ch := e.callAsync(toolKey, toolName, goodArgs)
			var first string
			select {
			case f := <-nodes["node-a"].calls:
				first = "node-a"
				nodes["node-a"].send(proto.ToolFrame{T: "result", ID: f.ID, Err: code})
			case f := <-nodes["node-b"].calls:
				first = "node-b"
				nodes["node-b"].send(proto.ToolFrame{T: "result", ID: f.ID, Err: code})
			case <-time.After(5 * time.Second):
				t.Fatal("no node got the call within 5 s")
			}
			wantToolText(t, recvResp(t, ch), toolUnavailable, true)
			e.wantLastRow(first, store.ToolNodeError)
			other := map[string]string{"node-a": "node-b", "node-b": "node-a"}[first]
			select {
			case f := <-nodes[other].calls:
				t.Fatalf("%s answered %s and the call went on to %s: %+v", first, code, other, f)
			default:
			}
			if rows := e.toolCallRows(); len(rows) != 1 {
				t.Fatalf("ledger %+v, want one row", rows)
			}
		})
	}
}

func TestBusyEveryNodeIsNodeError(t *testing.T) {
	e := newToolEnv(t)
	n := e.node("node-a", toolSHA, toolName)
	ch := e.callAsync(toolKey, toolName, goodArgs)
	f := n.nextCall()
	n.send(proto.ToolFrame{T: "result", ID: f.ID, Err: proto.ToolErrBusy})
	wantToolText(t, recvResp(t, ch), toolUnavailable, true)
	e.wantLastRow("node-a", store.ToolNodeError)
}

func TestToolErrorFromNode(t *testing.T) {
	e := newToolEnv(t)
	n := e.node("node-a", toolSHA, toolName)
	ch := e.callAsync(toolKey, toolName, goodArgs)
	f := n.nextCall()
	n.send(proto.ToolFrame{T: "result", ID: f.ID, Text: "no such city", IsError: true})
	wantToolText(t, recvResp(t, ch), "no such city", true)
	e.wantLastRow("node-a", store.ToolError)
}

func TestNodeTimeoutRow(t *testing.T) {
	e := newToolEnv(t)
	n := e.node("node-a", toolSHA, toolName)
	ch := e.callAsync(toolKey, toolName, goodArgs)
	n.nextCall()
	e.clock.Advance(5*time.Second + e.nodes.hub.Grace)
	wantToolText(t, recvResp(t, ch), toolUnavailable, true)
	r := e.wantLastRow("node-a", store.ToolTimeout)
	if r.DurationMS != (5*time.Second + e.nodes.hub.Grace).Milliseconds() {
		t.Fatalf("duration %d ms, want the time from the chain's start", r.DurationMS)
	}
}

// TestOwnerKeyPassesVouchStep: step 4 passes an enabled box's owner key (ADR 0013, ADR 0019) and a
// consumer key that holds a vouch, and refuses a disabled box's owner key and an unvouched key. A
// refusal counts at step vouch against that key; a pass counts nothing.
func TestOwnerKeyPassesVouchStep(t *testing.T) {
	cases := []struct {
		name string
		key  func(e *toolEnv) string // the secret the call carries
		pass bool
	}{
		{"owner key of an enabled box", func(e *toolEnv) string {
			return e.enroll("ownerbox", testCard("owner-host"), "Owner Box").ownerKey
		}, true},
		{"owner key of a disabled box", func(e *toolEnv) string {
			k := e.enroll("ownerbox", testCard("owner-host"), "Owner Box").ownerKey
			e.mustAdmin("disable-box", "ownerbox")
			return k
		}, false},
		{"vouched consumer key", func(*toolEnv) string { return toolKey }, true},
		{"unvouched consumer key", func(e *toolEnv) string {
			e.addKey("key_free", "ctk_free")
			return "ctk_free"
		}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newToolEnv(t)
			e.node("node-a", toolSHA, toolName).answerAll("sunny")
			res := e.call(c.key(e), toolName, goodArgs)
			got := e.refusals()
			if c.pass {
				wantToolText(t, res, "sunny", false)
				if len(got) != 0 {
					t.Fatalf("refusals %v, want none", got)
				}
				return
			}
			wantToolText(t, res, toolRefused, true)
			if len(got) != 1 || !strings.HasSuffix(got[0], " vouch 1") {
				t.Fatalf("refusals %v, want one at step vouch", got)
			}
			if rows := e.toolCallRows(); len(rows) != 0 {
				t.Fatalf("ledger rows %+v, want none: a refused call reaches no node", rows)
			}
		})
	}
}

func TestPluginToolWithoutKey(t *testing.T) {
	e := newToolEnv(t)
	e.node("node-a", toolSHA, toolName).answerAll("sunny")
	_, _, rpc := toolOutcome(t, e.call("", toolName, goodArgs))
	if rpc == nil || rpc.Code != -32602 {
		t.Fatalf("keyless call to a plugin tool: %+v, want -32602", rpc)
	}
	if rows, refused := e.toolCallRows(), e.refusals(); len(rows) != 0 || len(refused) != 0 {
		t.Fatalf("ledger %+v refusals %v, want neither", rows, refused)
	}
}

func TestToolCallStoresNoContent(t *testing.T) {
	const argMark, resultMark = "ARGMARK7731", "RESULTMARK9902"
	var logged bytes.Buffer
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	e := newToolEnv(t)
	n := e.node("node-a", toolSHA, toolName)
	args := `{"city":"` + argMark + `"}`

	ch := e.callAsync(toolKey, toolName, args)
	f := n.nextCall()
	n.send(proto.ToolFrame{T: "result", ID: f.ID, Text: resultMark})
	wantToolText(t, recvResp(t, ch), resultMark, false)

	wantToolText(t, e.call(toolKey, toolName, `{"city":"`+argMark+`","extra":1}`), toolRefused, true)

	ch = e.callAsync(toolKey, toolName, args)
	f = n.nextCall()
	n.send(proto.ToolFrame{T: "result", ID: f.ID, Text: resultMark, Err: proto.ToolErrSandbox})
	wantToolText(t, recvResp(t, ch), toolUnavailable, true)

	statuses := []string{}
	for _, r := range e.toolCallRows() {
		statuses = append(statuses, r.Status)
	}
	if !slices.Equal(statuses, []string{store.ToolOK, store.ToolNodeError}) {
		t.Fatalf("ledger statuses %v", statuses)
	}
	dump := e.dumpTables()
	if !strings.Contains(dump, toolKeyID) || !strings.Contains(dump, store.ToolNodeError) {
		t.Fatal("the dump holds no ledger row, so it proves nothing")
	}
	e.nodes.logs.mu.Lock()
	hubLog := strings.Join(e.nodes.logs.lines, "\n")
	e.nodes.logs.mu.Unlock()
	for _, mark := range []string{argMark, resultMark} {
		if strings.Contains(dump, mark) || strings.Contains(logged.String(), mark) || strings.Contains(hubLog, mark) {
			t.Fatalf("%s found in the database or the logs", mark)
		}
	}
}

// dumpTables returns every row of every table as text.
func (e *toolEnv) dumpTables() string {
	e.t.Helper()
	db, err := sql.Open("sqlite", e.dbPath)
	if err != nil {
		e.t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	tables := e.queryText(db, `SELECT name FROM sqlite_master WHERE type='table'`)
	if len(tables) < 10 {
		e.t.Fatalf("found %d tables, want the whole schema", len(tables))
	}
	var out strings.Builder
	for _, tbl := range tables {
		for _, row := range e.queryText(db, `SELECT * FROM "`+strings.TrimSuffix(tbl, "|")+`"`) {
			out.WriteString(row + "\n")
		}
	}
	return out.String()
}

// queryText runs query and returns each row as its columns' text joined by "|".
func (e *toolEnv) queryText(db *sql.DB, query string) []string {
	e.t.Helper()
	rows, err := db.QueryContext(e.t.Context(), query)
	if err != nil {
		e.t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	cols, err := rows.Columns()
	if err != nil {
		e.t.Fatal(err)
	}
	vals, ptrs := make([]any, len(cols)), make([]any, len(cols))
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	var out []string
	for rows.Next() {
		if err := rows.Scan(ptrs...); err != nil {
			e.t.Fatal(err)
		}
		var b strings.Builder
		for _, v := range vals {
			fmt.Fprintf(&b, "%s|", v)
		}
		out = append(out, b.String())
	}
	if err := rows.Err(); err != nil {
		e.t.Fatal(err)
	}
	return out
}

// A stored schema the MCP SDK cannot take (an x-mcp-header on an object) would make AddTool panic
// on every keyed request. plugin.Parse refuses it, so the tool is left out and the rest stay.
func TestToolListSkipsSchemaTheSDKRefuses(t *testing.T) {
	e := newToolEnv(t)
	bad := strings.Replace(toolManifest(webToolName, false), `"city":{"type":"string"}`, `"city":{"type":"object","x-mcp-header":"X-City"}`, 1)
	e.exec(`INSERT INTO plugins(name,manifest_json,sha256,approved_at) VALUES(?,?,?,?)`, webToolName, bad, toolSHA, e.clock.Now().Unix())
	res := mcpFrom(t, e.gwEnv, "203.0.113.9", mcpListBody, "Authorization", "Bearer "+toolKey).want(t, http.StatusOK)
	if !strings.Contains(string(res.body), `"name":"`+toolName+`"`) || strings.Contains(string(res.body), webToolName) {
		t.Fatalf("keyed list %s, want echo_tool and no web_lookup", res.body)
	}
}

// TestStoredRowsFailingValidateStayOff: rows stored before the schema rules (here written straight
// into the table, past approve-plugin) with a schema nested 1001 deep under x-note, and with a
// self-referencing $ref, are logged by name and left off the keyed server. The directory tools and
// the good plugin still answer on the same keyed request, and a call to a left-out tool is unknown.
func TestStoredRowsFailingValidateStayOff(t *testing.T) {
	var logged bytes.Buffer
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	e := newToolEnv(t)
	deep := strings.Repeat(`{"x-note":`, 1001) + `1` + strings.Repeat(`}`, 1001)
	rows := map[string]string{
		"deep_tool": strings.Replace(toolManifest("deep_tool", false), `"type":"object",`, `"type":"object","x-note":`+deep+`,`, 1),
		"self_tool": strings.Replace(toolManifest("self_tool", false), `"type":"object",`, `"$ref":"#","type":"object",`, 1),
	}
	for name, m := range rows {
		e.exec(`INSERT INTO plugins(name,manifest_json,sha256,approved_at) VALUES(?,?,?,?)`, name, m, toolSHA, e.clock.Now().Unix())
	}
	res := mcpFrom(t, e.gwEnv, "203.0.113.9", mcpListBody, "Authorization", "Bearer "+toolKey).want(t, http.StatusOK)
	body := string(res.body)
	if !strings.Contains(body, `"name":"`+toolName+`"`) || !strings.Contains(body, `"name":"ct_`) {
		t.Fatalf("keyed list %.300s, want echo_tool and the directory tools", body)
	}
	for name := range rows {
		if strings.Contains(body, name) {
			t.Fatalf("keyed list shows %s, a stored row that fails Validate", name)
		}
		if !strings.Contains(logged.String(), "plugin "+name+":") {
			t.Fatalf("log %q lacks a line naming %s", logged.String(), name)
		}
		if _, _, rpc := toolOutcome(t, e.call(toolKey, name, goodArgs)); rpc == nil {
			t.Fatalf("a call to %s answered as a tool, want unknown tool", name)
		}
	}
}

// TestNodeDropAfterSendNoFailover: a node that reads the call frame and then drops has seen the
// arguments.
func TestNodeDropAfterSendNoFailover(t *testing.T) {
	e := newToolEnv(t)
	nodes := map[string]*fakeNode{"node-a": e.node("node-a", toolSHA, toolName), "node-b": e.node("node-b", toolSHA, toolName)}
	ch := e.callAsync(toolKey, toolName, goodArgs)
	var first string
	select {
	case <-nodes["node-a"].calls:
		first = "node-a"
	case <-nodes["node-b"].calls:
		first = "node-b"
	case <-time.After(5 * time.Second):
		t.Fatal("no node got the call within 5 s")
	}
	other := map[string]string{"node-a": "node-b", "node-b": "node-a"}[first]
	_ = nodes[first].ws.CloseNow()
	select {
	case r := <-ch:
		wantToolText(t, r, toolUnavailable, true)
	case f := <-nodes[other].calls:
		t.Fatalf("%s got the call %d after %s dropped it, want no second node", other, f.ID, first)
	case <-time.After(5 * time.Second):
		t.Fatal("the tool call did not answer within 5 s")
	}
	select {
	case f := <-nodes[other].calls:
		t.Fatalf("%s got the call %d, want no second node", other, f.ID)
	default:
	}
	rows := e.toolCallRows()
	if len(rows) != 1 || rows[0].Node != first || rows[0].Status != store.ToolNodeError {
		t.Fatalf("ledger %+v, want one node_error row naming %s", rows, first)
	}
}

// TestDuplicateKeyIsSchemaRefusal: arguments with a duplicate key, or keys that differ in case
// alone, at the top or nested, are refused at step 6 and reach no node. The plugin's schema
// allows extra properties, so the schema alone would pass each of them.
func TestDuplicateKeyIsSchemaRefusal(t *testing.T) {
	e := newToolEnv(t)
	e.exec(`UPDATE plugins SET manifest_json=? WHERE name=?`,
		strings.Replace(toolManifest(toolName, false), `"additionalProperties":false`, `"additionalProperties":true`, 1), toolName)
	n := e.node("node-a", toolSHA, toolName)
	for i, args := range []string{
		`{"city":"Vancouver","city":"Victoria"}`,
		`{"city":"Vancouver","\u0063ity":"x"}`,
		`{"city":"Vancouver","extra":{"mode":"read","mode":"delete"}}`,
		`{"city":"Vancouver","City":"Victoria"}`,
		`{"city":"Vancouver","extra":[{"mode":"read","Mode":"delete"}]}`,
	} {
		wantToolText(t, e.call(toolKey, toolName, args), toolRefused, true)
		if got, want := e.refusals(), []string{fmt.Sprintf("%s schema %d", toolKeyID, i+1)}; !slices.Equal(got, want) {
			t.Fatalf("refusals %v, want %v", got, want)
		}
	}
	select {
	case f := <-n.calls:
		t.Fatalf("the node got call %+v, want none", f)
	default:
	}
	if rows := e.toolCallRows(); len(rows) != 0 {
		t.Fatalf("ledger %+v, want no row", rows)
	}
}

// TestOversizedArgsRefusedAtSchema: arguments over maxToolArgsBytes are refused at step 6, before
// CheckArgs decodes them, and counted as schema. Arguments of maxToolArgsBytes pass to the node.
func TestOversizedArgsRefusedAtSchema(t *testing.T) {
	e := newToolEnv(t)
	e.node("node-a", toolSHA, toolName).answerAll("sunny")
	city := func(n int) string { return `{"city":"` + strings.Repeat("x", n-len(`{"city":""}`)) + `"}` }
	wantToolText(t, e.call(toolKey, toolName, city(maxToolArgsBytes+1)), toolRefused, true)
	if got, want := e.refusals(), []string{toolKeyID + " schema 1"}; !slices.Equal(got, want) {
		t.Fatalf("refusals %v, want %v", got, want)
	}
	wantToolText(t, e.call(toolKey, toolName, city(maxToolArgsBytes)), "sunny", false)
	if rows := e.toolCallRows(); len(rows) != 1 {
		t.Fatalf("ledger %+v, want one row for the call at the limit", rows)
	}
}

// TestToolCheckDecidesOnItsFlag: a check that refuses is counted at step 7, a check that passes
// lets the call through, and a check that fails answers toolUnavailable with no refusal counted.
func TestToolCheckDecidesOnItsFlag(t *testing.T) {
	e := newToolEnv(t)
	e.node("node-a", toolSHA, toolName).answerAll("sunny")
	e.gw.toolChecks = []ToolCheck{func(context.Context, string, json.RawMessage) (bool, error) { return true, nil }}
	wantToolText(t, e.call(toolKey, toolName, goodArgs), toolRefused, true)
	if got, want := e.refusals(), []string{toolKeyID + " nsfc 1"}; !slices.Equal(got, want) {
		t.Fatalf("refusals %v, want %v", got, want)
	}
	e.gw.toolChecks = []ToolCheck{func(context.Context, string, json.RawMessage) (bool, error) { return false, nil }}
	wantToolText(t, e.call(toolKey, toolName, goodArgs), "sunny", false)
	e.gw.toolChecks = []ToolCheck{func(context.Context, string, json.RawMessage) (bool, error) {
		return false, errors.New("classifier unreachable")
	}}
	wantToolText(t, e.call(toolKey, toolName, goodArgs), toolUnavailable, true)
	if got, want := e.refusals(), []string{toolKeyID + " nsfc 1"}; !slices.Equal(got, want) {
		t.Fatalf("refusals after a failed check %v, want %v", got, want)
	}
}

// TestStoredManifestMustMatchItsRow: a stored manifest whose hash differs from its row's is left
// out, so the list does not show it and a call to it answers unknown tool with no node reached.
func TestStoredManifestMustMatchItsRow(t *testing.T) {
	e := newToolEnv(t)
	n := e.node("node-a", toolSHA, toolName)
	e.exec(`UPDATE plugins SET sha256=? WHERE name=?`, strings.Repeat("cd", 32), toolName)
	res := mcpFrom(t, e.gwEnv, "203.0.113.9", mcpListBody, "Authorization", "Bearer "+toolKey).want(t, http.StatusOK)
	if strings.Contains(string(res.body), toolName) {
		t.Fatalf("keyed list %s, want echo_tool left out", res.body)
	}
	if _, _, rpc := toolOutcome(t, e.call(toolKey, toolName, goodArgs)); rpc == nil || rpc.Code != -32602 {
		t.Fatalf("call to a plugin whose row and manifest differ: %+v, want -32602 unknown tool", rpc)
	}
	select {
	case f := <-n.calls:
		t.Fatalf("the node got call %+v for a row whose hash differs from its manifest", f)
	default:
	}
}

// TestManifestOf: a stored plugin parses once per stored text, a changed text parses again, and a
// row whose name or hash differs from its manifest fails.
func TestManifestOf(t *testing.T) {
	g := &Gateway{}
	row := store.Plugin{Name: toolName, ManifestJSON: toolManifest(toolName, false), SHA256: toolSHA}
	m, err := g.manifestOf(row)
	if err != nil || m.Name != toolName || len(g.manifests.m) != 1 {
		t.Fatalf("first parse: %+v %v, %d cached", m, err, len(g.manifests.m))
	}
	if _, err := g.manifestOf(row); err != nil || len(g.manifests.m) != 1 {
		t.Fatalf("second read: %v, %d cached, want the one entry", err, len(g.manifests.m))
	}
	changed := row
	changed.ManifestJSON = strings.Replace(row.ManifestJSON, "Answers for", "Replies for", 1)
	if m, err := g.manifestOf(changed); err != nil || !strings.HasPrefix(m.Description, "Replies for") {
		t.Fatalf("changed text: %+v %v, want the new description", m, err)
	}
	for name, bad := range map[string]store.Plugin{
		"name": {Name: "other_tool", ManifestJSON: row.ManifestJSON, SHA256: toolSHA},
		"hash": {Name: toolName, ManifestJSON: row.ManifestJSON, SHA256: strings.Repeat("cd", 32)},
		"text": {Name: toolName, ManifestJSON: `{"name":"echo_tool"}`, SHA256: toolSHA},
	} {
		if _, err := g.manifestOf(bad); err == nil {
			t.Errorf("a row whose %s differs passed", name)
		}
	}
}

// TestOfflineNodeFailsOverBeforeSend: a node that is offline before the call frame goes out saw
// nothing.
func TestOfflineNodeFailsOverBeforeSend(t *testing.T) {
	e := newToolEnv(t)
	b := e.node("node-b", toolSHA, toolName)
	m, err := e.gw.manifestOf(store.Plugin{Name: toolName, ManifestJSON: toolManifest(toolName, false), SHA256: toolSHA})
	if err != nil {
		t.Fatal(err)
	}
	caller := mcpCaller{keyed: true, key: store.Key{ID: toolKeyID, Label: "ol01"}}
	ch := make(chan *mcp.CallToolResult, 1)
	go func() {
		ch <- e.gw.forwardToolCall(t.Context(), caller, m, json.RawMessage(goodArgs), []string{"node-gone", "node-b"}, e.clock.Now())
	}()
	f := b.nextCall()
	b.send(proto.ToolFrame{T: "result", ID: f.ID, Text: "from node-b"})
	select {
	case r := <-ch:
		if text, ok := r.Content[0].(*mcp.TextContent); !ok || text.Text != "from node-b" || r.IsError {
			t.Fatalf("answer %+v, want node-b's text", r)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("forwardToolCall did not return within 5 s")
	}
	rows := e.toolCallRows()
	if len(rows) != 1 || rows[0].Node != "node-b" || rows[0].Status != store.ToolOK {
		t.Fatalf("ledger %+v, want one ok row naming node-b", rows)
	}
}
