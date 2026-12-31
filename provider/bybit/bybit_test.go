package bybit

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/taodardev/btcpeek/provider"
)

func TestBybitGetCurrentPrice(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v5/market/tickers" {
			t.Errorf("unexpected path %q", r.URL.Path)
		}
		if got := r.URL.Query().Get("category"); got != "spot" {
			t.Errorf("category = %q, want spot", got)
		}
		if got := r.URL.Query().Get("symbol"); got != "BTCUSDT" {
			t.Errorf("symbol = %q, want BTCUSDT", got)
		}
		_, _ = w.Write([]byte(`{"retCode":0,"retMsg":"OK","result":{"category":"spot","list":[{"symbol":"BTCUSDT","lastPrice":"95420.50"}]},"retExtInfo":{},"time":1700000000000}`))
	}))
	defer srv.Close()

	p := New(srv.URL, srv.Client())
	ticker, err := p.GetCurrentPrice(context.Background(), "BTCUSDT")
	if err != nil {
		t.Fatalf("GetCurrentPrice: %v", err)
	}
	if ticker.Symbol != "BTCUSDT" {
		t.Errorf("Symbol = %q, want BTCUSDT", ticker.Symbol)
	}
	if ticker.Price != 95420.50 {
		t.Errorf("Price = %v, want 95420.50", ticker.Price)
	}
	if ticker.Provider != "bybit" {
		t.Errorf("Provider = %q, want bybit", ticker.Provider)
	}
	wantTS := time.UnixMilli(1700000000000).UTC()
	if !ticker.Timestamp.Equal(wantTS) {
		t.Errorf("Timestamp = %v, want %v", ticker.Timestamp, wantTS)
	}
}

func TestBybitRateLimitDoesNotRetry(t *testing.T) {
	for _, status := range []int{http.StatusTooManyRequests, http.StatusForbidden} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			calls := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				w.Header().Set("Retry-After", "120")
				w.WriteHeader(status)
			}))
			defer srv.Close()

			p := New(srv.URL, srv.Client())
			_, err := p.GetCurrentPrice(context.Background(), "BTCUSDT")
			if err == nil {
				t.Fatal("expected error, got nil")
			}
			var rl *provider.RateLimitError
			if !errors.As(err, &rl) {
				t.Fatalf("error %v is not *RateLimitError", err)
			}
			if rl.StatusCode != status {
				t.Errorf("StatusCode = %d, want %d", rl.StatusCode, status)
			}
			if rl.RetryAfter != 120*time.Second {
				t.Errorf("RetryAfter = %v, want 120s", rl.RetryAfter)
			}
			if calls != 1 {
				t.Errorf("server called %d times, want exactly 1 (no retries)", calls)
			}
		})
	}
}

func TestBybitRetCodeError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"retCode":10001,"retMsg":"Invalid symbol","result":{}}`))
	}))
	defer srv.Close()

	p := New(srv.URL, srv.Client())
	if _, err := p.GetCurrentPrice(context.Background(), "NOPE"); err == nil || !strings.Contains(err.Error(), "10001") {
		t.Errorf("ticker error = %v, want retCode 10001", err)
	}
	if _, err := p.GetKlines(context.Background(), "NOPE", "1h", time.Time{}, time.Time{}); err == nil || !strings.Contains(err.Error(), "10001") {
		t.Errorf("klines error = %v, want retCode 10001", err)
	}
}

func TestBybitEmptyTickerList(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"retCode":0,"retMsg":"OK","result":{"list":[]}}`))
	}))
	defer srv.Close()

	p := New(srv.URL, srv.Client())
	if _, err := p.GetCurrentPrice(context.Background(), "NOPE"); err == nil {
		t.Fatal("expected error for empty ticker list")
	}
}

func TestBybitGetKlines(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v5/market/kline" {
			t.Errorf("unexpected path %q", r.URL.Path)
		}
		q := r.URL.Query()
		if got := q.Get("category"); got != "spot" {
			t.Errorf("category = %q, want spot", got)
		}
		if got := q.Get("symbol"); got != "BTCUSDT" {
			t.Errorf("symbol = %q, want BTCUSDT", got)
		}
		if got := q.Get("interval"); got != "60" {
			t.Errorf("interval = %q, want 60", got)
		}
		if got := q.Get("start"); got != "1700000000000" {
			t.Errorf("start = %q, want 1700000000000", got)
		}
		if got := q.Get("end"); got != "1700003600000" {
			t.Errorf("end = %q, want 1700003600000", got)
		}
		if got := q.Get("limit"); got != "1000" {
			t.Errorf("limit = %q, want 1000", got)
		}
		// Bybit returns rows newest-first.
		_, _ = w.Write([]byte(`{"retCode":0,"retMsg":"OK","result":{"category":"spot","symbol":"BTCUSDT","list":[
			["1700003600000","105.0","110.0","90.0","106.0","12.5","0"],
			["1700000000000","100.0","110.0","90.0","105.0","12.5","0"]
		]},"time":1700003600001}`))
	}))
	defer srv.Close()

	p := New(srv.URL, srv.Client())
	start := time.UnixMilli(1700000000000)
	end := time.UnixMilli(1700003600000)
	candles, err := p.GetKlines(context.Background(), "BTCUSDT", "1h", start, end)
	if err != nil {
		t.Fatalf("GetKlines: %v", err)
	}
	if len(candles) != 2 {
		t.Fatalf("len = %d, want 2", len(candles))
	}
	if !candles[0].OpenTime.Equal(start.UTC()) {
		t.Errorf("candles[0].OpenTime = %v, want %v", candles[0].OpenTime, start.UTC())
	}
	if !candles[1].OpenTime.Equal(end.UTC()) {
		t.Errorf("candles[1].OpenTime = %v, want %v", candles[1].OpenTime, end.UTC())
	}
	if candles[0].Open != 100 || candles[0].Close != 105 || candles[0].Volume != 12.5 {
		t.Errorf("unexpected first candle values: %+v", candles[0])
	}
	if candles[1].Open != 105 || candles[1].Close != 106 || candles[1].Volume != 12.5 {
		t.Errorf("unexpected second candle values: %+v", candles[1])
	}
}

