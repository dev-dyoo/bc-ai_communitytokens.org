package agent

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestConfigureKeepsChangesSavedWhileItWaits: configure reads config.json before it looks at the
// engine. A save that lands while it waits, from enroll or configure --online, changes the token,
// hours or controls. Configure's own save keeps those changes and sets only the fields it owns.
func TestConfigureKeepsChangesSavedWhileItWaits(t *testing.T) {
	eng := newCloudOllama(t, []string{"qwen4:35b-a3b"}, nil)
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	eng.show = func() {
		once.Do(func() {
			close(entered)
			<-release
		})
	}
	env, _ := newTestEnv(t, eng.srv.URL)
	saveTestConfig(t, env, "https://communitytokens.org", eng.srv.URL, "qwen4:35b-a3b")

	done := make(chan error, 1)
	go func() { done <- Configure(context.Background(), env, "qwen4:35b-a3b") }()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("configure did not reach the engine")
	}

	latest := loadTestConfig(t, env)
	latest.Token = "ctt_new"
	latest.Online = nights
	latest.VouchedOnly = true
	if err := SaveConfig(env.ConfigPath, latest); err != nil {
		t.Fatal(err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}

	got := loadTestConfig(t, env)
	if got.Token != "ctt_new" {
		t.Errorf("token %q, want the one saved while configure waited", got.Token)
	}
	if got.Online != nights {
		t.Errorf("online %q, want %q", got.Online, nights)
	}
	if !got.VouchedOnly {
		t.Error("vouched_only was lost")
	}
	if got.EngineBaseURL != eng.srv.URL || !reflect.DeepEqual(got.Models, []string{"qwen4:35b-a3b"}) {
		t.Errorf("configure's own changes missing: %+v", got)
	}
}

