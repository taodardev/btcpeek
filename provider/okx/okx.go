// Package okx implements the OKX public market data provider.
package okx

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
	// DefaultBaseURL is the public OKX v5 API endpoint.
	DefaultBaseURL = "https://www.okx.com"
	defaultTimeout = 10 * time.Second
	maxBodyBytes   = 1 << 20
	pageLimit      = 100
)

// intervalMap translates canonical kline intervals to OKX bar strings.
var intervalMap = map[string]string{
	"1m":  "1m",
	"3m":  "3m",
	"5m":  "5m",
	"15m": "15m",
	"30m": "30m",
	"1h":  "1H",
	"2h":  "2H",
	"4h":  "4H",
	"6h":  "6H",
	"12h": "12H",
	"1d":  "1D",
	"1w":  "1W",
	"1M":  "1M",
}

// quoteAssets maps canonical symbols to OKX instId values. Longer quotes come
// first so suffixes such as FDUSD match before USD.
var quoteAssets = []string{
	"FDUSD", "USDT", "USDC", "TUSD", "USDP", "BUSD", "DAI",
	"USD", "EUR", "GBP", "BTC", "ETH",
}

// Provider fetches public market data from OKX's v5 API without API keys.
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

func (p *Provider) Name() string { return "okx" }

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

func mapInterval(interval string) (string, error) {
	mapped, ok := intervalMap[interval]
	if !ok {
		return "", fmt.Errorf("unsupported interval %q", interval)
	}
	return mapped, nil
}

func checkOKXCode(code, msg string) error {
	if code == "0" {
		return nil
	}
	if code == "50011" {
		return &provider.RateLimitError{Provider: "okx", StatusCode: http.StatusTooManyRequests}
	}
	return fmt.Errorf("okx error %s: %s", code, msg)
}

// GetCurrentPrice returns the latest price for symbol.
func (p *Provider) GetCurrentPrice(ctx context.Context, symbol string) (provider.Ticker, error) {
	canonical := provider.NormalizeSymbol(symbol)
	instID, err := mapSymbol(canonical)
	if err != nil {
		return provider.Ticker{}, err
	}
	q := url.Values{"instId": {instID}}
	endpoint := p.baseURL + "/api/v5/market/ticker?" + q.Encode()
	body, err := p.get(ctx, endpoint)
	if err != nil {
		return provider.Ticker{}, fmt.Errorf("get current price: %w", err)
	}
	var payload struct {
		Code string `json:"code"`
		Msg  string `json:"msg"`
		Data []struct {
			InstID string `json:"instId"`
			Last   string `json:"last"`
			TS     string `json:"ts"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return provider.Ticker{}, fmt.Errorf("decode ticker: %w", err)
	}
	if err := checkOKXCode(payload.Code, payload.Msg); err != nil {
		return provider.Ticker{}, err
	}
	if len(payload.Data) == 0 {
		return provider.Ticker{}, fmt.Errorf("decode ticker: empty data for %s", canonical)
	}
	item := payload.Data[0]
	price, err := strconv.ParseFloat(item.Last, 64)
	if err != nil {
		return provider.Ticker{}, fmt.Errorf("parse price %q: %w", item.Last, err)
	}
	timestamp := time.Now().UTC()
	if item.TS != "" {
		ms, err := strconv.ParseInt(item.TS, 10, 64)
		if err != nil {
			return provider.Ticker{}, fmt.Errorf("parse timestamp %q: %w", item.TS, err)
		}
		if ms > 0 {
			timestamp = time.UnixMilli(ms).UTC()
		}
	}
	return provider.Ticker{
		Symbol:    canonical,
		Price:     price,
		Timestamp: timestamp,
		Provider:  p.Name(),
	}, nil
}

// GetKlines returns normalized candlesticks for the requested range. OKX
// returns klines newest-first; results are reversed into chronological order
// and paginated backwards from endTime when both bounds are set.
func (p *Provider) GetKlines(ctx context.Context, symbol, interval string, startTime, endTime time.Time) ([]provider.Candle, error) {
	instID, err := mapSymbol(symbol)
	if err != nil {
		return nil, err
	}
	bar, err := mapInterval(interval)
	if err != nil {
		return nil, err
	}
	if startTime.IsZero() || endTime.IsZero() {
		return p.getKlinesPage(ctx, instID, bar, startTime, endTime)
	}
	var all []provider.Candle
	end := endTime
	for {
		page, err := p.getKlinesPage(ctx, instID, bar, startTime, end)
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

func (p *Provider) getKlinesPage(ctx context.Context, instID, bar string, startTime, endTime time.Time) ([]provider.Candle, error) {
	q := url.Values{
		"instId": {instID},
		"bar":    {bar},
		"limit":  {strconv.Itoa(pageLimit)},
	}
	if !startTime.IsZero() {
		q.Set("before", strconv.FormatInt(startTime.Add(-time.Millisecond).UnixMilli(), 10))
	}
	if !endTime.IsZero() {
		q.Set("after", strconv.FormatInt(endTime.Add(time.Millisecond).UnixMilli(), 10))
	}
	endpoint := p.baseURL + "/api/v5/market/history-candles?" + q.Encode()
	body, err := p.get(ctx, endpoint)
	if err != nil {
		return nil, fmt.Errorf("get klines: %w", err)
	}
	var payload struct {
		Code string              `json:"code"`
		Msg  string              `json:"msg"`
		Data [][]json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, fmt.Errorf("decode klines: %w", err)
	}
	if err := checkOKXCode(payload.Code, payload.Msg); err != nil {
		return nil, err
	}
	rows := payload.Data
	candles := make([]provider.Candle, 0, len(rows))
	// OKX returns rows newest-first.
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

func (p *Provider) get(ctx context.Context, endpoint string) ([]byte, error) {
	return httpjson.Get(ctx, p.client, endpoint, p.Name(), httpjson.GetOptions{
		// OKX signals rate limiting or bans with 429 or 403. Never retry in a
		// loop: report immediately and let the caller fail over.
		RateLimitStatuses: []int{http.StatusTooManyRequests, http.StatusForbidden},
		MaxBodyBytes:      maxBodyBytes,
	})
}
