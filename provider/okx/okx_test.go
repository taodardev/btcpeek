package okx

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

func TestOKXGetCurrentPrice(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v5/market/ticker" {
			t.Errorf("unexpected path %q", r.URL.Path)
		}
		if got := r.URL.Query().Get("instId"); got != "BTC-USDT" {
			t.Errorf("instId = %q, want BTC-USDT", got)
		}
		_, _ = w.Write([]byte(`{"code":"0","msg":"","data":[{"instType":"SPOT","instId":"BTC-USDT","last":"95420.50","ts":"1700000000123"}]}`))
	}))
	defer srv.Close()

	p := New(srv.URL, srv.Client())
	ticker, err := p.GetCurrentPrice(context.Background(), "btcusdt")
	if err != nil {
		t.Fatalf("GetCurrentPrice: %v", err)
	}
	if ticker.Symbol != "BTCUSDT" {
		t.Errorf("Symbol = %q, want BTCUSDT", ticker.Symbol)
	}
	if ticker.Price != 95420.50 {
		t.Errorf("Price = %v, want 95420.50", ticker.Price)
	}
	if ticker.Provider != "okx" {
		t.Errorf("Provider = %q, want okx", ticker.Provider)
	}
	wantTS := time.UnixMilli(1700000000123).UTC()
	if !ticker.Timestamp.Equal(wantTS) {
		t.Errorf("Timestamp = %v, want %v", ticker.Timestamp, wantTS)
	}
}

func TestOKXRateLimitDoesNotRetry(t *testing.T) {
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

func TestOKXErrorCodes(t *testing.T) {
	t.Run("parameter error", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{"code":"51000","msg":"Parameter bar error","data":[]}`))
		}))
		defer srv.Close()
		p := New(srv.URL, srv.Client())
		if _, err := p.GetCurrentPrice(context.Background(), "BTCUSDT"); err == nil || !strings.Contains(err.Error(), "51000") {
			t.Errorf("ticker error = %v, want code 51000", err)
		}
		if _, err := p.GetKlines(context.Background(), "BTCUSDT", "1h", time.Time{}, time.Time{}); err == nil || !strings.Contains(err.Error(), "51000") {
			t.Errorf("klines error = %v, want code 51000", err)
		}
	})

	t.Run("rate limit code", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{"code":"50011","msg":"Rate limit reached","data":[]}`))
		}))
		defer srv.Close()
		p := New(srv.URL, srv.Client())
		_, err := p.GetCurrentPrice(context.Background(), "BTCUSDT")
		var rl *provider.RateLimitError
		if !errors.As(err, &rl) {
			t.Fatalf("error %v is not *RateLimitError", err)
		}
	})
}

func TestOKXEmptyTickerData(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"code":"0","msg":"","data":[]}`))
	}))
	defer srv.Close()

	p := New(srv.URL, srv.Client())
	if _, err := p.GetCurrentPrice(context.Background(), "BTCUSDT"); err == nil {
		t.Fatal("expected error for empty ticker data")
	}
}

func TestOKXGetKlines(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v5/market/history-candles" {
			t.Errorf("unexpected path %q", r.URL.Path)
		}
		q := r.URL.Query()
		if got := q.Get("instId"); got != "BTC-USDT" {
			t.Errorf("instId = %q, want BTC-USDT", got)
		}
		if got := q.Get("bar"); got != "1H" {
			t.Errorf("bar = %q, want 1H", got)
		}
		if got := q.Get("limit"); got != "100" {
			t.Errorf("limit = %q, want 100", got)
		}
		if got := q.Get("before"); got != "1699999999999" {
			t.Errorf("before = %q, want 1699999999999", got)
		}
		if got := q.Get("after"); got != "1700003600001" {
			t.Errorf("after = %q, want 1700003600001", got)
		}
		// OKX returns rows newest-first.
		_, _ = w.Write([]byte(`{"code":"0","msg":"","data":[
			["1700003600000","105.0","110.0","90.0","106.0","12.5","0","0","1"],
			["1700000000000","100.0","110.0","90.0","105.0","12.5","0","0","1"]
		]}`))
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

func TestOKXGetKlinesPaginates(t *testing.T) {
	base := time.UnixMilli(1700000000000)
	minute := time.Minute
	endTime := base.Add(time.Duration(pageLimit) * minute)
	pageCalls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pageCalls++
		q := r.URL.Query()
		if got := q.Get("before"); got != fmt.Sprintf("%d", base.UnixMilli()-1) {
			t.Errorf("before = %q, want %d", got, base.UnixMilli()-1)
		}
		var rows []string
		switch pageCalls {
		case 1:
			if got := q.Get("after"); got != fmt.Sprintf("%d", endTime.UnixMilli()+1) {
				t.Errorf("page 1 after = %q, want %d", got, endTime.UnixMilli()+1)
			}
			// Newest-first page covering indices pageLimit..1.
			for i := pageLimit; i >= 1; i-- {
				openMs := base.Add(time.Duration(i) * minute).UnixMilli()
				rows = append(rows, fmt.Sprintf(`["%d","1","1","1","1","1","0","0","1"]`, openMs))
			}
		case 2:
			oldest := base.Add(minute)
			wantAfter := oldest.UnixMilli()
			if got := q.Get("after"); got != fmt.Sprintf("%d", wantAfter) {
				t.Errorf("page 2 after = %q, want %d", got, wantAfter)
			}
			rows = append(rows, fmt.Sprintf(`["%d","1","1","1","1","1","0","0","1"]`, base.UnixMilli()))
		default:
			t.Fatalf("unexpected page request %d", pageCalls)
		}
		_, _ = w.Write([]byte(`{"code":"0","msg":"","data":[` + strings.Join(rows, ",") + `]}`))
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

func TestOKXGetKlinesRejectsUnsupportedInput(t *testing.T) {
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
	for _, symbol := range []string{"", "BTC", "???USDT"} {
		if _, err := p.GetKlines(context.Background(), symbol, "1h", time.Time{}, time.Time{}); err == nil {
			t.Errorf("symbol %q: expected error", symbol)
		}
	}
	if calls != 0 {
		t.Errorf("server calls = %d, want 0", calls)
	}
}

func TestMapInterval(t *testing.T) {
	want := map[string]string{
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

func TestMapSymbol(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{"BTCUSDT", "BTC-USDT"},
		{" ethusdt ", "ETH-USDT"},
		{"BTCEUR", "BTC-EUR"},
		{"BTCFDUSD", "BTC-FDUSD"},
		{"SOLBTC", "SOL-BTC"},
	}
	for _, tc := range cases {
		got, err := mapSymbol(tc.in)
		if err != nil {
			t.Errorf("mapSymbol(%q): %v", tc.in, err)
			continue
		}
		if got != tc.want {
			t.Errorf("mapSymbol(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	for _, symbol := range []string{"", "BTC", "USDT", "NOPE", "???"} {
		if _, err := mapSymbol(symbol); !errors.Is(err, provider.ErrUnsupportedSymbol) {
			t.Errorf("mapSymbol(%q) error = %v, want ErrUnsupportedSymbol", symbol, err)
		}
	}
}
