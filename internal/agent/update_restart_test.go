package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/past5/communitytokens.org/internal/agent/event"
	"github.com/past5/communitytokens.org/internal/hw"
)

// TestUpdateRestartsTheService (#368): an update brings a running user service back on the new
// binary, after the agent has drained and stopped. A service its producer had stopped stays stopped.
func TestUpdateRestartsTheService(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("user services are for macOS and Linux")
	}
	name := map[string]string{"darwin": "launchd", "linux": "systemd"}[runtime.GOOS]
	byHand := map[string]string{"darwin": "launchctl kickstart", "linux": "systemctl --user restart"}[runtime.GOOS]
	asset, err := updateAssetName(runtime.GOOS, runtime.GOARCH, false)
	if err != nil {
		t.Fatal(err)
	}
	next := fakeExecutableBytes(runtime.GOOS, "v9")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "SHA256SUMS") {
			_, _ = fmt.Fprintf(w, "%s  %s\n", sha256Hex(next), asset)
			return
		}
		_, _ = w.Write(next)
	}))
	t.Cleanup(srv.Close)

	up := func(pid int) hw.ServiceState { return hw.ServiceState{Up: true, PID: pid} }
	for _, tc := range []struct {
		name             string
		states           []hw.ServiceState // the answers in turn; the last one stays
		askErr, startErr error
		askErrAt         int // the one question that fails, counted from 1; with 0 askErr meets them all
		held             int // the process that holds this configuration's lock, 0 for none
		noRestart        bool
		wantDid          []string
		wantRestarted    bool
		wantOut, wantNot []string
	}{
		{name: "service running", states: []hw.ServiceState{up(77), up(77), up(77), {}}, held: 77, wantDid: []string{"signal 77", "start"}, wantRestarted: true,
			wantOut: []string{"Restarted " + name + " service."}, wantNot: []string{byHand, "Start serving again"}},
		{name: "service between two failed runs", states: []hw.ServiceState{up(0)}, wantDid: []string{"start"}, wantRestarted: true,
			wantNot: []string{"is stopped"}},
		{name: "service stopped by its producer", states: []hw.ServiceState{{}}, wantOut: []string{"service is stopped. Start it with: " + byHand},
			wantNot: []string{"Restarted", "Start serving again"}},
		{name: "service stopped, agent run by hand", states: []hw.ServiceState{{}}, held: 88, wantDid: []string{"stop"},
			wantOut: []string{"Start serving again with: "}, wantNot: []string{"Restarted", "is stopped"}},
		{name: "service beside an agent run by hand", states: []hw.ServiceState{up(77), {}}, held: 88, wantDid: []string{"stop", "signal 77", "start"}, wantRestarted: true,
			wantOut: []string{"Start serving again with: ", " run --config "}},
		{name: "the manager cannot be asked", states: []hw.ServiceState{{}}, askErr: errors.New("no user bus"), held: 77,
			wantOut: []string{"no user bus", byHand}, wantNot: []string{"Restarted " + name}},
		{name: "one question fails during the drain", states: []hw.ServiceState{up(77), {}, up(77), {}}, askErr: errors.New("busy"), askErrAt: 2, held: 77,
			wantDid: []string{"signal 77", "start"}, wantRestarted: true, wantNot: []string{"busy"}},
		{name: "the restart fails", states: []hw.ServiceState{up(77), {}}, held: 77, startErr: errors.New("unit not found"), wantDid: []string{"signal 77", "start"},
			wantOut: []string{"unit not found", byHand}, wantNot: []string{"Restarted " + name}},
		{name: "a drain that never ends", states: []hw.ServiceState{up(77)}, held: 77, wantDid: []string{"signal 77", "start"}, wantRestarted: true},
		{name: "--no-restart", states: []hw.ServiceState{up(77)}, held: 77, noRestart: true, wantOut: []string{byHand}, wantNot: []string{"Restarted " + name}},
	} {
		for _, asJSON := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, json %v", tc.name, asJSON), func(t *testing.T) {
				home := t.TempDir()
				t.Setenv("HOME", home)
				if err := ServiceInstall(Env{Out: &syncBuf{}}, "/bin/ct-agent"); err != nil {
					t.Fatal(err)
				}
				exe := filepath.Join(home, "ct-agent")
				writeFakeBinary(t, exe, "v1")
				var did []string
				var out, lines bytes.Buffer
				clock, asked := time.Now(), 0
				env := Env{ConfigPath: filepath.Join(home, "config.json"), Out: &out, Now: func() time.Time { return clock },
					Sleep: func(_ context.Context, d time.Duration) error { clock = clock.Add(d); return nil }}
				if asJSON {
					env.Events = event.NewWriter(&lines)
				}
				err := Update(t.Context(), env, UpdateOptions{Server: srv.URL, ExecutablePath: exe, NoRestart: tc.noRestart, service: &serviceControl{
					state: func(context.Context) (hw.ServiceState, error) {
						st := tc.states[min(asked, len(tc.states)-1)]
						asked++
						if tc.askErrAt != 0 && asked != tc.askErrAt {
							return st, nil
						}
						return st, tc.askErr
					},
					signal: func(pid int) error { did = append(did, fmt.Sprint("signal ", pid)); return nil },
					start:  func(context.Context) error { did = append(did, "start"); return tc.startErr },
					holder: func(string) (lockHeld, bool, error) { return lockHeld{pid: tc.held}, tc.held != 0, nil },
					stop:   func(context.Context, Env) (bool, error) { did = append(did, "stop"); return true, nil },
				}})
				if err != nil {
					t.Fatal(err)
				}
				if !slices.Equal(did, tc.wantDid) {
					t.Errorf("did %q, want %q", did, tc.wantDid)
				}
				said := out.String()
				if asJSON {
					var ev struct {
						Updated, Restarted bool
						Service            string
					}
					if n := bytes.Count(lines.Bytes(), []byte("\n")); n != 1 || json.Unmarshal(lines.Bytes(), &ev) != nil {
						t.Fatalf("want one event, got %q", lines.String())
					}
					if !ev.Updated || ev.Restarted != tc.wantRestarted || ev.Service != name {
						t.Errorf("event %+v, want restarted %v", ev, tc.wantRestarted)
					}
					if ev.Restarted {
						said += "Restarted " + name + " service." // the event says it
					}
				}
				for _, w := range tc.wantOut {
					if !strings.Contains(said, w) {
						t.Errorf("output lacks %q:\n%s", w, said)
					}
				}
				for _, w := range tc.wantNot {
					if strings.Contains(said, w) {
						t.Errorf("output holds %q:\n%s", w, said)
					}
				}
			})
		}
	}

	// The same through the system's own commands, with a script in the place of launchctl or systemctl.
	t.Run("the commands it runs", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("HOME", home)
		if err := ServiceInstall(Env{Out: &syncBuf{}}, "/bin/ct-agent"); err != nil {
			t.Fatal(err)
		}
		exe, bin, notes := filepath.Join(home, "ct-agent"), filepath.Join(home, "bin"), filepath.Join(home, "notes")
		writeFakeBinary(t, exe, "v1")
		if err := os.Mkdir(bin, 0o700); err != nil {
			t.Fatal(err)
		}
		script := "#!/bin/sh\necho \"$*\" >>'" + notes + "'\necho 'last exit code = 1'\necho ActiveState=activating\n"
		for _, tool := range []string{"launchctl", "systemctl"} {
			if err := os.WriteFile(filepath.Join(bin, tool), []byte(script), 0o700); err != nil { //nolint:gosec // G306: a script the test runs
				t.Fatal(err)
			}
		}
		t.Setenv("PATH", bin+":/usr/bin:/bin")
		var out bytes.Buffer
		if err := Update(t.Context(), Env{ConfigPath: filepath.Join(home, "config.json"), Out: &out}, UpdateOptions{Server: srv.URL, ExecutablePath: exe}); err != nil {
			t.Fatal(err)
		}
		uid := strconv.Itoa(os.Getuid())
		want := map[string]string{
			"darwin": "print gui/" + uid + "/org.communitytokens.agent\nkickstart -k gui/" + uid + "/org.communitytokens.agent\n",
			"linux":  "--user show --property=ActiveState,MainPID ct-agent.service\n--user restart ct-agent.service\n",
		}[runtime.GOOS]
		if got, _ := os.ReadFile(notes); string(got) != want { //nolint:gosec // G304: the test's own file
			t.Errorf("ran\n%s\nwant\n%s", got, want)
		}
		if !strings.Contains(out.String(), "Restarted "+name+" service.") {
			t.Errorf("output: %s", out.String())
		}
	})
}
