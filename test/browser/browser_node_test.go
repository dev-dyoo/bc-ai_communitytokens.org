package browser

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"github.com/past5/communitytokens.org/internal/store"
	"github.com/past5/communitytokens.org/web"
)

// TestBrowserNodeAndRecentFeaturesE2E walks the recently added UI flows end-to-end in real
// headless Chrome against a live in-process gateway:
//  1. /browser-node loads cleanly with zero CSP/console/network errors and verifies its WASM kernel.
//  2. A vouched browser tab connects over /agent/browser, answers GET /api/browser-nodes/{id}/v1/models,
//     and appears on /dashboard both in the separate Vouched Browser Tabs window and on the Global
//     Compute Network SVG as data-kind="wasm-tab".
//  3. Opening /messenger?tab=<id> pre-selects the [WASM TAB], streams a real reply from the browser
//     tab, and increments Calls on /dashboard.
//  4. /leaderboard renders white player links (rgb(255, 255, 255)) on the dark arcade screen.
//  5. /hero/<box> renders the Hero Profile and lets the owner update display name & city inline.
func TestBrowserNodeAndRecentFeaturesE2E(t *testing.T) {
	if os.Getenv("CT_BROWSER") != "1" {
		t.Skip("set CT_BROWSER=1 to run the browser test: it starts headless Chrome")
	}

	s := startSiteOn(t, inDecember) // the leaderboard lists the founding players, who joined by 31 December 2026
	s.gw.Chat = web.Chat()
	ownerKey := enrollOverHTTPAt(t, s, box, "Vancouver")

	// Issue a consumer key and peer-vouch it by the enrolled box so it can back a vouched browser tab.
	consumerKey, consumerKeyID := issueTestKey(t, s.origin, "E2E Tab Friend")
	if err := s.st.AddVouch(t.Context(), store.VouchSubjectKey, consumerKeyID, box, time.Now()); err != nil {
		t.Fatalf("add vouch: %v", err)
	}

	vp := viewport{name: "1440x900", width: 1440, height: 900, scale: 1}
	p := newTab(t, vp)
	defer p.finish(s)

	waitText := func(sel, want string) {
		t.Helper()
		p.wait(sel+" contains "+want,
			`(() => { const el = document.querySelector(`+strconv.Quote(sel)+`); return Boolean(el && el.textContent.includes(`+strconv.Quote(want)+`)); })()`,
			10*time.Second)
	}

	// 1. Open /browser-node in real Chrome: WASM kernel verifies, zero console/CSP errors.
	p.do("open /browser-node", chromedp.Navigate(s.origin+"/browser-node"))
	waitText("#cap-wasm", "Verified")
	if got := p.text("#bn-share-pill"); got != "LOCAL ONLY" {
		t.Fatalf("initial share pill = %q, want LOCAL ONLY", got)
	}

	// 2. Connect a vouched browser tab via POST /api/browser-nodes/session + WS /agent/browser.
	tabID, stopTab := connectStubBrowserTab(t, s.origin, consumerKey, "Sev Phone Tab", "SmolLM2-360M-Instruct-q4f16_1-MLC")
	defer stopTab()

	// Verify OpenAI-compatible GET /api/browser-nodes/{id}/v1/models answers with the tab's model.
	mReq, err := http.NewRequestWithContext(t.Context(), http.MethodGet, s.origin+"/api/browser-nodes/"+tabID+"/v1/models", nil)
	if err != nil {
		t.Fatalf("build /v1/models request: %v", err)
	}
	mResp, err := http.DefaultClient.Do(mReq)
	if err != nil {
		t.Fatalf("GET browser-node /v1/models: %v", err)
	}
	var mList struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	_ = json.NewDecoder(mResp.Body).Decode(&mList)
	_ = mResp.Body.Close()
	if mResp.StatusCode != http.StatusOK || len(mList.Data) != 1 || mList.Data[0].ID != "SmolLM2-360M-Instruct-q4f16_1-MLC" {
		t.Fatalf("GET browser-node /v1/models = %d %+v, want 200 with SmolLM2", mResp.StatusCode, mList)
	}

	// 3. Open /dashboard: verify Vouched Browser Tabs card + gold wasm-tab node on Network Map.
	p.do("open /dashboard", chromedp.Navigate(s.origin+"/dashboard"))
	waitText("#dash-bn-list", "Sev Phone Tab")
	waitText("#dash-bn-list", "Voucher: "+box)
	if !eval[bool](p, "wasm-tab in network svg",
		`Boolean(document.querySelector('#net-svg .node[data-kind="wasm-tab"][data-box="`+tabID+`"]'))`,
	) {
		t.Fatalf("network SVG missing data-kind=wasm-tab node for %s", tabID)
	}

	// 4. Open /messenger?tab=<tabID>, enter API key, send message, verify streamed reply from browser tab.
	p.do("open /messenger?tab="+tabID, chromedp.Navigate(s.origin+"/messenger?tab="+tabID))
	waitText("#box-pick", "[WASM TAB]")
	p.click("#quick-start-paste")
	p.typeInto("#key", ownerKey)
	p.click("#key-use")
	p.typeInto("#message", "Ping the browser tab")
	p.click("#send")
	waitText("#transcript", "Streaming live from Sev Phone Tab WebGPU!")

	// Confirm /dashboard now reflects Calls: 1, Tokens: 16, aggregate tab count, and aggregate tokens_all.
	p.do("reopen /dashboard", chromedp.Navigate(s.origin+"/dashboard"))
	waitText("#dash-bn-list", "Calls: 1 · Tokens: 16")
	waitText("#dash-bn-summary", "Online now: 1")
	waitText(`[data-stat="tokens_all"]`, "16")

	// 5. Open /leaderboard: verify player hero links are crisp white (never blue-on-blue).
	p.do("open /leaderboard", chromedp.Navigate(s.origin+"/leaderboard"))
	waitText("#hall-rows", box)
	linkColor := eval[string](p, "leaderboard link color",
		`(() => { const a = document.querySelector('#hall-rows a.hero-link'); return a ? getComputedStyle(a).color : ''; })()`,
	)
	if linkColor != "rgb(255, 255, 255)" {
		t.Fatalf("leaderboard hero-link computed color = %q, want rgb(255, 255, 255)", linkColor)
	}

	// 6. Open /hero/<box> and exercise self-service Edit profile.
	p.do("open /hero/"+box, chromedp.Navigate(s.origin+"/hero/"+box))
	waitText("#hero-name", box)
	p.click("#hero-edit-toggle")
	p.typeInto("#edit-owner-key", ownerKey)
	p.do("set display name and city",
		chromedp.SetValue(chromedp.CSS("#edit-display-name"), "Sev M4 Max"),
		chromedp.SetValue(chromedp.CSS("#edit-location"), "Vancouver, BC"),
	)
	p.click("#edit-save")
	waitText("#hero-name", "Sev M4 Max")
	waitText("#hero-meta", "Vancouver, BC")
}