func TestBybitGetKlinesPaginates(t *testing.T) {
	base := time.UnixMilli(1700000000000)
	minute := time.Minute
	endTime := base.Add(time.Duration(pageLimit) * minute)
	pageCalls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pageCalls++
		q := r.URL.Query()
		if got := q.Get("start"); got != fmt.Sprintf("%d", base.UnixMilli()) {
			t.Errorf("start = %q, want %d", got, base.UnixMilli())
		}
		var rows []string
		switch pageCalls {
		case 1:
			if got := q.Get("end"); got != fmt.Sprintf("%d", endTime.UnixMilli()) {
				t.Errorf("page 1 end = %q, want %d", got, endTime.UnixMilli())
			}
			// Newest-first page covering indices pageLimit..1.
			for i := pageLimit; i >= 1; i-- {
				openMs := base.Add(time.Duration(i) * minute).UnixMilli()
				rows = append(rows, fmt.Sprintf(`["%d","1","1","1","1","1"]`, openMs))
			}
		case 2:
			wantEnd := base.Add(minute - time.Millisecond).UnixMilli()
			if got := q.Get("end"); got != fmt.Sprintf("%d", wantEnd) {
				t.Errorf("page 2 end = %q, want %d", got, wantEnd)
			}
			rows = append(rows, fmt.Sprintf(`["%d","1","1","1","1","1"]`, base.UnixMilli()))
		default:
			t.Fatalf("unexpected page request %d", pageCalls)
		}
		_, _ = w.Write([]byte(`{"retCode":0,"retMsg":"OK","result":{"list":[` + strings.Join(rows, ",") + `]}}`))
	}))
	defer srv.Close()

	p := New(srv.URL, srv.Client())
	candles, err := p.GetKlines(context.Background(), "BTCUSDT", "1m", base, endTime)
	if err != nil {
		t.Fatalf("GetKlines: %v", err)
	}
	if len(candles) != pageLimit+1 {
		t.Fatalf("len = %d, want %d", len(candles), pageLimit+1)
	}
	if !candles[0].OpenTime.Equal(base.UTC()) {
		t.Errorf("first OpenTime = %v, want %v", candles[0].OpenTime, base.UTC())
	}
	if !candles[len(candles)-1].OpenTime.Equal(endTime.UTC()) {
		t.Errorf("last OpenTime = %v, want %v", candles[len(candles)-1].OpenTime, endTime.UTC())
	}
	for i := 1; i < len(candles); i++ {
		if !candles[i].OpenTime.After(candles[i-1].OpenTime) {
			t.Fatalf("candles not chronological at %d: %v then %v", i, candles[i-1].OpenTime, candles[i].OpenTime)
		}
	}
	if pageCalls != 2 {
		t.Errorf("page calls = %d, want 2", pageCalls)
	}
}

func TestBybitGetKlinesRejectsUnsupportedInterval(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
	}))
	defer srv.Close()

	p := New(srv.URL, srv.Client())
	for _, interval := range []string{"", "60m", "1H", "d", "2d"} {
		if _, err := p.GetKlines(context.Background(), "BTCUSDT", interval, time.Time{}, time.Time{}); err == nil {
			t.Errorf("interval %q: expected error", interval)
		}
	}
	if calls != 0 {
		t.Errorf("server calls = %d, want 0", calls)
	}
}

func TestMapInterval(t *testing.T) {
	want := map[string]string{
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
	canonical := provider.CanonicalIntervals()
	if len(want) != len(canonical) {
		t.Fatalf("intervalMap has %d entries, canonical set has %d", len(want), len(canonical))
	}
	for _, interval := range canonical {
		expected, ok := want[interval]
		if !ok {
			t.Fatalf("canonical interval %q missing from expected map", interval)
		}
		got, err := mapInterval(interval)
		if err != nil {
			t.Errorf("mapInterval(%q): %v", interval, err)
			continue
		}
		if got != expected {
			t.Errorf("mapInterval(%q) = %q, want %q", interval, got, expected)
		}
	}
	for _, interval := range []string{"", "60m", "1H", "d", "w", "m", "2d"} {
		if _, err := mapInterval(interval); err == nil {
			t.Errorf("mapInterval(%q): expected error", interval)
		}
	}
}
