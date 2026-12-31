// Package storage implements the volatile price cache and reserves the
// interface for persistent historical storage.
package storage

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/taodardev/btcpeek/internal/fileutil"
	"github.com/taodardev/btcpeek/provider"
)

// Cache is a TTL-bound file cache stored under the application cache directory.
type Cache struct {
	dir string
	ttl time.Duration
	now func() time.Time
}

type cacheEntry struct {
	StoredAt time.Time       `json:"stored_at"`
	Payload  json.RawMessage `json:"payload"`
}

// NewCache creates a cache rooted at dir with the given entry TTL.
func NewCache(dir string, ttl time.Duration) (*Cache, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("storage: create cache directory %q: %w", dir, err)
	}
	return &Cache{dir: dir, ttl: ttl, now: time.Now}, nil
}

func (c *Cache) entryPath(key string) string {
	sum := sha256.Sum256([]byte(key))
	return filepath.Join(c.dir, hex.EncodeToString(sum[:])+".json")
}

// Get returns the cached value for key when it exists and is still fresh.
func (c *Cache) Get(key string, dst any) (bool, error) {
	payload, storedAt, ok, err := c.read(key)
	if err != nil || !ok {
		return false, err
	}
	if c.ttl <= 0 || c.now().Sub(storedAt) > c.ttl {
		return false, nil
	}
	if dst != nil {
		if err := json.Unmarshal(payload, dst); err != nil {
			return false, fmt.Errorf("storage: decode cached value: %w", err)
		}
	}
	return true, nil
}

// GetStale returns the cached value for key regardless of its TTL.
func (c *Cache) GetStale(key string, dst any) (bool, error) {
	payload, _, ok, err := c.read(key)
	if err != nil || !ok {
		return false, err
	}
	if dst != nil {
		if err := json.Unmarshal(payload, dst); err != nil {
			return false, fmt.Errorf("storage: decode cached value: %w", err)
		}
	}
	return true, nil
}

func (c *Cache) read(key string) (json.RawMessage, time.Time, bool, error) {
	data, err := os.ReadFile(c.entryPath(key))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, time.Time{}, false, nil
		}
		return nil, time.Time{}, false, fmt.Errorf("storage: read cache entry: %w", err)
	}
	var entry cacheEntry
	if err := json.Unmarshal(data, &entry); err != nil {
		// A corrupt entry is treated as a cache miss.
		return nil, time.Time{}, false, nil
	}
	return entry.Payload, entry.StoredAt, true, nil
}

// Set stores value for key with the current timestamp.
func (c *Cache) Set(key string, value any) error {
	payload, err := json.Marshal(value)
	if err != nil {
		return fmt.Errorf("storage: encode cache value: %w", err)
	}
	data, err := json.Marshal(cacheEntry{StoredAt: c.now().UTC(), Payload: payload})
	if err != nil {
		return fmt.Errorf("storage: encode cache entry: %w", err)
	}
	if err := fileutil.WriteAtomic(c.entryPath(key), data); err != nil {
		return fmt.Errorf("storage: commit cache entry: %w", err)
	}
	return nil
}

// HistoricalStore is the contract for persistent, incremental OHLCV storage
// under the application data directory. It is reserved for future historical
// storage and intentionally has no implementation yet.
type HistoricalStore interface {
	AppendCandles(symbol, interval string, candles []provider.Candle) error
	LastCandleTime(symbol, interval string) (time.Time, bool, error)
	Range(symbol, interval string, from, to time.Time) ([]provider.Candle, error)
}
