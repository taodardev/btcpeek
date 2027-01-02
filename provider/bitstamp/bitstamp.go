// Package bitstamp implements the Bitstamp public market data provider.
package bitstamp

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
	// DefaultBaseURL is the public Bitstamp v2 API endpoint.
	DefaultBaseURL = "https://www.bitstamp.net"
	defaultTimeout = 10 * time.Second
	maxBodyBytes   = 1 << 20
	pageLimit      = 1000
)

// intervalMap translates supported canonical kline intervals to Bitstamp's
// OHLC step in seconds. Bitstamp does not support 1w or 1M natively.
var intervalMap = map[string]int64{
	"1m":  60,
	"3m":  180,
	"5m":  300,
	"15m": 900,
	"30m": 1800,
	"1h":  3600,
	"2h":  7200,
	"4h":  14400,
	"6h":  21600,
	"12h": 43200,
	"1d":  86400,
}

// quoteAssets are matched longest-first so USDT wins over USD.
var quoteAssets = []string{
	"USDT", "USDC", "USD", "EUR", "GBP", "BTC", "ETH",
}

// Provider fetches public market data from Bitstamp without API keys.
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

func (p *Provider) Name() string { return "bitstamp" }

func mapSymbol(symbol string) (string, error) {
	symbol = provider.NormalizeSymbol(symbol)
	for _, quote := range quoteAssets {
		if strings.HasSuffix(symbol, quote) {
			base := strings.TrimSuffix(symbol, quote)
			if !validAsset(base) {
				return "", fmt.Errorf("%w %q", provider.ErrUnsupportedSymbol, symbol)
			}
			return strings.ToLower(symbol), nil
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
	pair, err := mapSymbol(canonical)
	if err != nil {
		return provider.Ticker{}, err
	}
	endpoint := p.baseURL + "/api/v2/ticker/" + url.PathEscape(pair) + "/"
	body, err := p.get(ctx, endpoint)
	if err != nil {
		return provider.Ticker{}, fmt.Errorf("get current price: %w", err)
	}
	var payload struct {
		Last      string `json:"last"`
		Timestamp string `json:"timestamp"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return provider.Ticker{}, fmt.Errorf("decode ticker: %w", err)
	}
	if payload.Last == "" {
		return provider.Ticker{}, fmt.Errorf("decode ticker: missing last price for %s", canonical)
	}
	price, err := strconv.ParseFloat(payload.Last, 64)
	if err != nil {
		return provider.Ticker{}, fmt.Errorf("parse price %q: %w", payload.Last, err)
	}
	timestamp := time.Now().UTC()
	if payload.Timestamp != "" {
		seconds, err := strconv.ParseInt(payload.Timestamp, 10, 64)
		if err != nil {
			return provider.Ticker{}, fmt.Errorf("parse timestamp %q: %w", payload.Timestamp, err)
		}
		if seconds > 0 {
			timestamp = time.Unix(seconds, 0).UTC()
		}
	}
	return provider.Ticker{
		Symbol:    canonical,
		Price:     price,
		Timestamp: timestamp,
		Provider:  p.Name(),
	}, nil
}

// GetKlines returns normalized candlesticks for the requested range. Bitstamp
// OHLC rows are chronological; results are paginated forward from startTime
// when both bounds are set.
func (p *Provider) GetKlines(ctx context.Context, symbol, interval string, startTime, endTime time.Time) ([]provider.Candle, error) {
	pair, err := mapSymbol(symbol)
	if err != nil {
		return nil, err
	}
	step, err := mapInterval(interval)
	if err != nil {
		return nil, err
	}
	if startTime.IsZero() || endTime.IsZero() {
		return p.getKlinesPage(ctx, pair, step, startTime, endTime)
	}
	var all []provider.Candle
	cursor := startTime
	for {
		page, err := p.getKlinesPage(ctx, pair, step, cursor, endTime)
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
		next := last.Add(time.Second)
		if !next.After(cursor) || next.After(endTime) {
			break
		}
		cursor = next
	}
	return all, nil
}

type ohlcRow struct {
	Timestamp string `json:"timestamp"`
	Open      string `json:"open"`
	High      string `json:"high"`
	Low       string `json:"low"`
	Close     string `json:"close"`
	Volume    string `json:"volume"`
}

func (p *Provider) getKlinesPage(ctx context.Context, pair string, step int64, startTime, endTime time.Time) ([]provider.Candle, error) {
	q := url.Values{
		"step":  {strconv.FormatInt(step, 10)},
		"limit": {strconv.Itoa(pageLimit)},
	}
	if !startTime.IsZero() {
		q.Set("start", strconv.FormatInt(startTime.Unix(), 10))
	}
	if !endTime.IsZero() {
		q.Set("end", strconv.FormatInt(endTime.Unix(), 10))
	}
	endpoint := p.baseURL + "/api/v2/ohlc/" + url.PathEscape(pair) + "/?" + q.Encode()
	body, err := p.get(ctx, endpoint)
	if err != nil {
		return nil, fmt.Errorf("get klines: %w", err)
	}
	var payload struct {
		Data struct {
			OHLC []ohlcRow `json:"ohlc"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, fmt.Errorf("decode klines: %w", err)
	}
	candles := make([]provider.Candle, 0, len(payload.Data.OHLC))
	for i, row := range payload.Data.OHLC {
		candle, err := parseRow(row)
		if err != nil {
			return nil, fmt.Errorf("decode klines: row %d: %w", i, err)
		}
		candles = append(candles, candle)
	}
	return candles, nil
}

func parseRow(row ohlcRow) (provider.Candle, error) {
	seconds, err := strconv.ParseInt(row.Timestamp, 10, 64)
	if err != nil {
		return provider.Candle{}, fmt.Errorf("open time: %w", err)
	}
	open, err := strconv.ParseFloat(row.Open, 64)
	if err != nil {
		return provider.Candle{}, fmt.Errorf("open: %w", err)
	}
	high, err := strconv.ParseFloat(row.High, 64)
	if err != nil {
		return provider.Candle{}, fmt.Errorf("high: %w", err)
	}
	low, err := strconv.ParseFloat(row.Low, 64)
	if err != nil {
		return provider.Candle{}, fmt.Errorf("low: %w", err)
	}
	closePrice, err := strconv.ParseFloat(row.Close, 64)
	if err != nil {
		return provider.Candle{}, fmt.Errorf("close: %w", err)
	}
	volume, err := strconv.ParseFloat(row.Volume, 64)
	if err != nil {
		return provider.Candle{}, fmt.Errorf("volume: %w", err)
	}
	return provider.Candle{
		OpenTime: time.Unix(seconds, 0).UTC(),
		Open:     open,
		High:     high,
		Low:      low,
		Close:    closePrice,
		Volume:   volume,
	}, nil
}

func (p *Provider) get(ctx context.Context, endpoint string) ([]byte, error) {
	return httpjson.Get(ctx, p.client, endpoint, p.Name(), httpjson.GetOptions{
		// Bitstamp signals rate limiting or bans with 429 or 403. Never retry
		// in a loop: report immediately and let the caller fail over.
		RateLimitStatuses: []int{http.StatusTooManyRequests, http.StatusForbidden},
		MaxBodyBytes:      maxBodyBytes,
	})
}
