package agent

import (
	"bytes"
	"context"
	"reflect"
	"strings"
	"testing"
	"time"
	_ "time/tzdata" // the zones, on a computer that has none

	"github.com/past5/communitytokens.org/internal/agent/event"
)

const (
	nights     = "Mo-Fr 18:00-08:00"
	nightsText = "mo-fr 18:00-08:00" // as a person may type it
)

// deadEngine is an address on this computer where no engine listens.
const deadEngine = "http://127.0.0.1:9"

// atDenver sets env's clock and zone: Denver, at a time in the layout 2006-01-02 15:04.
func atDenver(t *testing.T, env *Env, at string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation("America/Denver")
	if err != nil {
		t.Fatal(err)
	}
	now, err := time.ParseInLocation("2006-01-02 15:04", at, loc)
	if err != nil {
		t.Fatal(err)
	}
	env.Now = func() time.Time { return now }
	env.Zone = func() (*time.Location, string) { return loc, "America/Denver" }
	return loc
}

// TestConfigureOnlineAlone (#229): --online and nothing else saves the hours and leaves everything
// else in the file as it was, with the engine off and no terminal to ask.
func TestConfigureOnlineAlone(t *testing.T) {
	env, out := newTestEnv(t, "")
	want := Config{Server: "https://communitytokens.org", Box: "sevslaptop", Token: "ctt_test",
		Models: []string{"qwen4:35b-a3b", "qwen2.5:0.5b"}, ShareAll: true, EngineBaseURL: deadEngine,
		AllowTools: true, AllowEndpoints: []string{"chat"}, VouchedOnly: true}
	if err := SaveConfig(env.ConfigPath, want); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ online, saved string }{{nightsText, nights}, {"24/7", ""}} {
		env.Online, env.OnlineSet = tc.online, true
		if err := Configure(t.Context(), env, ""); err != nil {
			t.Fatalf("configure --online %q: %v", tc.online, err)
		}
		want.Online = tc.saved
		if got := loadTestConfig(t, env); !reflect.DeepEqual(got, want) {
			t.Errorf("after --online %q: %+v\nwant %+v", tc.online, got, want)
		}
	}
	if raw := readRaw(t, env.ConfigPath); bytes.Contains(raw, []byte(`"online"`)) {
		t.Errorf("24/7 left the field in the file:\n%s", raw)
	}
	for _, line := range []string{"Sharing hours: " + nights + "\n", "Sharing hours: 24/7\n", "within 30 seconds. Restart one that started before version 0.1.39."} {
		if !strings.Contains(out.String(), line) {
			t.Errorf("output lacks %q:\n%s", line, out)
		}
	}
	if strings.Contains(out.String(), "ctt_test") {
		t.Error("configure printed the box token")
	}
}

// TestConfigureOnlineWithModel: with another setting configure reads the engine and saves both.
func TestConfigureOnlineWithModel(t *testing.T) {
	eng := newStubEngine(t)
	env, _ := newTestEnv(t, eng.srv.URL)
	saveTestConfig(t, env, "https://communitytokens.org", deadEngine, "qwen4:35b-a3b")
	env.Online, env.OnlineSet = nightsText, true
	if err := Configure(t.Context(), env, "qwen2.5:0.5b"); err != nil {
		t.Fatal(err)
	}
	if got := loadTestConfig(t, env); got.Online != nights || got.EngineBaseURL != eng.srv.URL || !reflect.DeepEqual(got.Models, []string{"qwen2.5:0.5b"}) {
		t.Errorf("config %+v", got)
	}
	// A control alone counts as a setting, and a configure without --online keeps the hours.
	env.OnlineSet, env.Online, env.VouchedOnly, env.VouchedOnlySet = false, "", true, true
	if err := Configure(t.Context(), env, "qwen2.5:0.5b"); err != nil {
		t.Fatal(err)
	}
	if got := loadTestConfig(t, env); got.Online != nights || !got.VouchedOnly {
		t.Errorf("without --online: config %+v", got)
	}
}

// TestEnrollKeepsHours: enroll --online saves the hours, and enrolling again without it keeps them,
// so a second run of the install command does not open the box in the daytime.
func TestEnrollKeepsHours(t *testing.T) {
	eng, gw := newStubEngine(t), newTestGateway(t)
	env, _ := newTestEnv(t, eng.srv.URL)
	for _, set := range []bool{true, false} {
		out := &syncBuf{}
		env.Out, env.OnlineSet, env.Online = out, set, ""
		if set {
			env.Online = nightsText
		}
		s := gw.start(t, "sevslaptop")
		errc := enrollAsync(env, s.Code, gw.srv.URL, "qwen4:35b-a3b")
		gw.confirmFromOutput(t, out, s)
		if err := wait(t, errc); err != nil {
			t.Fatalf("enroll: %v\n%s", err, out)
		}
		if got := loadTestConfig(t, env).Online; got != nights {
			t.Errorf("--online passed %v: saved %q, want %q", set, got, nights)
		}
	}
}

