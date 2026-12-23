package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/past5/communitytokens.org/internal/recommend"
)

func TestCatalogRefreshCLI(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/language/models/free" {
			_, _ = w.Write([]byte(`{"data":[{"id":"aa-99","name":"Meta Muse Glimmer 1.5","slug":"muse-glimmer-1.5","open_weights":true,"model_creator":{"name":"Meta"},"evaluations":{"artificial_analysis_intelligence_index":88.1}}]}`))
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)

	dir := t.TempDir()
	catPath := filepath.Join(dir, "catalog.json")
	repPath := filepath.Join(dir, "summary.md")
	src, err := os.ReadFile("../../internal/recommend/catalog.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(catPath, src, 0o600); err != nil { //nolint:gosec // G703: temp path inside t.TempDir()
		t.Fatal(err)
	}

	// Missing API key fails cleanly with exit 1.
	var out, errOut bytes.Buffer
	if code := run(t.Context(), []string{"--catalog", catPath}, "", &out, &errOut); code != 1 {
		t.Fatalf("missing key exit %d, want 1", code)
	}

	// Valid run updates catalog.json and writes Markdown report.
	out.Reset()
	errOut.Reset()
	args := []string{"--catalog", catPath, "--base-url", srv.URL, "--report-out", repPath}
	if code := run(t.Context(), args, "test-key", &out, &errOut); code != 0 {
		t.Fatalf("refresh exit %d: %s", code, errOut.String())
	}
	updated, err := recommend.LoadCatalogFile(catPath)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, m := range updated.Models {
		if m.ID == "aa-muse-glimmer-15-30b" && m.AAID == "aa-99" && m.Score != nil && *m.Score == 88.1 {
			found = true
		}
	}
	if !found {
		t.Fatal("catalog.json was not updated with verified AA score 88.1")
	}
	repBytes, err := os.ReadFile(repPath) //nolint:gosec // G304: test temp summary path
	if err != nil || !strings.Contains(string(repBytes), "88.10") {
		t.Fatalf("report = %q err=%v", string(repBytes), err)
	}
}