// TestMessengerCouncilE2E exercises /council end-to-end in real headless Chrome across two live
// online chat nodes, verifying parallel node answers and final consensus synthesis render cleanly.
func TestMessengerCouncilE2E(t *testing.T) {
	if os.Getenv("CT_BROWSER") != "1" {
		t.Skip("set CT_BROWSER=1 to run the browser test: it starts headless Chrome")
	}

	s := startSite(t)
	s.gw.Chat = web.Chat()
	ownerKey := enrollOverHTTPAt(t, s, box, "Vancouver")

	keyAlpha, keyAlphaID := issueTestKey(t, s.origin, "Council Alpha Friend")
	if err := s.st.AddVouch(t.Context(), store.VouchSubjectKey, keyAlphaID, box, time.Now()); err != nil {
		t.Fatalf("add vouch alpha: %v", err)
	}
	keyBeta, keyBetaID := issueTestKey(t, s.origin, "Council Beta Friend")
	if err := s.st.AddVouch(t.Context(), store.VouchSubjectKey, keyBetaID, box, time.Now()); err != nil {
		t.Fatalf("add vouch beta: %v", err)
	}

	_, stopAlpha := connectStubBrowserTab(t, s.origin, keyAlpha, "Council Alpha", "SmolLM2-360M-Instruct-q4f16_1-MLC")
	defer stopAlpha()
	_, stopBeta := connectStubBrowserTab(t, s.origin, keyBeta, "Council Beta", "Qwen2.5-0.5B-Instruct-q4f16_1-MLC")
	defer stopBeta()

	vp := viewport{name: "1440x900", width: 1440, height: 900, scale: 1}
	p := newTab(t, vp)
	defer p.finish(s)

	waitText := func(sel, want string) {
		t.Helper()
		p.wait(sel+" contains "+want,
			`(() => { const el = document.querySelector(`+strconv.Quote(sel)+`); return Boolean(el && el.textContent.includes(`+strconv.Quote(want)+`)); })()`,
			15*time.Second)
	}

	p.do("open /messenger", chromedp.Navigate(s.origin+"/messenger"))
	waitText("#box-pick", "Council Alpha")
	waitText("#box-pick", "Council Beta")

	p.click("#quick-start-paste")
	p.typeInto("#key", ownerKey)
	p.click("#key-use")
	p.typeInto("#message", "/council What makes community AI resilient?")
	p.click("#send")

	waitText("#transcript", "/council What makes community AI resilient?")
	waitText("#transcript", "Streaming live from Council Alpha WebGPU!")
	waitText("#transcript", "Streaming live from Council Beta WebGPU!")
	waitText("#transcript", "Council Consensus (via ")
	waitText("#transcript", "Council: 2 boxes answered")
}

