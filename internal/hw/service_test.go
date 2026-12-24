package hw

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// fakeTool puts a shell script called name first on the PATH. It notes its arguments in the log and
// runs body.
func fakeTool(t *testing.T, name, body string) (log func() string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the stand-ins are shell scripts")
	}
	dir := t.TempDir()
	notes := filepath.Join(dir, "log")
	script := "#!/bin/sh\necho \"$*\" >>'" + notes + "'\n" + body + "\n"
	if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0o700); err != nil { //nolint:gosec // G306: a script the test runs
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":/usr/bin:/bin")
	return func() string {
		b, _ := os.ReadFile(notes) //nolint:gosec // G304: the test's own log
		return strings.TrimSpace(string(b))
	}
}

func TestUserService(t *testing.T) {
	launchd := func(lines string) string { return "printf 'gui/501/x = {\\n" + lines + "}\\n'" }
	for _, tc := range []struct {
		name, goos, tool, body string
		want                   ServiceState
		wantErr                string
	}{
		{"launchd, running", "darwin", "launchctl", launchd("\\tstate = running\\n\\tpid = 4312\\n\\tforks = 7\\n"), ServiceState{true, 4312}, ""},
		{"launchd, stopped cleanly", "darwin", "launchctl", launchd("\\tstate = not running\\n\\tlast exit code = 0\\n"), ServiceState{}, ""},
		{"launchd, never run", "darwin", "launchctl", launchd("\\tstate = not running\\n\\tlast exit code = (never exited)\\n"), ServiceState{}, ""},
		{"launchd, failed and about to run again", "darwin", "launchctl", launchd("\\tstate = spawn scheduled\\n\\tlast exit code = 1\\n"), ServiceState{Up: true}, ""},
		{"launchd, killed", "darwin", "launchctl", launchd("\\tlast terminating signal = Killed: 9\\n"), ServiceState{Up: true}, ""},
		{"launchd, not loaded", "darwin", "launchctl", "echo 'Could not find service' >&2; exit 113", ServiceState{}, ""},
		{"launchd, no session", "darwin", "launchctl", "echo 'Domain does not support specified action' >&2; exit 125", ServiceState{}, "Domain does not support"},
		{"systemd, running", "linux", "systemctl", "echo MainPID=977; echo ActiveState=active", ServiceState{true, 977}, ""},
		{"systemd, waiting to run again", "linux", "systemctl", "echo MainPID=0; echo ActiveState=activating", ServiceState{Up: true}, ""},
		{"systemd, stopped", "linux", "systemctl", "echo MainPID=0; echo ActiveState=inactive", ServiceState{}, ""},
		{"systemd, no user bus", "linux", "systemctl", "echo 'Failed to connect to bus' >&2; exit 1", ServiceState{}, "Failed to connect to bus"},
		{"another system", "windows", "none", "", ServiceState{}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fakeTool(t, tc.tool, tc.body)
			got, err := userService(t.Context(), tc.goos, 501, "x")
			if got != tc.want || (err == nil) != (tc.wantErr == "") || err != nil && !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("got %+v, %v, want %+v, error %q", got, err, tc.want, tc.wantErr)
			}
		})
	}
}

func TestStartUserService(t *testing.T) {
	log := fakeTool(t, "launchctl", "exit 0")
	if err := startUserService(t.Context(), "darwin", 501, "org.example.agent"); err != nil || log() != "kickstart -k gui/501/org.example.agent" {
		t.Errorf("launchd: %v, ran %q", err, log())
	}
	log = fakeTool(t, "systemctl", "exit 0")
	if err := startUserService(t.Context(), "linux", 501, "example.service"); err != nil || log() != "--user restart example.service" {
		t.Errorf("systemd: %v, ran %q", err, log())
	}
	fakeTool(t, "systemctl", "echo 'Unit not found.' >&2; exit 5")
	if err := startUserService(t.Context(), "linux", 501, "example.service"); err == nil || !strings.Contains(err.Error(), "Unit not found.") {
		t.Errorf("a refused restart gave %v, want systemd's own words", err)
	}
	if err := startUserService(t.Context(), "windows", 501, "x"); err == nil {
		t.Error("a system with no user service restarted one")
	}
}
