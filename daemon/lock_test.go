package daemon

import (
	"errors"
	"os"
	"testing"
)

func TestRecoverStaleLockWith(t *testing.T) {
	cases := []struct {
		name        string
		readPID     func(string) (int, bool)
		pidAlive    func(int) bool
		removeErr   error
		want        bool
		removeCalls int
	}{
		{
			name:        "live owner",
			readPID:     func(string) (int, bool) { return 42, true },
			pidAlive:    func(int) bool { return true },
			removeErr:   nil,
			want:        false,
			removeCalls: 0,
		},
		{
			name:        "dead owner removed",
			readPID:     func(string) (int, bool) { return 42, true },
			pidAlive:    func(int) bool { return false },
			removeErr:   nil,
			want:        true,
			removeCalls: 1,
		},
		{
			name:        "removal fails",
			readPID:     func(string) (int, bool) { return 42, true },
			pidAlive:    func(int) bool { return false },
			removeErr:   os.ErrPermission,
			want:        false,
			removeCalls: 1,
		},
		{
			name:        "unreadable pid removed",
			readPID:     func(string) (int, bool) { return 0, false },
			pidAlive:    func(int) bool { return false },
			removeErr:   nil,
			want:        true,
			removeCalls: 1,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			l := lockLiveness{
				readPID:  tc.readPID,
				pidAlive: tc.pidAlive,
				remove: func(path string) error {
					calls++
					return tc.removeErr
				},
			}
			if got := recoverStaleLockWith(l, "btcpeek.lock"); got != tc.want {
				t.Errorf("recoverStaleLockWith = %v, want %v", got, tc.want)
			}
			if calls != tc.removeCalls {
				t.Errorf("remove calls = %d, want %d", calls, tc.removeCalls)
			}
		})
	}
}

func TestAcquireInstanceLockPropagatesNonContentionError(t *testing.T) {
	// A directory path cannot be locked: OpenFile fails, and the error must not
	// be reported as errAlreadyRunning.
	dir := t.TempDir()
	release, err := acquireInstanceLock(dir)
	if err == nil {
		if release != nil {
			release()
		}
		t.Fatal("acquireInstanceLock = nil error on a directory, want error")
	}
	if errors.Is(err, errAlreadyRunning) {
		t.Fatalf("acquireInstanceLock returned errAlreadyRunning for a directory")
	}
}
