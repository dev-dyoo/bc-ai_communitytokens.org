//go:build darwin || linux || windows

package agent

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/past5/communitytokens.org/internal/agent/event"
)

// boxStatus is the box's status on gw's card.
func boxStatus(t *testing.T, gw *testGateway, box string) string {
	t.Helper()
	_, b := gw.call(t, "GET", "/api/boxes/"+box, nil)
	var card struct{ Status string }
	_ = json.Unmarshal(b, &card)
	return card.Status
}

// secondRun is Run as install.sh starts it after an enrollment, with its output. It ends within 5 s.
func secondRun(t *testing.T, env Env) (string, error) {
	t.Helper()
	out := &syncBuf{}
	env.Out = out
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	err := Run(ctx, env)
	if ctx.Err() != nil {
		t.Errorf("the second run served instead of ending: %s", out)
	}
	return out.String(), err
}

// TestMovedGatewayNeedsARestart: a box moved to another gateway under the same name, while a run is
// open. The open run keeps its token at the first gateway, which still accepts it, so it reads no
// new enrollment. Enroll and the run install.sh starts after it both say so, name both gateways and
// give the commands that restart the agent, and that run fails. After the restart the box is
// online on the new gateway and offline on the first.
func TestMovedGatewayNeedsARestart(t *testing.T) {
	eng, home, away := newStubEngine(t), newTestGateway(t), newTestGateway(t)
	env, out := newTestEnv(t, eng.srv.URL)
	s := home.start(t, "sevslaptop")
	errc := enrollAsync(env, s.Code, home.srv.URL, "qwen4:35b-a3b")
	home.confirmFromOutput(t, out, s)
	if err := wait(t, errc); err != nil {
		t.Fatal(err)
	}
	open := env
	open.Out = &syncBuf{}
	stop := startRun(t, open)
	waitFor(t, "box online at home", func() bool { return boxStatus(t, home, "sevslaptop") == "online" })

	moved, movedOut := env, &syncBuf{}
	moved.Out, moved.Hub, moved.Gateway = movedOut, newTestHub(t, listOf(entry("frankfurt", "Frankfurt", away.srv.URL, "online"))), "frankfurt"
	s = away.start(t, "sevslaptop")
	errc = enrollAsync(moved, s.Code, "", "qwen4:35b-a3b")
	away.confirmFromOutput(t, movedOut, s)
	if err := wait(t, errc); err != nil {
		t.Fatalf("enroll on the other gateway: %v\n%s", err, movedOut)
	}

	said, err := secondRun(t, env)
	if event.Code(err) != event.CodeLocked || strings.Contains(said, "so this run ends here") {
		t.Fatalf("the run after the move: %v, output %q; want code %s", err, said, event.CodeLocked)
	}
	exe, exeErr := os.Executable()
	if exeErr != nil {
		t.Fatal(exeErr)
	}
	for _, want := range []string{
		"another ct-agent run (process " + strconv.Itoa(os.Getpid()) + ") is serving sevslaptop on " + home.srv.URL + ".",
		env.ConfigPath + " now names sevslaptop on " + away.srv.URL + ".",
		exe + " stop --config " + env.ConfigPath + "\n",
		exe + " run --config " + env.ConfigPath,
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the run after the move lacks %q:\n%v", want, err)
		}
		if want = strings.Replace(want, "another", "Another", 1); !strings.Contains(movedOut.String(), want) {
			t.Errorf("enroll lacks %q:\n%s", want, movedOut)
		}
	}

	if err := stop(); err != nil {
		t.Fatal(err)
	}
	again := env
	again.Out = &syncBuf{}
	startRun(t, again)
	waitFor(t, "box online at the new gateway", func() bool { return boxStatus(t, away, "sevslaptop") == "online" })
	waitFor(t, "box offline at home", func() bool { return boxStatus(t, home, "sevslaptop") == "offline" })
}

// holdLock holds path's run lock until the test ends, with content in the lock file as another
// version of the agent left it.
func holdLock(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	release, _, err := lockRun(path, "x", "https://x.example.org")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(release)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestRunMeetsALock: a second run succeeds only when the lock names its own box and gateway. A lock
// that names no gateway, as ct-agent before 0.1.23 writes it, or one that holds anything else, leaves
// open where the box is served, so the run fails and says how to restart.
func TestRunMeetsALock(t *testing.T) {
	const server = "https://frankfurt.example.org"
	for name, tc := range map[string]struct {
		holds, want string // want is "" for success
	}{
		"same box and gateway":        {"41 sevslaptop " + server, ""},
		"another gateway":             {"41 sevslaptop https://communitytokens.org", "(process 41) is serving sevslaptop on https://communitytokens.org."},
		"another box":                 {"41 studio " + server, "(process 41) is serving studio on " + server + "."},
		"an older agent":              {"41 sevslaptop", "(process 41) is serving sevslaptop, and its lock file does not say on which gateway"},
		"an older agent, another box": {"41 studio", "(process 41) is serving studio, and its lock file does not say on which gateway"},
		"the oldest agent":            {"41", "(process 41) is open, and its lock file does not say which box it serves"},
		"an empty lock":               {"", "another ct-agent run is open, and its lock file does not say which box it serves"},
		"a gateway cut short":         {"41 sevslaptop https://frankfurt.example.or", "is serving sevslaptop on https://frankfurt.example.or."},
		"a hostile gateway":           {"41 sevslaptop https://a\u202eb.example.org", "its lock file does not say on which gateway"},
		"a gateway with a path":       {"41 sevslaptop " + server + "/x", "its lock file does not say on which gateway"},
	} {
		t.Run(name, func(t *testing.T) {
			env, _ := newTestEnv(t, "")
			saveTestConfig(t, env, server, "http://127.0.0.1:9", "qwen4:35b-a3b")
			holdLock(t, env.ConfigPath+".lock", tc.holds+"\n")
			said, err := secondRun(t, env)
			if tc.want == "" {
				if err != nil || !strings.Contains(said, "so this run ends here") {
					t.Fatalf("got %v, output %q", err, said)
				}
				return
			}
			if event.Code(err) != event.CodeLocked || said != "" {
				t.Fatalf("got %v (%s), output %q; want code %s", err, event.Code(err), said, event.CodeLocked)
			}
			for _, want := range []string{tc.want, "now names sevslaptop on " + server + ".", " stop --config ", " run --config "} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("the message lacks %q:\n%v", want, err)
				}
			}
			if strings.Contains(err.Error(), "\u202e") {
				t.Errorf("the message holds the lock file's direction character: %q", err)
			}
		})
	}
}

