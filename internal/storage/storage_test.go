package storage

import (
	"testing"
	"time"
)

func TestCacheTTLAndStale(t *testing.T) {
	dir := t.TempDir()
	now := time.Unix(1700000000, 0)
	cache, err := NewCache(dir, 30*time.Second)
	if err != nil {
		t.Fatalf("NewCache: %v", err)
	}
	cache.now = func() time.Time { return now }

	type payload struct {
		Price float64 `json:"price"`
	}
	if err := cache.Set("price:BTCUSDT", payload{Price: 100}); err != nil {
		t.Fatalf("Set: %v", err)
	}

	var got payload
	ok, err := cache.Get("price:BTCUSDT", &got)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if !ok || got.Price != 100 {
		t.Fatalf("fresh get = %v, %v; want true, 100", got.Price, ok)
	}

	// Advance beyond the TTL: Get must miss, GetStale must still hit.
	now = now.Add(31 * time.Second)
	ok, err = cache.Get("price:BTCUSDT", &got)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if ok {
		t.Fatal("expected stale entry to miss in Get")
	}

	got = payload{}
	ok, err = cache.GetStale("price:BTCUSDT", &got)
	if err != nil {
		t.Fatalf("GetStale: %v", err)
	}
	if !ok || got.Price != 100 {
		t.Fatalf("stale get = %v, %v; want true, 100", got.Price, ok)
	}
}
