package gateway

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/past5/communitytokens.org/internal/store"
)

func TestShowcasePublishPreviewAndSandbox(t *testing.T) {
	fc := newFakeClock()
	e := newGatewayEnv(t, fc)
	sev := e.enroll("sev", testCard("sev-mac"), "Sev MacBook")
	apr := e.enroll("apr", testCard("apr-rig"), "April Rig")
	if err := e.st.InsertKey(t.Context(), store.Key{
		ID: "key_consumer", Hash: hashSecret("ctk_consumer"), Label: "cons01", CreatedAt: fc.Now(),
	}); err != nil {
		t.Fatal(err)
	}

	get := func(path string) apiResp {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil)
		r.Host = "communitytokens.org"
		return e.serve(r)
	}
	post := func(bearer, body string) apiResp {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/showcase", strings.NewReader(body))
		r.Host = "communitytokens.org"
		r.Header.Set("Content-Type", "application/json")
		if bearer != "" {
			r.Header.Set("Authorization", "Bearer "+bearer)
		}
		return e.serve(r)
	}

	// Empty list initially.
	var list []showcaseMeta
	get("/api/showcase").want(t, http.StatusOK).decode(t, &list)
	if len(list) != 0 {
		t.Fatalf("initial showcase list = %+v, want empty", list)
	}

	// Unauthenticated and unvouched consumer-key publishes are rejected.
	post("", `{"title":"Demo","html":"<h1>Hi</h1>"}`).wantError(t, http.StatusUnauthorized, "invalid key")
	post("ctk_consumer", `{"title":"Demo","html":"<h1>Hi</h1>"}`).wantError(t, http.StatusForbidden, "vouched")

	// Once vouched by an enrolled box owner, the regular API user key can publish to /showcase too.
	if err := e.st.AddVouch(t.Context(), store.VouchSubjectKey, "key_consumer", "sev", fc.Now()); err != nil {
		t.Fatal(err)
	}
	var vouchedMeta showcaseMeta
	post("ctk_consumer", `{"slug":"api-user-demo","title":"API User Portfolio","code_box":"sev","image_box":"apr","item_count":1,"html":"<h1>API User</h1>"}`).
		want(t, http.StatusOK).decode(t, &vouchedMeta)
	if vouchedMeta.ID != "api-user-demo" || vouchedMeta.Publisher != "cons01" {
		t.Fatalf("vouched consumer meta = %+v", vouchedMeta)
	}

	// Bad slug or missing fields are rejected.
	post(sev.ownerKey, `{"slug":"../bad","title":"Demo","html":"<h1>Hi</h1>"}`).wantError(t, http.StatusBadRequest, "slug")
	post(sev.ownerKey, `{"title":"","html":"<h1>Hi</h1>"}`).wantError(t, http.StatusBadRequest, "title")
	post(sev.ownerKey, `{"title":"Demo","html":""}`).wantError(t, http.StatusBadRequest, "html")

	// Valid publish succeeds and stores multi-node provenance.
	payload := `{"slug":"icon-library","title":"Retro Icon Library","summary":"Built across two boxes","code_box":"sev","code_model":"qwen4:35b-a3b","image_box":"apr","image_model":"flux","item_count":3,"html":"<!doctype html><html><body><h1>Icons</h1></body></html>"}`
	var meta showcaseMeta
	post(sev.ownerKey, payload).want(t, http.StatusOK).decode(t, &meta)
	if meta.ID != "icon-library" || meta.OwnerBox != "sev" || meta.CodeBox != "sev" || meta.ImageBox != "apr" || meta.ItemCount != 3 {
		t.Fatalf("published meta = %+v", meta)
	}

	// Rapid re-publish is rate limited.
	post(sev.ownerKey, payload).want(t, http.StatusTooManyRequests)

	// Another publisher cannot hijack sev's slug.
	post(apr.ownerKey, payload).wantError(t, http.StatusForbidden, "another publisher")

	// After showcaseMinGap, sev updates the growing portfolio in place.
	fc.Advance(showcaseMinGap)
	payload2 := `{"slug":"icon-library","title":"Retro Icon Library","code_box":"sev","code_model":"qwen4:35b-a3b","image_box":"apr","image_model":"flux","item_count":6,"html":"<!doctype html><html><body><h1>6 Icons</h1></body></html>"}`
	meta = showcaseMeta{}
	post(sev.ownerKey, payload2).want(t, http.StatusOK).decode(t, &meta)
	if meta.ItemCount != 6 {
		t.Fatalf("updated item_count = %d, want 6", meta.ItemCount)
	}

	// List returns metadata only (two entries: sev's updated portfolio first, then cons01's).
	list = nil
	get("/api/showcase").want(t, http.StatusOK).decode(t, &list)
	if len(list) != 2 || list[0].ID != "icon-library" || list[0].ItemCount != 6 {
		t.Fatalf("list after update = %+v", list)
	}

	// Preview enforces strict non-script sandbox CSP and serves updated HTML.
	prev := get("/api/showcase/icon-library/preview").want(t, http.StatusOK)
	if csp := prev.hdr.Get("Content-Security-Policy"); csp != showcasePreviewCSP {
		t.Errorf("preview CSP = %q, want %q", csp, showcasePreviewCSP)
	}
	if !strings.Contains(string(prev.body), "<h1>6 Icons</h1>") {
		t.Errorf("preview body = %q", prev.body)
	}

	// Download enforces attachment disposition + strict sandbox CSP.
	dl := get("/api/showcase/icon-library/download").want(t, http.StatusOK)
	if disp := dl.hdr.Get("Content-Disposition"); disp != `attachment; filename="icon-library.html"` {
		t.Errorf("download Content-Disposition = %q", disp)
	}
	if csp := dl.hdr.Get("Content-Security-Policy"); csp != showcasePreviewCSP {
		t.Errorf("download CSP = %q", csp)
	}

	// Unknown slug answers 404.
	get("/api/showcase/missing/preview").want(t, http.StatusNotFound)

	// Restarting the gateway against the same SQLite database preserves published showcases.
	hub2 := NewHub(t.Context(), e.st, fc.Now)
	t.Cleanup(hub2.Close)
	gw2 := NewGateway(hub2, NewProxy(hub2))
	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/showcase", nil)
	req.Host = "communitytokens.org"
	gw2.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"icon-library"`) || !strings.Contains(rec.Body.String(), `"api-user-demo"`) {
		t.Fatalf("after restart /api/showcase = %d %s", rec.Code, rec.Body.String())
	}
}

func TestShowcaseFlexibleNodesAndBackwardCompat(t *testing.T) {
	fc := newFakeClock()
	e := newGatewayEnv(t, fc)
	sev := e.enroll("sev", testCard("sev-mac"), "Sev MacBook")

	post := func(body string) apiResp {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/showcase", strings.NewReader(body))
		r.Host = "communitytokens.org"
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+sev.ownerKey)
		return e.serve(r)
	}
	get := func(path string) apiResp {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil)
		r.Host = "communitytokens.org"
		return e.serve(r)
	}

	// Invalid box name inside nodes[] is refused.
	post(`{"slug":"bad-nodes","title":"Bad","nodes":[{"box":"../bad","model":"m"}],"html":"<h1>x</h1>"}`).
		wantError(t, http.StatusBadRequest, "invalid node box name")

	// Multi-node arbitrary combination (3 vision nodes, no code_box/image_box) succeeds and persists.
	var meta showcaseMeta
	post(`{
		"slug":"photo-archive-200",
		"title":"200-Photo Vision Catalog",
		"summary":"3 nodes in parallel",
		"item_count":200,
		"nodes":[
			{"box":"sev","model":"qwen3.5:4b","role":"vision"},
			{"box":"apr","model":"qwen3.5:4b","role":"vision"},
			{"box":"sev-mac-mini","model":"qwen3.5:4b","role":"vision"}
		],
		"html":"<h1>200 Photos</h1>"
	}`).want(t, http.StatusOK).decode(t, &meta)
	if len(meta.Nodes) != 3 || meta.Nodes[0].Box != "sev" || meta.Nodes[2].Box != "sev-mac-mini" || meta.Nodes[0].Role != "vision" {
		t.Fatalf("multi-node meta = %+v", meta)
	}

	// Legacy code_box + image_box publish still works and synthesizes nodes[].
	fc.Advance(showcaseMinGap)
	var legacy showcaseMeta
	post(`{"slug":"legacy-demo","title":"Legacy","code_box":"sev","code_model":"qwen4","image_box":"apr","image_model":"flux","html":"<h1>Legacy</h1>"}`).
		want(t, http.StatusOK).decode(t, &legacy)
	if len(legacy.Nodes) != 2 || legacy.Nodes[0].Box != "sev" || legacy.Nodes[1].Box != "apr" {
		t.Fatalf("legacy synthesized nodes = %+v", legacy.Nodes)
	}

	// Reload from SQLite via GET /api/showcase preserves nodes[].
	var list []showcaseMeta
	get("/api/showcase").want(t, http.StatusOK).decode(t, &list)
	if len(list) != 2 || len(list[1].Nodes) != 3 || list[1].Nodes[1].Box != "apr" {
		t.Fatalf("listed showcases after reload = %+v", list)
	}
}

func TestShowcaseNeverEvictsBuilds(t *testing.T) {
	fc := newFakeClock()
	e := newGatewayEnv(t, fc)
	sev := e.enroll("sev", testCard("sev-mac"), "Sev MacBook")

	post := func(body string) apiResp {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/showcase", strings.NewReader(body))
		r.Host = "communitytokens.org"
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+sev.ownerKey)
		return e.serve(r)
	}
	get := func(path string) apiResp {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil)
		r.Host = "communitytokens.org"
		return e.serve(r)
	}

	const total = 205
	for i := 1; i <= total; i++ {
		if i > 1 {
			fc.Advance(showcaseMinGap)
		}
		body := fmt.Sprintf(
			`{"slug":"build-%03d","title":"Build %03d","nodes":[{"box":"sev","model":"qwen4","role":"code"}],"html":"<h1>Build %03d</h1>"}`,
			i, i, i,
		)
		post(body).want(t, http.StatusOK)
	}

	var list []showcaseMeta
	get("/api/showcase").want(t, http.StatusOK).decode(t, &list)
	if len(list) != total {
		t.Fatalf("len(/api/showcase) = %d, want %d (oldest builds were evicted)", len(list), total)
	}
	if list[0].ID != "build-205" || list[total-1].ID != "build-001" {
		t.Fatalf("showcase order = [%s .. %s], want [build-205 .. build-001]", list[0].ID, list[total-1].ID)
	}
	prev := get("/api/showcase/build-001/preview").want(t, http.StatusOK)
	if !strings.Contains(string(prev.body), "<h1>Build 001</h1>") {
		t.Errorf("oldest build preview body = %q", prev.body)
	}
}
