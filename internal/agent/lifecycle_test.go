package agent

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

// TestConnectedLineSaysHowToStop verifies ct-agent run's connected line tells the producer how to
// stop sharing.
func TestConnectedLineSaysHowToStop(t *testing.T) {
	eng, gw := newStubEngine(t), newFakeGateway(t)
	env, out := newTestEnv(t, "")
	saveTestConfig(t, env, gw.srv.URL, eng.srv.URL, "qwen4:35b-a3b")
	stop := startRun(t, env)
	gw.next(t)
	waitOut(t, out, "connected: sevslaptop is online")
	if err := stop(); err != nil {
		t.Fatalf("run: %v", err)
	}
	var connectedLine string
	for _, line := range strings.Split(out.String(), "\n") {
		if strings.Contains(line, "connected: sevslaptop is online") {
			connectedLine = line
			break
		}
	}
	if !strings.Contains(connectedLine, "Ctrl-C") || !strings.Contains(connectedLine, "ct-agent stop") {
		t.Fatalf("connected line lacks stop instructions: %q", connectedLine)
	}
}

// TestServiceInstallWritesUserUnit verifies ct-agent service install writes the platform user unit
// under a temporary HOME without executing launchctl/systemctl, and service remove deletes it.
func TestServiceInstallWritesUserUnit(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("user service units are installed on macOS and Linux")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)

	var out syncBuf
	env := Env{Out: &out}
	binPath := filepath.Join(home, ".communitytokens", "bin", "ct-agent")
	if err := ServiceInstall(env, binPath); err != nil {
		t.Fatalf("ServiceInstall: %v", err)
	}

	unitPath, err := serviceUnitPath(runtime.GOOS, home)
	if err != nil {
		t.Fatalf("serviceUnitPath: %v", err)
	}
	raw, err := os.ReadFile(unitPath) //nolint:gosec // G304: unitPath is inside t.TempDir()
	if err != nil {
		t.Fatalf("reading installed service unit %s: %v", unitPath, err)
	}
	content := string(raw)
	if !strings.Contains(content, binPath) {
		t.Errorf("service unit does not point to %q:\n%s", binPath, content)
	}
	switch runtime.GOOS {
	case "darwin":
		if filepath.Base(unitPath) != "org.communitytokens.agent.plist" {
			t.Errorf("darwin unit path = %q", unitPath)
		}
		for _, want := range []string{"org.communitytokens.agent", "<string>run</string>"} {
			if !strings.Contains(content, want) {
				t.Errorf("plist lacks %q:\n%s", want, content)
			}
		}
		if !strings.Contains(out.String(), "launchctl load") {
			t.Errorf("install output lacks launchctl load hint:\n%s", out.String())
		}
	case "linux":
		if filepath.Base(unitPath) != "ct-agent.service" {
			t.Errorf("linux unit path = %q", unitPath)
		}
		for _, want := range []string{"ExecStart=", " run", "[Install]"} {
			if !strings.Contains(content, want) {
				t.Errorf("systemd unit lacks %q:\n%s", want, content)
			}
		}
		if !strings.Contains(out.String(), "systemctl --user enable --now") {
			t.Errorf("install output lacks systemctl hint:\n%s", out.String())
		}
	}

	// Render checks cover both macOS and Linux units on every OS.
	for _, tc := range []struct {
		goos string
		want []string
	}{
		{"darwin", []string{"org.communitytokens.agent", "<string>/bin/ct-agent</string>", "<string>run</string>"}},
		{"linux", []string{"[Unit]", "[Service]", "ExecStart=/bin/ct-agent run", "[Install]"}},
	} {
		rendered, err := renderServiceUnit(tc.goos, "/bin/ct-agent", "", filepath.Join(home, ".communitytokens", "ct-agent.log"))
		if err != nil {
			t.Fatalf("renderServiceUnit(%s): %v", tc.goos, err)
		}
		for _, w := range tc.want {
			if !strings.Contains(rendered, w) {
				t.Errorf("%s unit lacks %q:\n%s", tc.goos, w, rendered)
			}
		}
	}

	// Remove deletes the unit cleanly.
	var remOut syncBuf
	if err := ServiceRemove(Env{Out: &remOut}); err != nil {
		t.Fatalf("ServiceRemove: %v", err)
	}
	// The unit file is gone by the time the producer reads the command, so the command names the service.
	unload := map[string]string{"darwin": "launchctl bootout gui/" + strconv.Itoa(os.Getuid()) + "/org.communitytokens.agent\n",
		"linux": "systemctl --user stop ct-agent.service && systemctl --user daemon-reload\n"}[runtime.GOOS]
	if !strings.Contains(remOut.String(), unload) {
		t.Errorf("remove output lacks %q:\n%s", unload, remOut.String())
	}
	if _, err := os.Stat(unitPath); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("service unit still exists after remove: %v", err)
	}
	// Removing again when absent succeeds cleanly.
	var remOut2 syncBuf
	if err := ServiceRemove(Env{Out: &remOut2}); err != nil {
		t.Fatalf("second ServiceRemove: %v", err)
	}
}

