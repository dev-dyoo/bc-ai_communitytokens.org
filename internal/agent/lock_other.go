//go:build !darwin && !linux && !windows

package agent

import "errors"

// lockRun takes no lock where neither flock nor LockFileEx is used; ct-agent ships for macOS, Linux
// and Windows.
func lockRun(string, string, string) (func(), lockHeld, error) { return func() {}, lockHeld{}, nil }

// lockUpdate takes no lock where neither flock nor LockFileEx is used.
func lockUpdate(string) (func(), error) { return func() {}, nil }

func lockHolder(string) (lockHeld, bool, error) {
	return lockHeld{}, false, errors.New("lock inspection is unsupported on this operating system")
}

func stopProcess(int) error {
	return errors.New("stopping a running agent is unsupported on this operating system")
}
