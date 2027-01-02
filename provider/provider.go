// Package provider defines the market data provider contract and the
// failover orchestrator.
package provider

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
)

// Ticker is a normalized current price quote. Timestamp is the time the quote
// was observed (by the exchange or by a custom push source).
type Ticker struct {
	Symbol    string    `json:"symbol"`
	Price     float64   `json:"price"`
	Timestamp time.Time `json:"timestamp"`
	Provider  string    `json:"provider"`
}

// Candle is a normalized OHLCV candlestick.
type Candle struct {
	OpenTime time.Time `json:"open_time"`
	Open     float64   `json:"open"`
	High     float64   `json:"high"`
	Low      float64   `json:"low"`
	Close    float64   `json:"close"`
	Volume   float64   `json:"volume"`
}

// ErrUnsupportedSymbol identifies symbols that a provider cannot map to its
// native market representation.
var ErrUnsupportedSymbol = errors.New("unsupported symbol")

// MarketProvider is implemented by every market data source. Callers pass
// symbols in canonical form (uppercase, see NormalizeSymbol) and kline
// intervals from CanonicalIntervals; providers translate canonical values to
// their native representation internally.
type MarketProvider interface {
	Name() string
	GetCurrentPrice(ctx context.Context, symbol string) (Ticker, error)
	GetKlines(ctx context.Context, symbol, interval string, startTime, endTime time.Time) ([]Candle, error)
}

// RateLimitError reports that a provider refused a request because of rate
// limiting or an IP ban. RetryAfter carries the parsed Retry-After header, if
// present. Callers must not retry the same provider immediately.
type RateLimitError struct {
	Provider   string
	StatusCode int
	RetryAfter time.Duration
}

func (e *RateLimitError) Error() string {
	if e.RetryAfter > 0 {
		return fmt.Sprintf("rate limited (HTTP %d, retry after %s)", e.StatusCode, e.RetryAfter)
	}
	return fmt.Sprintf("rate limited (HTTP %d)", e.StatusCode)
}

// ProviderHealth reports the last observed outcome for a provider.
type ProviderHealth struct {
	OK        bool
	LastError string
	LastSeen  time.Time
}

// AllRateLimitedError reports that every configured provider was skipped or
// failed because of rate limiting or an active cooldown. It wraps the combined
// provider error so callers can still inspect individual causes.
type AllRateLimitedError struct {
	Err error
}

func (e *AllRateLimitedError) Error() string { return e.Err.Error() }

func (e *AllRateLimitedError) Unwrap() error { return e.Err }

// StaleFunc returns a previously cached quote for symbol when every provider
// fails.
type StaleFunc func(symbol string) (Ticker, bool)

// FallbackOptions configures a FallbackProvider. Zero values select defaults.
type FallbackOptions struct {
	Stale           StaleFunc
	Now             func() time.Time
	DefaultCooldown time.Duration
}

// FallbackProvider tries a list of providers in order until one succeeds.
// It tracks per-provider rate-limit cooldowns and never retries a provider
// while its cooldown is active. On failure it optionally delegates to a stale
// local cache.
type FallbackProvider struct {
	providers       []MarketProvider
	stale           StaleFunc
	now             func() time.Time
	defaultCooldown time.Duration

	mu        sync.Mutex
	cooldowns map[string]time.Time
	health    map[string]ProviderHealth
}

// NewFallbackProvider builds a failover orchestrator.
func NewFallbackProvider(providers []MarketProvider, opts FallbackOptions) *FallbackProvider {
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	cooldown := opts.DefaultCooldown
	if cooldown <= 0 {
		cooldown = 30 * time.Second
	}
	return &FallbackProvider{
		providers:       append([]MarketProvider(nil), providers...),
		stale:           opts.Stale,
		now:             now,
		defaultCooldown: cooldown,
		cooldowns:       make(map[string]time.Time),
		health:          make(map[string]ProviderHealth),
	}
}

func (f *FallbackProvider) Name() string { return "fallback" }

func (f *FallbackProvider) cooldown(name string) (time.Time, bool) {
	now := f.now()
	f.mu.Lock()
	defer f.mu.Unlock()
	until, ok := f.cooldowns[name]
	if !ok {
		return time.Time{}, false
	}
	if !now.Before(until) {
		delete(f.cooldowns, name)
		return time.Time{}, false
	}
	return until, true
}

