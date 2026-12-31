package provider

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

type stubProvider struct {
	name        string
	quote       Ticker
	err         error
	calls       int
	klinesCalls int
}

func (s *stubProvider) Name() string { return s.name }

func (s *stubProvider) GetCurrentPrice(ctx context.Context, symbol string) (Ticker, error) {
	s.calls++
	if s.err != nil {
		return Ticker{}, s.err
	}
	return s.quote, nil
}

func (s *stubProvider) GetKlines(ctx context.Context, symbol, interval string, startTime, endTime time.Time) ([]Candle, error) {
	s.klinesCalls++
	if s.err != nil {
		return nil, s.err
	}
	return nil, nil
}

func TestFallbackProviderFailover(t *testing.T) {
	now := time.Unix(1700000000, 0)
	first := &stubProvider{name: "first", err: &RateLimitError{Provider: "first", StatusCode: 429, RetryAfter: time.Minute}}
	second := &stubProvider{name: "second", quote: Ticker{Symbol: "BTCUSDT", Price: 100}}
	fb := NewFallbackProvider([]MarketProvider{first, second}, FallbackOptions{Now: func() time.Time { return now }})

	quote, err := fb.GetCurrentPrice(context.Background(), "BTCUSDT")
	if err != nil {
		t.Fatalf("GetCurrentPrice: %v", err)
	}
	if quote.Price != 100 {
		t.Errorf("Price = %v, want 100", quote.Price)
	}
	if quote.Provider != "second" {
		t.Errorf("Provider = %q, want second", quote.Provider)
	}
	if first.calls != 1 || second.calls != 1 {
		t.Errorf("calls = %d, %d; want 1, 1", first.calls, second.calls)
	}
}

func TestFallbackProviderRespectsPerProviderCooldown(t *testing.T) {
	now := time.Unix(1700000000, 0)
	first := &stubProvider{name: "first", err: &RateLimitError{Provider: "first", StatusCode: 429, RetryAfter: time.Minute}}
	second := &stubProvider{name: "second", quote: Ticker{Symbol: "BTCUSDT", Price: 100}}
	fb := NewFallbackProvider([]MarketProvider{first, second}, FallbackOptions{Now: func() time.Time { return now }})

	if _, err := fb.GetCurrentPrice(context.Background(), "BTCUSDT"); err != nil {
		t.Fatalf("first call: %v", err)
	}
	if first.calls != 1 {
		t.Fatalf("first calls = %d, want 1", first.calls)
	}

	// During the cooldown the limited provider must not be called again, while
	// healthy providers continue to serve requests.
	if _, err := fb.GetCurrentPrice(context.Background(), "BTCUSDT"); err != nil {
		t.Fatalf("second call: %v", err)
	}
	if first.calls != 1 {
		t.Errorf("first calls during cooldown = %d, want 1", first.calls)
	}
	if until, ok := fb.RateLimitedUntil(); !ok || !until.Equal(now.Add(time.Minute)) {
		t.Errorf("RateLimitedUntil = %v, %v; want %v, true", until, ok, now.Add(time.Minute))
	}

	now = now.Add(61 * time.Second)
	if _, ok := fb.RateLimitedUntil(); ok {
		t.Error("expected cooldown to expire")
	}
	first.err = nil
	first.quote = Ticker{Symbol: "BTCUSDT", Price: 101}
	quote, err := fb.GetCurrentPrice(context.Background(), "BTCUSDT")
	if err != nil {
		t.Fatalf("after cooldown: %v", err)
	}
	if quote.Price != 101 || quote.Provider != "first" {
		t.Errorf("quote = %+v, want first/101", quote)
	}
	if first.calls != 2 {
		t.Errorf("first calls after cooldown = %d, want 2", first.calls)
	}
}

func TestFallbackProviderUsesStaleCache(t *testing.T) {
	failing := &stubProvider{name: "only", err: errors.New("boom")}
	stale := func(symbol string) (Ticker, bool) {
		return Ticker{Symbol: symbol, Price: 42, Provider: "binance"}, true
	}
	fb := NewFallbackProvider([]MarketProvider{failing}, FallbackOptions{Stale: stale})
	quote, err := fb.GetCurrentPrice(context.Background(), "BTCUSDT")
	if err != nil {
		t.Fatalf("GetCurrentPrice: %v", err)
	}
	if quote.Price != 42 {
		t.Errorf("Price = %v, want 42", quote.Price)
	}
}