// TestServiceInstallWritesAFullPath: launchd and systemd start the agent from a folder of their own, so
// the unit names a --config given from the producer's folder in full.
func TestServiceInstallWritesAFullPath(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("user service units are installed on macOS and Linux")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Chdir(home)
	if err := ServiceInstall(Env{Out: &syncBuf{}, ConfigPath: "frankfurt.json"}, "/bin/ct-agent"); err != nil {
		t.Fatal(err)
	}
	if unit := installedUnit(); !unitServes(runtime.GOOS, unit, filepath.Join(home, "frankfurt.json"), false) {
		t.Errorf("the unit lacks the full path:\n%s", unit)
	}
}

// TestUninstallRemovesLocalFiles verifies ct-agent uninstall removes ~/.communitytokens and any
// installed user service unit, refuses without --yes when non-interactive, and prints the public
// ledger notice.
func TestUninstallRemovesLocalFiles(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	cfgDir := filepath.Join(home, ".communitytokens")
	cfgPath := filepath.Join(cfgDir, "config.json")
	if err := SaveConfig(cfgPath, Config{
		Server:        "https://communitytokens.org",
		Box:           "sevslaptop",
		Token:         "ctt_test",
		Models:        []string{"qwen4:35b-a3b"},
		EngineBaseURL: "http://127.0.0.1:11434",
	}); err != nil {
		t.Fatal(err)
	}
	binDir := filepath.Join(cfgDir, "bin")
	if err := os.MkdirAll(binDir, 0o700); err != nil {
		t.Fatal(err)
	}
	binPath := filepath.Join(binDir, "ct-agent")
	if err := os.WriteFile(binPath, []byte("stub"), 0o600); err != nil {
		t.Fatal(err)
	}

	var unitPath string
	if runtime.GOOS == "darwin" || runtime.GOOS == "linux" {
		if err := ServiceInstall(Env{Out: &syncBuf{}}, binPath); err != nil {
			t.Fatalf("ServiceInstall: %v", err)
		}
		var err error
		unitPath, err = serviceUnitPath(runtime.GOOS, home)
		if err != nil {
			t.Fatal(err)
		}
	}

	// Non-interactive without --yes refuses and leaves files intact.
	if err := Uninstall(t.Context(), Env{Out: &syncBuf{}}, false); err == nil || !strings.Contains(err.Error(), "--yes") {
		t.Fatalf("Uninstall without --yes = %v, want error mentioning --yes", err)
	}
	if _, err := os.Stat(cfgPath); err != nil {
		t.Fatalf("config removed despite refusal: %v", err)
	}

	// Uninstall with --yes removes ~/.communitytokens, removes the service unit, and prints notice.
	var out syncBuf
	if err := Uninstall(t.Context(), Env{Out: &out}, true); err != nil {
		t.Fatalf("Uninstall(--yes): %v", err)
	}
	if _, err := os.Stat(cfgDir); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("%s still exists after uninstall: %v", cfgDir, err)
	}
	if unitPath != "" {
		if _, err := os.Stat(unitPath); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("service unit %s still exists after uninstall: %v", unitPath, err)
		}
	}
	got := out.String()
	for _, want := range []string{
		"Public ledger rows stay public",
		"box card stays listed offline until an operator releases the name",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("uninstall output lacks %q:\n%s", want, got)
		}
	}
}

// TestUninstallRemovesUpdateLock: uninstall deletes the configuration's update lock along with the
// configuration when other files in the folder stay.
func TestUninstallRemovesUpdateLock(t *testing.T) {
	env, _ := newTestEnv(t, "")
	env.ConfigPath = filepath.Join(t.TempDir(), "box", "config.json")
	saveTestConfig(t, env, "https://communitytokens.org", deadEngine, "qwen4:35b-a3b")
	lock := env.ConfigPath + ".update.lock"
	if err := os.WriteFile(lock, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Uninstall(t.Context(), env, true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(lock); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("update lock stayed after uninstall: %v", err)
	}
}
