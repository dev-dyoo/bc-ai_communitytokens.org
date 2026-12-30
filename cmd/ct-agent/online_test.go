package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestOnlineFlag: enroll and run hand --online to the agent, normalized; without it OnlineSet is off.
func TestOnlineFlag(t *testing.T) {
	config := filepath.Join(t.TempDir(), "config.json")
	for _, args := range [][]string{{"run"}, {"enroll", "CODE"}} {
		for _, online := range []string{"", "sa,su 00:00-24:00", "24/7"} {
			seen := stubAgents(t, strings.NewReader(""))
			full := append(append([]string{}, args...), "--config", config)
			want := ""
			if online != "" {
				full = append(full, "--online", online)
				want = strings.Replace(online, "sa,su", "Sa,Su", 1)
			}
			var out, errOut bytes.Buffer
			if code := run(context.Background(), full, &out, &errOut); code != 0 {
				t.Fatalf("%q: exit %d: %s", full, code, errOut.String())
			}
			if len(*seen) != 1 || (*seen)[0].Online != want || (*seen)[0].OnlineSet != (online != "") {
				t.Errorf("%q: the agent got %+v", full, *seen)
			}
		}
	}
}

// TestOnlineFlagRefused: hours that cannot be read exit 2 with the reason, before any file or
// network use. A command that takes no hours refuses the flag.
func TestOnlineFlagRefused(t *testing.T) {
	config := filepath.Join(t.TempDir(), "none", "config.json")
	for _, args := range [][]string{{"run"}, {"enroll", "CODE"}, {"configure"}} {
		for _, bad := range []string{"off", ""} {
			seen := stubAgents(t, strings.NewReader(""))
			var out, errOut bytes.Buffer
			full := append(append([]string{}, args...), "--config", config, "--online", bad)
			if code := run(context.Background(), full, &out, &errOut); code != 2 || !strings.Contains(errOut.String(), `cannot read "`+bad+`" in the schedule`) {
				t.Errorf("%q: exit %d, stderr %q", full, code, errOut.String())
			}
			if len(*seen) != 0 {
				t.Errorf("%q: the agent ran", full)
			}
		}
	}
	if _, err := os.Stat(filepath.Dir(config)); !os.IsNotExist(err) {
		t.Errorf("a refused command touched the configuration's folder: %v", err)
	}
	var out, errOut bytes.Buffer
	if code := run(context.Background(), []string{"status", "--online", "24/7"}, &out, &errOut); code != 2 {
		t.Errorf("status --online: exit %d", code)
	}
}
