//go:build darwin || linux

package agent

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"syscall"
)

// lockRun takes an exclusive, non-blocking flock on path and holds it until release is called or
// the process ends, so one configuration is served by one process at a time. The file holds the
// holder's line (lockLine): when the lock is taken, lockRun returns errLocked and what that line
// says. Release empties the file first, so a line left there is not taken for the next holder's.
func lockRun(path, box, server string) (release func(), held lockHeld, err error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600) //nolint:gosec // G304: path is the lock beside the producer's own configuration file
	if err != nil {
		return nil, lockHeld{}, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		defer func() { _ = f.Close() }()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			b, _ := io.ReadAll(io.LimitReader(f, maxLockLine))
			return nil, parseLock(string(b)), errLocked
		}
		return nil, lockHeld{}, err
	}
	if f.Truncate(0) == nil {
		_, _ = f.WriteAt([]byte(lockLine(os.Getpid(), box, server)), 0)
	}
	return func() {
		_ = f.Truncate(0)
		_ = f.Close()
	}, lockHeld{}, nil
}

// lockHolder checks whether another process currently holds the run lock at path and returns what its
// line says. A missing or unlocked file reports running=false.
func lockHolder(path string) (held lockHeld, running bool, err error) {
	f, err := os.OpenFile(path, os.O_RDWR, 0) //nolint:gosec // G304: path is the lock beside the producer's own configuration file
	if errors.Is(err, fs.ErrNotExist) {
		return lockHeld{}, false, nil
	}
	if err != nil {
		return lockHeld{}, false, err
	}
	defer func() { _ = f.Close() }()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err == nil {
		return lockHeld{}, false, nil
	} else if !errors.Is(err, syscall.EWOULDBLOCK) {
		return lockHeld{}, false, err
	}
	b, err := io.ReadAll(io.LimitReader(f, maxLockLine))
	if err != nil {
		return lockHeld{}, true, err
	}
	return parseLock(string(b)), true, nil
}

// lockUpdate takes an exclusive blocking flock on path for the short read and save of the
// configuration beside it, and returns the call that releases it. It waits for another command's
// update to finish.
func lockUpdate(path string) (release func(), err error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600) //nolint:gosec // G304: path is the update lock beside the producer's own configuration file
	if err != nil {
		return nil, err
	}
	for {
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX)
		if !errors.Is(err, syscall.EINTR) {
			break
		}
	}
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	return func() { _ = f.Close() }, nil
}

// stopProcess sends SIGTERM to pid so ct-agent run drains and exits cleanly.
func stopProcess(pid int) error {
	p, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	err = p.Signal(syscall.SIGTERM)
	if errors.Is(err, os.ErrProcessDone) || errors.Is(err, syscall.ESRCH) {
		return nil
	}
	return err
}
