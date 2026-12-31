package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLoadDefaultsWhenMissing(t *testing.T) {
	cfg, err := Load(filepath.Join(t.TempDir(), "missing.json"))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.DefaultSymbol != DefaultSymbol {
		t.Errorf("DefaultSymbol = %q, want %q", cfg.DefaultSymbol, DefaultSymbol)
	}
	if len(cfg.Providers) != 1 || cfg.Providers[0] != "binance" {
		t.Errorf("Providers = %v, want [binance]", cfg.Providers)
	}
	if cfg.CacheTTL != DefaultCacheTTL {
		t.Errorf("CacheTTL = %v, want %v", cfg.CacheTTL, DefaultCacheTTL)
	}
}

func TestWatchSymbols(t *testing.T) {
	cfg := Defaults()
	if got := cfg.WarmSymbols(); len(got) != 1 || got[0] != DefaultSymbol {
		t.Errorf("WarmSymbols() = %v, want [%s]", got, DefaultSymbol)
	}

	path := filepath.Join(t.TempDir(), FileName)
	content := `{"watch_symbols":[" btcusdt ","ethusdt","BTCUSDT",""]}`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	loaded, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	got := loaded.WarmSymbols()
	want := []string{"BTCUSDT", "ETHUSDT"}
	if len(got) != len(want) {
		t.Fatalf("WarmSymbols() = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("WarmSymbols()[%d] = %q, want %q", i, got[i], want[i])
		}
	}
}

func TestLoadOverrides(t *testing.T) {
	tests := []struct {
		name          string
		content       string
		wantSymbol    string
		wantProviders []string
		wantTTL       time.Duration
		wantErr       bool
	}{
		{
			name:          "override all",
			content:       `{"default_symbol":"ETHUSDT","providers":["binance","kraken"],"cache_ttl":"1m"}`,
			wantSymbol:    "ETHUSDT",
			wantProviders: []string{"binance", "kraken"},
			wantTTL:       time.Minute,
		},
		{
			name:          "partial keeps defaults",
			content:       `{"default_symbol":"ETHUSDT"}`,
			wantSymbol:    "ETHUSDT",
			wantProviders: []string{"binance"},
			wantTTL:       DefaultCacheTTL,
		},
		{
			name:          "symbol normalized",
			content:       `{"default_symbol":" ethusdt "}`,
			wantSymbol:    "ETHUSDT",
			wantProviders: []string{"binance"},
			wantTTL:       DefaultCacheTTL,
		},
		{
			name:    "invalid ttl",
			content: `{"cache_ttl":"nope"}`,
			wantErr: true,
		},
		{
			name:    "negative ttl",
			content: `{"cache_ttl":"-5s"}`,
			wantErr: true,
		},
		{
			name:    "invalid json",
			content: `{`,
			wantErr: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), FileName)
			if err := os.WriteFile(path, []byte(tt.content), 0o600); err != nil {
				t.Fatalf("write config: %v", err)
			}
			cfg, err := Load(path)
			if tt.wantErr {
				if err == nil {
					t.Fatal("expected error, got nil")
				}
				return
			}
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			if cfg.DefaultSymbol != tt.wantSymbol {
				t.Errorf("DefaultSymbol = %q, want %q", cfg.DefaultSymbol, tt.wantSymbol)
			}
			if len(cfg.Providers) != len(tt.wantProviders) {
				t.Errorf("Providers = %v, want %v", cfg.Providers, tt.wantProviders)
			} else {
				for i := range cfg.Providers {
					if cfg.Providers[i] != tt.wantProviders[i] {
						t.Errorf("Providers[%d] = %q, want %q", i, cfg.Providers[i], tt.wantProviders[i])
					}
				}
			}
			if cfg.CacheTTL != tt.wantTTL {
				t.Errorf("CacheTTL = %v, want %v", cfg.CacheTTL, tt.wantTTL)
			}
		})
	}
}
