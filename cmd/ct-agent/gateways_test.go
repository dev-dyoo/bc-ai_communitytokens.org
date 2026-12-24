package main

import (
	"bytes"
	"context"
	"io"
	"path/filepath"
	"strings"
	"testing"

	"github.com/past5/communitytokens.org/internal/agent"
	"github.com/past5/communitytokens.org/internal/agent/event"
)

// TestGatewayFlag: enroll joins the built-in server unless --server names another, or --gateway an
// id on the hub's list. Both together, and an empty id, are usage errors and reach no gateway.
func TestGatewayFlag(t *testing.T) {
	type call struct{ server, gateway string }
	var got []call
	enrollAgent = func(_ context.Context, env agent.Env, _, server, _ string) error {
		got = append(got, call{server, env.Gateway})
		return nil
	}
	t.Cleanup(func() { enrollAgent = agent.Enroll })
	config := filepath.Join(t.TempDir(), "config.json")
	for _, tc := range []struct {
		args   []string
		code   int
		want   call
		errOut string
	}{
		{[]string{"enroll", "CODE"}, 0, call{server: agent.DefaultServer}, ""},
		{[]string{"enroll", "CODE", "--server", "https://a.example"}, 0, call{server: "https://a.example"}, ""},
		{[]string{"enroll", "CODE", "--gateway", "frankfurt"}, 0, call{gateway: "frankfurt"}, ""},
		{[]string{"enroll", "CODE", "--gateway", "frankfurt", "--server", "https://a.example"}, 2, call{}, "one of --gateway and --server"},
		{[]string{"enroll", "CODE", "--gateway", "frankfurt", "--server", agent.DefaultServer}, 2, call{}, "one of --gateway and --server"},
		{[]string{"enroll", "CODE", "--gateway", ""}, 2, call{}, "--gateway takes"},
		{[]string{"run", "--gateway", "frankfurt"}, 2, call{}, "flag provided but not defined: -gateway"},
	} {
		got = nil
		var errOut bytes.Buffer
		code := run(context.Background(), append(tc.args, "--config", config), io.Discard, &errOut)
		if code != tc.code || !strings.Contains(errOut.String(), tc.errOut) || (code == 0) != (len(got) == 1) || (len(got) == 1 && got[0] != tc.want) {
			t.Errorf("%q: exit %d, agent got %+v\nstderr %q", tc.args, code, got, errOut.String())
		}
	}
}

// TestGatewaysCommand: gateways prints the report for a person, and with --json one JSON line on
// standard output.
func TestGatewaysCommand(t *testing.T) {
	listGateways = func(_ context.Context, env agent.Env) error {
		rep := &event.Gateways{Hub: agent.DefaultServer, Gateways: []event.Gateway{{ID: "frankfurt", Name: "Frankfurt"}}}
		if env.Events != nil {
			return env.Events.Write(rep)
		}
		_, err := io.WriteString(env.Out, rep.Text()+"\n")
		return err
	}
	t.Cleanup(func() { listGateways = agent.Gateways })
	var out, errOut bytes.Buffer
	if code := run(context.Background(), []string{"gateways"}, &out, &errOut); code != 0 || !strings.Contains(out.String(), "frankfurt\n") {
		t.Errorf("exit %d\nstdout %q\nstderr %q", code, out.String(), errOut.String())
	}
	out.Reset()
	if code := run(context.Background(), []string{"gateways", "--json"}, &out, &errOut); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, errOut.String())
	}
	if ls := jsonLines(t, out.String()); len(ls) != 1 || ls[0]["type"] != "gateways" {
		t.Errorf("lines %+v", ls)
	}
}
