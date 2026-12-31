// Package binance implements the Binance public market data provider.
package binance

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/taodardev/btcpeek/provider"
	"github.com/taodardev/btcpeek/provider/internal/httpjson"
)

const (
	// DefaultBaseURL is the anonymous public market data endpoint.
	// The apex binance.vision host serves the corporate site, not the API;
	// data-api.binance.vision is the public market-data mirror.
	DefaultBaseURL = "https://data-api.binance.vision"
	defaultTimeout = 10 * time.Second
	maxBodyBytes   = 1 << 20
	pageLimit      = 1000
)

// Provider fetches public market data from Binance's anonymous endpoints
// without API keys.
type Provider struct {
	baseURL    string
	client     *http.Client
	usedWeight atomic.Int64
}

// New builds a provider. Empty baseURL and nil client select the public
// endpoint and a client with a sane timeout.
func New(baseURL string, client *http.Client) *Provider {
	if baseURL == "" {
		baseURL = DefaultBaseURL
	}
	if client == nil {
		client = &http.Client{Timeout: defaultTimeout}
	}
	return &Provider{
		baseURL: strings.TrimRight(baseURL, "/"),
		client:  client,
	}
}

func (b *Provider) Name() string { return "binance" }

// UsedWeight returns the last observed X-MBX-USED-WEIGHT-1M header value, or 0
// when the header has not been seen yet.
func (b *Provider) UsedWeight() int64 { return b.usedWeight.Load() }

// GetCurrentPrice returns the latest price for symbol.
func (b *Provider) GetCurrentPrice(ctx context.Context, symbol string) (provider.Ticker, error) {
	endpoint := b.baseURL + "/api/v3/ticker/price?" + url.Values{"symbol": {symbol}}.Encode()
	body, err := b.get(ctx, endpoint)
	if err != nil {
		return provider.Ticker{}, fmt.Errorf("get current price: %w", err)
	}
	var payload struct {
		Symbol string `json:"symbol"`
		Price  string `json:"price"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return provider.Ticker{}, fmt.Errorf("decode ticker: %w", err)
	}
	price, err := strconv.ParseFloat(payload.Price, 64)
	if err != nil {
		return provider.Ticker{}, fmt.Errorf("parse price %q: %w", payload.Price, err)
	}
	if payload.Symbol == "" {
		payload.Symbol = symbol
	}
	return provider.Ticker{
		Symbol:    payload.Symbol,
		Price:     price,
		Timestamp: time.Now().UTC(),
		Provider:  b.Name(),
	}, nil
}

// mapInterval translates a canonical interval to Binance's native string.
// Binance uses the same tokens as the canonical contract, so this validates
// and passes the value through unchanged.
func mapInterval(interval string) (string, error) {
	if !provider.IsCanonicalInterval(interval) {
		return "", fmt.Errorf("unsupported interval %q", interval)
	}
	return interval, nil
}

// GetKlines returns normalized candlesticks for the requested range,
// paginating through Binance's 1000-candle page limit when both bounds are set.
func (b *Provider) GetKlines(ctx context.Context, symbol, interval string, startTime, endTime time.Time) ([]provider.Candle, error) {
	nativeInterval, err := mapInterval(interval)
	if err != nil {
		return nil, err
	}
	if startTime.IsZero() || endTime.IsZero() {
		return b.getKlinesPage(ctx, symbol, nativeInterval, startTime, endTime)
	}
	var all []provider.Candle
	cursor := startTime
	for {
		page, err := b.getKlinesPage(ctx, symbol, nativeInterval, cursor, endTime)
		if err != nil {
			return nil, err
		}
		if len(page) == 0 {
			break
		}
		all = append(all, page...)
		if len(page) < pageLimit {
			break
		}
		last := page[len(page)-1].OpenTime
		if !last.Before(endTime) {
			break
		}
		next := last.Add(time.Millisecond)
		if !next.After(cursor) || next.After(endTime) {
			break
		}
		cursor = next
	}
	return all, nil
}

func (b *Provider) getKlinesPage(ctx context.Context, symbol, interval string, startTime, endTime time.Time) ([]provider.Candle, error) {
	q := url.Values{
		"symbol":   {symbol},
		"interval": {interval},
		"limit":    {strconv.Itoa(pageLimit)},
	}
	if !startTime.IsZero() {
		q.Set("startTime", strconv.FormatInt(startTime.UnixMilli(), 10))
	}
	if !endTime.IsZero() {
		q.Set("endTime", strconv.FormatInt(endTime.UnixMilli(), 10))
	}
	endpoint := b.baseURL + "/api/v3/klines?" + q.Encode()
	body, err := b.get(ctx, endpoint)
	if err != nil {
		return nil, fmt.Errorf("get klines: %w", err)
	}
	var rows [][]json.RawMessage
	if err := json.Unmarshal(body, &rows); err != nil {
		return nil, fmt.Errorf("decode klines: %w", err)
	}
	candles := make([]provider.Candle, 0, len(rows))
	for i, row := range rows {
		if len(row) < 6 {
			return nil, fmt.Errorf("decode klines: row %d has %d fields, want at least 6", i, len(row))
		}
		candle, err := httpjson.ParseKlineRow(row, true, 5)
		if err != nil {
			return nil, fmt.Errorf("decode klines: row %d: %w", i, err)
		}
		candles = append(candles, candle)
	}
	return candles, nil
}

func (b *Provider) get(ctx context.Context, endpoint string) ([]byte, error) {
	return httpjson.Get(ctx, b.client, endpoint, b.Name(), httpjson.GetOptions{
		// 429 (Too Many Requests) and 418 (IP ban) must never be retried in a
		// loop: report immediately and let the caller fail over.
		RateLimitStatuses: []int{http.StatusTooManyRequests, http.StatusTeapot},
		MaxBodyBytes:      maxBodyBytes,
		OnHeader: func(h http.Header) {
			if weight := h.Get("X-MBX-USED-WEIGHT-1M"); weight != "" {
				if n, err := strconv.ParseInt(weight, 10, 64); err == nil {
					b.usedWeight.Store(n)
				}
			}
		},
	})
}