func (f *FallbackProvider) setCooldown(name string, retryAfter time.Duration) {
	if retryAfter <= 0 {
		retryAfter = f.defaultCooldown
	}
	until := f.now().Add(retryAfter)
	f.mu.Lock()
	defer f.mu.Unlock()
	if until.After(f.cooldowns[name]) {
		f.cooldowns[name] = until
	}
}

// Cooldowns returns the active per-provider cooldown deadlines keyed by
// provider name. Expired entries are pruned.
func (f *FallbackProvider) Cooldowns() map[string]time.Time {
	now := f.now()
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make(map[string]time.Time)
	for name, until := range f.cooldowns {
		if !now.Before(until) {
			delete(f.cooldowns, name)
			continue
		}
		out[name] = until
	}
	return out
}

// Health returns the last observed outcome per provider. Providers that have
// not been attempted yet are omitted.
func (f *FallbackProvider) Health() map[string]ProviderHealth {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make(map[string]ProviderHealth, len(f.health))
	for name, h := range f.health {
		out[name] = h
	}
	return out
}

func (f *FallbackProvider) recordHealth(name string, err error) {
	f.mu.Lock()
	h := f.health[name]
	h.LastSeen = f.now()
	if err != nil {
		h.OK = false
		h.LastError = err.Error()
	} else {
		h.OK = true
		h.LastError = ""
	}
	f.health[name] = h
	f.mu.Unlock()
}

// RateLimitedUntil reports the latest active provider cooldown, if any.
func (f *FallbackProvider) RateLimitedUntil() (time.Time, bool) {
	var latest time.Time
	for _, until := range f.Cooldowns() {
		if until.After(latest) {
			latest = until
		}
	}
	if latest.IsZero() {
		return time.Time{}, false
	}
	return latest, true
}

// GetCurrentPrice returns the first successful quote across providers, then
// falls back to the stale cache.
func (f *FallbackProvider) GetCurrentPrice(ctx context.Context, symbol string) (Ticker, error) {
	if len(f.providers) == 0 {
		return Ticker{}, errors.New("no providers configured")
	}
	var errs []error
	allRateLimited := true
	for _, p := range f.providers {
		if err := ctx.Err(); err != nil {
			return Ticker{}, err
		}
		if until, ok := f.cooldown(p.Name()); ok {
			errs = append(errs, fmt.Errorf("%s: rate limited until %s", p.Name(), until.UTC().Format(time.RFC3339)))
			continue
		}
		t, err := p.GetCurrentPrice(ctx, symbol)
		f.recordHealth(p.Name(), err)
		if err == nil {
			if t.Symbol == "" {
				t.Symbol = symbol
			}
			t.Provider = p.Name()
			return t, nil
		}
		var rl *RateLimitError
		if errors.As(err, &rl) {
			f.setCooldown(p.Name(), rl.RetryAfter)
		} else {
			allRateLimited = false
		}
		errs = append(errs, fmt.Errorf("%s: %w", p.Name(), err))
	}
	if f.stale != nil {
		if t, ok := f.stale(symbol); ok {
			if t.Symbol == "" {
				t.Symbol = symbol
			}
			return t, nil
		}
	}
	return Ticker{}, allProvidersFailed(errs, allRateLimited)
}

// GetKlines returns the first successful candle series across providers.
func (f *FallbackProvider) GetKlines(ctx context.Context, symbol, interval string, startTime, endTime time.Time) ([]Candle, error) {
	if len(f.providers) == 0 {
		return nil, errors.New("no providers configured")
	}
	var errs []error
	allRateLimited := true
	for _, p := range f.providers {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if until, ok := f.cooldown(p.Name()); ok {
			errs = append(errs, fmt.Errorf("%s: rate limited until %s", p.Name(), until.UTC().Format(time.RFC3339)))
			continue
		}
		candles, err := p.GetKlines(ctx, symbol, interval, startTime, endTime)
		f.recordHealth(p.Name(), err)
		if err == nil {
			return candles, nil
		}
		var rl *RateLimitError
		if errors.As(err, &rl) {
			f.setCooldown(p.Name(), rl.RetryAfter)
		} else {
			allRateLimited = false
		}
		errs = append(errs, fmt.Errorf("%s: %w", p.Name(), err))
	}
	return nil, allProvidersFailed(errs, allRateLimited)
}

func allProvidersFailed(errs []error, allRateLimited bool) error {
	err := fmt.Errorf("all providers failed: %w", errors.Join(errs...))
	if allRateLimited {
		return &AllRateLimitedError{Err: err}
	}
	return err
}
