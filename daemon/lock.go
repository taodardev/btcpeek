package daemon

import "errors"

// errAlreadyRunning reports that another btcpeek daemon holds the instance
// lock, so this process must not start a second instance.
var errAlreadyRunning = errors.New("daemon: another instance is already running")

// lockLiveness probes the state of an existing instance lock. It is injected
// into recoverStaleLockWith so the recovery decision is testable on every
// platform.
type lockLiveness struct {
	readPID  func(path string) (int, bool)
	pidAlive func(pid int) bool
	remove   func(path string) error
}

// recoverStaleLockWith reports whether the instance lock at path is stale and
// removes it when it is. A lock is stale when its recorded owner PID is no
// longer alive. When the owner is alive, or removal fails, it returns false so
// the caller surfaces "already running" instead of starting a second instance.
func recoverStaleLockWith(l lockLiveness, path string) bool {
	if pid, ok := l.readPID(path); ok && l.pidAlive(pid) {
		return false
	}
	return l.remove(path) == nil
}
