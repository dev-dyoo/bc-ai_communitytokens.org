package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/past5/communitytokens.org/internal/recommend"
)

// aaServer serves internal/recommend/testdata/aa as the five free boards, the language board by
// ?page=N, to a request carrying x-api-key: test-key. A path starting with failPrefix gets 500.
func aaServer(t *testing.T, failPrefix string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-api-key") != "test-key" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if failPrefix != "" && strings.HasPrefix(r.URL.Path, failPrefix) {
			http.Error(w, "boom", http.StatusInternalServerError)
			return
		}
		name := map[string]string{
			"/language/models/free":             "language-" + r.URL.Query().Get("page") + ".json",
			"/media/text-to-image/models/free":  "text-to-image.json",
			"/media/text-to-speech/models/free": "text-to-speech.json",
			"/media/text-to-video/models/free":  "text-to-video.json",
			"/media/speech-to-text/models/free": "speech-to-text.json",
		}[r.URL.Path]
		b, err := os.ReadFile(filepath.Join("..", "..", "internal", "recommend", "testdata", "aa", filepath.Base(name)))
		if name == "" || err != nil {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(b)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// scratchCatalog writes the committed catalog, its score fields cleared, into a temp dir and
// returns its path and bytes. Clearing them keeps the counts below the same after the weekly
// refresh writes scores into the committed file.
func scratchCatalog(t *testing.T) (string, []byte) {
	t.Helper()
	cat, err := recommend.LoadCatalogFile("../../internal/recommend/catalog.json")
	if err != nil {
		t.Fatal(err)
	}
	for i := range cat.Models {
		m := &cat.Models[i]
		m.Score, m.ScoreMetric, m.ScoreFetchedAt, m.AAName = nil, "", "", ""
	}
	src, err := recommend.MarshalCatalog(cat)
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "catalog.json")
	if err := os.WriteFile(p, src, 0o600); err != nil {
		t.Fatal(err)
	}
	return p, src
}

