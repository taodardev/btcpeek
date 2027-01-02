package coinbase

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

func TestCoinbaseGetCurrentPrice(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/products/BTC-USDT/ticker" {
			t.Errorf("unexpected path %q", r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"price":"95420.50","time":"2026-12-31T14:53:36.322045038Z"}`))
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
	if ticker.Provider != "coinbase" {
		t.Errorf("Provider = %q, want coinbase", ticker.Provider)
	}
	wantTime := time.Date(2026, 12, 31, 14, 53, 36, 322045038, time.UTC)
	if !ticker.Timestamp.Equal(wantTime) {
		t.Errorf("Timestamp = %v, want %v", ticker.Timestamp, wantTime)
	}
}

func TestCoinbaseRateLimitDoesNotRetry(t *testing.T) {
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

func TestCoinbaseErrors(t *testing.T) {
	t.Run("upstream error", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"message":"NotFound"}`))
		}))
		defer srv.Close()
		p := New(srv.URL, srv.Client())
		if _, err := p.GetCurrentPrice(context.Background(), "BTCUSDT"); err == nil || !strings.Contains(err.Error(), "NotFound") {
			t.Errorf("ticker error = %v, want NotFound", err)
		}
		if _, err := p.GetKlines(context.Background(), "BTCUSDT", "1h", time.Time{}, time.Time{}); err == nil || !strings.Contains(err.Error(), "NotFound") {
			t.Errorf("klines error = %v, want NotFound", err)
		}
	})

	t.Run("missing price", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{"time":"2026-12-31T14:53:36Z"}`))
		}))
		defer srv.Close()
		p := New(srv.URL, srv.Client())
		if _, err := p.GetCurrentPrice(context.Background(), "BTCUSDT"); err == nil || !strings.Contains(err.Error(), "missing price") {
			t.Errorf("error = %v, want missing price", err)
		}
	})

	t.Run("invalid timestamp", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{"price":"1","time":"not-a-time"}`))
		}))
		defer srv.Close()
		p := New(srv.URL, srv.Client())
		if _, err := p.GetCurrentPrice(context.Background(), "BTCUSDT"); err == nil || !strings.Contains(err.Error(), "parse timestamp") {
			t.Errorf("error = %v, want parse timestamp", err)
		}
	})

	t.Run("short kline row", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`[[1700000000,90,110,100,105]]`))
		}))
		defer srv.Close()
		p := New(srv.URL, srv.Client())
		if _, err := p.GetKlines(context.Background(), "BTCUSDT", "1h", time.Time{}, time.Time{}); err == nil || !strings.Contains(err.Error(), "want at least 6") {
			t.Errorf("error = %v, want short row error", err)
		}
	})
}

func TestCoinbaseGetKlines(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/products/BTC-USDT/candles" {
			t.Errorf("unexpected path %q", r.URL.Path)
		}
		q := r.URL.Query()
		if got := q.Get("granularity"); got != "3600" {
			t.Errorf("granularity = %q, want 3600", got)
		}
		if got := q.Get("start"); got != "2023-11-14T22:13:20Z" {
			t.Errorf("start = %q, want 2023-11-14T22:13:20Z", got)
		}
		if got := q.Get("end"); got != "2023-11-14T23:13:20Z" {
			t.Errorf("end = %q, want 2023-11-14T23:13:20Z", got)
		}
		// Coinbase rows are newest-first as [time, low, high, open, close, volume].
		_, _ = w.Write([]byte(`[
			[1700003600,"80.0","120.0","100.0","101.0","3.5"],
			[1700000000,"90.0","110.0","100.0","105.0","12.5"]
		]`))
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
		t.Fatalf("len = %d, want 2", len(candles))
	}
	if !candles[0].OpenTime.Equal(start) || !candles[1].OpenTime.Equal(end) {
		t.Errorf("OpenTimes = %v, %v; want %v, %v", candles[0].OpenTime, candles[1].OpenTime, start, end)
	}
	if candles[0].Open != 100 || candles[0].High != 110 || candles[0].Low != 90 || candles[0].Close != 105 || candles[0].Volume != 12.5 {
		t.Errorf("unexpected first candle values: %+v", candles[0])
	}
	if candles[1].Open != 100 || candles[1].High != 120 || candles[1].Low != 80 || candles[1].Close != 101 || candles[1].Volume != 3.5 {
		t.Errorf("unexpected second candle values: %+v", candles[1])
	}
}

