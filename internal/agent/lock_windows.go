//go:build windows

package agent

import (
	"errors"
	"io"
	"io/fs"
	"os"

	"golang.org/x/sys/windows"
)

// lockOffset is where lockRun's one locked byte sits, far past the holder's line. A Windows lock
// also stops other handles reading the bytes it covers, so the line itself stays unlocked and a
// second run can read who holds the lock.
const lockOffset = 1 << 62

// lockRun takes an exclusive, non-blocking LockFileEx lock on path and holds it until release is
// called or the process ends, so one configuration is served by one process at a time. The file
// holds the holder's line (lockLine): when the lock is taken, lockRun returns errLocked and what
// that line says. It behaves as the flock in lock_unix.go does.
func lockRun(path, box, server string) (release func(), held lockHeld, err error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600) //nolint:gosec // G304: path is the lock beside the producer's own configuration file
	if err != nil {
		return nil, lockHeld{}, err
	}
	ol := &windows.Overlapped{Offset: uint32(lockOffset & 0xffffffff), OffsetHigh: uint32(lockOffset >> 32)}
	if err := windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY,
		0, 1, 0, ol); err != nil {
		defer func() { _ = f.Close() }()
		if errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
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
		_ = f.Close() // closing the handle releases the lock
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
	ol := &windows.Overlapped{Offset: uint32(lockOffset & 0xffffffff), OffsetHigh: uint32(lockOffset >> 32)}
	if err := windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY,
		0, 1, 0, ol); err == nil {
		return lockHeld{}, false, nil
	} else if !errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
		return lockHeld{}, false, err
	}
	b, err := io.ReadAll(io.LimitReader(f, maxLockLine))
	if err != nil {
		return lockHeld{}, true, err
	}
	return parseLock(string(b)), true, nil
}

// lockUpdate takes an exclusive blocking LockFileEx lock on path for the short read and save of the
// configuration beside it, and returns the call that releases it. It waits for another command's
// update to finish.
func lockUpdate(path string) (release func(), err error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600) //nolint:gosec // G304: path is the update lock beside the producer's own configuration file
	if err != nil {
		return nil, err
	}
	ol := &windows.Overlapped{Offset: uint32(lockOffset & 0xffffffff), OffsetHigh: uint32(lockOffset >> 32)}
	if err := windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK, 0, 1, 0, ol); err != nil {
		_ = f.Close()
		return nil, err
	}
	return func() { _ = f.Close() }, nil
}

// stopProcess ends pid on Windows.
func stopProcess(pid int) error {
	p, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	err = p.Kill()
	if errors.Is(err, os.ErrProcessDone) {
		return nil
	}
	return err
}
