// Command ct-catalog-refresh fetches open-weights rankings from Artificial Analysis API v2,
// merges verified scores into internal/recommend/catalog.json, validates the catalog and writes an
// optional Markdown summary of updates and newly detected unmapped open-weights leaders.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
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

	catalogPath := fs.String("catalog", "internal/recommend/catalog.json", "path to model catalog JSON to update")
	baseURL := fs.String("base-url", recommend.DefaultAABaseURL, "Artificial Analysis API v2 base URL")
	reportOut := fs.String("report-out", "", "optional path to write a Markdown refresh summary")
	dryRun := fs.Bool("dry-run", false, "fetch and validate without writing the catalog file")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if strings.TrimSpace(apiKey) == "" {
		_, _ = fmt.Fprintln(stderr, "ct-catalog-refresh: ARTIFICIAL_ANALYSIS_API_KEY is not set")
		return 1
	}

	base, err := recommend.LoadCatalogFile(*catalogPath)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "ct-catalog-refresh: %v\n", err)
		return 1
	}
	res, err := recommend.RefreshFromArtificialAnalysis(ctx, base, recommend.RefreshOptions{
		BaseURL: *baseURL,
		APIKey:  apiKey,
	})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "ct-catalog-refresh: %v\n", err)
		return 1
	}

	if !*dryRun {
		b, err := json.MarshalIndent(res.Catalog, "", "  ")
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "ct-catalog-refresh: marshaling catalog: %v\n", err)
			return 1
		}
		b = append(b, '\n')
		if err := os.WriteFile(*catalogPath, b, 0o644); err != nil { //nolint:gosec // G306: catalog JSON holds public benchmark metadata only
			_, _ = fmt.Fprintf(stderr, "ct-catalog-refresh: writing %s: %v\n", *catalogPath, err)
			return 1
		}
	}

	md := recommend.FormatRefreshMarkdown(res)
	if strings.TrimSpace(*reportOut) != "" {
		if err := os.WriteFile(*reportOut, []byte(md), 0o600); err != nil {
			_, _ = fmt.Fprintf(stderr, "ct-catalog-refresh: writing report %s: %v\n", *reportOut, err)
			return 1
		}
	}
	_, _ = io.WriteString(stdout, md)
	return 0
}
