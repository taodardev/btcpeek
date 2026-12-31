// Package httpjson provides shared HTTP/JSON helpers for market-data
// providers: a bounded GET with per-provider rate-limit handling, the
// Retry-After parser, and the numeric/row decoders used across provider
// responses. Providers keep exchange-specific symbol/interval mapping and
// payload shapes local; only the transport and parsing boilerplate is shared.
package httpjson

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/taodardev/btcpeek/provider"
)

// DefaultMaxBodyBytes is the response body cap applied when MaxBodyBytes is
// not positive.
const DefaultMaxBodyBytes = 1 << 20

// GetOptions configures a bounded GET request.
type GetOptions struct {
	// RateLimitStatuses are HTTP statuses reported as *provider.RateLimitError
	// instead of a generic error. Providers never retry these in a loop.
	RateLimitStatuses []int
	// MaxBodyBytes caps the response body read; non-positive values select
	// DefaultMaxBodyBytes.
	MaxBodyBytes int64
	// OnHeader, when non-nil, is called with the response headers before the
	// body is read. It is used for rate-limit telemetry (for example Binance's
	// weight header).
	OnHeader func(http.Header)
}

// Get issues a GET request for endpoint and returns the bounded response body.
// Responses matching RateLimitStatuses become *provider.RateLimitError with
// any parsed Retry-After; other non-2xx responses return an error that embeds
// the trimmed body.
func Get(ctx context.Context, client *http.Client, endpoint, name string, opts GetOptions) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Accept", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("request failed: %w", err)
	}
	defer resp.Body.Close()

	if opts.OnHeader != nil {
		opts.OnHeader(resp.Header)
	}

	for _, status := range opts.RateLimitStatuses {
		if resp.StatusCode == status {
			return nil, &provider.RateLimitError{
				Provider:   name,
				StatusCode: resp.StatusCode,
				RetryAfter: ParseRetryAfter(resp.Header.Get("Retry-After")),
			}
		}
	}

	limit := opts.MaxBodyBytes
	if limit <= 0 {
		limit = DefaultMaxBodyBytes
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit))
	if err != nil {
		return nil, fmt.Errorf("read body: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("unexpected status %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return body, nil
}

// ParseRetryAfter parses a Retry-After header value into a duration. It
// accepts delta-seconds and HTTP-date forms and returns 0 for empty, invalid
// or non-positive values.
func ParseRetryAfter(value string) time.Duration {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0
	}
	if seconds, err := strconv.Atoi(value); err == nil {
		if seconds <= 0 {
			return 0
		}
		return time.Duration(seconds) * time.Second
	}
	if t, err := http.ParseTime(value); err == nil {
		if d := time.Until(t); d > 0 {
			return d
		}
	}
	return 0
}

// ParseJSONFloat decodes a JSON number that may be encoded as a string or a
// bare number into a float64.
func ParseJSONFloat(raw json.RawMessage) (float64, error) {
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return strconv.ParseFloat(s, 64)
	}
	var f float64
	if err := json.Unmarshal(raw, &f); err == nil {
		return f, nil
	}
	return 0, fmt.Errorf("cannot parse %s as number", string(raw))
}

// ParseJSONInt decodes a JSON number that may be encoded as a string or a bare
// number into an int64.
func ParseJSONInt(raw json.RawMessage) (int64, error) {
	var n int64
	if err := json.Unmarshal(raw, &n); err == nil {
		return n, nil
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return strconv.ParseInt(s, 10, 64)
	}
	return 0, fmt.Errorf("cannot parse %s as integer", string(raw))
}

// ParseKlineRow decodes a raw OHLCV row. openTimeMillis selects millisecond
// (Binance/Bybit/OKX) versus second (Kraken) timestamps, and volumeIndex
// selects the volume field (5 for the millisecond providers, 6 for Kraken).
func ParseKlineRow(row []json.RawMessage, openTimeMillis bool, volumeIndex int) (provider.Candle, error) {
	openTime, err := ParseJSONInt(row[0])
	if err != nil {
		return provider.Candle{}, fmt.Errorf("open time: %w", err)
	}
	open, err := ParseJSONFloat(row[1])
	if err != nil {
		return provider.Candle{}, fmt.Errorf("open: %w", err)
	}
	high, err := ParseJSONFloat(row[2])
	if err != nil {
		return provider.Candle{}, fmt.Errorf("high: %w", err)
	}
	low, err := ParseJSONFloat(row[3])
	if err != nil {
		return provider.Candle{}, fmt.Errorf("low: %w", err)
	}
	closePrice, err := ParseJSONFloat(row[4])
	if err != nil {
		return provider.Candle{}, fmt.Errorf("close: %w", err)
	}
	volume, err := ParseJSONFloat(row[volumeIndex])
	if err != nil {
		return provider.Candle{}, fmt.Errorf("volume: %w", err)
	}

	var openTimeT time.Time
	if openTimeMillis {
		openTimeT = time.UnixMilli(openTime).UTC()
	} else {
		openTimeT = time.Unix(openTime, 0).UTC()
	}
	return provider.Candle{
		OpenTime: openTimeT,
		Open:     open,
		High:     high,
		Low:      low,
		Close:    closePrice,
		Volume:   volume,
	}, nil
}
