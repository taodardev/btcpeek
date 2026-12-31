// Package client is a thin client for the local btcpeek daemon. Long-lived
// processes can embed it to read cached market data in sub-millisecond time.
package client

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"time"

	"github.com/taodardev/btcpeek/api"
	"github.com/taodardev/btcpeek/internal/local"
	"github.com/taodardev/btcpeek/provider"
)

// APIError reports an error status returned by a reachable daemon.
type APIError struct {
	StatusCode int
	Code       string
	Message    string
}

func (e *APIError) Error() string {
	if e.Message == "" {
		return fmt.Sprintf("daemon returned HTTP %d", e.StatusCode)
	}
	if e.Code == "" {
		return fmt.Sprintf("daemon: %s (HTTP %d)", e.Message, e.StatusCode)
	}
	return fmt.Sprintf("daemon: %s: %s (HTTP %d)", e.Code, e.Message, e.StatusCode)
}

// Client talks to the local daemon over its socket or loopback address.
type Client struct {
	endpoint local.Endpoint
	http     *http.Client
}

// New resolves the daemon endpoint and builds a client. It returns an error
// when the daemon is not running (metadata missing).
func New() (*Client, error) {
	ep, err := local.Resolve()
	if err != nil {
		return nil, err
	}
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, ep.Network, ep.Address)
		},
		MaxIdleConns:        8,
		MaxIdleConnsPerHost: 8,
		IdleConnTimeout:     60 * time.Second,
		DisableCompression:  true,
	}
	return &Client{
		endpoint: ep,
		http: &http.Client{
			Transport: transport,
			Timeout:   5 * time.Second,
		},
	}, nil
}

func (c *Client) do(ctx context.Context, path string, q url.Values, out any) error {
	target := "http://btcpeek" + path
	if len(q) > 0 {
		target += "?" + q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return err
	}
	req.Header.Set(api.TokenHeader, c.endpoint.Token)

	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		var payload api.ErrorResponse
		_ = json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&payload)
		return &APIError{StatusCode: resp.StatusCode, Code: payload.Error.Code, Message: payload.Error.Message}
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// Price returns the current quote for symbol and whether it came from cache.
func (c *Client) Price(ctx context.Context, symbol string) (provider.Ticker, bool, error) {
	q := url.Values{}
	if symbol != "" {
		q.Set("symbol", symbol)
	}
	return c.price(ctx, q)
}

// Refresh forces an upstream fetch for symbol, bypassing fresh cache.
func (c *Client) Refresh(ctx context.Context, symbol string) (provider.Ticker, bool, error) {
	q := url.Values{api.QueryRefresh: {"1"}}
	if symbol != "" {
		q.Set("symbol", symbol)
	}
	return c.price(ctx, q)
}

func (c *Client) price(ctx context.Context, q url.Values) (provider.Ticker, bool, error) {
	var resp api.PriceResponse
	if err := c.do(ctx, api.PathPrice, q, &resp); err != nil {
		return provider.Ticker{}, false, err
	}
	return provider.Ticker{
		Symbol:    resp.Symbol,
		Price:     resp.Price,
		Timestamp: resp.Timestamp,
		Provider:  resp.Provider,
	}, resp.Cached, nil
}

// Klines returns candlesticks for the requested range.
func (c *Client) Klines(ctx context.Context, symbol, interval string, start, end time.Time) ([]provider.Candle, error) {
	q := url.Values{"symbol": {symbol}, "interval": {interval}}
	if !start.IsZero() {
		q.Set("start", start.UTC().Format(time.RFC3339))
	}
	if !end.IsZero() {
		q.Set("end", end.UTC().Format(time.RFC3339))
	}
	var resp api.KlinesResponse
	if err := c.do(ctx, api.PathKlines, q, &resp); err != nil {
		return nil, err
	}
	return resp.Candles, nil
}

// Status returns daemon diagnostics.
func (c *Client) Status(ctx context.Context) (api.StatusResponse, error) {
	var resp api.StatusResponse
	if err := c.do(ctx, api.PathStatus, nil, &resp); err != nil {
		return api.StatusResponse{}, err
	}
	return resp, nil
}

// Ping checks that the daemon is reachable and authenticated.
func (c *Client) Ping(ctx context.Context) error {
	return c.do(ctx, api.PathHealth, nil, &struct{}{})
}