func TestFallbackProviderAllFailWithoutStale(t *testing.T) {
	failing := &stubProvider{name: "only", err: errors.New("boom")}
	fb := NewFallbackProvider([]MarketProvider{failing}, FallbackOptions{})
	if _, err := fb.GetCurrentPrice(context.Background(), "BTCUSDT"); err == nil {
		t.Fatal("expected error, got nil")
	}
}

func TestFallbackProviderAllRateLimited(t *testing.T) {
	now := time.Unix(1700000000, 0)
	clock := func() time.Time { return now }

	t.Run("provider returns rate limit", func(t *testing.T) {
		limited := &stubProvider{name: "only", err: &RateLimitError{Provider: "only", StatusCode: 429, RetryAfter: time.Minute}}
		fb := NewFallbackProvider([]MarketProvider{limited}, FallbackOptions{Now: clock})
		_, err := fb.GetCurrentPrice(context.Background(), "BTCUSDT")
		var all *AllRateLimitedError
		if !errors.As(err, &all) {
			t.Fatalf("error %v is not *AllRateLimitedError", err)
		}
		var rl *RateLimitError
		if !errors.As(err, &rl) {
			t.Fatalf("error %v does not wrap *RateLimitError", err)
		}
	})

	t.Run("provider skipped during cooldown", func(t *testing.T) {
		limited := &stubProvider{name: "only", err: &RateLimitError{Provider: "only", StatusCode: 429, RetryAfter: time.Minute}}
		fb := NewFallbackProvider([]MarketProvider{limited}, FallbackOptions{Now: clock})
		if _, err := fb.GetCurrentPrice(context.Background(), "BTCUSDT"); err == nil {
			t.Fatal("first call: expected error")
		}
		_, err := fb.GetCurrentPrice(context.Background(), "BTCUSDT")
		var all *AllRateLimitedError
		if !errors.As(err, &all) {
			t.Fatalf("second call error %v is not *AllRateLimitedError", err)
		}
		if limited.calls != 1 {
			t.Errorf("calls during cooldown = %d, want 1", limited.calls)
		}
	})

	t.Run("non rate limit failure", func(t *testing.T) {
		failing := &stubProvider{name: "only", err: errors.New("boom")}
		fb := NewFallbackProvider([]MarketProvider{failing}, FallbackOptions{Now: clock})
		_, err := fb.GetCurrentPrice(context.Background(), "BTCUSDT")
		if err == nil {
			t.Fatal("expected error")
		}
		var all *AllRateLimitedError
		if errors.As(err, &all) {
			t.Fatalf("error %v must not be *AllRateLimitedError", err)
		}
	})
}

func TestFallbackProviderCooldowns(t *testing.T) {
	now := time.Unix(1700000000, 0)
	first := &stubProvider{name: "first", err: &RateLimitError{Provider: "first", StatusCode: 429, RetryAfter: time.Minute}}
	second := &stubProvider{name: "second", err: &RateLimitError{Provider: "second", StatusCode: 429, RetryAfter: 2 * time.Minute}}
	fb := NewFallbackProvider([]MarketProvider{first, second}, FallbackOptions{Now: func() time.Time { return now }})
	if _, err := fb.GetCurrentPrice(context.Background(), "BTCUSDT"); err == nil {
		t.Fatal("expected error")
	}
	cooldowns := fb.Cooldowns()
	if len(cooldowns) != 2 {
		t.Fatalf("cooldowns = %v, want 2 entries", cooldowns)
	}
	if !cooldowns["first"].Equal(now.Add(time.Minute)) || !cooldowns["second"].Equal(now.Add(2*time.Minute)) {
		t.Errorf("cooldowns = %v", cooldowns)
	}
	until, ok := fb.RateLimitedUntil()
	if !ok || !until.Equal(now.Add(2*time.Minute)) {
		t.Errorf("RateLimitedUntil = %v, %v; want %v, true", until, ok, now.Add(2*time.Minute))
	}

	now = now.Add(61 * time.Second)
	cooldowns = fb.Cooldowns()
	if len(cooldowns) != 1 {
		t.Fatalf("cooldowns after expiry = %v, want 1 entry", cooldowns)
	}
	if _, ok := cooldowns["first"]; ok {
		t.Error("first cooldown should be pruned")
	}
	if _, ok := cooldowns["second"]; !ok {
		t.Error("second cooldown should remain active")
	}
}

