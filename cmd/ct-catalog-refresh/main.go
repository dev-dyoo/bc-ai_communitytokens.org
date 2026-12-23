// Command ct-catalog-refresh reads the five free Artificial Analysis boards and refreshes the
// scores of the rows internal/recommend/catalog.json pins.
//
//	go run ./cmd/ct-catalog-refresh --catalog PATH [--base-url URL] [--report-out PATH] [--dry-run]
//
// The key comes from ARTIFICIAL_ANALYSIS_API_KEY. The command writes the catalog only when some
// entry's score, aa_name or score_metric changed, and leaves it byte for byte as it was
// otherwise; quality_tier, the maintainer's tier, stays as it is in either case. It prints one
// line, "ct-catalog-refresh: N scores updated, M cleared, catalog written" (or "unchanged"),
// and writes the Markdown report to --report-out on success and on failure. Exit status: 0
// when every board was read; 1 when a board failed or the input was bad, with the catalog
// untouched; 2 on a usage error.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/past5/communitytokens.org/internal/recommend"
)

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	os.Exit(run(ctx, os.Args[1:], os.Getenv("ARTIFICIAL_ANALYSIS_API_KEY"), os.Stdout, os.Stderr))
}

func run(ctx context.Context, args []string, apiKey string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("ct-catalog-refresh", flag.ContinueOnError)
	fs.SetOutput(stderr)
	catalogPath := fs.String("catalog", "internal/recommend/catalog.json", "path to the model catalog JSON to refresh")
	baseURL := fs.String("base-url", recommend.DefaultAABaseURL, "Artificial Analysis API v2 base URL")
	reportOut := fs.String("report-out", "", "path to write the Markdown report to, on success and on failure")
	dryRun := fs.Bool("dry-run", false, "read and merge the boards without writing the catalog")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() > 0 {
		_, _ = fmt.Fprintf(stderr, "ct-catalog-refresh: unexpected argument %q\n", fs.Arg(0))
		fs.Usage()
		return 2
	}

	res, err := refresh(ctx, *catalogPath, *baseURL, apiKey)
	res.DryRun = *dryRun
	write := err == nil && res.Changed && !*dryRun
	var data []byte
	if write {
		if data, err = recommend.MarshalCatalog(res.Catalog); err != nil {
			res.Error = err.Error()
		}
	}
	if err != nil {
		return failed(stdout, stderr, *reportOut, res, err)
	}
	if err := writeReport(*reportOut, res); err != nil {
		res.Error = err.Error()
		return failed(stdout, stderr, "", res, err)
	}
	if write {
		if err := writeAtomic(*catalogPath, data); err != nil {
			res.Error = err.Error()
			return failed(stdout, stderr, *reportOut, res, err)
		}
	}
	printSummary(stdout, res, write)
	return 0
}

// refresh loads the catalog and refreshes it, naming any failure in the result's Error.
func refresh(ctx context.Context, catalogPath, baseURL, apiKey string) (recommend.RefreshResult, error) {
	if strings.TrimSpace(apiKey) == "" {
		err := errors.New("ARTIFICIAL_ANALYSIS_API_KEY is not set")
		return recommend.RefreshResult{Error: err.Error()}, err
	}
	base, err := recommend.LoadCatalogFile(catalogPath)
	if err != nil {
		return recommend.RefreshResult{Error: err.Error()}, err
	}
	return recommend.RefreshFromArtificialAnalysis(ctx, base, recommend.RefreshOptions{BaseURL: baseURL, APIKey: apiKey})
}

// failed reports a run that leaves the catalog untouched: the report, if asked for, names the
// failure; stdout carries the summary line with nothing written; stderr carries the error.
func failed(stdout, stderr io.Writer, reportOut string, res recommend.RefreshResult, err error) int {
	res.Changed, res.UpdatedCount, res.ClearedCount = false, 0, 0
	if res.Error == "" {
		res.Error = err.Error()
	}
	if rerr := writeReport(reportOut, res); rerr != nil {
		_, _ = fmt.Fprintf(stderr, "ct-catalog-refresh: %v\n", rerr)
	}
	printSummary(stdout, res, false)
	_, _ = fmt.Fprintf(stderr, "ct-catalog-refresh: %v\n", err)
	return 1
}

func printSummary(w io.Writer, res recommend.RefreshResult, written bool) {
	state := "unchanged"
	if written {
		state = "written"
	}
	_, _ = fmt.Fprintf(w, "ct-catalog-refresh: %d scores updated, %d cleared, catalog %s\n", res.UpdatedCount, res.ClearedCount, state)
}

func writeReport(path string, res recommend.RefreshResult) error {
	if strings.TrimSpace(path) == "" {
		return nil
	}
	if err := os.WriteFile(path, []byte(recommend.FormatRefreshMarkdown(res)), 0o600); err != nil { //nolint:gosec // G703: --report-out is the operator's own output path
		return fmt.Errorf("writing report %s: %w", path, err)
	}
	return nil
}

// writeAtomic replaces path with data through a temporary file in the same directory, so a
// failed write leaves the old catalog whole.
func writeAtomic(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".catalog-*.json")
	if err != nil {
		return fmt.Errorf("writing %s: %w", path, err)
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("writing %s: %w", path, err)
	}
	if err := tmp.Chmod(0o644); err != nil { // catalog.json is public and checked in, so others may read it
		_ = tmp.Close()
		return fmt.Errorf("writing %s: %w", path, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("writing %s: %w", path, err)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return fmt.Errorf("writing %s: %w", path, err)
	}
	return nil
}