func readFile(t *testing.T, p string) []byte {
	t.Helper()
	b, err := os.ReadFile(p) //nolint:gosec // G304: test temp path
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// TestRefreshWritesOnlyWhenAScoreChanges fails when a run that read new scores leaves the file
// alone, writes it in another format, prints more than its one line, or when a second run that
// read the same scores touches a byte.
func TestRefreshWritesOnlyWhenAScoreChanges(t *testing.T) {
	srv := aaServer(t, "")
	catPath, original := scratchCatalog(t)
	repPath := filepath.Join(t.TempDir(), "report.md")
	args := []string{"--catalog", catPath, "--base-url", srv.URL, "--report-out", repPath}

	var out, errOut bytes.Buffer
	if code := run(t.Context(), args, "test-key", &out, &errOut); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	if want := "ct-catalog-refresh: 11 scores updated, 0 cleared, catalog written\n"; out.String() != want || errOut.Len() != 0 {
		t.Errorf("stdout %q, stderr %q; want %q and nothing", out.String(), errOut.String(), want)
	}
	written := readFile(t, catPath)
	if bytes.Equal(written, original) {
		t.Fatal("catalog left as it was")
	}
	cat, err := recommend.LoadCatalogFile(catPath)
	if err != nil {
		t.Fatal(err)
	}
	if canonical, _ := recommend.MarshalCatalog(cat); !bytes.Equal(canonical, written) {
		t.Error("the written catalog is not in MarshalCatalog's format")
	}
	if today := time.Now().UTC().Format(time.DateOnly); cat.FetchedAt != today {
		t.Errorf("fetched_at %q, want %q", cat.FetchedAt, today)
	}
	var before recommend.Catalog
	if err := json.Unmarshal(original, &before); err != nil {
		t.Fatal(err)
	}
	for i, m := range cat.Models {
		if m.ID == "aa-muse-glimmer-15-30b" && (m.Score == nil || *m.Score != 41.5 || m.AAName != "Lumen Spark 1.5 (Xhigh)") {
			t.Errorf("%s: %+v", m.ID, m)
		}
		if m.QualityTier != before.Models[i].QualityTier {
			t.Errorf("%s: the refresh wrote quality_tier %d over the maintainer's %d", m.ID, m.QualityTier, before.Models[i].QualityTier)
		}
	}
	rep := string(readFile(t, repPath))
	if !strings.HasPrefix(rep, recommend.AttributionLine+"\n\n"+recommend.NonEndorsementNotice+"\n") || !strings.Contains(rep, "11 scores updated, 0 cleared") {
		t.Errorf("report:\n%s", rep)
	}

	out.Reset()
	if code := run(t.Context(), args, "test-key", &out, &errOut); code != 0 {
		t.Fatalf("second run exit %d: %s", code, errOut.String())
	}
	if want := "ct-catalog-refresh: 0 scores updated, 0 cleared, catalog unchanged\n"; out.String() != want {
		t.Errorf("second run stdout %q, want %q", out.String(), want)
	}
	if !bytes.Equal(readFile(t, catPath), written) {
		t.Error("a run that read the same scores rewrote the catalog")
	}
}

// TestRefreshFailureLeavesTheCatalogUntouched fails when an endpoint failure exits 0, changes a
// byte of the catalog, or leaves the report without the failure.
func TestRefreshFailureLeavesTheCatalogUntouched(t *testing.T) {
	srv := aaServer(t, "/media/text-to-video/")
	catPath, original := scratchCatalog(t)
	repPath := filepath.Join(t.TempDir(), "report.md")
	var out, errOut bytes.Buffer
	code := run(t.Context(), []string{"--catalog", catPath, "--base-url", srv.URL, "--report-out", repPath}, "test-key", &out, &errOut)
	if code != 1 {
		t.Fatalf("exit %d, want 1", code)
	}
	if !bytes.Equal(readFile(t, catPath), original) {
		t.Error("a failed run changed the catalog")
	}
	if want := "ct-catalog-refresh: 0 scores updated, 0 cleared, catalog unchanged\n"; out.String() != want {
		t.Errorf("stdout %q, want %q", out.String(), want)
	}
	if !strings.Contains(errOut.String(), "text-to-video") {
		t.Errorf("stderr %q names no failure", errOut.String())
	}
	rep := string(readFile(t, repPath))
	for _, w := range []string{recommend.AttributionLine, "catalog untouched", "`text-to-video`", "HTTP 500"} {
		if !strings.Contains(rep, w) {
			t.Errorf("report lacks %q:\n%s", w, rep)
		}
	}
}

// TestRefreshDryRunWritesNothing fails when --dry-run touches the catalog.
func TestRefreshDryRunWritesNothing(t *testing.T) {
	srv := aaServer(t, "")
	catPath, original := scratchCatalog(t)
	repPath := filepath.Join(t.TempDir(), "report.md")
	var out, errOut bytes.Buffer
	if code := run(t.Context(), []string{"--catalog", catPath, "--base-url", srv.URL, "--report-out", repPath, "--dry-run"}, "test-key", &out, &errOut); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	if !bytes.Equal(readFile(t, catPath), original) {
		t.Error("--dry-run changed the catalog")
	}
	if want := "ct-catalog-refresh: 11 scores updated, 0 cleared, catalog unchanged\n"; out.String() != want {
		t.Errorf("stdout %q, want %q", out.String(), want)
	}
	if rep := string(readFile(t, repPath)); !strings.Contains(rep, "Dry run") {
		t.Errorf("report does not say dry run:\n%s", rep)
	}
}

// TestRefreshUsageAndInputErrors fails when a usage error exits other than 2, or bad input
// (no key, no catalog, an insecure base URL) exits other than 1 or skips the report.
func TestRefreshUsageAndInputErrors(t *testing.T) {
	catPath, original := scratchCatalog(t)
	// Every case names a loopback base URL first, so a run that goes further than it should
	// still reaches no host off this machine.
	loopback := aaServer(t, "/").URL
	for _, c := range []struct {
		name string
		args []string
		key  string
		code int
		want string
	}{
		{"an unknown flag", []string{"--catalgo", catPath}, "test-key", 2, ""},
		{"a stray argument", []string{"--catalog", catPath, "extra"}, "test-key", 2, ""},
		{"no key", []string{"--catalog", catPath}, "", 1, "ARTIFICIAL_ANALYSIS_API_KEY"},
		{"no catalog", []string{"--catalog", filepath.Join(t.TempDir(), "missing.json")}, "test-key", 1, "missing.json"},
		{"an insecure base URL", []string{"--catalog", catPath, "--base-url", "http://example.com/api/v2"}, "test-key", 1, "https"},
	} {
		t.Run(c.name, func(t *testing.T) {
			repPath := filepath.Join(t.TempDir(), "report.md")
			args := append([]string{"--base-url", loopback, "--report-out", repPath}, c.args...)
			var out, errOut bytes.Buffer
			if code := run(t.Context(), args, c.key, &out, &errOut); code != c.code {
				t.Fatalf("exit %d, want %d (stderr %q)", code, c.code, errOut.String())
			}
			if !bytes.Equal(readFile(t, catPath), original) {
				t.Error("catalog changed")
			}
			if c.code == 1 {
				if rep := string(readFile(t, repPath)); !strings.Contains(rep, "catalog untouched") || !strings.Contains(rep, c.want) {
					t.Errorf("report lacks the failure %q:\n%s", c.want, rep)
				}
				if !strings.Contains(errOut.String(), c.want) {
					t.Errorf("stderr %q lacks %q", errOut.String(), c.want)
				}
			}
		})
	}
}
