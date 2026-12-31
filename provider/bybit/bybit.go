// Package bybit implements the Bybit public market data provider.
package bybit

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/taodardev/btcpeek/provider"
	"github.com/taodardev/btcpeek/provider/internal/httpjson"
)

const (
	// DefaultBaseURL is the public Bybit v5 API endpoint.
	DefaultBaseURL = "https://api.bybit.com"
	defaultTimeout = 10 * time.Second
	maxBodyBytes   = 1 << 20
	pageLimit      = 1000
)

// intervalMap translates canonical kline intervals to Bybit v5 interval
// strings.
var intervalMap = map[string]string{
	"1m":  "1",
	"3m":  "3",
	"5m":  "5",
	"15m": "15",
	"30m": "30",
	"1h":  "60",
	"2h":  "120",
	"4h":  "240",
	"6h":  "360",
	"12h": "720",
	"1d":  "D",
	"1w":  "W",
	"1M":  "M",
}

// Provider fetches public market data from Bybit's v5 API without API keys.
type Provider struct {
	baseURL string
	client  *http.Client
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

func (b *Provider) Name() string { return "bybit" }

func mapInterval(interval string) (string, error) {
	mapped, ok := intervalMap[interval]
	if !ok {
		return "", fmt.Errorf("unsupported interval %q", interval)
	}
	return mapped, nil
}

// GetCurrentPrice returns the latest price for symbol.
func (b *Provider) GetCurrentPrice(ctx context.Context, symbol string) (provider.Ticker, error) {
	q := url.Values{"category": {"spot"}, "symbol": {symbol}}
	endpoint := b.baseURL + "/v5/market/tickers?" + q.Encode()
	body, err := b.get(ctx, endpoint)
	if err != nil {
		return provider.Ticker{}, fmt.Errorf("get current price: %w", err)
	}
	var payload struct {
		RetCode int    `json:"retCode"`
		RetMsg  string `json:"retMsg"`
		Result  struct {
			List []struct {
				Symbol    string `json:"symbol"`
				LastPrice string `json:"lastPrice"`
			} `json:"list"`
		} `json:"result"`
		Time int64 `json:"time"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return provider.Ticker{}, fmt.Errorf("decode ticker: %w", err)
	}
	if payload.RetCode != 0 {
		return provider.Ticker{}, fmt.Errorf("bybit error %d: %s", payload.RetCode, payload.RetMsg)
	}
	if len(payload.Result.List) == 0 {
		return provider.Ticker{}, fmt.Errorf("decode ticker: empty list for %s", symbol)
	}
	item := payload.Result.List[0]
	price, err := strconv.ParseFloat(item.LastPrice, 64)
	if err != nil {
		return provider.Ticker{}, fmt.Errorf("parse price %q: %w", item.LastPrice, err)
	}
	if item.Symbol == "" {
		item.Symbol = symbol
	}
	timestamp := time.Now().UTC()
	if payload.Time > 0 {
		timestamp = time.UnixMilli(payload.Time).UTC()
	}
	return provider.Ticker{
		Symbol:    item.Symbol,
		Price:     price,
		Timestamp: timestamp,
		Provider:  b.Name(),
	}, nil
}

// GetKlines returns normalized candlesticks for the requested range. Bybit
// returns klines newest-first; results are reversed into chronological order
// and paginated backwards from endTime when both bounds are set.
func (b *Provider) GetKlines(ctx context.Context, symbol, interval string, startTime, endTime time.Time) ([]provider.Candle, error) {
	nativeInterval, err := mapInterval(interval)
	if err != nil {
		return nil, err
	}
	if startTime.IsZero() || endTime.IsZero() {
		return b.getKlinesPage(ctx, symbol, nativeInterval, startTime, endTime)
	}
	var all []provider.Candle
	end := endTime
	for {
		page, err := b.getKlinesPage(ctx, symbol, nativeInterval, startTime, end)
		if err != nil {
			return nil, err
		}
		if len(page) == 0 {
			break
		}
		all = append(page, all...)
		if len(page) < pageLimit {
			break
		}
		oldest := page[0].OpenTime
		if !oldest.After(startTime) {
			break
		}
		nextEnd := oldest.Add(-time.Millisecond)
		if !nextEnd.Before(end) || nextEnd.Before(startTime) {
			break
		}
		end = nextEnd
	}
	return all, nil
}

func (b *Provider) getKlinesPage(ctx context.Context, symbol, interval string, startTime, endTime time.Time) ([]provider.Candle, error) {
	q := url.Values{
		"category": {"spot"},
		"symbol":   {symbol},
		"interval": {interval},
		"limit":    {strconv.Itoa(pageLimit)},
	}
	if !startTime.IsZero() {
		q.Set("start", strconv.FormatInt(startTime.UnixMilli(), 10))
	}
	if !endTime.IsZero() {
		q.Set("end", strconv.FormatInt(endTime.UnixMilli(), 10))
	}
	endpoint := b.baseURL + "/v5/market/kline?" + q.Encode()
	body, err := b.get(ctx, endpoint)
	if err != nil {
		return nil, fmt.Errorf("get klines: %w", err)
	}
	var payload struct {
		RetCode int    `json:"retCode"`
		RetMsg  string `json:"retMsg"`
		Result  struct {
			List [][]json.RawMessage `json:"list"`
		} `json:"result"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, fmt.Errorf("decode klines: %w", err)
	}
	if payload.RetCode != 0 {
		return nil, fmt.Errorf("bybit error %d: %s", payload.RetCode, payload.RetMsg)
	}
	rows := payload.Result.List
	candles := make([]provider.Candle, 0, len(rows))
	// Bybit returns rows newest-first.
	for i := len(rows) - 1; i >= 0; i-- {
		row := rows[i]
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
		// Bybit signals rate limiting or IP bans with 429 or 403. Never retry
		// in a loop: report immediately and let the caller fail over.
		RateLimitStatuses: []int{http.StatusTooManyRequests, http.StatusForbidden},
		MaxBodyBytes:      maxBodyBytes,
	})
}
