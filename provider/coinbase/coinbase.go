// Package coinbase implements the Coinbase Exchange public market data
// provider.
package coinbase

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
	// DefaultBaseURL is the public Coinbase Exchange API endpoint.
	DefaultBaseURL = "https://api.exchange.coinbase.com"
	defaultTimeout = 10 * time.Second
	maxBodyBytes   = 1 << 20
	// pageLimit is the maximum number of aggregations accepted per bounded
	// /candles request; wider ranges are fetched in backwards windows.
	pageLimit = 300
)

// intervalMap translates supported canonical kline intervals to Coinbase
// granularity in seconds. Coinbase Exchange only supports these granularities.
var intervalMap = map[string]int64{
	"1m":  60,
	"5m":  300,
	"15m": 900,
	"1h":  3600,
	"6h":  21600,
	"1d":  86400,
}

// quoteAssets maps canonical symbols to Coinbase product IDs. Longer quotes
// come first so suffixes such as USDT match before USD.
var quoteAssets = []string{
	"FDUSD", "USDT", "USDC", "TUSD", "USDP", "BUSD", "DAI",
	"USD", "EUR", "GBP", "BTC", "ETH",
}

// Provider fetches public market data from Coinbase Exchange without API keys.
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

func (p *Provider) Name() string { return "coinbase" }

