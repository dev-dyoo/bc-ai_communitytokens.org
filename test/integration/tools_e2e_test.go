package integration

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"database/sql" //nolint:depguard // the ledger and the table dump read the database through a connection of their own, as a second process does
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/past5/communitytokens.org/internal/execnode"
	"github.com/past5/communitytokens.org/internal/gateway"
	"github.com/past5/communitytokens.org/internal/plugin"
	"github.com/past5/communitytokens.org/internal/proto"
	"github.com/past5/communitytokens.org/internal/sandbox"
	"github.com/past5/communitytokens.org/internal/store"
)

// The gateway's fixed refusal and unavailable texts (internal/gateway/toolchain.go).
const (
	toolRefused     = "This tool call was refused. Tool calls take a vouched key and follow the community's rules."
	toolUnavailable = "This tool is unavailable at the moment. Try again later."
)

const (
	argMarker    = "ARGMARK-4471"
	resultMarker = "RESULTMARK-9208"
	nodeName     = "node-e2e"
)

// buildTestPlugin compiles the sandbox's test plugin for wasip1.
func buildTestPlugin(t *testing.T) []byte {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
	out := filepath.Join(t.TempDir(), "testplugin.wasm")
	// -buildvcs=false keeps the commit out of the module, so its bytes and its compile cache entry
	// stay the same from one commit to the next.
	cmd := exec.CommandContext(ctx, "go", "build", "-buildvcs=false", "-o", out, "../../internal/sandbox/testdata/testplugin") //nolint:gosec // G204: out is this test's temporary file and the package is the sandbox's test plugin
	cmd.Env = append(os.Environ(), "GOOS=wasip1", "GOARCH=wasm", "CGO_ENABLED=0")
	if msg, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("building the test plugin: %v: %s", err, msg)
	}
	b, err := os.ReadFile(out) //nolint:gosec // G304: the file go build wrote in this test's temporary directory
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func e2eManifest(name, sha string, hosts string, timeoutMS int) string {
	requests, response := 0, 0
	if hosts != "[]" {
		requests, response = 2, 65536
	}
	return fmt.Sprintf(`{"name":%q,"description":"The end-to-end test plugin.","input_schema":{"type":"object"},"sha256":%q,"hosts":%s,"secrets":[],`+
		`"limits":{"timeout_ms":%d,"memory_mb":64,"max_result_bytes":4096,"max_requests":%d,"max_response_bytes":%d}}`,
		name, sha, hosts, timeoutMS, requests, response)
}

// keyedClient is an MCP client that sends key as its bearer token, or none when key is empty.
func keyedClient(t *testing.T, url, key string) *mcp.ClientSession {
	t.Helper()
	hc := &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		if key != "" {
			r = r.Clone(r.Context())
			r.Header.Set("Authorization", "Bearer "+key)
		}
		return http.DefaultTransport.RoundTrip(r)
	})}
	c := mcp.NewClient(&mcp.Implementation{Name: "e2e-client", Version: "0"}, nil)
	sess, err := c.Connect(t.Context(), &mcp.StreamableClientTransport{Endpoint: url + "/mcp", HTTPClient: hc, DisableStandaloneSSE: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sess.Close() })
	return sess
}

