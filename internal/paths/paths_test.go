package paths

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDirectoryResolution(t *testing.T) {
	home := t.TempDir()
	appData := filepath.Join(t.TempDir(), "AppData")
	localAppData := filepath.Join(t.TempDir(), "LocalAppData")
	xdgConfig := filepath.Join(t.TempDir(), "xdg-config")
	xdgCache := filepath.Join(t.TempDir(), "xdg-cache")
	xdgData := filepath.Join(t.TempDir(), "xdg-data")

	tests := []struct {
		name    string
		goos    string
		env     map[string]string
		resolve func() (string, error)
		want    string
	}{
		{
			name:    "linux config default",
			goos:    "linux",
			env:     map[string]string{"XDG_CONFIG_HOME": ""},
			resolve: ConfigDir,
			want:    filepath.Join(home, ".config", "btcpeek"),
		},
		{
			name:    "linux config honors XDG_CONFIG_HOME",
			goos:    "linux",
			env:     map[string]string{"XDG_CONFIG_HOME": xdgConfig},
			resolve: ConfigDir,
			want:    filepath.Join(xdgConfig, "btcpeek"),
		},
		{
			name:    "linux cache default",
			goos:    "linux",
			env:     map[string]string{"XDG_CACHE_HOME": ""},
			resolve: CacheDir,
			want:    filepath.Join(home, ".cache", "btcpeek"),
		},
		{
			name:    "linux cache honors XDG_CACHE_HOME",
			goos:    "linux",
			env:     map[string]string{"XDG_CACHE_HOME": xdgCache},
			resolve: CacheDir,
			want:    filepath.Join(xdgCache, "btcpeek"),
		},
		{
			name:    "linux data default",
			goos:    "linux",
			env:     map[string]string{"XDG_DATA_HOME": ""},
			resolve: DataDir,
			want:    filepath.Join(home, ".local", "share", "btcpeek"),
		},
		{
			name:    "linux data honors XDG_DATA_HOME",
			goos:    "linux",
			env:     map[string]string{"XDG_DATA_HOME": xdgData},
			resolve: DataDir,
			want:    filepath.Join(xdgData, "btcpeek"),
		},
		{
			name:    "windows config default",
			goos:    "windows",
			env:     map[string]string{"XDG_CONFIG_HOME": "", "AppData": appData},
			resolve: ConfigDir,
			want:    filepath.Join(appData, "btcpeek"),
		},
		{
			name:    "windows cache default",
			goos:    "windows",
			env:     map[string]string{"XDG_CACHE_HOME": "", "LocalAppData": localAppData},
			resolve: CacheDir,
			want:    filepath.Join(localAppData, "btcpeek", "cache"),
		},
		{
			name:    "windows data default",
			goos:    "windows",
			env:     map[string]string{"XDG_DATA_HOME": "", "LocalAppData": localAppData},
			resolve: DataDir,
			want:    filepath.Join(localAppData, "btcpeek", "data"),
		},
		{
			name:    "windows honors XDG override",
			goos:    "windows",
			env:     map[string]string{"XDG_CACHE_HOME": xdgCache},
			resolve: CacheDir,
			want:    filepath.Join(xdgCache, "btcpeek"),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("HOME", home)
			// Reset every override first so each case is self-contained.
			t.Setenv("XDG_CONFIG_HOME", "")
			t.Setenv("XDG_CACHE_HOME", "")
			t.Setenv("XDG_DATA_HOME", "")
			t.Setenv("AppData", "")
			t.Setenv("LocalAppData", "")
			for k, v := range tt.env {
				t.Setenv(k, v)
			}
			old := goos
			goos = tt.goos
			t.Cleanup(func() { goos = old })

			got, err := tt.resolve()
			if err != nil {
				t.Fatalf("resolve: %v", err)
			}
			if got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestEnsureDirectories(t *testing.T) {
	base := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(base, "cfg"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(base, "cache"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(base, "data"))
	old := goos
	goos = "linux"
	t.Cleanup(func() { goos = old })

	tests := []struct {
		name   string
		ensure func() (string, error)
		want   string
	}{
		{"config", EnsureConfigDir, filepath.Join(base, "cfg", "btcpeek")},
		{"cache", EnsureCacheDir, filepath.Join(base, "cache", "btcpeek")},
		{"data", EnsureDataDir, filepath.Join(base, "data", "btcpeek")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir, err := tt.ensure()
			if err != nil {
				t.Fatalf("ensure: %v", err)
			}
			if dir != tt.want {
				t.Errorf("got %q, want %q", dir, tt.want)
			}
			info, err := os.Stat(dir)
			if err != nil {
				t.Fatalf("stat: %v", err)
			}
			if !info.IsDir() {
				t.Fatalf("%q is not a directory", dir)
			}
		})
	}
}