// TestEnrollKeepsChangesSavedWhileItWaits: enroll reads config.json before it redeems the code and
// waits for Confirm. A save that lands while it waits changes the hours and controls. The
// enrollment saves its box, token and models and keeps those changes.
func TestEnrollKeepsChangesSavedWhileItWaits(t *testing.T) {
	eng := newStubEngine(t)
	var polls atomic.Int32
	polled := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	releasePoll := func() { releaseOnce.Do(func() { close(release) }) }
	defer releasePoll()
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/enroll/redeem":
			_, _ = io.WriteString(w, `{"redeem_secret":"sec","confirm_code":"123456"}`)
		case "/api/enroll/token":
			if polls.Add(1) == 1 {
				close(polled)
				w.WriteHeader(http.StatusAccepted)
				return
			}
			<-release
			_, _ = io.WriteString(w, `{"box":"sevslaptop","token":"ctt_new"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(gw.Close)
	env, _ := newTestEnv(t, eng.srv.URL)
	saveTestConfig(t, env, gw.URL, eng.srv.URL, "qwen4:35b-a3b")

	errc := enrollAsync(env, "CODE123", gw.URL, "qwen4:35b-a3b")
	select {
	case <-polled:
	case <-time.After(5 * time.Second):
		t.Fatal("enroll did not wait for Confirm")
	}

	latest := loadTestConfig(t, env)
	latest.Online = nights
	latest.VouchedOnly = true
	if err := SaveConfig(env.ConfigPath, latest); err != nil {
		t.Fatal(err)
	}
	releasePoll()
	if err := wait(t, errc); err != nil {
		t.Fatal(err)
	}

	got := loadTestConfig(t, env)
	if got.Token != "ctt_new" || got.Box != "sevslaptop" {
		t.Errorf("box %q token %q, want the new enrollment", got.Box, got.Token)
	}
	if got.Online != nights {
		t.Errorf("online %q, want %q", got.Online, nights)
	}
	if !got.VouchedOnly {
		t.Error("vouched_only was lost")
	}
}

// TestRunOnlineKeepsChangesSavedWhileItWaits: run --online reads config.json before it takes the
// update lock. A save that lands while it waits changes the controls. Its save sets only the hours
// and keeps those controls.
func TestRunOnlineKeepsChangesSavedWhileItWaits(t *testing.T) {
	eng, gw := newStubEngine(t), newFakeGateway(t)
	env, _ := newTestEnv(t, "")
	saveSupervisedConfig(t, env, gw.srv.URL, eng.srv.URL, "qwen4:35b-a3b")
	env.Token, env.Online, env.OnlineSet = "ctt_fromsupervisor", nightsText, true

	release, err := lockUpdate(env.ConfigPath + ".update.lock")
	if err != nil {
		t.Fatal(err)
	}
	stop := startRun(t, env)
	waited, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	<-waited.Done()
	if got := loadTestConfig(t, env); got.Online != "" {
		t.Error("run saved while the update lock was held")
	}
	latest := loadTestConfig(t, env)
	latest.VouchedOnly = true
	latest.AllowTools = true
	if err := SaveConfig(env.ConfigPath, latest); err != nil {
		t.Fatal(err)
	}
	release()

	gw.next(t)
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	got := loadTestConfig(t, env)
	if got.Online != nights {
		t.Errorf("online %q, want %q", got.Online, nights)
	}
	if !got.VouchedOnly || !got.AllowTools {
		t.Errorf("controls lost: vouched_only %v allow_tools %v", got.VouchedOnly, got.AllowTools)
	}
	if got.Token != "" || !got.TokenFromSupervisor {
		t.Errorf("run saved the supervisor's token: %+v", got)
	}
}

// TestUpdateConfigWaitsForLock: a second update reads only after the first releases the lock, so
// both changes are saved.
func TestUpdateConfigWaitsForLock(t *testing.T) {
	env, _ := newTestEnv(t, "")
	saveTestConfig(t, env, "https://communitytokens.org", deadEngine, "qwen4:35b-a3b")
	held, entered := make(chan struct{}), make(chan struct{})
	first := make(chan error, 1)
	go func() {
		first <- updateConfig(env.ConfigPath, false, func(c *Config) error {
			c.AllowTools = true
			close(entered)
			<-held
			return nil
		})
	}()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("first update did not take the lock")
	}
	second := make(chan error, 1)
	go func() {
		second <- updateConfig(env.ConfigPath, false, func(c *Config) error {
			c.Online = nights
			if !c.AllowTools {
				return errors.New("first update missing")
			}
			return nil
		})
	}()
	select {
	case err := <-second:
		close(held)
		t.Fatalf("second update finished before the first released the lock: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	close(held)
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	if err := <-second; err != nil {
		t.Fatal(err)
	}
	got := loadTestConfig(t, env)
	if !got.AllowTools || got.Online != nights {
		t.Errorf("config lost one update: %+v", got)
	}
}

// TestUpdateConfigMissingDoesNotCreateFolder: a command that cannot create a configuration leaves
// no folder or lock beside the missing path.
func TestUpdateConfigMissingDoesNotCreateFolder(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "missing")
	if err := updateConfig(filepath.Join(dir, "config.json"), false, func(*Config) error {
		t.Error("change ran without a configuration")
		return nil
	}); !errors.Is(err, ErrNotEnrolled) {
		t.Fatalf("updateConfig missing = %v, want ErrNotEnrolled", err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("updateConfig made %s: %v", dir, err)
	}
}

// TestUpdateConfigCreatesFolder: the first enrollment writes config.json in a folder that does not
// exist yet.
func TestUpdateConfigCreatesFolder(t *testing.T) {
	env, _ := newTestEnv(t, "")
	if err := updateConfig(env.ConfigPath, true, func(c *Config) error {
		c.Server, c.Box, c.Token = "https://communitytokens.org", "sevslaptop", "ctt_test"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if got := loadTestConfig(t, env); got.Box != "sevslaptop" {
		t.Errorf("config %+v", got)
	}
}
