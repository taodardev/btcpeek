package binance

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

func TestBinanceGetCurrentPrice(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v3/ticker/price" {
			t.Errorf("unexpected path %q", r.URL.Path)
		}
		if got := r.URL.Query().Get("symbol"); got != "BTCUSDT" {
			t.Errorf("symbol = %q, want BTCUSDT", got)
		}
		w.Header().Set("X-MBX-USED-WEIGHT-1M", "7")
		_, _ = w.Write([]byte(`{"symbol":"BTCUSDT","price":"95420.50"}`))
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
	if ticker.Provider != "binance" {
		t.Errorf("Provider = %q, want binance", ticker.Provider)
	}
	if ticker.Timestamp.IsZero() {
		t.Error("Timestamp is zero")
	}
	if got := p.UsedWeight(); got != 7 {
		t.Errorf("UsedWeight = %d, want 7", got)
	}
}

func TestBinanceRateLimitDoesNotRetry(t *testing.T) {
	for _, status := range []int{http.StatusTooManyRequests, http.StatusTeapot} {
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

func TestBinanceGetKlines(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v3/klines" {
			t.Errorf("unexpected path %q", r.URL.Path)
		}
		if got := r.URL.Query().Get("interval"); got != "1h" {
			t.Errorf("interval = %q, want 1h", got)
		}
		if got := r.URL.Query().Get("startTime"); got != "1700000000000" {
			t.Errorf("startTime = %q, want 1700000000000", got)
		}
		if got := r.URL.Query().Get("endTime"); got != "1700003600000" {
			t.Errorf("endTime = %q, want 1700003600000", got)
		}
		_, _ = w.Write([]byte(`[[1700000000000,"100.0","110.0","90.0","105.0","12.5",1700003599999,"0",0,"0","0","0"]]`))
	}))
	defer srv.Close()

	p := New(srv.URL, srv.Client())
	start := time.UnixMilli(1700000000000)
	end := time.UnixMilli(1700003600000)
	candles, err := p.GetKlines(context.Background(), "BTCUSDT", "1h", start, end)
	if err != nil {
		t.Fatalf("GetKlines: %v", err)
	}
	if len(candles) != 1 {
		t.Fatalf("len = %d, want 1", len(candles))
	}
	c := candles[0]
	if !c.OpenTime.Equal(start.UTC()) {
		t.Errorf("OpenTime = %v, want %v", c.OpenTime, start.UTC())
	}
	if c.Open != 100 || c.High != 110 || c.Low != 90 || c.Close != 105 || c.Volume != 12.5 {
		t.Errorf("unexpected candle values: %+v", c)
	}
}

func TestBinanceGetKlinesPaginates(t *testing.T) {
	base := time.UnixMilli(1700000000000)
	pageCalls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pageCalls++
		var rows []string
		switch pageCalls {
		case 1:
			if got := r.URL.Query().Get("startTime"); got != "1700000000000" {
				t.Errorf("page 1 startTime = %q", got)
			}
			for i := 0; i < pageLimit; i++ {
				openMs := base.Add(time.Duration(i) * time.Minute).UnixMilli()
				rows = append(rows, fmt.Sprintf(`[%d,"1","1","1","1","1"]`, openMs))
			}
		case 2:
			lastPage1 := base.Add(time.Duration(pageLimit-1) * time.Minute)
			wantStart := lastPage1.Add(time.Millisecond).UnixMilli()
			if got := r.URL.Query().Get("startTime"); got != fmt.Sprintf("%d", wantStart) {
				t.Errorf("page 2 startTime = %q, want %d", got, wantStart)
			}
			openMs := base.Add(time.Duration(pageLimit) * time.Minute).UnixMilli()
			rows = append(rows, fmt.Sprintf(`[%d,"1","1","1","1","1"]`, openMs))
		default:
			t.Fatalf("unexpected page request %d", pageCalls)
		}
		_, _ = w.Write([]byte("[" + strings.Join(rows, ",") + "]"))
	}))
	defer srv.Close()

	p := New(srv.URL, srv.Client())
	start := base
	end := base.Add(time.Duration(pageLimit) * time.Minute)
	candles, err := p.GetKlines(context.Background(), "BTCUSDT", "1m", start, end)
	if err != nil {
		t.Fatalf("GetKlines: %v", err)
	}
	if len(candles) != pageLimit+1 {
		t.Errorf("len = %d, want %d", len(candles), pageLimit+1)
	}
	if pageCalls != 2 {
		t.Errorf("page calls = %d, want 2", pageCalls)
	}
}

func TestMapInterval(t *testing.T) {
	for _, interval := range provider.CanonicalIntervals() {
		got, err := mapInterval(interval)
		if err != nil {
			t.Errorf("mapInterval(%q): %v", interval, err)
			continue
		}
		if got != interval {
			t.Errorf("mapInterval(%q) = %q", interval, got)
		}
	}
}

func TestBinanceGetKlinesRejectsUnsupportedInterval(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
	}))
	defer srv.Close()

	p := New(srv.URL, srv.Client())
	for _, interval := range []string{"", "60m", "1H", "2d"} {
		if _, err := p.GetKlines(context.Background(), "BTCUSDT", interval, time.Time{}, time.Time{}); err == nil {
			t.Errorf("interval %q: expected error", interval)
		}
	}
	if calls != 0 {
		t.Errorf("server calls = %d, want 0", calls)
	}
}

func TestBinanceGetKlinesStopsOnRateLimit(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()

	p := New(srv.URL, srv.Client())
	_, err := p.GetKlines(context.Background(), "BTCUSDT", "1h", time.Unix(1700000000, 0), time.Unix(1800000000, 0))
	if err == nil {
		t.Fatal("expected rate limit error")
	}
	var rl *provider.RateLimitError
	if !errors.As(err, &rl) {
		t.Fatalf("error %v is not *RateLimitError", err)
	}
	if calls != 1 {
		t.Errorf("server calls = %d, want 1", calls)
	}
}
