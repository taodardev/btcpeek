// Package paths resolves the application's XDG-compliant configuration,
// cache, and data directories on Linux and Windows.
package paths

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
)

// goos is a variable so tests can exercise the Windows layout on any host.
var goos = runtime.GOOS

// ConfigDir returns the directory holding user configuration.
// XDG_CONFIG_HOME takes precedence on every platform.
func ConfigDir() (string, error) {
	if base := os.Getenv("XDG_CONFIG_HOME"); base != "" {
		return filepath.Join(base, "btcpeek"), nil
	}
	if goos == "windows" {
		base := os.Getenv("AppData")
		if base == "" {
			return "", fmt.Errorf("paths: AppData environment variable is not set")
		}
		return filepath.Join(base, "btcpeek"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("paths: resolve home directory: %w", err)
	}
	return filepath.Join(home, ".config", "btcpeek"), nil
}

// CacheDir returns the directory holding volatile cached data.
// XDG_CACHE_HOME takes precedence on every platform.
func CacheDir() (string, error) {
	if base := os.Getenv("XDG_CACHE_HOME"); base != "" {
		return filepath.Join(base, "btcpeek"), nil
	}
	if goos == "windows" {
		return windowsLocalDir("cache")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("paths: resolve home directory: %w", err)
	}
	return filepath.Join(home, ".cache", "btcpeek"), nil
}

// DataDir returns the directory holding persistent application data.
// XDG_DATA_HOME takes precedence on every platform.
func DataDir() (string, error) {
	if base := os.Getenv("XDG_DATA_HOME"); base != "" {
		return filepath.Join(base, "btcpeek"), nil
	}
	if goos == "windows" {
		return windowsLocalDir("data")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("paths: resolve home directory: %w", err)
	}
	return filepath.Join(home, ".local", "share", "btcpeek"), nil
}

func windowsLocalDir(sub string) (string, error) {
	base := os.Getenv("LocalAppData")
	if base == "" {
		return "", fmt.Errorf("paths: LocalAppData environment variable is not set")
	}
	return filepath.Join(base, "btcpeek", sub), nil
}

// EnsureConfigDir creates the configuration directory if needed and returns it.
func EnsureConfigDir() (string, error) { return ensure(ConfigDir) }

// EnsureCacheDir creates the cache directory if needed and returns it.
func EnsureCacheDir() (string, error) { return ensure(CacheDir) }

// EnsureDataDir creates the data directory if needed and returns it.
func EnsureDataDir() (string, error) { return ensure(DataDir) }

func ensure(resolve func() (string, error)) (string, error) {
	dir, err := resolve()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("paths: create directory %q: %w", dir, err)
	}
	return dir, nil
}
