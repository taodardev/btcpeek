package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/taodardev/btcpeek/api"
	"github.com/taodardev/btcpeek/provider"
	"github.com/taodardev/btcpeek/service"
)

type fakeProvider struct {
	name        string
	calls       int
	klinesCalls int
	quote       provider.Ticker
	err         error
}

func (f *fakeProvider) Name() string { return f.name }

func (f *fakeProvider) GetCurrentPrice(ctx context.Context, symbol string) (provider.Ticker, error) {
	f.calls++
	if f.err != nil {
		return provider.Ticker{}, f.err
	}
	q := f.quote
	q.Symbol = symbol
	return q, nil
}

func (f *fakeProvider) GetKlines(ctx context.Context, symbol, interval string, start, end time.Time) ([]provider.Candle, error) {
	f.klinesCalls++
	if f.err != nil {
		return nil, f.err
	}
	return []provider.Candle{{Open: 1, High: 2, Low: 0.5, Close: 1.5, Volume: 10}}, nil
}

func TestHandlerAuthAndPrice(t *testing.T) {
	fp := &fakeProvider{name: "fake", quote: provider.Ticker{Price: 123.5}}
	svc := service.New(service.Options{Providers: []provider.MarketProvider{fp}, TTL: 30 * time.Second, DefaultSymbol: "BTCUSDT"})
	h := Handler(svc, "secret")

	req := httptest.NewRequest(http.MethodGet, api.PathPrice+"?symbol=BTCUSDT", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("status without token = %d, want 401", rec.Code)
	}
	if !bytes.Contains(rec.Body.Bytes(), []byte(`"code":"unauthorized"`)) {
		t.Errorf("error body = %s, want structured code", rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodGet, api.PathPrice+"?symbol=BTCUSDT", nil)
	req.Header.Set(api.TokenHeader, "secret")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	if !bytes.Contains(rec.Body.Bytes(), []byte(`"price":123.5`)) {
		t.Errorf("unexpected body: %s", rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodGet, api.PathPrice+"?symbol=BTCUSDT&refresh=1", nil)
	req.Header.Set(api.TokenHeader, "secret")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("refresh status = %d: %s", rec.Code, rec.Body.String())
	}
	if fp.calls != 2 {
		t.Errorf("provider calls = %d, want 2", fp.calls)
	}
}

func TestHandlerErrorCodeRateLimited(t *testing.T) {
	fp := &fakeProvider{name: "fake", err: &provider.RateLimitError{Provider: "fake", StatusCode: 429, RetryAfter: time.Minute}}
	svc := service.New(service.Options{Providers: []provider.MarketProvider{fp}, TTL: 30 * time.Second, DefaultSymbol: "BTCUSDT"})
	h := Handler(svc, "secret")

	req := httptest.NewRequest(http.MethodGet, api.PathPrice, nil)
	req.Header.Set(api.TokenHeader, "secret")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429", rec.Code)
	}
	if !bytes.Contains(rec.Body.Bytes(), []byte(`"code":"rate_limited"`)) {
		t.Errorf("body = %s, want rate_limited code", rec.Body.String())
	}

	// A second call is skipped because of the active cooldown; it must still
	// map to 429 through AllRateLimitedError.
	req = httptest.NewRequest(http.MethodGet, api.PathPrice+"?refresh=1", nil)
	req.Header.Set(api.TokenHeader, "secret")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("status during cooldown = %d, want 429", rec.Code)
	}
	if !bytes.Contains(rec.Body.Bytes(), []byte(`"code":"rate_limited"`)) {
		t.Errorf("body = %s, want rate_limited code", rec.Body.String())
	}
}

func TestHandlerStatusIncludesProviderHealth(t *testing.T) {
	fp := &fakeProvider{name: "fake", quote: provider.Ticker{Price: 123.5}}
	svc := service.New(service.Options{Providers: []provider.MarketProvider{fp}, TTL: 30 * time.Second, DefaultSymbol: "BTCUSDT"})
	h := Handler(svc, "secret")

	req := httptest.NewRequest(http.MethodGet, api.PathPrice, nil)
	req.Header.Set(api.TokenHeader, "secret")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("price status = %d: %s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodGet, api.PathStatus, nil)
	req.Header.Set(api.TokenHeader, "secret")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	var status api.StatusResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &status); err != nil {
		t.Fatalf("decode status: %v", err)
	}
	health, ok := status.ProviderHealth["fake"]
	if !ok || !health.OK || health.LastSeen == "" {
		t.Errorf("ProviderHealth[fake] = %+v (present=%v), want ok with last_seen", health, ok)
	}
}

