// Package kraken implements the Kraken public market data provider.
package kraken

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
	// DefaultBaseURL is the public Kraken API endpoint.
	DefaultBaseURL = "https://api.kraken.com"
	defaultTimeout = 10 * time.Second
	maxBodyBytes   = 1 << 20
)

// intervalMap translates supported canonical kline intervals to Kraken's
// interval minutes. Kraken does not support 2h, 6h or 1M natively.
var intervalMap = map[string]string{
	"1m":  "1",
	"3m":  "3",
	"5m":  "5",
	"15m": "15",
	"30m": "30",
	"1h":  "60",
	"4h":  "240",
	"12h": "720",
	"1d":  "1440",
	"1w":  "10080",
}

// quoteAssets are matched longest-first so FDUSD wins over USD.
var quoteAssets = []string{
	"FDUSD", "USDT", "USDC", "TUSD", "USDP", "BUSD", "DAI",
	"USD", "EUR", "GBP", "BTC", "ETH",
}

// Provider fetches public market data from Kraken without API keys.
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

func (p *Provider) Name() string { return "kraken" }

func mapSymbol(symbol string) (string, error) {
	symbol = provider.NormalizeSymbol(symbol)
	for _, quote := range quoteAssets {
		if strings.HasSuffix(symbol, quote) {
			base := strings.TrimSuffix(symbol, quote)
			if !validAsset(base) {
				return "", fmt.Errorf("%w %q", provider.ErrUnsupportedSymbol, symbol)
			}
			if base == "BTC" {
				base = "XBT"
			}
			mappedQuote := quote
			if quote == "BTC" {
				mappedQuote = "XBT"
			}
			return base + mappedQuote, nil
		}
	}
	return "", fmt.Errorf("%w %q", provider.ErrUnsupportedSymbol, symbol)
}

func validAsset(asset string) bool {
	if asset == "" {
		return false
	}
	for _, r := range asset {
		if (r < 'A' || r > 'Z') && (r < '0' || r > '9') {
			return false
		}
	}
	return true
}

func mapInterval(interval string) (string, error) {
	mapped, ok := intervalMap[interval]
	if !ok {
		return "", fmt.Errorf("unsupported interval %q", interval)
	}
	return mapped, nil
}

func checkKrakenErrors(errs []string) error {
	if len(errs) == 0 {
		return nil
	}
	for _, msg := range errs {
		if strings.Contains(strings.ToLower(msg), "too many requests") {
			return &provider.RateLimitError{Provider: "kraken", StatusCode: http.StatusTooManyRequests}
		}
	}
	return fmt.Errorf("kraken error: %s", strings.Join(errs, "; "))
}

// GetCurrentPrice returns the latest price for symbol.
func (p *Provider) GetCurrentPrice(ctx context.Context, symbol string) (provider.Ticker, error) {
	canonical := provider.NormalizeSymbol(symbol)
	pair, err := mapSymbol(canonical)
	if err != nil {
		return provider.Ticker{}, err
	}
	q := url.Values{"pair": {pair}}
	endpoint := p.baseURL + "/0/public/Ticker?" + q.Encode()
	body, err := p.get(ctx, endpoint)
	if err != nil {
		return provider.Ticker{}, fmt.Errorf("get current price: %w", err)
	}
	var payload struct {
		Error  []string `json:"error"`
		Result map[string]struct {
			C []json.RawMessage `json:"c"`
		} `json:"result"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return provider.Ticker{}, fmt.Errorf("decode ticker: %w", err)
	}
	if err := checkKrakenErrors(payload.Error); err != nil {
		return provider.Ticker{}, err
	}
	if len(payload.Result) != 1 {
		return provider.Ticker{}, fmt.Errorf("decode ticker: unexpected result count %d for %s", len(payload.Result), canonical)
	}
	var item struct {
		C []json.RawMessage `json:"c"`
	}
	for _, value := range payload.Result {
		item = value
	}
	if len(item.C) == 0 {
		return provider.Ticker{}, fmt.Errorf("decode ticker: missing last trade price for %s", canonical)
	}
	price, err := httpjson.ParseJSONFloat(item.C[0])
	if err != nil {
		return provider.Ticker{}, fmt.Errorf("parse price: %w", err)
	}
	return provider.Ticker{
		Symbol:    canonical,
		Price:     price,
		Timestamp: time.Now().UTC(),
		Provider:  p.Name(),
	}, nil
}

// GetKlines returns normalized candlesticks for the requested range. Kraken
// OHLC rows are chronological; the endpoint returns at most the last 720
// candles for the interval, so older parts of a wider range are unavailable.
func (p *Provider) GetKlines(ctx context.Context, symbol, interval string, startTime, endTime time.Time) ([]provider.Candle, error) {
	pair, err := mapSymbol(symbol)
	if err != nil {
		return nil, err
	}
	krakenInterval, err := mapInterval(interval)
	if err != nil {
		return nil, err
	}
	q := url.Values{
		"pair":     {pair},
		"interval": {krakenInterval},
	}
	if !startTime.IsZero() {
		q.Set("since", strconv.FormatInt(startTime.Unix(), 10))
	}
	endpoint := p.baseURL + "/0/public/OHLC?" + q.Encode()
	body, err := p.get(ctx, endpoint)
	if err != nil {
		return nil, fmt.Errorf("get klines: %w", err)
	}
	var payload struct {
		Error  []string                   `json:"error"`
		Result map[string]json.RawMessage `json:"result"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, fmt.Errorf("decode klines: %w", err)
	}
	if err := checkKrakenErrors(payload.Error); err != nil {
		return nil, err
	}
	var rows [][]json.RawMessage
	for key, raw := range payload.Result {
		if key == "last" {
			continue
		}
		if err := json.Unmarshal(raw, &rows); err != nil {
			return nil, fmt.Errorf("decode klines: result %q: %w", key, err)
		}
		break
	}
	candles := make([]provider.Candle, 0, len(rows))
	for i, row := range rows {
		if len(row) < 7 {
			return nil, fmt.Errorf("decode klines: row %d has %d fields, want at least 7", i, len(row))
		}
		candle, err := httpjson.ParseKlineRow(row, false, 6)
		if err != nil {
			return nil, fmt.Errorf("decode klines: row %d: %w", i, err)
		}
		if !startTime.IsZero() && candle.OpenTime.Before(startTime) {
			continue
		}
		if !endTime.IsZero() && candle.OpenTime.After(endTime) {
			continue
		}
		candles = append(candles, candle)
	}
	return candles, nil
}

func (p *Provider) get(ctx context.Context, endpoint string) ([]byte, error) {
	return httpjson.Get(ctx, p.client, endpoint, p.Name(), httpjson.GetOptions{
		// Kraken signals rate limiting or bans with 429 or 403. Never retry in
		// a loop: report immediately and let the caller fail over.
		RateLimitStatuses: []int{http.StatusTooManyRequests, http.StatusForbidden},
		MaxBodyBytes:      maxBodyBytes,
	})
}