func mapSymbol(symbol string) (string, error) {
	symbol = provider.NormalizeSymbol(symbol)
	for _, quote := range quoteAssets {
		if strings.HasSuffix(symbol, quote) {
			base := strings.TrimSuffix(symbol, quote)
			if !validAsset(base) {
				return "", fmt.Errorf("%w %q", provider.ErrUnsupportedSymbol, symbol)
			}
			return base + "-" + quote, nil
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

func mapInterval(interval string) (int64, error) {
	seconds, ok := intervalMap[interval]
	if !ok {
		return 0, fmt.Errorf("unsupported interval %q", interval)
	}
	return seconds, nil
}

// GetCurrentPrice returns the latest price for symbol.
func (p *Provider) GetCurrentPrice(ctx context.Context, symbol string) (provider.Ticker, error) {
	canonical := provider.NormalizeSymbol(symbol)
	productID, err := mapSymbol(canonical)
	if err != nil {
		return provider.Ticker{}, err
	}
	endpoint := p.baseURL + "/products/" + url.PathEscape(productID) + "/ticker"
	body, err := p.get(ctx, endpoint)
	if err != nil {
		return provider.Ticker{}, fmt.Errorf("get current price: %w", err)
	}
	var payload struct {
		Price json.RawMessage `json:"price"`
		Time  string          `json:"time"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return provider.Ticker{}, fmt.Errorf("decode ticker: %w", err)
	}
	if len(payload.Price) == 0 {
		return provider.Ticker{}, fmt.Errorf("decode ticker: missing price for %s", canonical)
	}
	price, err := httpjson.ParseJSONFloat(payload.Price)
	if err != nil {
		return provider.Ticker{}, fmt.Errorf("parse price: %w", err)
	}
	timestamp := time.Now().UTC()
	if payload.Time != "" {
		parsed, err := time.Parse(time.RFC3339Nano, payload.Time)
		if err != nil {
			return provider.Ticker{}, fmt.Errorf("parse timestamp %q: %w", payload.Time, err)
		}
		timestamp = parsed.UTC()
	}
	return provider.Ticker{
		Symbol:    canonical,
		Price:     price,
		Timestamp: timestamp,
		Provider:  p.Name(),
	}, nil
}

// GetKlines returns normalized candlesticks for the requested range. Coinbase
// Exchange returns /candles rows newest-first as [time, low, high, open, close,
// volume] with times in seconds and rejects bounded ranges spanning more than
// 300 aggregations. Rows are reversed into chronological order and ranges are
// paginated backwards in windows of up to 300 candles when start and/or end
// are set.
func (p *Provider) GetKlines(ctx context.Context, symbol, interval string, startTime, endTime time.Time) ([]provider.Candle, error) {
	productID, err := mapSymbol(symbol)
	if err != nil {
		return nil, err
	}
	granularity, err := mapInterval(interval)
	if err != nil {
		return nil, err
	}
	if startTime.IsZero() && endTime.IsZero() {
		return p.getKlinesPage(ctx, productID, granularity, time.Time{}, time.Time{})
	}
	cursorEnd := endTime
	if cursorEnd.IsZero() {
		cursorEnd = time.Now().UTC()
	}
	cursorEnd = cursorEnd.UTC().Truncate(time.Second)
	maxWindow := time.Duration(pageLimit) * time.Duration(granularity) * time.Second
	var all []provider.Candle
	seen := make(map[time.Time]bool)
	for {
		windowStart := cursorEnd.Add(-maxWindow)
		if !startTime.IsZero() && windowStart.Before(startTime) {
			windowStart = startTime
		}
		page, err := p.getKlinesPage(ctx, productID, granularity, windowStart, cursorEnd)
		if err != nil {
			return nil, err
		}
		filtered := make([]provider.Candle, 0, len(page))
		for _, candle := range page {
			if !startTime.IsZero() && candle.OpenTime.Before(startTime) {
				continue
			}
			if !endTime.IsZero() && candle.OpenTime.After(endTime) {
				continue
			}
			if seen[candle.OpenTime] {
				continue
			}
			seen[candle.OpenTime] = true
			filtered = append(filtered, candle)
		}
		if len(filtered) == 0 {
			break
		}
		all = append(filtered, all...)
		if startTime.IsZero() {
			break
		}
		oldest := filtered[0].OpenTime
		if !oldest.After(startTime) {
			break
		}
		nextEnd := oldest.Add(-time.Second)
		if nextEnd.Before(startTime) || !nextEnd.Before(cursorEnd) {
			break
		}
		cursorEnd = nextEnd
	}
	return all, nil
}

func (p *Provider) getKlinesPage(ctx context.Context, productID string, granularity int64, startTime, endTime time.Time) ([]provider.Candle, error) {
	q := url.Values{
		"granularity": {strconv.FormatInt(granularity, 10)},
	}
	if !startTime.IsZero() {
		q.Set("start", startTime.UTC().Format(time.RFC3339))
	}
	if !endTime.IsZero() {
		q.Set("end", endTime.UTC().Format(time.RFC3339))
	}
	endpoint := p.baseURL + "/products/" + url.PathEscape(productID) + "/candles?" + q.Encode()
	body, err := p.get(ctx, endpoint)
	if err != nil {
		return nil, fmt.Errorf("get klines: %w", err)
	}
	var rows [][]json.RawMessage
	if err := json.Unmarshal(body, &rows); err != nil {
		return nil, fmt.Errorf("decode klines: %w", err)
	}
	candles := make([]provider.Candle, 0, len(rows))
	// Coinbase Exchange returns rows newest-first.
	for i := len(rows) - 1; i >= 0; i-- {
		candle, err := parseCandleRow(rows[i])
		if err != nil {
			return nil, fmt.Errorf("decode klines: row %d: %w", i, err)
		}
		candles = append(candles, candle)
	}
	return candles, nil
}

// parseCandleRow decodes a Coinbase candle row ordered as
// [time, low, high, open, close, volume] with the time in seconds.
func parseCandleRow(row []json.RawMessage) (provider.Candle, error) {
	if len(row) < 6 {
		return provider.Candle{}, fmt.Errorf("row has %d fields, want at least 6", len(row))
	}
	openTime, err := httpjson.ParseJSONInt(row[0])
	if err != nil {
		return provider.Candle{}, fmt.Errorf("open time: %w", err)
	}
	low, err := httpjson.ParseJSONFloat(row[1])
	if err != nil {
		return provider.Candle{}, fmt.Errorf("low: %w", err)
	}
	high, err := httpjson.ParseJSONFloat(row[2])
	if err != nil {
		return provider.Candle{}, fmt.Errorf("high: %w", err)
	}
	open, err := httpjson.ParseJSONFloat(row[3])
	if err != nil {
		return provider.Candle{}, fmt.Errorf("open: %w", err)
	}
	closePrice, err := httpjson.ParseJSONFloat(row[4])
	if err != nil {
		return provider.Candle{}, fmt.Errorf("close: %w", err)
	}
	volume, err := httpjson.ParseJSONFloat(row[5])
	if err != nil {
		return provider.Candle{}, fmt.Errorf("volume: %w", err)
	}
	return provider.Candle{
		OpenTime: time.Unix(openTime, 0).UTC(),
		Open:     open,
		High:     high,
		Low:      low,
		Close:    closePrice,
		Volume:   volume,
	}, nil
}

func (p *Provider) get(ctx context.Context, endpoint string) ([]byte, error) {
	return httpjson.Get(ctx, p.client, endpoint, p.Name(), httpjson.GetOptions{
		// Coinbase Exchange signals rate limiting or bans with 429 or 403.
		// Never retry in a loop: report immediately and let the caller fail
		// over.
		RateLimitStatuses: []int{http.StatusTooManyRequests, http.StatusForbidden},
		MaxBodyBytes:      maxBodyBytes,
	})
}
