package service

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/taodardev/btcpeek/provider"
)

type fakeProvider struct {
	name  string
	mu    sync.Mutex
	calls int
	quote provider.Ticker
	err   error
	delay time.Duration
}

func (f *fakeProvider) Name() string { return f.name }

func (f *fakeProvider) GetCurrentPrice(ctx context.Context, symbol string) (provider.Ticker, error) {
	f.mu.Lock()
	f.calls++
	delay := f.delay
	q := f.quote
	err := f.err
	f.mu.Unlock()
	if delay > 0 {
		select {
		case <-time.After(delay):
		case <-ctx.Done():
			return provider.Ticker{}, ctx.Err()
		}
	}
	if err != nil {
		return provider.Ticker{}, err
	}
	q.Symbol = symbol
	return q, nil
}

func (f *fakeProvider) GetKlines(ctx context.Context, symbol, interval string, start, end time.Time) ([]provider.Candle, error) {
	f.mu.Lock()
	err := f.err
	f.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return []provider.Candle{{Open: 1, High: 2, Low: 0.5, Close: 1.5, Volume: 10}}, nil
}

func (f *fakeProvider) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func (f *fakeProvider) setErr(err error) {
	f.mu.Lock()
	f.err = err
	f.mu.Unlock()
}

func TestServicePriceCachesWithinTTL(t *testing.T) {
	now := time.Unix(1700000000, 0)
	fp := &fakeProvider{name: "fake", quote: provider.Ticker{Price: 100, Timestamp: now}}
	svc := New(Options{
		Providers:     []provider.MarketProvider{fp},
		TTL:           30 * time.Second,
		DefaultSymbol: "BTCUSDT",
		Now:           func() time.Time { return now },
	})

	q1, cached, err := svc.Price(context.Background(), "BTCUSDT")
	if err != nil || cached || q1.Price != 100 {
		t.Fatalf("first: q=%+v cached=%v err=%v", q1, cached, err)
	}
	q2, cached, err := svc.Price(context.Background(), "btcusdt")
	if err != nil || !cached || q2.Price != 100 {
		t.Fatalf("second: q=%+v cached=%v err=%v", q2, cached, err)
	}
	if fp.callCount() != 1 {
		t.Errorf("provider calls = %d, want 1", fp.callCount())
	}

	now = now.Add(31 * time.Second)
	if _, _, err := svc.Price(context.Background(), "BTCUSDT"); err != nil {
		t.Fatalf("after ttl: %v", err)
	}
	if fp.callCount() != 2 {
		t.Errorf("provider calls = %d, want 2", fp.callCount())
	}
}

func TestServicePriceCoalescesConcurrentRequests(t *testing.T) {
	fp := &fakeProvider{name: "fake", quote: provider.Ticker{Price: 100}, delay: 50 * time.Millisecond}
	svc := New(Options{Providers: []provider.MarketProvider{fp}, TTL: 30 * time.Second, DefaultSymbol: "BTCUSDT"})

	var wg sync.WaitGroup
	const n = 10
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, _, err := svc.Price(context.Background(), "BTCUSDT"); err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("Price: %v", err)
	}
	if got := fp.callCount(); got != 1 {
		t.Errorf("provider calls = %d, want 1", got)
	}
}

func TestServiceHonorsRetryAfterWithoutRetrying(t *testing.T) {
	now := time.Unix(1700000000, 0)
	fp := &fakeProvider{name: "fake", err: &provider.RateLimitError{Provider: "fake", StatusCode: 429, RetryAfter: time.Minute}}
	svc := New(Options{
		Providers:     []provider.MarketProvider{fp},
		TTL:           30 * time.Second,
		DefaultSymbol: "BTCUSDT",
		Now:           func() time.Time { return now },
	})

	if _, _, err := svc.Price(context.Background(), "BTCUSDT"); err == nil {
		t.Fatal("expected error on rate limit without stale cache")
	}
	if fp.callCount() != 1 {
		t.Errorf("calls after first = %d, want 1", fp.callCount())
	}
	if _, _, err := svc.Price(context.Background(), "BTCUSDT"); err == nil {
		t.Fatal("expected rate-limited error")
	}
	if fp.callCount() != 1 {
		t.Errorf("calls during cooldown = %d, want 1", fp.callCount())
	}
	now = now.Add(61 * time.Second)
	if _, _, err := svc.Price(context.Background(), "BTCUSDT"); err == nil {
		t.Fatal("expected error while provider still fails")
	}
	if fp.callCount() != 2 {
		t.Errorf("calls after cooldown = %d, want 2", fp.callCount())
	}
}

func TestServiceFallsBackToStaleOnFailure(t *testing.T) {
	now := time.Unix(1700000000, 0)
	fp := &fakeProvider{name: "fake", quote: provider.Ticker{Price: 100}}
	svc := New(Options{
		Providers:     []provider.MarketProvider{fp},
		TTL:           30 * time.Second,
		DefaultSymbol: "BTCUSDT",
		Now:           func() time.Time { return now },
	})
	if _, _, err := svc.Price(context.Background(), "BTCUSDT"); err != nil {
		t.Fatalf("seed: %v", err)
	}
	now = now.Add(31 * time.Second)
	fp.setErr(errors.New("network down"))

	q, cached, err := svc.Price(context.Background(), "BTCUSDT")
	if err != nil {
		t.Fatalf("stale: %v", err)
	}
	if !cached || q.Price != 100 {
		t.Errorf("q=%+v cached=%v, want 100/true", q, cached)
	}
}