// TestRunOnlineSaved: run --online saves the hours and keeps the supervisor's token out of the file.
// A run without it leaves the file alone.
func TestRunOnlineSaved(t *testing.T) {
	eng, gw := newStubEngine(t), newFakeGateway(t)
	env, _ := newTestEnv(t, "")
	atDenver(t, &env, "2027-01-04 20:00")
	saveSupervisedConfig(t, env, gw.srv.URL, eng.srv.URL, "qwen4:35b-a3b")
	env.Token, env.Online, env.OnlineSet = "ctt_fromsupervisor", nightsText, true
	stop := startRun(t, env)
	gw.next(t)
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	saved := readRaw(t, env.ConfigPath)
	if got := loadTestConfig(t, env); got.Online != nights || got.Token != "" || !got.TokenFromSupervisor {
		t.Errorf("config %+v", got)
	}
	if bytes.Contains(saved, []byte("ctt_")) {
		t.Error("run saved the supervisor's token")
	}
	env.Online, env.OnlineSet = "", false
	stop = startRun(t, env)
	gw.next(t)
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	if after := readRaw(t, env.ConfigPath); !bytes.Equal(after, saved) {
		t.Errorf("a run without --online changed the file:\n%s", after)
	}
}

// TestRunOnlineBesideRunning: a run that meets an open run of the same box still saves the hours,
// which the open run then takes up.
func TestRunOnlineBesideRunning(t *testing.T) {
	const server = "https://frankfurt.example.org"
	env, _ := newTestEnv(t, "")
	saveSupervisedConfig(t, env, server, deadEngine, "qwen4:35b-a3b")
	holdLock(t, env.ConfigPath+".lock", "41 sevslaptop "+server+"\n")
	env.Token, env.Online, env.OnlineSet = "ctt_fromsupervisor", nightsText, true
	said, err := secondRun(t, env)
	if err != nil || !strings.Contains(said, "Sharing hours: "+nights+"\n") {
		t.Fatalf("got %v, output %q", err, said)
	}
	if got := loadTestConfig(t, env); got.Online != nights || got.Token != "" {
		t.Errorf("config %+v", got)
	}
}

// TestBadHours: hours that cannot be read stop each command before it changes the file, and saved
// ones stop run, which would otherwise share all day. --online replaces them.
func TestBadHours(t *testing.T) {
	env, _ := newTestEnv(t, "")
	saveTestConfig(t, env, "https://communitytokens.org", deadEngine, "qwen4:35b-a3b")
	before := readRaw(t, env.ConfigPath)
	env.Online, env.OnlineSet = "off", true
	for name, err := range map[string]error{
		"enroll":    Enroll(t.Context(), env, "CODE", "", ""),
		"configure": Configure(t.Context(), env, ""),
		"run":       Run(t.Context(), env),
	} {
		if event.Code(err) != event.CodeUsage || !strings.Contains(err.Error(), `"off"`) {
			t.Errorf("%s: %v (%s)", name, err, event.Code(err))
		}
	}
	if after := readRaw(t, env.ConfigPath); !bytes.Equal(after, before) {
		t.Errorf("the file changed:\n%s", after)
	}

	cfg := loadTestConfig(t, env)
	cfg.Online = "Mo-Fr evenings"
	if err := SaveConfig(env.ConfigPath, cfg); err != nil {
		t.Fatal(err)
	}
	env.Online, env.OnlineSet = "", false
	if err := Run(t.Context(), env); event.Code(err) != event.CodeConfigInvalid || !strings.Contains(err.Error(), "evenings") {
		t.Errorf("run with bad saved hours: %v (%s)", err, event.Code(err))
	}
	env.Online, env.OnlineSet = nightsText, true
	if err := Configure(t.Context(), env, ""); err != nil || loadTestConfig(t, env).Online != nights {
		t.Errorf("configure over bad saved hours: %v", err)
	}
}

// TestStatusShowsSchedule: 4 January 2027 is a Monday.
func TestStatusShowsSchedule(t *testing.T) {
	const once = "Mo-Sa 00:00-24:00; Su 00:00-02:00,03:00-24:00"
	for _, tc := range []struct{ name, online, at, want string }{
		{"paused", nights, "2027-01-04 12:00", "Schedule: " + nights + " (America/Denver)\nHours: paused by schedule; serving again Mon 18:00\n"},
		{"serving", nights, "2027-01-04 19:00", "Schedule: " + nights + " (America/Denver)\nHours: serving by schedule; pausing Tue 08:00\n"},
		{"a week or more away", once, "2027-03-07 04:00", "Hours: serving by schedule; pausing Sun 21 Mar 02:00\n"},
		{"no gap", "00:00-24:00", "2027-01-04 12:00", "Hours: serving by schedule\n"},
		{"unreadable", "Mo-Fr evenings", "2027-01-04 12:00", `Schedule: cannot read "Mo-Fr evenings"`},
		{"none", "", "2027-01-04 12:00", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env, out := newTestEnv(t, "")
			atDenver(t, &env, tc.at)
			if err := SaveConfig(env.ConfigPath, Config{Server: deadEngine, Box: "sevslaptop", Token: "ctt_test",
				EngineBaseURL: deadEngine, Online: tc.online}); err != nil {
				t.Fatal(err)
			}
			if err := Status(context.Background(), env); err != nil {
				t.Fatal(err)
			}
			if tc.want == "" && (strings.Contains(out.String(), "Schedule:") || strings.Contains(out.String(), "Hours:")) || !strings.Contains(out.String(), tc.want) {
				t.Errorf("want %q in:\n%s", tc.want, out)
			}
		})
	}
}