func TestFallbackProviderHealth(t *testing.T) {
	now := time.Unix(1700000000, 0)
	clock := func() time.Time { return now }
	first := &stubProvider{name: "first", err: errors.New("boom")}
	second := &stubProvider{name: "second", quote: Ticker{Symbol: "BTCUSDT", Price: 100}}
	fb := NewFallbackProvider([]MarketProvider{first, second}, FallbackOptions{Now: clock})

	if _, err := fb.GetCurrentPrice(context.Background(), "BTCUSDT"); err != nil {
		t.Fatalf("GetCurrentPrice: %v", err)
	}
	health := fb.Health()
	firstHealth, ok := health["first"]
	if !ok || firstHealth.OK || !strings.Contains(firstHealth.LastError, "boom") || !firstHealth.LastSeen.Equal(now) {
		t.Errorf("first health = %+v (present=%v), want error with last_seen", firstHealth, ok)
	}
	secondHealth, ok := health["second"]
	if !ok || !secondHealth.OK || secondHealth.LastError != "" || !secondHealth.LastSeen.Equal(now) {
		t.Errorf("second health = %+v (present=%v), want ok with last_seen", secondHealth, ok)
	}

	now = now.Add(time.Minute)
	first.err = nil
	first.quote = Ticker{Symbol: "BTCUSDT", Price: 101}
	if _, err := fb.GetCurrentPrice(context.Background(), "BTCUSDT"); err != nil {
		t.Fatalf("second GetCurrentPrice: %v", err)
	}
	health = fb.Health()
	firstHealth = health["first"]
	if !firstHealth.OK || firstHealth.LastError != "" || !firstHealth.LastSeen.Equal(now) {
		t.Errorf("first health after recovery = %+v, want ok without error", firstHealth)
	}
}

func TestFallbackProviderKlinesAllRateLimited(t *testing.T) {
	now := time.Unix(1700000000, 0)
	limited := &stubProvider{name: "only", err: &RateLimitError{Provider: "only", StatusCode: 429, RetryAfter: time.Minute}}
	fb := NewFallbackProvider([]MarketProvider{limited}, FallbackOptions{Now: func() time.Time { return now }})
	_, err := fb.GetKlines(context.Background(), "BTCUSDT", "1h", time.Time{}, time.Time{})
	var all *AllRateLimitedError
	if !errors.As(err, &all) {
		t.Fatalf("error %v is not *AllRateLimitedError", err)
	}
}

func TestFallbackProviderKlinesSkipsRateLimitedProvider(t *testing.T) {
	now := time.Unix(1700000000, 0)
	first := &stubProvider{name: "first"}
	second := &stubProvider{name: "second"}
	fb := NewFallbackProvider([]MarketProvider{first, second}, FallbackOptions{Now: func() time.Time { return now }})

	first.err = &RateLimitError{Provider: "first", StatusCode: 429, RetryAfter: time.Minute}
	if _, err := fb.GetKlines(context.Background(), "BTCUSDT", "1h", time.Time{}, time.Time{}); err != nil {
		t.Fatalf("first klines: %v", err)
	}
	first.err = nil
	if _, err := fb.GetKlines(context.Background(), "BTCUSDT", "1h", time.Time{}, time.Time{}); err != nil {
		t.Fatalf("second klines: %v", err)
	}
	if first.klinesCalls != 1 {
		t.Errorf("first klines calls = %d, want 1 during cooldown", first.klinesCalls)
	}
	if second.klinesCalls != 2 {
		t.Errorf("second klines calls = %d, want 2", second.klinesCalls)
	}
}
