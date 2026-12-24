package main

import (
	"bytes"
	"context"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/past5/communitytokens.org/internal/agent"
)

// TestWindowsStepsNameTheGateway: docs/windows.md sets the gateway once, at the top of the steps. The
// downloads and the enrollment use it, so a code from another gateway goes to the gateway that made
// it.
func TestWindowsStepsNameTheGateway(t *testing.T) {
	b, err := os.ReadFile("../../docs/windows.md")
	if err != nil {
		t.Fatal(err)
	}
	_, steps, _ := strings.Cut(strings.ReplaceAll(string(b), "\r\n", "\n"), "```powershell\n")
	steps, _, ok := strings.Cut(steps, "```")
	if !ok {
		t.Fatal("docs/windows.md has no PowerShell steps")
	}
	first, rest, _ := strings.Cut(steps, "\n")
	m := regexp.MustCompile(`^\$server = '(https://[a-z.]+)'$`).FindStringSubmatch(first)
	if m == nil {
		t.Fatalf("the first step is %q, want it to set $server", first)
	}
	if strings.Contains(rest, "https://") || strings.Count(rest, `Invoke-WebRequest "$server/dl/`) != 2 {
		t.Errorf("a step after the first names an address, or a download leaves out $server:\n%s", rest)
	}
	line := regexp.MustCompile(`(?m)^& "\$dir\\ct-agent\.exe" (enroll .*)$`).FindStringSubmatch(rest)
	if line == nil {
		t.Fatalf("no enroll step:\n%s", rest)
	}
	const chosen = "https://frankfurt.communitytokens.org"
	var got string
	old := enrollAgent
	t.Cleanup(func() { enrollAgent = old })
	enrollAgent = func(_ context.Context, _ agent.Env, _, server, _ string) error { got = server; return nil }
	var out, errOut bytes.Buffer
	if code := run(t.Context(), strings.Fields(strings.ReplaceAll(line[1], "$server", chosen)), &out, &errOut); code != 0 || got != chosen {
		t.Errorf("%q enrolls on %q (exit %d, %s), want %s", line[1], got, code, errOut.String(), chosen)
	}
}
