// Package service implements the core btcpeek market data service: cache,
// request coalescing, provider failover with per-provider rate limiting,
// background prefetch, and push ingestion for custom feeds.
package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"strings"
	"sync"
	"time"

	"github.com/taodardev/btcpeek/api"
	"github.com/taodardev/btcpeek/provider"
)

// Cache is the volatile persistence contract used by the service. The default
// implementation is internal/storage.Cache; embedders may supply their own or
// nil to keep cache in memory only.
type Cache interface {
	Get(key string, dst any) (bool, error)
	GetStale(key string, dst any) (bool, error)
	Set(key string, value any) error
}

// Options configures a Service.
type Options struct {
	Providers     []provider.MarketProvider
	TTL           time.Duration
	Symbols       []string
	DefaultSymbol string
	Cache         Cache
	Log           io.Writer
	Now           func() time.Time
}

type entry struct {
	ticker   provider.Ticker
	storedAt time.Time
}

type call struct {
	done   chan struct{}
	ticker provider.Ticker
	cached bool
	err    error
}

// Service holds the shared market data state.
type Service struct {
	opts     Options
	fallback *provider.FallbackProvider

	mu      sync.Mutex
	entries map[string]entry
	calls   map[string]*call
}

// New builds a Service with sane defaults.
func New(opts Options) *Service {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Log == nil {
		opts.Log = io.Discard
	}
	if opts.DefaultSymbol == "" && len(opts.Symbols) > 0 {
		opts.DefaultSymbol = opts.Symbols[0]
	}
	opts.Symbols = append([]string(nil), opts.Symbols...)
	s := &Service{
		opts:    opts,
		entries: make(map[string]entry),
		calls:   make(map[string]*call),
	}
	s.fallback = provider.NewFallbackProvider(opts.Providers, provider.FallbackOptions{Now: opts.Now})
	return s
}

// DefaultSymbol returns the configured default trading pair.
func (s *Service) DefaultSymbol() string { return s.opts.DefaultSymbol }

// Price returns the current quote for symbol and whether it was served from
// cache. It uses memory/disk cache when fresh, then the provider chain.
func (s *Service) Price(ctx context.Context, symbol string) (provider.Ticker, bool, error) {
	return s.get(ctx, symbol, false)
}

// Refresh forces an upstream fetch for symbol, bypassing fresh cache, and
// stores the result in memory and disk cache.
func (s *Service) Refresh(ctx context.Context, symbol string) (provider.Ticker, bool, error) {
	return s.get(ctx, symbol, true)
}

func (s *Service) get(ctx context.Context, symbol string, force bool) (provider.Ticker, bool, error) {
	symbol = provider.NormalizeSymbol(symbol)
	if symbol == "" {
		symbol = s.opts.DefaultSymbol
	}
	if symbol == "" {
		return provider.Ticker{}, false, errors.New("no symbol provided and no default configured")
	}
	key := "price:" + symbol

	if !force {
		if t, ok := s.fresh(key); ok {
			return t, true, nil
		}
		if t, ok := s.freshCache(key); ok {
			return t, true, nil
		}
	}

	// Coalesce concurrent identical fetches (singleflight).
	s.mu.Lock()
	if c, ok := s.calls[key]; ok {
		s.mu.Unlock()
		select {
		case <-c.done:
			return c.ticker, c.cached, c.err
		case <-ctx.Done():
			return provider.Ticker{}, false, ctx.Err()
		}
	}
	c := &call{done: make(chan struct{})}
	s.calls[key] = c
	s.mu.Unlock()

	t, cached, err := s.fetch(ctx, symbol)
	c.ticker, c.cached, c.err = t, cached, err
	if err == nil && !cached {
		s.mu.Lock()
		s.entries[key] = entry{ticker: t, storedAt: s.opts.Now()}
		s.mu.Unlock()
	}
	close(c.done)

	s.mu.Lock()
	delete(s.calls, key)
	s.mu.Unlock()

	return t, cached, err
}

func (s *Service) fetch(ctx context.Context, symbol string) (provider.Ticker, bool, error) {
	if err := ctx.Err(); err != nil {
		return provider.Ticker{}, false, err
	}
	t, err := s.fallback.GetCurrentPrice(ctx, symbol)
	if err == nil {
		if t.Symbol == "" {
			t.Symbol = symbol
		}
		if s.opts.Cache != nil {
			if err := s.opts.Cache.Set("price:"+symbol, t); err != nil {
				fmt.Fprintf(s.opts.Log, "btcpeek: warning: could not write cache: %v\n", err)
			}
		}
		return t, false, nil
	}
	if stale, ok := s.stale("price:" + symbol); ok {
		return stale, true, nil
	}
	return provider.Ticker{}, false, err
}

func (s *Service) fresh(key string) (provider.Ticker, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.entries[key]
	if !ok {
		return provider.Ticker{}, false
	}
	if s.opts.TTL <= 0 || s.opts.Now().Sub(e.storedAt) > s.opts.TTL {
		return provider.Ticker{}, false
	}
	return e.ticker, true
}

func (s *Service) freshCache(key string) (provider.Ticker, bool) {
	if s.opts.Cache == nil {
		return provider.Ticker{}, false
	}
	var t provider.Ticker
	ok, err := s.opts.Cache.Get(key, &t)
	if err != nil || !ok {
		return provider.Ticker{}, false
	}
	return t, true
}