func TestServiceIngestUpdatesCache(t *testing.T) {
	now := time.Unix(1700000000, 0)
	fp := &fakeProvider{name: "fake", quote: provider.Ticker{Price: 100}}
	svc := New(Options{
		Providers:     []provider.MarketProvider{fp},
		TTL:           time.Hour,
		DefaultSymbol: "BTCUSDT",
		Now:           func() time.Time { return now },
	})
	if _, _, err := svc.Price(context.Background(), "BTCUSDT"); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if err := svc.Ingest(provider.Ticker{Symbol: "btcusdt", Price: 123, Provider: "hft-feed"}); err != nil {
		t.Fatalf("Ingest: %v", err)
	}
	q, cached, err := svc.Price(context.Background(), "BTCUSDT")
	if err != nil {
		t.Fatalf("Price: %v", err)
	}
	if !cached || q.Price != 123 || q.Provider != "hft-feed" {
		t.Errorf("q=%+v cached=%v, want 123/hft-feed/true", q, cached)
	}
	if fp.callCount() != 1 {
		t.Errorf("provider calls = %d, want 1", fp.callCount())
	}
	if err := svc.Ingest(provider.Ticker{Price: 1}); err == nil {
		t.Error("expected error for empty symbol")
	}
}

func TestServiceUsesIndependentProviderCooldowns(t *testing.T) {
	now := time.Unix(1700000000, 0)
	limited := &fakeProvider{name: "limited", err: &provider.RateLimitError{Provider: "limited", StatusCode: 429, RetryAfter: time.Minute}}
	healthy := &fakeProvider{name: "healthy", quote: provider.Ticker{Price: 200}}
	svc := New(Options{
		Providers:     []provider.MarketProvider{limited, healthy},
		TTL:           time.Hour,
		DefaultSymbol: "BTCUSDT",
		Now:           func() time.Time { return now },
	})
	q, cached, err := svc.Price(context.Background(), "BTCUSDT")
	if err != nil || cached || q.Provider != "healthy" || q.Price != 200 {
		t.Fatalf("first: q=%+v cached=%v err=%v", q, cached, err)
	}
	now = now.Add(time.Second)
	if _, _, err := svc.Refresh(context.Background(), "BTCUSDT"); err != nil {
		t.Fatalf("refresh: %v", err)
	}
	if limited.callCount() != 1 {
		t.Errorf("limited calls = %d, want 1 during cooldown", limited.callCount())
	}
	if healthy.callCount() != 2 {
		t.Errorf("healthy calls = %d, want 2", healthy.callCount())
	}
}

func TestServiceStatusReportsFreshnessAndCooldowns(t *testing.T) {
	now := time.Unix(1700000000, 0)
	limited := &fakeProvider{name: "limited", err: &provider.RateLimitError{Provider: "limited", StatusCode: 429, RetryAfter: time.Minute}}
	healthy := &fakeProvider{name: "healthy", quote: provider.Ticker{Price: 200}}
	svc := New(Options{
		Providers:     []provider.MarketProvider{limited, healthy},
		TTL:           30 * time.Second,
		DefaultSymbol: "BTCUSDT",
		Now:           func() time.Time { return now },
	})
	if _, _, err := svc.Price(context.Background(), "BTCUSDT"); err != nil {
		t.Fatalf("Price: %v", err)
	}
	st := svc.Status()
	if st.CachedEntries != 1 {
		t.Errorf("CachedEntries = %d, want 1", st.CachedEntries)
	}
	wantFresh := now.Add(30 * time.Second).UTC().Format(time.RFC3339)
	if st.FreshUntil != wantFresh {
		t.Errorf("FreshUntil = %q, want %q", st.FreshUntil, wantFresh)
	}
	wantCooldown := now.Add(time.Minute).UTC().Format(time.RFC3339)
	if got := st.Cooldowns["limited"]; got != wantCooldown {
		t.Errorf("Cooldowns[limited] = %q, want %q", got, wantCooldown)
	}
	if _, ok := st.Cooldowns["healthy"]; ok {
		t.Error("healthy provider should not have a cooldown")
	}
	if st.RateLimitedUntil != wantCooldown {
		t.Errorf("RateLimitedUntil = %q, want %q", st.RateLimitedUntil, wantCooldown)
	}
	limitedHealth, ok := st.ProviderHealth["limited"]
	if !ok || limitedHealth.OK || limitedHealth.LastError == "" || limitedHealth.LastSeen != now.UTC().Format(time.RFC3339) {
		t.Errorf("ProviderHealth[limited] = %+v (present=%v), want error with last_seen", limitedHealth, ok)
	}
	healthyHealth, ok := st.ProviderHealth["healthy"]
	if !ok || !healthyHealth.OK || healthyHealth.LastError != "" || healthyHealth.LastSeen != now.UTC().Format(time.RFC3339) {
		t.Errorf("ProviderHealth[healthy] = %+v (present=%v), want ok with last_seen", healthyHealth, ok)
	}
}

func BenchmarkServicePriceCached(b *testing.B) {
	fp := &fakeProvider{name: "fake", quote: provider.Ticker{Price: 100}}
	svc := New(Options{
		Providers:     []provider.MarketProvider{fp},
		TTL:           time.Hour,
		DefaultSymbol: "BTCUSDT",
	})
	if _, _, err := svc.Price(context.Background(), "BTCUSDT"); err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, _, err := svc.Price(context.Background(), "BTCUSDT"); err != nil {
			b.Fatal(err)
		}
	}
}
