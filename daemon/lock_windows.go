//go:build windows

package daemon

import (
	"errors"
	"io/fs"
	"os"
	"strconv"
	"strings"
)

// acquireInstanceLock creates path exclusively as the instance lock, writing
// the process ID inside. On success it returns a release func that closes and
// removes the file. It returns errAlreadyRunning when the file already exists
// (either a live daemon or a stale lock left by a crash, which the caller
// recovers from via recoverStaleLock).
func acquireInstanceLock(path string) (func() error, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		if errors.Is(err, fs.ErrExist) {
			return nil, errAlreadyRunning
		}
		return nil, err
	}
	if _, err := f.WriteString(strconv.Itoa(os.Getpid())); err != nil {
		f.Close()
		os.Remove(path)
		return nil, err
	}
	return func() error {
		f.Close()
		return os.Remove(path)
	}, nil
}

// recoverStaleLock reports whether the lock file at path was left behind by a
// crashed daemon and removes it when it was. The recorded owner PID is the
// primary liveness signal: a live PID means a running daemon, so the lock is
// kept. Removal is attempted only when the owner is dead or unreadable, and a
// failed removal (for example a sharing violation from a still-open handle) is
// treated as not recovered.
func recoverStaleLock(path string) bool {
	return recoverStaleLockWith(lockLiveness{
		readPID:  readLockPID,
		pidAlive: processAlive,
		remove:   os.Remove,
	}, path)
}

func readLockPID(path string) (int, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || pid <= 0 {
		return 0, false
	}
	return pid, true
}

func processAlive(pid int) bool {
	p, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	_ = p.Release()
	return true
}
