package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/past5/communitytokens.org/internal/gateway"
	"github.com/past5/communitytokens.org/internal/store"
)

// runbookSSH stands in for ssh: it reads what deploy/admin.sh passes it, writes "HOST<TAB>COMMAND" to
// the folder in STUB_DIR, one file a call, and connects to no host.
const runbookSSH = `#!/bin/bash
while [[ $# -gt 0 ]]; do
	case $1 in
	-i | -o) shift 2 ;;
	*) break ;;
	esac
done
printf '%s\t%s' "$1" "$2" >"$(mktemp "${STUB_DIR}/call.XXXXXX")"
`

// remoteArgs is what a recorded command hands to ct-gateway, split by bash as the host's shell does.
func remoteArgs(t *testing.T, command string) []string {
	t.Helper()
	script := `sudo() { [[ $1 = systemctl ]] || { [[ "$1 $2 $3" = "-u ct /opt/ct/ct-gateway" ]] && shift 3 && printf '%s\0' "$@"; }; }` + "\n" + command
	out, err := exec.CommandContext(t.Context(), "bash", "-c", script).Output() //nolint:gosec // G204: the command deploy/admin.sh built from the runbook in this checkout
	if err != nil {
		t.Fatalf("%s: %v", command, err)
	}
	return strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00")
}

// TestRunbookSetsPlaces: the commands of docs/operations.md, "Adding a region", step 6, run through
// deploy/admin.sh and carried out on three gateways of this test, put Vancouver, Frankfurt and
// Singapore on the hub's list with their places and coordinates, and give each city's own list the
// same place as the hub's.
func TestRunbookSetsPlaces(t *testing.T) {
	doc, err := os.ReadFile("../../docs/operations.md")
	if err != nil {
		t.Fatal(err)
	}
	_, region, _ := strings.Cut(string(doc), "\n## Adding a region\n")
	_, step, _ := strings.Cut(region, "\n### 6. ")
	step, _, _ = strings.Cut(step, "\n### ")
	var commands []string
	for _, m := range regexp.MustCompile("(?s)\n```sh\n(.*?)```").FindAllStringSubmatch(step, -1) {
		commands = append(commands, m[1])
	}
	if len(commands) == 0 {
		t.Fatal("the runbook's step 6 has no commands")
	}

	dir := t.TempDir()
	if err := os.CopyFS(filepath.Join(dir, "deploy"), os.DirFS("../../deploy")); err != nil {
		t.Fatal(err)
	}
	hosts := map[string]string{}
	for file, ip := range map[string]string{"infra": "192.0.2.1", "frankfurt": "192.0.2.2", "singapore": "192.0.2.3"} {
		path := filepath.Join(dir, "deploy", "aws", file+".env")
		b, err := os.ReadFile(path) //nolint:gosec // G304: this test's own copy of a target file
		if err != nil {
			t.Fatal(err)
		}
		b = regexp.MustCompile(`(?m)^ELASTIC_IP=.*$`).ReplaceAll(b, []byte("ELASTIC_IP="+ip))
		if err := os.WriteFile(path, b, 0o600); err != nil { //nolint:gosec // G703: the same copy
			t.Fatal(err)
		}
		hosts["ubuntu@"+ip] = file
	}
	calls := filepath.Join(dir, "calls")
	bin := filepath.Join(dir, "bin")
	for _, d := range []string{calls, bin} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(bin, "ssh"), []byte(runbookSSH), 0o700); err != nil { //nolint:gosec // G306: the stand-in has to run
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "bash", "-e", "-c", strings.Join(commands, "\n")) //nolint:gosec // G204: the runbook in this checkout, with ssh replaced
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"), "STUB_DIR="+calls, "HOME="+dir)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("the runbook's commands: %v\n%s", err, out)
	}

	type server struct {
		st  *store.Store
		url string
	}
	servers := map[string]server{}
	for _, name := range hosts {
		st := openStore(t)
		hub := gateway.NewHub(t.Context(), st, time.Now)
		t.Cleanup(hub.Close)
		srv := httptest.NewServer(gateway.NewGateway(hub, gateway.NewProxy(hub)))
		t.Cleanup(srv.Close)
		servers[name] = server{st, srv.URL}
	}
	files, err := filepath.Glob(filepath.Join(calls, "call.*"))
	if err != nil {
		t.Fatal(err)
	}
	type remote struct {
		on   string
		args []string
	}
	var admins, beacons []remote // the invites first: the two ends of the runbook's pipe start together
	for _, f := range files {
		b, err := os.ReadFile(f) //nolint:gosec // G304: a file the stand-in for ssh wrote
		if err != nil {
			t.Fatal(err)
		}
		host, command, _ := strings.Cut(string(b), "\t")
		r := remote{hosts[host], remoteArgs(t, command)}
		if r.args[0] == "beacon" {
			beacons = append(beacons, r)
		} else {
			admins = append(admins, r)
		}
	}
	invites := map[string]string{}
	for _, r := range admins {
		var out strings.Builder
		if err := gateway.Admin(t.Context(), servers[r.on].st, r.args[1:], &out); err != nil {
			t.Errorf("%s: %q: %v", r.on, r.args, err)
		}
		if i := slices.Index(r.args, "--id"); r.args[1] == "gateway-invite" && r.on == "infra" && i > 0 {
			invites[r.args[i+1]] = strings.TrimSpace(out.String())
		}
	}
	for _, r := range beacons {
		i := slices.Index(r.args, "--invite-stdin")
		if r.args[1] != "enroll" || i < 0 {
			t.Errorf("%s: %q does not take its invite from the pipe", r.on, r.args)
			continue
		}
		args := append(slices.Delete(r.args, i, i+1), "--config", filepath.Join(dir, r.on+".json"), "--hub", servers["infra"].url,
			"--local", servers[r.on].url, invites[r.on])
		if err := beacon(t.Context(), args[1:]); err != nil {
			t.Errorf("%s: beacon enroll: %v", r.on, err)
		}
	}

	// places reads a gateway's public list as "NAME|PLACE|LAT|LON|STATUS" by id.
	places := func(name string) map[string]string {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, servers[name].url+"/api/constellation", nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		var v struct{ Gateways []map[string]any }
		if err := json.NewDecoder(resp.Body).Decode(&v); err != nil {
			t.Fatal(err)
		}
		got := map[string]string{}
		for _, g := range v.Gateways {
			got[fmt.Sprint(g["id"])] = fmt.Sprintf("%v|%v|%v|%v", g["location"], g["lat"], g["lon"], g["status"])
		}
		return got
	}
	hubList := places("infra")
	for id, want := range map[string]string{"self": "Vancouver, BC|49.28|-123.12|online", "frankfurt": "Frankfurt, Germany|50.11|8.68|online",
		"singapore": "Singapore|1.35|103.82|online"} {
		if hubList[id] != want {
			t.Errorf("the hub lists %s as %q, want %q", id, hubList[id], want)
		}
		if id != "self" {
			if got := places(id)["self"]; got != want {
				t.Errorf("%s lists itself as %q, want %q", id, got, want)
			}
		}
	}
}
