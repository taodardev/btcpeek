// Package api defines the local HTTP/JSON contract shared by the daemon and
// its clients.
package api

import (
	"time"

	"github.com/taodardev/btcpeek/provider"
)

const (
	// PathPrice returns the current price for a symbol. Passing refresh=1
	// forces an upstream fetch instead of returning a fresh cached value.
	PathPrice = "/v1/price"
	// PathKlines returns candlesticks for a symbol.
	PathKlines = "/v1/klines"
	// PathStatus returns daemon diagnostics.
	PathStatus = "/v1/status"
	// PathHealth reports daemon liveness.
	PathHealth = "/healthz"
	// TokenHeader carries the shared authentication token.
	TokenHeader = "X-Btcpeek-Token"
	// QueryRefresh is the query parameter that forces a refresh on PathPrice.
	QueryRefresh = "refresh"
)

// PriceResponse is the payload of GET /v1/price.
type PriceResponse struct {
	Symbol    string    `json:"symbol"`
	Price     float64   `json:"price"`
	Timestamp time.Time `json:"timestamp"`
	Provider  string    `json:"provider"`
	Cached    bool      `json:"cached"`
}

// KlinesResponse is the payload of GET /v1/klines.
type KlinesResponse struct {
	Symbol   string            `json:"symbol"`
	Interval string            `json:"interval"`
	Candles  []provider.Candle `json:"candles"`
}

// StatusResponse is the payload of GET /v1/status.
type StatusResponse struct {
	Providers        []string                  `json:"providers"`
	TTL              string                    `json:"ttl"`
	Symbols          []string                  `json:"symbols"`
	CachedEntries    int                       `json:"cached_entries"`
	UsedWeight       int64                     `json:"used_weight"`
	RateLimitedUntil string                    `json:"rate_limited_until,omitempty"`
	Cooldowns        map[string]string         `json:"cooldowns,omitempty"`
	FreshUntil       string                    `json:"fresh_until,omitempty"`
	ProviderHealth   map[string]ProviderHealth `json:"provider_health,omitempty"`
}

// ProviderHealth reports the last observed outcome for a provider.
type ProviderHealth struct {
	OK        bool   `json:"ok"`
	LastError string `json:"last_error,omitempty"`
	LastSeen  string `json:"last_seen,omitempty"`
}

// ErrorResponse is the payload returned for non-200 responses.
type ErrorResponse struct {
	Error ErrorBody `json:"error"`
}

// ErrorBody carries a stable machine-readable code and a human message.
type ErrorBody struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}