func TestHandlerErrorCodeIgnoresUnrelatedCooldown(t *testing.T) {
	limited := &fakeProvider{name: "limited", err: &provider.RateLimitError{Provider: "limited", StatusCode: 429, RetryAfter: time.Minute}}
	healthy := &fakeProvider{name: "healthy", quote: provider.Ticker{Price: 100}}
	svc := service.New(service.Options{Providers: []provider.MarketProvider{limited, healthy}, TTL: 30 * time.Second, DefaultSymbol: "BTCUSDT"})
	h := Handler(svc, "secret")

	do := func(query string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, api.PathPrice+query, nil)
		req.Header.Set(api.TokenHeader, "secret")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	if rec := do("?symbol=ETHUSDT"); rec.Code != http.StatusOK {
		t.Fatalf("initial status = %d: %s", rec.Code, rec.Body.String())
	}
	healthy.err = errors.New("upstream broke")
	rec := do("?symbol=BTCUSDT")
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502: %s", rec.Code, rec.Body.String())
	}
	if !bytes.Contains(rec.Body.Bytes(), []byte(`"code":"upstream_error"`)) {
		t.Errorf("body = %s, want upstream_error code", rec.Body.String())
	}
}

func TestHandlerKlinesValidation(t *testing.T) {
	cases := []struct {
		name  string
		query string
		want  int
	}{
		{"missing interval", "?symbol=BTCUSDT", http.StatusBadRequest},
		{"unsupported interval", "?symbol=BTCUSDT&interval=60m", http.StatusBadRequest},
		{"invalid start", "?symbol=BTCUSDT&interval=1h&start=bad", http.StatusBadRequest},
		{"reversed range", "?symbol=BTCUSDT&interval=1h&start=2026-01-02T00:00:00Z&end=2026-01-01T00:00:00Z", http.StatusBadRequest},
		{"valid range", "?symbol=BTCUSDT&interval=1h&start=2026-01-01T00:00:00Z&end=2026-01-02T00:00:00Z", http.StatusOK},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fp := &fakeProvider{name: "fake", quote: provider.Ticker{Price: 1}}
			svc := service.New(service.Options{Providers: []provider.MarketProvider{fp}, TTL: 30 * time.Second, DefaultSymbol: "BTCUSDT"})
			h := Handler(svc, "secret")
			req := httptest.NewRequest(http.MethodGet, api.PathKlines+tc.query, nil)
			req.Header.Set(api.TokenHeader, "secret")
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != tc.want {
				t.Fatalf("status = %d, want %d: %s", rec.Code, tc.want, rec.Body.String())
			}
			wantCalls := 1
			if tc.want != http.StatusOK {
				wantCalls = 0
				if !bytes.Contains(rec.Body.Bytes(), []byte(`"code":"invalid_request"`)) {
					t.Errorf("body = %s, want invalid_request code", rec.Body.String())
				}
			}
			if fp.klinesCalls != wantCalls {
				t.Errorf("provider kline calls = %d, want %d", fp.klinesCalls, wantCalls)
			}
		})
	}
}

func TestHandlerKlinesInvalidStart(t *testing.T) {
	fp := &fakeProvider{name: "fake", quote: provider.Ticker{Price: 1}}
	svc := service.New(service.Options{Providers: []provider.MarketProvider{fp}, TTL: 30 * time.Second, DefaultSymbol: "BTCUSDT"})
	h := Handler(svc, "secret")

	req := httptest.NewRequest(http.MethodGet, api.PathKlines+"?symbol=BTCUSDT&interval=1h&start=bad", nil)
	req.Header.Set(api.TokenHeader, "secret")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
	if !bytes.Contains(rec.Body.Bytes(), []byte(`"code":"invalid_request"`)) {
		t.Errorf("body = %s, want invalid_request code", rec.Body.String())
	}
}
