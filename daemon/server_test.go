package daemon

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/taodardev/btcpeek/internal/local"
)

func TestAcquireInstanceLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "btcpeek.lock")
	release, err := acquireInstanceLock(path)
	if err != nil {
		t.Fatalf("first acquire: %v", err)
	}
	if _, err := acquireInstanceLock(path); !errors.Is(err, errAlreadyRunning) {
		t.Errorf("second acquire = %v, want errAlreadyRunning", err)
	}
	if err := release(); err != nil {
		t.Fatalf("release: %v", err)
	}
	release2, err := acquireInstanceLock(path)
	if err != nil {
		t.Fatalf("reacquire after release: %v", err)
	}
	if err := release2(); err != nil {
		t.Fatalf("release2: %v", err)
	}
}

func TestListenUnixAlreadyRunning(t *testing.T) {
	if local.IsWindows() {
		t.Skip("unix socket test")
	}
	dir := t.TempDir()
	t.Setenv("XDG_RUNTIME_DIR", dir)
	runtimeDir := filepath.Join(dir, "btcpeek")
	if err := os.MkdirAll(runtimeDir, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	// Hold the instance lock to simulate a running daemon.
	release, err := acquireInstanceLock(filepath.Join(runtimeDir, "btcpeek.lock"))
	if err != nil {
		t.Fatalf("acquire lock: %v", err)
	}
	defer release()

	_, _, err = listen("tok")
	if err == nil || !strings.Contains(err.Error(), "already running") {
		t.Errorf("err = %v, want already running", err)
	}
}

func TestListenUnixStaleSocket(t *testing.T) {
	if local.IsWindows() {
		t.Skip("unix socket test")
	}
	dir := t.TempDir()
	t.Setenv("XDG_RUNTIME_DIR", dir)
	runtimeDir := filepath.Join(dir, "btcpeek")
	if err := os.MkdirAll(runtimeDir, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	sock := filepath.Join(runtimeDir, "btcpeek.sock")

	// A leftover file at the socket path simulates a crashed daemon's stale
	// socket; listen must remove it and bind.
	if err := os.WriteFile(sock, nil, 0o600); err != nil {
		t.Fatalf("write stale: %v", err)
	}

	got, cleanup, err := listen("tok")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer cleanup()
	defer got.Close()

	if _, err := os.Stat(filepath.Join(runtimeDir, "btcpeek.token")); err != nil {
		t.Errorf("token file missing after listen: %v", err)
	}
}

func TestRemoveIfSame(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "f")
	if err := os.WriteFile(path, []byte("a"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	orig, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}

	// Replace the file with a new inode (simulates a newer daemon's metadata).
	// Create the replacement while the original still exists so the two inodes
	// are guaranteed to differ; on filesystems that reuse freed inode numbers
	// immediately (e.g. tmpfs), removing and rewriting in place can silently
	// reuse the same inode and make os.SameFile report them equal.
	replacement := filepath.Join(dir, "replacement")
	if err := os.WriteFile(replacement, []byte("b"), 0o600); err != nil {
		t.Fatalf("write replacement: %v", err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if err := os.Rename(replacement, path); err != nil {
		t.Fatalf("rename: %v", err)
	}

	removeIfSame(path, orig) // orig refers to the replaced file; keep path.
	if _, err := os.Stat(path); err != nil {
		t.Errorf("replacement removed, want kept: %v", err)
	}

	cur, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	removeIfSame(path, cur)
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("file still present after removeIfSame with matching info")
	}
}
