package kraken

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/taodardev/btcpeek/provider"
)

func TestKrakenGetCurrentPrice(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/0/public/Ticker" {
			t.Errorf("unexpected path %q", r.URL.Path)
		}
		if got := r.URL.Query().Get("pair"); got != "XBTUSDT" {
			t.Errorf("pair = %q, want XBTUSDT", got)
		}
		_, _ = w.Write([]byte(`{"error":[],"result":{"XBTUSDT":{"c":["95420.50","0.001"],"v":["1","2"]}}}`))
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
	if ticker.Provider != "kraken" {
		t.Errorf("Provider = %q, want kraken", ticker.Provider)
	}
	if ticker.Timestamp.IsZero() {
		t.Error("Timestamp is zero")
	}
}

func TestKrakenRateLimitDoesNotRetry(t *testing.T) {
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

func TestKrakenErrors(t *testing.T) {
	t.Run("api error", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{"error":["EQuery:Unknown asset pair"],"result":{}}`))
		}))
		defer srv.Close()
		p := New(srv.URL, srv.Client())
		if _, err := p.GetCurrentPrice(context.Background(), "BTCUSDT"); err == nil || !strings.Contains(err.Error(), "Unknown asset pair") {
			t.Errorf("ticker error = %v, want Unknown asset pair", err)
		}
		if _, err := p.GetKlines(context.Background(), "BTCUSDT", "1h", time.Time{}, time.Time{}); err == nil || !strings.Contains(err.Error(), "Unknown asset pair") {
			t.Errorf("klines error = %v, want Unknown asset pair", err)
		}
	})

	t.Run("rate limit message", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{"error":["EGeneral:Too many requests"],"result":{}}`))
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

func TestKrakenGetKlines(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/0/public/OHLC" {
			t.Errorf("unexpected path %q", r.URL.Path)
		}
		q := r.URL.Query()
		if got := q.Get("pair"); got != "XBTUSDT" {
			t.Errorf("pair = %q, want XBTUSDT", got)
		}
		if got := q.Get("interval"); got != "60" {
			t.Errorf("interval = %q, want 60", got)
		}
		if got := q.Get("since"); got != "1700000000" {
			t.Errorf("since = %q, want 1700000000", got)
		}
		// Kraken rows are chronological; row[5] is vwap, row[6] is volume.
		_, _ = w.Write([]byte(`{"error":[],"result":{"XBTUSDT":[
			[1699999900,"99.0","100.0","98.0","99.5","99.0","1.0",10],
			[1700000000,"100.0","110.0","90.0","105.0","101.0","12.5",20],
			[1700003600,"105.0","110.0","90.0","106.0","104.0","7.5",30]
		],"last":1700003600}}`))
	}))
	defer srv.Close()

	p := New(srv.URL, srv.Client())
	start := time.Unix(1700000000, 0).UTC()
	end := time.Unix(1700003600, 0).UTC()
	candles, err := p.GetKlines(context.Background(), "BTCUSDT", "1h", start, end)
	if err != nil {
		t.Fatalf("GetKlines: %v", err)
	}
	if len(candles) != 2 {
		t.Fatalf("len = %d, want 2 (rows filtered to range)", len(candles))
	}
	if !candles[0].OpenTime.Equal(start) || !candles[1].OpenTime.Equal(end) {
		t.Errorf("OpenTimes = %v, %v; want %v, %v", candles[0].OpenTime, candles[1].OpenTime, start, end)
	}
	if candles[0].Open != 100 || candles[0].High != 110 || candles[0].Low != 90 || candles[0].Close != 105 || candles[0].Volume != 12.5 {
		t.Errorf("unexpected candle values: %+v", candles[0])
	}
}

func TestKrakenGetKlinesRejectsUnsupportedInput(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
	}))
	defer srv.Close()

	p := New(srv.URL, srv.Client())
	for _, interval := range []string{"", "2h", "6h", "1M", "60m", "d"} {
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
	for interval, expected := range want {
		if !provider.IsCanonicalInterval(interval) {
			t.Fatalf("interval %q is not canonical", interval)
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
	for _, interval := range provider.CanonicalIntervals() {
		if _, ok := want[interval]; ok {
			continue
		}
		if _, err := mapInterval(interval); err == nil {
			t.Errorf("mapInterval(%q): expected unsupported error", interval)
		}
	}
	for _, interval := range []string{"", "60m", "1H", "d", "2d"} {
		if _, err := mapInterval(interval); err == nil {
			t.Errorf("mapInterval(%q): expected error", interval)
		}
	}
}

func TestMapSymbol(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{"BTCUSDT", "XBTUSDT"},
		{" ethusd ", "ETHUSD"},
		{"BTCEUR", "XBTEUR"},
		{"ETHUSDT", "ETHUSDT"},
		{"SOLBTC", "SOLXBT"},
		{"BTCFDUSD", "XBTFDUSD"},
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
