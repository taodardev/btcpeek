//go:build !windows

package daemon

import (
	"errors"
	"os"
	"syscall"
)

// acquireInstanceLock takes an exclusive, non-blocking advisory lock (flock)
// on path. On success it returns a release func that unlocks and closes the
// file. The kernel releases the lock automatically if the process exits
// without calling it, so a crashed daemon never leaves a stale lock.
// It returns errAlreadyRunning when another process holds the lock; any other
// flock failure is propagated (for example ENOLCK on filesystems that do not
// support locking).
func acquireInstanceLock(path string) (func() error, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
			return nil, errAlreadyRunning
		}
		return nil, err
	}
	return func() error {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		return f.Close()
	}, nil
}

// recoverStaleLock is a no-op on Unix: flock is released automatically when a
// process exits, so errAlreadyRunning always means a live daemon holds it.
func recoverStaleLock(path string) bool { return false }