// TestBrowserNodeLiveWebGPUSmolLM2 loads the real SmolLM2-360M-Instruct model from Hugging Face
// into IndexedDB in real headless Chrome on WebGPU and streams a real answer locally.
// Gated behind CT_LIVE_WEBGPU=1 because it downloads ~250 MB from Hugging Face.
func TestBrowserNodeLiveWebGPUSmolLM2(t *testing.T) {
	if os.Getenv("CT_LIVE_WEBGPU") != "1" {
		t.Skip("set CT_LIVE_WEBGPU=1 to run the live Hugging Face + WebGPU SmolLM2 E2E test")
	}
	s := startSite(t)
	opts := append(chromedp.DefaultExecAllocatorOptions[:],
		chromedp.NoSandbox,
		chromedp.Flag("headless", "new"),
		chromedp.Flag("enable-unsafe-webgpu", true),
	)
	allocCtx, cancel := chromedp.NewExecAllocator(context.Background(), opts...)
	defer cancel()
	ctx, cancel := chromedp.NewContext(allocCtx)
	defer cancel()
	ctx, cancel = context.WithTimeout(ctx, 6*time.Minute)
	defer cancel()

	modelID := strings.TrimSpace(os.Getenv("CT_LIVE_MODEL"))
	actions := []chromedp.Action[chromedp.Void]{
		chromedp.Navigate(s.origin + "/browser-node"),
		chromedp.WaitVisible(chromedp.CSS("#bn-load")),
		chromedp.Sleep(1 * time.Second),
	}
	if modelID != "" {
		actions = append(actions, chromedp.Click(chromedp.CSS(`#bn-model [value="`+modelID+`"]`)))
	}
	actions = append(actions, chromedp.Click(chromedp.CSS("#bn-load")))
	if err := chromedp.Do(ctx, actions...); err != nil {
		t.Fatalf("open & click Load model: %v", err)
	}

	// Wait until #bn-load-status reports "Ready: SmolLM2-360M-Instruct-q4f16_1-MLC" or an error.
	deadline := time.Now().Add(5 * time.Minute)
	var status string
	for time.Now().Before(deadline) {
		var err error
		status, err = chromedp.Run(ctx, chromedp.TextContent(chromedp.CSS("#bn-load-status")))
		if err != nil {
			t.Fatalf("read status: %v", err)
		}
		status = strings.TrimSpace(status)
		now, _ := chromedp.Run(ctx, chromedp.Evaluate[string](`["bn-wait-now", "bn-wait-size", "bn-wait-time"].map((id) => document.getElementById(id).textContent).join(" | ")`))
		t.Logf("the wait says: %s", now)
		if strings.HasPrefix(status, "Ready:") {
			break
		}
		if strings.Contains(status, "Failed") || strings.Contains(status, "Error") || strings.Contains(status, "unavailable") {
			t.Fatalf("model load failed: %s", status)
		}
		pause(ctx, 1500*time.Millisecond)
	}
	if !strings.HasPrefix(status, "Ready:") {
		t.Fatalf("timed out waiting for SmolLM2 to load; last status: %q", status)
	}
	t.Logf("loaded successfully: %s", status)
	took, err := chromedp.Run(ctx, chromedp.TextContent(chromedp.CSS("#bn-load-took")))
	if err != nil || !strings.Contains(took, " MB of model files. ") {
		t.Errorf("the page says of the load %q (%v), want its time and its size", took, err)
	}
	t.Logf("the receipt: %s", took)

	// Click "Run locally" and verify real streamed tokens appear in #bn-test-out.
	if err := chromedp.Do(ctx, chromedp.Click(chromedp.CSS("#bn-test-run"))); err != nil {
		t.Fatalf("click Run locally: %v", err)
	}
	genDeadline := time.Now().Add(45 * time.Second)
	var out string
	for time.Now().Before(genDeadline) {
		out, _ = chromedp.Run(ctx, chromedp.TextContent(chromedp.CSS("#bn-test-out")))
		out = strings.TrimSpace(out)
		if len(out) > 20 && !strings.HasPrefix(out, "Load a model") {
			break
		}
		pause(ctx, 500*time.Millisecond)
	}
	if len(out) <= 20 || strings.HasPrefix(out, "Error:") {
		t.Fatalf("unexpected SmolLM2 generation output: %q", out)
	}
	t.Logf("SmolLM2 live WebGPU output: %q", out)
}