func TestCoinbaseGetKlinesPagination(t *testing.T) {
	end := time.Unix(1700000000, 0).UTC()
	start := end.Add(-310 * 24 * time.Hour)
	var starts, ends []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if got := q.Get("granularity"); got != "86400" {
			t.Errorf("granularity = %q, want 86400", got)
		}
		starts = append(starts, q.Get("start"))
		ends = append(ends, q.Get("end"))
		row := func(ts time.Time) string {
			sec := ts.Unix()
			return fmt.Sprintf(`[%d,"%d","%d","%d","%d","1.0"]`, sec, sec-2, sec+2, sec-1, sec)
		}
		switch len(starts) {
		case 1:
			// Newest page. Rows are newest-first; the oldest row is end-2d so
			// the provider must request an older window next.
			_, _ = w.Write([]byte("[" + row(end.Add(-24*time.Hour)) + "," + row(end.Add(-48*time.Hour)) + "]"))
		case 2:
			// Older page, including a duplicate of the previous oldest row to
			// exercise deduplication, plus a row exactly at start.
			_, _ = w.Write([]byte("[" + row(end.Add(-48*time.Hour)) + "," + row(start.Add(24*time.Hour)) + "," + row(start) + "]"))
		default:
			t.Errorf("unexpected extra request: start=%q end=%q", q.Get("start"), q.Get("end"))
		}
	}))
	defer srv.Close()

	p := New(srv.URL, srv.Client())
	candles, err := p.GetKlines(context.Background(), "BTCUSDT", "1d", start, end)
	if err != nil {
		t.Fatalf("GetKlines: %v", err)
	}
	if len(starts) != 2 {
		t.Fatalf("requests = %d, want 2", len(starts))
	}
	if starts[0] != end.Add(-300*24*time.Hour).Format(time.RFC3339) || ends[0] != end.Format(time.RFC3339) {
		t.Errorf("first window = [%s, %s], want [%s, %s]", starts[0], ends[0], end.Add(-300*24*time.Hour).Format(time.RFC3339), end.Format(time.RFC3339))
	}
	wantSecondEnd := end.Add(-48 * time.Hour).Add(-time.Second).Format(time.RFC3339)
	if ends[1] != wantSecondEnd {
		t.Errorf("second window end = %s, want %s", ends[1], wantSecondEnd)
	}
	wantTimes := []time.Time{
		start,
		start.Add(24 * time.Hour),
		end.Add(-48 * time.Hour),
		end.Add(-24 * time.Hour),
	}
	if len(candles) != len(wantTimes) {
		t.Fatalf("len = %d, want %d: %+v", len(candles), len(wantTimes), candles)
	}
	for i, want := range wantTimes {
		if !candles[i].OpenTime.Equal(want) {
			t.Errorf("candles[%d].OpenTime = %v, want %v", i, candles[i].OpenTime, want)
		}
	}
}

func TestCoinbaseGetKlinesUnbounded(t *testing.T) {
	t.Run("no bounds", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			q := r.URL.Query()
			if q.Get("start") != "" || q.Get("end") != "" {
				t.Errorf("unexpected bounds: start=%q end=%q", q.Get("start"), q.Get("end"))
			}
			_, _ = w.Write([]byte(`[[1700003600,80,120,100,101,3.5],[1700000000,90,110,100,105,12.5]]`))
		}))
		defer srv.Close()
		p := New(srv.URL, srv.Client())
		candles, err := p.GetKlines(context.Background(), "BTCUSDT", "1h", time.Time{}, time.Time{})
		if err != nil {
			t.Fatalf("GetKlines: %v", err)
		}
		if len(candles) != 2 || !candles[0].OpenTime.Equal(time.Unix(1700000000, 0)) {
			t.Fatalf("unexpected candles: %+v", candles)
		}
	})

	t.Run("end only", func(t *testing.T) {
		end := time.Unix(1700000000, 0).UTC()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			q := r.URL.Query()
			wantStart := end.Add(-300 * time.Hour).Format(time.RFC3339)
			if q.Get("start") != wantStart {
				t.Errorf("start = %q, want %q", q.Get("start"), wantStart)
			}
			if q.Get("end") != end.Format(time.RFC3339) {
				t.Errorf("end = %q, want %q", q.Get("end"), end.Format(time.RFC3339))
			}
			_, _ = w.Write([]byte(`[[1700000000,90,110,100,105,12.5]]`))
		}))
		defer srv.Close()
		p := New(srv.URL, srv.Client())
		if _, err := p.GetKlines(context.Background(), "BTCUSDT", "1h", time.Time{}, end); err != nil {
			t.Fatalf("GetKlines: %v", err)
		}
	})
}

func TestCoinbaseGetKlinesRejectsUnsupportedInput(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
	}))
	defer srv.Close()

	p := New(srv.URL, srv.Client())
	for _, interval := range []string{"", "3m", "30m", "2h", "4h", "12h", "1w", "1M", "60m", "1H", "d"} {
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
	want := map[string]int64{
		"1m":  60,
		"5m":  300,
		"15m": 900,
		"1h":  3600,
		"6h":  21600,
		"1d":  86400,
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
			t.Errorf("mapInterval(%q) = %d, want %d", interval, got, expected)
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
		{"BTCUSDT", "BTC-USDT"},
		{" ethusd ", "ETH-USD"},
		{"ETHUSDT", "ETH-USDT"},
		{"ETHUSDC", "ETH-USDC"},
		{"SOLBTC", "SOL-BTC"},
		{"BTCFDUSD", "BTC-FDUSD"},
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
