// Package config loads user settings with built-in defaults.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"time"

	"github.com/taodardev/btcpeek/provider"
)

const (
	// DefaultSymbol is the trading pair used when none is configured.
	DefaultSymbol = "BTCUSDT"
	// DefaultCacheTTL is the cache lifetime used when none is configured.
	DefaultCacheTTL = 30 * time.Second
	// FileName is the configuration file name inside the config directory.
	FileName = "config.json"
)

// Config holds the resolved user settings.
type Config struct {
	DefaultSymbol string
	WatchSymbols  []string
	Providers     []string
	CacheTTL      time.Duration
}

// fileConfig mirrors the on-disk JSON with presence-aware fields so that
// omitted values keep their defaults.
type fileConfig struct {
	DefaultSymbol *string  `json:"default_symbol"`
	WatchSymbols  []string `json:"watch_symbols"`
	Providers     []string `json:"providers"`
	CacheTTL      *string  `json:"cache_ttl"`
}

// Defaults returns the built-in configuration.
func Defaults() *Config {
	return &Config{
		DefaultSymbol: DefaultSymbol,
		Providers:     []string{"binance"},
		CacheTTL:      DefaultCacheTTL,
	}
}

// Load reads the configuration from path. If the file does not exist the
// built-in defaults are returned unchanged.
func Load(path string) (*Config, error) {
	cfg := Defaults()
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return cfg, nil
		}
		return nil, fmt.Errorf("config: read %q: %w", path, err)
	}

	var fc fileConfig
	if err := json.Unmarshal(data, &fc); err != nil {
		return nil, fmt.Errorf("config: parse %q: %w", path, err)
	}
	if fc.DefaultSymbol != nil {
		if symbol := provider.NormalizeSymbol(*fc.DefaultSymbol); symbol != "" {
			cfg.DefaultSymbol = symbol
		}
	}
	if len(fc.WatchSymbols) > 0 {
		seen := make(map[string]struct{}, len(fc.WatchSymbols))
		for _, raw := range fc.WatchSymbols {
			symbol := provider.NormalizeSymbol(raw)
			if symbol == "" {
				continue
			}
			if _, ok := seen[symbol]; ok {
				continue
			}
			seen[symbol] = struct{}{}
			cfg.WatchSymbols = append(cfg.WatchSymbols, symbol)
		}
	}
	if len(fc.Providers) > 0 {
		cfg.Providers = fc.Providers
	}
	if fc.CacheTTL != nil && *fc.CacheTTL != "" {
		ttl, err := time.ParseDuration(*fc.CacheTTL)
		if err != nil {
			return nil, fmt.Errorf("config: invalid cache_ttl %q: %w", *fc.CacheTTL, err)
		}
		if ttl < 0 {
			return nil, fmt.Errorf("config: cache_ttl must not be negative: %q", *fc.CacheTTL)
		}
		cfg.CacheTTL = ttl
	}
	return cfg, nil
}

// WarmSymbols returns the symbols to keep warm, defaulting to DefaultSymbol.
func (c *Config) WarmSymbols() []string {
	if len(c.WatchSymbols) > 0 {
		return append([]string(nil), c.WatchSymbols...)
	}
	if c.DefaultSymbol != "" {
		return []string{c.DefaultSymbol}
	}
	return []string{DefaultSymbol}
}