// TestRestartNamesTheService: with a user service installed for this configuration, the second step
// restarts the service. A service for another configuration changes nothing.
func TestRestartNamesTheService(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("user service units are installed on macOS and Linux")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	env, _ := newTestEnv(t, "")
	env.ConfigPath = filepath.Join(home, ".communitytokens", "config.json")
	saveTestConfig(t, env, "https://frankfurt.example.org", "http://127.0.0.1:9", "qwen4:35b-a3b")
	holdLock(t, env.ConfigPath+".lock", "41 sevslaptop https://communitytokens.org\n")

	_, err := secondRun(t, env)
	if err == nil || !strings.HasSuffix(err.Error(), " run") || strings.Contains(err.Error(), "--config") {
		t.Fatalf("with no service: %v", err)
	}
	restart := map[string]string{"darwin": "launchctl kickstart -k gui/" + strconv.Itoa(os.Getuid()) + "/org.communitytokens.agent",
		"linux": "systemctl --user restart ct-agent.service"}[runtime.GOOS]
	if err := ServiceInstall(Env{Out: &syncBuf{}}, "/bin/ct-agent"); err != nil {
		t.Fatal(err)
	}
	if _, err = secondRun(t, env); err == nil || !strings.Contains(err.Error(), " stop\n  "+restart) {
		t.Errorf("with the service installed: %v\nwant in it %q", err, restart)
	}
	// The same service, installed with the default path written out.
	if err := ServiceInstall(Env{Out: &syncBuf{}, ConfigPath: env.ConfigPath}, "/bin/ct-agent"); err != nil {
		t.Fatal(err)
	}
	if _, err = secondRun(t, env); err == nil || !strings.Contains(err.Error(), " stop\n  "+restart) {
		t.Errorf("with the service installed for the default path by name: %v\nwant in it %q", err, restart)
	}
	if err := ServiceInstall(Env{Out: &syncBuf{}, ConfigPath: filepath.Join(home, "other.json")}, "/bin/ct-agent"); err != nil {
		t.Fatal(err)
	}
	if _, err = secondRun(t, env); err == nil || strings.Contains(err.Error(), restart) {
		t.Errorf("with a service for another configuration: %v", err)
	}
}

// TestRestartUnderASupervisor: a plain run has no box token when a supervisor holds it, so the text
// sends the person to that program and never prints the token.
func TestRestartUnderASupervisor(t *testing.T) {
	env, _ := newTestEnv(t, "")
	if err := SaveConfig(env.ConfigPath, Config{Server: "https://frankfurt.example.org", Box: "sevslaptop",
		TokenFromSupervisor: true, Models: []string{"m"}, EngineBaseURL: "http://127.0.0.1:9"}); err != nil {
		t.Fatal(err)
	}
	holdLock(t, env.ConfigPath+".lock", "41 sevslaptop https://communitytokens.org\n")
	env.Token = "ctt_from_the_supervisor"
	_, err := secondRun(t, env)
	if err == nil {
		t.Fatal("the second run reported success")
	}
	text := err.Error()
	if !strings.Contains(text, " stop --config ") || !strings.Contains(text, "from the program that supervises it") || !strings.Contains(text, supervisorFlags) {
		t.Errorf("the text does not say how to restart: %s", text)
	}
	if strings.Contains(text, " run --config ") || strings.Contains(text, env.Token) {
		t.Errorf("the text gives a command that cannot work, or the token: %s", text)
	}
}

// TestReloadTakesTheSameGateway: the lock and reload compare gateways alike, so a run that a second
// one leaves to serve does read the new enrollment.
func TestReloadTakesTheSameGateway(t *testing.T) {
	env, _ := newTestEnv(t, "")
	saveTestConfig(t, env, "https://frankfurt.example.org", "http://127.0.0.1:9", "qwen4:35b-a3b")
	cfg := loadTestConfig(t, env)
	r := &runner{env: env, cfg: cfg, server: "https://frankfurt.example.org"}
	r.cfg.Token = "ctt_old"
	r.cfg.Server += "/" // as a person who wrote the file by hand may have it
	if err := r.reload(t.Context()); err != nil || r.cfg.Token != "ctt_test" {
		t.Errorf("reload: %v", err)
	}
	r.cfg.Token, r.server = "ctt_old", "https://communitytokens.org"
	if err := r.reload(t.Context()); event.Code(err) != event.CodeTokenRefused {
		t.Errorf("reload for another gateway: %v", errors.Unwrap(err))
	}
}