func (s *Service) stale(key string) (provider.Ticker, bool) {
	s.mu.Lock()
	e, ok := s.entries[key]
	s.mu.Unlock()
	if ok {
		return e.ticker, true
	}
	if s.opts.Cache != nil {
		var t provider.Ticker
		if hit, err := s.opts.Cache.GetStale(key, &t); err == nil && hit {
			return t, true
		}
	}
	return provider.Ticker{}, false
}

// Ingest pushes a quote from an external or in-process feed into the cache.
// The quote is immediately visible to Price callers and persisted to disk when
// a cache is configured. It is intended for users with their own WebSocket or
// low-latency provider.
func (s *Service) Ingest(t provider.Ticker) error {
	symbol := provider.NormalizeSymbol(t.Symbol)
	if symbol == "" {
		return errors.New("service: symbol is required")
	}
	t.Symbol = symbol
	key := "price:" + symbol
	s.mu.Lock()
	s.entries[key] = entry{ticker: t, storedAt: s.opts.Now()}
	s.mu.Unlock()
	if s.opts.Cache != nil {
		if err := s.opts.Cache.Set(key, t); err != nil {
			fmt.Fprintf(s.opts.Log, "btcpeek: warning: could not write cache: %v\n", err)
		}
	}
	return nil
}

// Klines returns candlesticks for the requested range.
func (s *Service) Klines(ctx context.Context, symbol, interval string, start, end time.Time) ([]provider.Candle, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	symbol = provider.NormalizeSymbol(symbol)
	if symbol == "" {
		symbol = s.opts.DefaultSymbol
	}
	interval = strings.TrimSpace(interval)
	if interval == "" {
		return nil, errors.New("interval is required")
	}
	return s.fallback.GetKlines(ctx, symbol, interval, start, end)
}

// RateLimitedUntil reports the latest active provider cooldown, if any.
func (s *Service) RateLimitedUntil() (time.Time, bool) {
	return s.fallback.RateLimitedUntil()
}

// Status reports service diagnostics.
func (s *Service) Status() api.StatusResponse {
	s.mu.Lock()
	cached := len(s.entries)
	var latestStored time.Time
	for _, e := range s.entries {
		if e.storedAt.After(latestStored) {
			latestStored = e.storedAt
		}
	}
	s.mu.Unlock()

	names := make([]string, 0, len(s.opts.Providers))
	var weight int64
	for _, p := range s.opts.Providers {
		names = append(names, p.Name())
		if w, ok := p.(interface{ UsedWeight() int64 }); ok {
			if v := w.UsedWeight(); v > weight {
				weight = v
			}
		}
	}
	st := api.StatusResponse{
		Providers:     names,
		TTL:           s.opts.TTL.String(),
		Symbols:       append([]string(nil), s.opts.Symbols...),
		CachedEntries: cached,
		UsedWeight:    weight,
	}
	if s.opts.TTL > 0 && !latestStored.IsZero() {
		st.FreshUntil = latestStored.Add(s.opts.TTL).UTC().Format(time.RFC3339)
	}
	cooldowns := s.fallback.Cooldowns()
	if len(cooldowns) > 0 {
		st.Cooldowns = make(map[string]string, len(cooldowns))
		var latest time.Time
		for name, until := range cooldowns {
			st.Cooldowns[name] = until.UTC().Format(time.RFC3339)
			if until.After(latest) {
				latest = until
			}
		}
		if !latest.IsZero() {
			st.RateLimitedUntil = latest.UTC().Format(time.RFC3339)
		}
	}
	health := s.fallback.Health()
	if len(health) > 0 {
		st.ProviderHealth = make(map[string]api.ProviderHealth, len(health))
		for name, h := range health {
			st.ProviderHealth[name] = api.ProviderHealth{
				OK:        h.OK,
				LastError: h.LastError,
				LastSeen:  h.LastSeen.UTC().Format(time.RFC3339),
			}
		}
	}
	return st
}

// Prefetch keeps the configured symbols warm until ctx is cancelled.
func (s *Service) Prefetch(ctx context.Context) {
	if s.opts.TTL <= 0 || len(s.opts.Symbols) == 0 {
		return
	}
	interval := s.opts.TTL / 2
	if interval < time.Second {
		interval = time.Second
	}
	// Warm the cache immediately after starting.
	for _, symbol := range s.opts.Symbols {
		if ctx.Err() != nil {
			return
		}
		s.refreshLogged(ctx, symbol)
	}
	timer := time.NewTimer(jitter(interval))
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			for _, symbol := range s.opts.Symbols {
				if ctx.Err() != nil {
					return
				}
				s.refreshLogged(ctx, symbol)
			}
			timer.Reset(jitter(interval))
		}
	}
}

func (s *Service) refreshLogged(ctx context.Context, symbol string) {
	if _, _, err := s.Refresh(ctx, symbol); err != nil {
		fmt.Fprintf(s.opts.Log, "btcpeek: prefetch %s: %v\n", symbol, err)
	}
}

func jitter(d time.Duration) time.Duration {
	if d <= 0 {
		return d
	}
	extra := d / 5
	if extra <= 0 {
		return d
	}
	return d + time.Duration(rand.Int63n(int64(extra)))
}
