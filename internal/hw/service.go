package hw

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// The producer's user service, as launchd or systemd runs it. These commands live here because this
// package is the only one that runs any (.golangci.yml).

const (
	serviceAskWait   = 10 * time.Second
	serviceStartWait = 2 * time.Minute // systemd answers a restart once the old process has ended
)

// ServiceState is what launchd or systemd says of a user service. Up means that it runs, or that its
// manager is about to start it again after a failure. PID is its process, 0 between two runs.
type ServiceState struct {
	Up  bool
	PID int
}

var (
	launchdPID    = regexp.MustCompile(`(?m)^\s*pid = (\d+)\s*$`)
	launchdFailed = regexp.MustCompile(`(?m)^\s*(last exit code = [1-9]|last terminating signal = )`)
)

// launchctlNoService is launchctl print's exit code for a service that is not loaded.
const launchctlNoService = 113

// UserService asks for the state of the user service called name. One that is stopped or not
// installed is the zero state. An error means that its manager could not be asked, so the service
// may well be running.
func UserService(ctx context.Context, name string) (ServiceState, error) {
	return userService(ctx, runtime.GOOS, os.Getuid(), name)
}

func userService(ctx context.Context, goos string, uid int, name string) (ServiceState, error) {
	ctx, cancel := context.WithTimeout(ctx, serviceAskWait)
	defer cancel()
	switch goos {
	case "darwin":
		cmd := exec.CommandContext(ctx, "launchctl", "print", launchdTarget(uid, name)) //nolint:gosec // G204: the agent's own service name
		out, err := cmd.CombinedOutput()
		if err != nil {
			if cmd.ProcessState != nil && cmd.ProcessState.ExitCode() == launchctlNoService {
				return ServiceState{}, nil
			}
			return ServiceState{}, commandError(cmd, out, err)
		}
		if m := launchdPID.FindSubmatch(out); m != nil {
			pid, err := strconv.Atoi(string(m[1]))
			return ServiceState{Up: err == nil, PID: pid}, err
		}
		return ServiceState{Up: launchdFailed.Match(out)}, nil // a failed run is started again (KeepAlive)
	case "linux":
		cmd := exec.CommandContext(ctx, "systemctl", "--user", "show", "--property=ActiveState,MainPID", name) //nolint:gosec // G204: the agent's own service name
		out, err := cmd.CombinedOutput()
		if err != nil {
			return ServiceState{}, commandError(cmd, out, err)
		}
		var st ServiceState
		for line := range strings.Lines(string(out)) {
			key, value, _ := strings.Cut(strings.TrimSpace(line), "=")
			switch key {
			case "ActiveState": // activating covers the wait before a restart
				st.Up = value == "active" || value == "activating" || value == "reloading"
			case "MainPID":
				if st.PID, err = strconv.Atoi(value); err != nil {
					return ServiceState{}, fmt.Errorf("systemctl shows MainPID %q", value)
				}
			}
		}
		return st, nil
	default:
		return ServiceState{}, nil
	}
}

// StartUserService starts the user service called name, or restarts it when it still runs.
func StartUserService(ctx context.Context, name string) error {
	return startUserService(ctx, runtime.GOOS, os.Getuid(), name)
}

func startUserService(ctx context.Context, goos string, uid int, name string) error {
	ctx, cancel := context.WithTimeout(ctx, serviceStartWait)
	defer cancel()
	var cmd *exec.Cmd
	switch goos {
	case "darwin":
		cmd = exec.CommandContext(ctx, "launchctl", "kickstart", "-k", launchdTarget(uid, name)) //nolint:gosec // G204: the agent's own service name
	case "linux":
		cmd = exec.CommandContext(ctx, "systemctl", "--user", "restart", name) //nolint:gosec // G204: the agent's own service name
	default:
		return errors.New("ct-agent has a user service on macOS and Linux only")
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		return commandError(cmd, out, err)
	}
	return nil
}

// commandError is err with what the command said.
func commandError(cmd *exec.Cmd, out []byte, err error) error {
	if said := strings.TrimSpace(string(out)); said != "" {
		return fmt.Errorf("%s: %w: %s", cmd.Args[0], err, said)
	}
	return fmt.Errorf("%s: %w", cmd.Args[0], err)
}

func launchdTarget(uid int, name string) string { return fmt.Sprintf("gui/%d/%s", uid, name) }
