//go:build darwin || linux

package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/past5/communitytokens.org/internal/agent"
)

// TestRunWhileAnotherServes: install.sh ends with `exec ct-agent run`, so its exit status is run's.
// Run again while another run holds the configuration's lock for the same box on the same gateway, as
// after the install command runs again in a second terminal, run says the open run keeps serving
// and exits 0. For another box or gateway, or a lock that names no gateway, it exits 1 with the
// commands that restart the agent. None reaches the engine or a gateway: the lock comes first.
func TestRunWhileAnotherServes(t *testing.T) {
	dir := t.TempDir()
	config := filepath.Join(dir, "config.json")
	if err := agent.SaveConfig(config, agent.Config{Server: "https://communitytokens.org", Box: "sevslaptop", Token: "ctt_test",
		Models: []string{"qwen4:35b-a3b"}, EngineBaseURL: "http://127.0.0.1:9"}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		holder string // what the open run wrote in the lock file
		code   int
		out    string
		errOut string
	}{
		{"sevslaptop https://communitytokens.org", 0, "is already serving sevslaptop from " + config + " and takes any new enrollment saved there, so this run ends here\n", ""},
		{"studio https://communitytokens.org", 1, "", "is serving studio on https://communitytokens.org. " + config +
			" now names sevslaptop on https://communitytokens.org. To serve that, restart ct-agent:\n"},
		{"sevslaptop https://frankfurt.example.org", 1, "", "is serving sevslaptop on https://frankfurt.example.org. "},
		{"sevslaptop", 1, "", "is serving sevslaptop, and its lock file does not say on which gateway"},
	} {
		f, err := os.OpenFile(config+".lock", os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o600) //nolint:gosec // G304: the test's own temporary folder
		if err != nil {
			t.Fatal(err)
		}
		if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
			t.Fatal(err)
		}
		if _, err := f.WriteString(strconv.Itoa(os.Getpid()) + " " + tc.holder + "\n"); err != nil {
			t.Fatal(err)
		}
		var out, errOut bytes.Buffer
		code := run(context.Background(), []string{"run", "--config", config}, &out, &errOut)
		_ = f.Close() // releases the lock
		if code != tc.code || !strings.Contains(out.String(), tc.out) || !strings.Contains(errOut.String(), tc.errOut) {
			t.Errorf("open run on %s: exit %d\nstdout %q\nstderr %q", tc.holder, code, out.String(), errOut.String())
		}
	}
}
