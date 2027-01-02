package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/taodardev/btcpeek/internal/config"
	"github.com/taodardev/btcpeek/provider"
)

func TestFormatPrice(t *testing.T) {
	tests := []struct {
		name  string
		price float64
		want  string
	}{
		{"two decimals", 95420.5, "95420.50"},
		{"integer", 100, "100.00"},
		{"zero", 0, "0.00"},
		{"high precision", 0.00012345, "0.00012345"},
		{"tiny price", 0.00000000123, "0.00000000123"},
		{"negative", -1.2, "-1.20"},
		{"trims beyond two", 1.23456789, "1.23456789"},
		{"keeps two", 1.2, "1.20"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := formatPrice(tt.price); got != tt.want {
				t.Errorf("formatPrice(%v) = %q, want %q", tt.price, got, tt.want)
			}
		})
	}
}

func TestWriteQuote(t *testing.T) {
	quote := provider.Ticker{
		Symbol:    "BTCUSDT",
		Price:     95420.5,
		Timestamp: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		Provider:  "binance",
	}

	var raw bytes.Buffer
	if err := writeQuote(&raw, quote, false, true, false); err != nil {
		t.Fatalf("raw: %v", err)
	}
	if got, want := raw.String(), "95420.50\n"; got != want {
		t.Errorf("raw = %q, want %q", got, want)
	}

	var text bytes.Buffer
	if err := writeQuote(&text, quote, true, false, false); err != nil {
		t.Fatalf("text: %v", err)
	}
	if got, want := text.String(), "BTCUSDT: 95420.50 (binance) (cached)\n"; got != want {
		t.Errorf("text = %q, want %q", got, want)
	}

	var js bytes.Buffer
	if err := writeQuote(&js, quote, false, false, true); err != nil {
		t.Fatalf("json: %v", err)
	}
	line := strings.TrimSpace(js.String())
	if !strings.Contains(line, `"price":95420.50`) {
		t.Errorf("json price not formatted as 95420.50: %s", line)
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(line), &parsed); err != nil {
		t.Fatalf("invalid json %q: %v", line, err)
	}
	for _, key := range []string{"symbol", "price", "timestamp", "provider", "cached"} {
		if _, ok := parsed[key]; !ok {
			t.Errorf("missing json key %q", key)
		}
	}
}

func TestGlobalOutputFlags(t *testing.T) {
	tests := []struct {
		name string
		args []string
	}{
		{"after subcommand", []string{"now", "--raw", "--json"}},
		{"before subcommand", []string{"--raw", "--json", "now"}},
		{"mixed", []string{"--raw", "now", "--json"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out, errOut bytes.Buffer
			if got := run(tt.args, &out, &errOut); got != 2 {
				t.Errorf("exit = %d, want 2", got)
			}
			if !strings.Contains(errOut.String(), "cannot be used together") {
				t.Errorf("stderr = %q, want mutual exclusion message", errOut.String())
			}
			if out.Len() != 0 {
				t.Errorf("stdout = %q, want empty", out.String())
			}
		})
	}
}

func TestUnsupportedGlobalFlagsRejected(t *testing.T) {
	tests := []struct {
		name string
		args []string
	}{
		{"json warm", []string{"--json", "warm"}},
		{"raw serve", []string{"--raw", "serve"}},
		{"raw status", []string{"--raw", "status"}},
		{"raw probe", []string{"--raw", "probe"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out, errOut bytes.Buffer
			if got := run(tt.args, &out, &errOut); got != 2 {
				t.Errorf("exit = %d, want 2", got)
			}
			if out.Len() != 0 {
				t.Errorf("stdout = %q, want empty", out.String())
			}
			if errOut.Len() == 0 {
				t.Error("stderr empty, want error")
			}
		})
	}
}

func TestWarmFailed(t *testing.T) {
	cases := []struct {
		name                  string
		failed, stale, strict bool
		want                  bool
	}{
		{"success", false, false, false, false},
		{"stale lenient", false, true, false, false},
		{"stale strict", false, true, true, true},
		{"failed lenient", true, false, false, true},
		{"failed stale strict", true, true, true, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := warmFailed(tc.failed, tc.stale, tc.strict); got != tc.want {
				t.Errorf("warmFailed(%v,%v,%v) = %v, want %v", tc.failed, tc.stale, tc.strict, got, tc.want)
			}
		})
	}
}

func TestBuildProviders(t *testing.T) {
	cfg := &config.Config{Providers: []string{"binance", "bybit", "okx", "kraken", "coinbase", "bitstamp"}}
	providers, err := buildProviders(cfg)
	if err != nil {
		t.Fatalf("buildProviders: %v", err)
	}
	if len(providers) != 6 {
		t.Fatalf("len = %d, want 6", len(providers))
	}
	want := []string{"binance", "bybit", "okx", "kraken", "coinbase", "bitstamp"}
	for i, name := range want {
		if providers[i].Name() != name {
			t.Errorf("providers[%d].Name() = %q, want %q", i, providers[i].Name(), name)
		}
	}
}

func TestUnknownProviderGoesToStderr(t *testing.T) {
	cfgRoot := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfgRoot)
	t.Setenv("XDG_CACHE_HOME", t.TempDir())

	dir := filepath.Join(cfgRoot, "btcpeek")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(`{"providers":["nope"]}`), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	var out, errOut bytes.Buffer
	if got := run([]string{"now", "--raw"}, &out, &errOut); got != 1 {
		t.Errorf("exit = %d, want 1", got)
	}
	if out.Len() != 0 {
		t.Errorf("stdout = %q, want empty", out.String())
	}
	if !strings.Contains(errOut.String(), "unknown provider") {
		t.Errorf("stderr = %q, want unknown provider message", errOut.String())
	}
}

func TestRunUnknownCommand(t *testing.T) {
	var out, errOut bytes.Buffer
	if got := run([]string{"frobnicate"}, &out, &errOut); got != 2 {
		t.Errorf("exit = %d, want 2", got)
	}
	if out.Len() != 0 {
		t.Errorf("stdout = %q, want empty", out.String())
	}
	if !strings.Contains(errOut.String(), "unknown command") {
		t.Errorf("stderr = %q, want unknown command message", errOut.String())
	}
}

func TestRunStatusDaemonNotRunning(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())

	var out, errOut bytes.Buffer
	if got := run([]string{"status"}, &out, &errOut); got != 1 {
		t.Errorf("exit = %d, want 1", got)
	}
	if out.Len() != 0 {
		t.Errorf("stdout = %q, want empty", out.String())
	}
	if !strings.Contains(errOut.String(), "daemon is not running") {
		t.Errorf("stderr = %q, want daemon is not running message", errOut.String())
	}
}