func issueTestKey(t *testing.T, origin, label string) (string, string) {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"accept": true, "label": label})
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, origin+"/api/keys", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var out struct {
		Key   string `json:"key"`
		KeyID string `json:"key_id"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil || out.Key == "" || out.KeyID == "" {
		t.Fatalf("issue key failed (%d): %v", resp.StatusCode, err)
	}
	return out.Key, out.KeyID
}

func connectStubBrowserTab(t *testing.T, origin, vouchedKey, displayName, modelName string) (string, func()) {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"display_name": displayName, "model": modelName, "engine": "WebGPU + WebAssembly (WebLLM)"})
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, origin+"/api/browser-nodes/session", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+vouchedKey)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var sess struct {
		ID           string `json:"id"`
		SessionToken string `json:"session_token"`
	}
	if resp.StatusCode != http.StatusCreated || json.NewDecoder(resp.Body).Decode(&sess) != nil {
		t.Fatalf("browser-nodes session status=%d", resp.StatusCode)
	}

	wsURL := "ws" + strings.TrimPrefix(origin, "http") + "/agent/browser"
	ws, dialResp, err := websocket.Dial(t.Context(), wsURL, nil)
	if dialResp != nil && dialResp.Body != nil {
		_ = dialResp.Body.Close()
	}
	if err != nil {
		t.Fatalf("dial /agent/browser: %v", err)
	}
	if err := wsjson.Write(t.Context(), ws, map[string]any{
		"type":         "auth",
		"token":        sess.SessionToken,
		"model":        modelName,
		"display_name": displayName,
		"engine":       "WebGPU + WebAssembly (WebLLM)",
		"gpu":          "Apple Metal (WebGPU)",
	}); err != nil {
		t.Fatalf("write auth: %v", err)
	}
	var welcome map[string]any
	if err := wsjson.Read(t.Context(), ws, &welcome); err != nil || welcome["type"] != "welcome" {
		t.Fatalf("read welcome: %v %+v", err, welcome)
	}

	ctx, cancel := context.WithCancel(t.Context())
	go func() {
		for {
			var msg struct {
				Type  string `json:"type"`
				ReqID string `json:"req_id"`
			}
			if err := wsjson.Read(ctx, ws, &msg); err != nil {
				return
			}
			if msg.Type == "ping" {
				_ = wsjson.Write(ctx, ws, map[string]any{"type": "pong"})
				continue
			}
			if msg.Type == "req" {
				_ = wsjson.Write(ctx, ws, map[string]any{"type": "chunk", "req_id": msg.ReqID, "delta": "Streaming live from "})
				_ = wsjson.Write(ctx, ws, map[string]any{"type": "chunk", "req_id": msg.ReqID, "delta": displayName + " WebGPU!"})
				_ = wsjson.Write(ctx, ws, map[string]any{
					"type": "done", "req_id": msg.ReqID, "content": "Streaming live from " + displayName + " WebGPU!",
					"finish_reason": "stop", "prompt_tokens": 8, "completion_tokens": 8,
				})
			}
		}
	}()
	return sess.ID, func() {
		cancel()
		_ = ws.CloseNow()
	}
}
