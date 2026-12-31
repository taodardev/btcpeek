package local

import (
	"os"
	"path/filepath"
	"testing"
)

func saveGOOS(t *testing.T) {
	t.Helper()
	orig := goos
	t.Cleanup(func() { goos = orig })
}

func TestSocketAndTokenPaths(t *testing.T) {
	saveGOOS(t)
	goos = "linux"
	dir := t.TempDir()
	t.Setenv("XDG_RUNTIME_DIR", dir)

	sock, err := SocketPath()
	if err != nil {
		t.Fatalf("SocketPath: %v", err)
	}
	if want := filepath.Join(dir, "btcpeek", "btcpeek.sock"); sock != want {
		t.Errorf("SocketPath = %q, want %q", sock, want)
	}

	token, err := TokenFile()
	if err != nil {
		t.Fatalf("TokenFile: %v", err)
	}
	if want := filepath.Join(dir, "btcpeek", "btcpeek.token"); token != want {
		t.Errorf("TokenFile = %q, want %q", token, want)
	}
}

func TestEnsureDir(t *testing.T) {
	saveGOOS(t)
	goos = "linux"
	dir := t.TempDir()
	t.Setenv("XDG_RUNTIME_DIR", dir)

	got, err := EnsureDir()
	if err != nil {
		t.Fatalf("EnsureDir: %v", err)
	}
	if want := filepath.Join(dir, "btcpeek"); got != want {
		t.Errorf("EnsureDir = %q, want %q", got, want)
	}
	info, err := os.Stat(got)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if info.Mode().Perm() != 0o700 {
		t.Errorf("perm = %v, want 0700", info.Mode().Perm())
	}
}

func TestResolveUnix(t *testing.T) {
	saveGOOS(t)
	goos = "linux"
	dir := t.TempDir()
	t.Setenv("XDG_RUNTIME_DIR", dir)

	runtime := filepath.Join(dir, "btcpeek")
	if err := os.MkdirAll(runtime, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(runtime, "btcpeek.token"), []byte("secret\n"), 0o600); err != nil {
		t.Fatalf("write token: %v", err)
	}

	ep, err := Resolve()
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if ep.Network != "unix" {
		t.Errorf("Network = %q, want unix", ep.Network)
	}
	if want := filepath.Join(runtime, "btcpeek.sock"); ep.Address != want {
		t.Errorf("Address = %q, want %q", ep.Address, want)
	}
	if ep.Token != "secret" {
		t.Errorf("Token = %q, want secret", ep.Token)
	}
}

func TestResolveEmptyToken(t *testing.T) {
	saveGOOS(t)
	goos = "linux"
	dir := t.TempDir()
	t.Setenv("XDG_RUNTIME_DIR", dir)

	runtime := filepath.Join(dir, "btcpeek")
	if err := os.MkdirAll(runtime, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(runtime, "btcpeek.token"), []byte("  \n"), 0o600); err != nil {
		t.Fatalf("write token: %v", err)
	}

	if _, err := Resolve(); err == nil {
		t.Error("Resolve = nil error, want error for empty token")
	}
}

func TestResolveWindows(t *testing.T) {
	saveGOOS(t)
	goos = "windows"
	data := t.TempDir()
	t.Setenv("XDG_DATA_HOME", data)

	runtime := filepath.Join(data, "btcpeek")
	if err := os.MkdirAll(runtime, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	payload, err := MarshalEndpoint("tok", "127.0.0.1:1234")
	if err != nil {
		t.Fatalf("MarshalEndpoint: %v", err)
	}
	if err := os.WriteFile(filepath.Join(runtime, "btcpeek.endpoint"), payload, 0o600); err != nil {
		t.Fatalf("write endpoint: %v", err)
	}

	ep, err := Resolve()
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if ep.Network != "tcp" {
		t.Errorf("Network = %q, want tcp", ep.Network)
	}
	if ep.Address != "127.0.0.1:1234" {
		t.Errorf("Address = %q, want 127.0.0.1:1234", ep.Address)
	}
	if ep.Token != "tok" {
		t.Errorf("Token = %q, want tok", ep.Token)
	}
}

func TestResolveWindowsEmptyEndpoint(t *testing.T) {
	saveGOOS(t)
	goos = "windows"
	data := t.TempDir()
	t.Setenv("XDG_DATA_HOME", data)

	runtime := filepath.Join(data, "btcpeek")
	if err := os.MkdirAll(runtime, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	payload, err := MarshalEndpoint("", "127.0.0.1:1234")
	if err != nil {
		t.Fatalf("MarshalEndpoint: %v", err)
	}
	if err := os.WriteFile(filepath.Join(runtime, "btcpeek.endpoint"), payload, 0o600); err != nil {
		t.Fatalf("write endpoint: %v", err)
	}

	if _, err := Resolve(); err == nil {
		t.Error("Resolve = nil error, want error for empty endpoint token")
	}
}

func TestLockAndEndpointPaths(t *testing.T) {
	saveGOOS(t)
	dir := t.TempDir()

	goos = "linux"
	t.Setenv("XDG_RUNTIME_DIR", dir)
	lock, err := LockFile()
	if err != nil {
		t.Fatalf("LockFile: %v", err)
	}
	if want := filepath.Join(dir, "btcpeek", "btcpeek.lock"); lock != want {
		t.Errorf("LockFile = %q, want %q", lock, want)
	}

	goos = "windows"
	data := t.TempDir()
	t.Setenv("XDG_DATA_HOME", data)
	ep, err := EndpointFile()
	if err != nil {
		t.Fatalf("EndpointFile: %v", err)
	}
	if want := filepath.Join(data, "btcpeek", "btcpeek.endpoint"); ep != want {
		t.Errorf("EndpointFile = %q, want %q", ep, want)
	}
}

func TestIsWindows(t *testing.T) {
	saveGOOS(t)
	goos = "windows"
	if !IsWindows() {
		t.Error("IsWindows() = false, want true")
	}
	goos = "linux"
	if IsWindows() {
		t.Error("IsWindows() = true, want false")
	}
}
