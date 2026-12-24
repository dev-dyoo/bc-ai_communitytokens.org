//go:build darwin || linux || windows

package agent

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

// TestLockRun: a second lockRun on the same lock file, from another open file as a second
// ct-agent run makes, gets errLocked and what the holder's "PID BOX SERVER" line says. Release
// empties the file. The lock is free again then, and the file names the next holder. flock (macOS and
// Linux) and LockFileEx (Windows) behave alike here.
func TestLockRun(t *testing.T) {
	const home, away = "https://communitytokens.org", "https://frankfurt.example.org:8443"
	path := filepath.Join(t.TempDir(), "config.json.lock")
	content := func() string {
		b, err := os.ReadFile(path) //nolint:gosec // G304: the test's own temporary folder
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	release, held, err := lockRun(path, "sevslaptop", home)
	if err != nil || held != (lockHeld{}) {
		t.Fatalf("first lock: held %+v, err %v", held, err)
	}
	want := lockHeld{pid: os.Getpid(), box: "sevslaptop", server: home}
	if _, held, err := lockRun(path, "studio", away); !errors.Is(err, errLocked) || held != want {
		t.Fatalf("second lock while the first holds it: held %+v, err %v; want %+v and errLocked", held, err, want)
	}
	if held, running, err := lockHolder(path); err != nil || !running || held != want {
		t.Fatalf("holder %+v, running %v, err %v; want %+v", held, running, err, want)
	}
	release()
	if got := content(); got != "" {
		t.Fatalf("after release the lock file holds %q", got)
	}
	if held, running, err := lockHolder(path); err != nil || running || held != (lockHeld{}) {
		t.Fatalf("after release: holder %+v, running %v, err %v", held, running, err)
	}
	release2, held, err := lockRun(path, "studio", away)
	if err != nil || held != (lockHeld{}) {
		t.Fatalf("lock after release: held %+v, err %v", held, err)
	}
	defer release2()
	if got, want := content(), strconv.Itoa(os.Getpid())+" studio "+away+"\n"; got != want {
		t.Fatalf("lock file holds %q; want %q", got, want)
	}
}

// TestRestartCommands: the steps as each system's shell takes them, with and without an installed
// service, for the default configuration ("") and another one, and with paths that need quotes.
func TestRestartCommands(t *testing.T) {
	const mac, linux = "launchctl kickstart -k gui/501/org.communitytokens.agent", "systemctl --user restart ct-agent.service"
	const orRun = "\nThe second command restarts the installed service. If it finds no service, run this in its place:\n  "
	for _, tc := range []struct{ goos, exe, config, service, want string }{
		{"darwin", "/Users/sev/.communitytokens/bin/ct-agent", "", "",
			"  /Users/sev/.communitytokens/bin/ct-agent stop\n  /Users/sev/.communitytokens/bin/ct-agent run"},
		{"darwin", "/bin/ct-agent", "", mac, "  /bin/ct-agent stop\n  " + mac + orRun + "/bin/ct-agent run"},
		{"linux", "/bin/ct-agent", "", linux, "  /bin/ct-agent stop\n  " + linux + orRun + "/bin/ct-agent run"},
		{"linux", "/home/a b/ct-agent", "/it's/c.json", "",
			`  '/home/a b/ct-agent' stop --config '/it'\''s/c.json'` + "\n" + `  '/home/a b/ct-agent' run --config '/it'\''s/c.json'`},
		{"windows", `C:\Users\sev\ct-agent.exe`, "", "", "  C:\\Users\\sev\\ct-agent.exe stop\n  C:\\Users\\sev\\ct-agent.exe run"},
		{"windows", `C:\Users\Sev G\ct-agent.exe`, `D:\my $c.json`, "",
			"  & \"C:\\Users\\Sev G\\ct-agent.exe\" stop --config \"D:\\my `$c.json\"\n  & \"C:\\Users\\Sev G\\ct-agent.exe\" run --config \"D:\\my `$c.json\""},
	} {
		if got := restartCommands(tc.goos, tc.exe, tc.config, tc.service); got != tc.want {
			t.Errorf("%s, %s, config %q, service %q:\n%s\nwant\n%s", tc.goos, tc.exe, tc.config, tc.service, got, tc.want)
		}
	}
}

// TestUnitServes: a unit counts for the configuration it runs alone.
func TestUnitServes(t *testing.T) {
	for _, goos := range []string{"darwin", "linux"} {
		for _, installed := range []string{"", "/a/c.json", "/a b/c&d.json"} {
			unit, err := renderServiceUnit(goos, "/bin/ct-agent", installed, "/a/ct-agent.log")
			if err != nil {
				t.Fatal(err)
			}
			for _, config := range []string{"/a/c.json", "/a b/c&d.json", "/a"} {
				if got := unitServes(goos, unit, config, false); got != (config == installed) {
					t.Errorf("%s: a unit for %q serves %q: %v", goos, installed, config, got)
				}
				// As the default configuration, a unit runs it by naming it or by naming none.
				if got := unitServes(goos, unit, config, true); got != (config == installed || installed == "") {
					t.Errorf("%s: a unit for %q serves %q, the default: %v", goos, installed, config, got)
				}
			}
		}
	}
}