// sendRequest sends one request with an optional JSON body.
func sendRequest(t *testing.T, method, url, body string) (*http.Response, error) {
	t.Helper()
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	req, err := http.NewRequestWithContext(t.Context(), method, url, rd)
	if err != nil {
		return nil, err
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	return http.DefaultClient.Do(req)
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// callText runs one tool call and returns its text and isError, or the protocol error.
func callText(t *testing.T, s *mcp.ClientSession, tool string, args map[string]any) (string, bool, error) {
	t.Helper()
	res, err := s.CallTool(t.Context(), &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		return "", false, err
	}
	if len(res.Content) != 1 {
		t.Fatalf("%s answered %d contents, want 1", tool, len(res.Content))
	}
	tc, ok := res.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatalf("%s answered %T, want text", tool, res.Content[0])
	}
	return tc.Text, res.IsError, nil
}

func wantText(t *testing.T, s *mcp.ClientSession, tool string, args map[string]any, text string, isError bool) {
	t.Helper()
	got, gotErr, err := callText(t, s, tool, args)
	if err != nil || got != text || gotErr != isError {
		t.Fatalf("%s = %q, isError %v, err %v; want %q, isError %v", tool, got, gotErr, err, text, isError)
	}
}

func listCount(t *testing.T, s *mcp.ClientSession) (int, []string) {
	t.Helper()
	res, err := s.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tl := range res.Tools {
		names = append(names, tl.Name)
	}
	return len(names), names
}

// queryRows returns each row of query as its columns' text joined by "|".
func queryRows(t *testing.T, path, query string) []string {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	rows, err := db.QueryContext(t.Context(), query)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	cols, err := rows.Columns()
	if err != nil {
		t.Fatal(err)
	}
	vals, ptrs := make([]any, len(cols)), make([]any, len(cols))
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	var out []string
	for rows.Next() {
		if err := rows.Scan(ptrs...); err != nil {
			t.Fatal(err)
		}
		var b strings.Builder
		for _, v := range vals {
			fmt.Fprintf(&b, "%s|", v)
		}
		out = append(out, b.String())
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func dumpAllTables(t *testing.T, path string) string {
	t.Helper()
	tables := queryRows(t, path, `SELECT name FROM sqlite_master WHERE type='table'`)
	if len(tables) < 10 {
		t.Fatalf("found %d tables, want the whole schema", len(tables))
	}
	var out strings.Builder
	for _, tbl := range tables {
		for _, row := range queryRows(t, path, `SELECT * FROM "`+strings.TrimSuffix(tbl, "|")+`"`) {
			out.WriteString(row + "\n")
		}
	}
	return out.String()
}

type ledgerCall struct{ ID, Node, Tool, KeyID, Status string }

func ledger(t *testing.T, path string) []ledgerCall {
	t.Helper()
	var out []ledgerCall
	for _, r := range queryRows(t, path, `SELECT id,node,tool,key_id,status FROM tool_calls ORDER BY ts, rowid`) {
		f := strings.Split(strings.TrimSuffix(r, "|"), "|")
		out = append(out, ledgerCall{f[0], f[1], f[2], f[3], f[4]})
	}
	return out
}

func receiptLines(t *testing.T, dir string) []string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, "receipts.jsonl")) //nolint:gosec // G304: the test's own temporary directory
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

// TestToolsEndToEnd: an MCP client calls a plugin tool through the gateway, a node that dialled in
// runs it in the sandbox, and the call, its receipt and its ledger row agree. The permission
// chain, the kill switches and the sandbox's host list act on live calls, and no argument or
// result text reaches a table, a log or the node's output.
func TestToolsEndToEnd(t *testing.T) {
	wasm := buildTestPlugin(t)
	sha := plugin.FileSHA256(wasm)

	logged := &lockedBuffer{} // the gateway logs from its own goroutines while the test reads
	log.SetOutput(logged)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })

	// The gateway, with a receipt key and a node hub.
	dbPath := filepath.Join(t.TempDir(), "ct.db")
	st, err := store.Open(t.Context(), dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	_, rkey, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	hub := gateway.NewHub(t.Context(), st, time.Now)
	proxy := gateway.NewProxy(hub)
	proxy.Domain = domain
	gw := gateway.NewGateway(hub, proxy)
	nodes := gateway.NewNodeHub(st, time.Now, rkey, domain)
	gw.SetNodes(nodes)
	srv := httptest.NewServer(gw)
	t.Cleanup(func() {
		nodes.Close()
		hub.Close()
		srv.CloseClientConnections()
		srv.Close()
	})
	admin := func(args ...string) string {
		t.Helper()
		var out bytes.Buffer
		if err := gateway.Admin(t.Context(), st, args, &out); err != nil {
			t.Fatalf("admin %v: %v", args, err)
		}
		return out.String()
	}

	// Two approved plugins, one node, bound and vouched.
	tmp := t.TempDir()
	echoManifest := e2eManifest("test_echo", sha, `[]`, 500)
	fetchManifest := e2eManifest("test_fetch", sha, `[{"scheme":"https","host":"api.test.example","port":443,"methods":["GET"]}]`, 5000)
	for name, m := range map[string]string{"test_echo": echoManifest, "test_fetch": fetchManifest} {
		f := filepath.Join(tmp, name+".json")
		if err := os.WriteFile(f, []byte(m), 0o600); err != nil {
			t.Fatal(err)
		}
		admin("approve-plugin", f)
	}
	token := strings.TrimSpace(admin("add-node", nodeName))
	admin("vouch", "node", nodeName)
	admin("bind-plugin", "test_fetch", nodeName)

	// The node directory, with both plugins enabled, and the node running in process.
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "plugins"), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, m := range map[string]string{"test_echo": echoManifest, "test_fetch": fetchManifest} {
		if err := os.WriteFile(filepath.Join(dir, "plugins", name+".wasm"), wasm, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "plugins", name+".json"), []byte(m), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := execnode.Enroll(dir, srv.URL, token); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"test_echo", "test_fetch"} {
		if _, err := execnode.Enable(dir, name); err != nil {
			t.Fatal(err)
		}
	}
	nodeOut := &lockedBuffer{}
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan error, 1)
	// The compile cache folder internal/sandbox's and internal/execnode's tests share: under -race
	// the test plugin's compile takes about 11 s, and a warm run loads it from there.
	base, err := os.UserCacheDir()
	if err != nil {
		t.Fatal(err)
	}
	cache, err := sandbox.NewCacheDir(filepath.Join(base, "communitytokens.org", "wazero"))
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		done <- execnode.Run(ctx, execnode.Env{Dir: dir, Version: "e2e", Out: nodeOut, Cache: cache,
			Backoff: func(int) time.Duration { return 10 * time.Millisecond }, Recheck: 20 * time.Millisecond})
	}()
	t.Cleanup(func() {
		stop()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("the node's Run = %v after its context ended, want nil", err)
			}
		case <-time.After(20 * time.Second):
			t.Errorf("the node's Run did not return within 20 s of its context ending")
		}
		if t.Failed() {
			t.Logf("node output:\n%s", nodeOut.String())
		}
	})
	// The node announces each plugin under the manifest hash of the file it holds, a copy of the
	// approved one.
	echoPlugin := proto.NodePlugin{Name: "test_echo", SHA256: sha, ManifestSHA256: plugin.ManifestHash([]byte(echoManifest))}
	fetchPlugin := proto.NodePlugin{Name: "test_fetch", SHA256: sha, ManifestSHA256: plugin.ManifestHash([]byte(fetchManifest))}
	waitFor(t, "the node online with both plugins", 90*time.Second, func() bool {
		return slices.Equal(nodes.Hosting(echoPlugin), []string{nodeName}) && slices.Equal(nodes.Hosting(fetchPlugin), []string{nodeName})
	})

	echo := map[string]any{"do": "echo", "text": resultMarker, "note": argMarker}

	// A keyless client sees the eight directory tools and cannot call a plugin tool.
	anon := keyedClient(t, srv.URL, "")
	if n, names := listCount(t, anon); n != 8 || slices.Contains(names, "test_echo") {
		t.Fatalf("a keyless client lists %d tools %v, want the 8 directory tools", n, names)
	}
	if _, _, err := callText(t, anon, "test_echo", echo); err == nil {
		t.Fatal("a keyless call to test_echo succeeded, want an unknown-tool error")
	}

	// An unvouched key lists the two plugin tools beside the seven, and its call is refused.
	var issued struct {
		Key   string `json:"key"`
		KeyID string `json:"key_id"`
	}
	resp, err := sendRequest(t, http.MethodPost, srv.URL+"/api/keys", `{"accept":true,"label":"e2e"}`)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err := json.Unmarshal(body, &issued); err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/keys = %d %s", resp.StatusCode, body)
	}
	user := keyedClient(t, srv.URL, issued.Key)
	if n, _ := listCount(t, user); n != 10 {
		t.Fatalf("an unvouched key lists %d tools, want 10", n)
	}
	wantText(t, user, "test_echo", echo, toolRefused, true)

	// After the steward vouches for the key, the call runs on the node.
	admin("vouch", "key", issued.KeyID)
	wantText(t, user, "test_echo", echo, resultMarker, false)
	rows := ledger(t, dbPath)
	if len(rows) != 1 || rows[0].Status != store.ToolOK || rows[0].Node != nodeName || rows[0].Tool != "test_echo" || rows[0].KeyID != issued.KeyID {
		t.Fatalf("ledger after the first call = %+v, want one ok row for %s on %s by %s", rows, "test_echo", nodeName, issued.KeyID)
	}

	// The node kept a receipt that verifies under the gateway's published key.
	waitFor(t, "the receipt line", 10*time.Second, func() bool { return len(receiptLines(t, dir)) == 1 })
	kresp, err := sendRequest(t, http.MethodGet, srv.URL+"/api/gateway-key", "")
	if err != nil {
		t.Fatal(err)
	}
	var gk struct {
		Alg       string `json:"alg"`
		KeyID     string `json:"key_id"`
		PublicKey string `json:"public_key"`
	}
	err = json.NewDecoder(kresp.Body).Decode(&gk)
	_ = kresp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	pub, err := base64.StdEncoding.DecodeString(gk.PublicKey)
	if err != nil || gk.Alg != "ed25519" {
		t.Fatalf("GET /api/gateway-key = %+v, %v", gk, err)
	}
	var line struct{ Receipt, Sig []byte }
	if err := json.Unmarshal([]byte(receiptLines(t, dir)[0]), &line); err != nil {
		t.Fatal(err)
	}
	rc, err := proto.VerifyReceipt(ed25519.PublicKey(pub), line.Receipt, line.Sig)
	if err != nil {
		t.Fatalf("the receipt does not verify under the gateway's key: %v", err)
	}
	if rc.Call != rows[0].ID || rc.Node != nodeName || rc.Tool != "test_echo" || rc.PluginSHA256 != sha || rc.KeyID != gk.KeyID || rc.Gateway != domain {
		t.Fatalf("receipt %+v does not match the ledger row %+v", rc, rows[0])
	}

	// A host outside the manifest's list is refused inside the sandbox, and the plugin says so.
	got, isErr, err := callText(t, user, "test_fetch", map[string]any{"do": "fetch", "request": map[string]any{"method": "GET", "url": "https://other.test.example/"}})
	if err != nil || isErr || !strings.Contains(got, "not_allowed") {
		t.Fatalf("test_fetch to another host = %q, %v, %v; want text holding not_allowed", got, isErr, err)
	}

	// A guest that never returns stops at the manifest's 500 ms timeout.
	wantText(t, user, "test_echo", map[string]any{"do": "spin"}, toolUnavailable, true)
	rows = ledger(t, dbPath)
	if last := rows[len(rows)-1]; last.Status != store.ToolTimeout || last.Tool != "test_echo" || last.Node != nodeName {
		t.Fatalf("ledger after the spin = %+v, want a timeout row for test_echo on %s", last, nodeName)
	}

	// The pause switch applies on the next call, and lifting it restores the tool.
	admin("pause-tools", "on")
	wantText(t, user, "test_echo", echo, toolRefused, true)
	admin("pause-tools", "off")
	wantText(t, user, "test_echo", echo, resultMarker, false)

	// A plugin that leaves the node's enabled list is gone from the node's announcement.
	if _, err := execnode.Disable(dir, "test_echo"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the node dropping test_echo", 30*time.Second, func() bool { return len(nodes.Hosting(echoPlugin)) == 0 })
	wantText(t, user, "test_echo", echo, toolUnavailable, true)

	want := []string{store.ToolOK, store.ToolOK, store.ToolTimeout, store.ToolOK, store.ToolNoNode}
	var statuses []string
	for _, r := range ledger(t, dbPath) {
		statuses = append(statuses, r.Status)
	}
	if !slices.Equal(statuses, want) {
		t.Fatalf("ledger statuses %v, want %v", statuses, want)
	}

	// Neither marker is stored or logged anywhere.
	dump := dumpAllTables(t, dbPath)
	if !strings.Contains(dump, issued.KeyID) || !strings.Contains(dump, store.ToolTimeout) {
		t.Fatal("the dump holds no ledger row, so it proves nothing")
	}
	receipts, err := os.ReadFile(filepath.Join(dir, "receipts.jsonl")) //nolint:gosec // G304: the test's own temporary directory
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(nodeOut.String(), "call test_echo") {
		t.Fatalf("the node's output holds no call line, so it proves nothing:\n%s", nodeOut.String())
	}
	for _, mark := range []string{argMarker, resultMarker} {
		for what, text := range map[string]string{"a table": dump, "the gateway's log": logged.String(), "the node's output": nodeOut.String(), "receipts.jsonl": string(receipts)} {
			if strings.Contains(text, mark) {
				t.Errorf("%s found in %s", mark, what)
			}
		}
	}
}
