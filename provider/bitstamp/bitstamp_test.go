package bitstamp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/taodardev/btcpeek/provider"
)

func writeOHLC(t *testing.T, w http.ResponseWriter, rows []ohlcRow) {
	t.Helper()
	payload := struct {
		Data struct {
			Pair string    `json:"pair"`
			OHLC []ohlcRow `json:"ohlc"`
		} `json:"data"`
	}{}
	payload.Data.Pair = "BTC/USDT"
	payload.Data.OHLC = rows
	if err := json.NewEncoder(w).Encode(payload); err != nil {
		t.Errorf("encode response: %v", err)
	}
}

func makeRow(ts time.Time, i int) ohlcRow {
	return ohlcRow{
		Timestamp: strconv.FormatInt(ts.Unix(), 10),
		Open:      strconv.Itoa(100 + i),
		High:      strconv.Itoa(110 + i),
		Low:       strconv.Itoa(90 + i),
		Close:     strconv.Itoa(105 + i),
		Volume:    "1.5",
	}
}

func TestBitstampGetCurrentPrice(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v2/ticker/btcusdt/" {
			t.Errorf("unexpected path %q", r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"timestamp":"1700000000","last":"95420.50","market_type":"SPOT"}`))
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
	if ticker.Provider != "bitstamp" {
		t.Errorf("Provider = %q, want bitstamp", ticker.Provider)
	}
	if want := time.Unix(1700000000, 0).UTC(); !ticker.Timestamp.Equal(want) {
		t.Errorf("Timestamp = %v, want %v", ticker.Timestamp, want)
	}
}

func TestBitstampRateLimitDoesNotRetry(t *testing.T) {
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

func TestBitstampErrors(t *testing.T) {
	t.Run("upstream error", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"Pair not found"}`))
		}))
		defer srv.Close()
		p := New(srv.URL, srv.Client())
		if _, err := p.GetCurrentPrice(context.Background(), "BTCUSDT"); err == nil || !strings.Contains(err.Error(), "Pair not found") {
			t.Errorf("ticker error = %v, want Pair not found", err)
		}
		if _, err := p.GetKlines(context.Background(), "BTCUSDT", "1h", time.Time{}, time.Time{}); err == nil || !strings.Contains(err.Error(), "Pair not found") {
			t.Errorf("klines error = %v, want Pair not found", err)
		}
	})

	t.Run("missing price", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{"timestamp":"1700000000"}`))
		}))
		defer srv.Close()
		p := New(srv.URL, srv.Client())
		if _, err := p.GetCurrentPrice(context.Background(), "BTCUSDT"); err == nil || !strings.Contains(err.Error(), "missing last price") {
			t.Errorf("error = %v, want missing last price", err)
		}
	})

	t.Run("invalid timestamp", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{"last":"1","timestamp":"not-a-time"}`))
		}))
		defer srv.Close()
		p := New(srv.URL, srv.Client())
		if _, err := p.GetCurrentPrice(context.Background(), "BTCUSDT"); err == nil || !strings.Contains(err.Error(), "parse timestamp") {
			t.Errorf("error = %v, want parse timestamp", err)
		}
	})

	t.Run("invalid kline row", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{"data":{"ohlc":[{"timestamp":"bad","open":"1","high":"1","low":"1","close":"1","volume":"1"}]}}`))
		}))
		defer srv.Close()
		p := New(srv.URL, srv.Client())
		if _, err := p.GetKlines(context.Background(), "BTCUSDT", "1h", time.Time{}, time.Time{}); err == nil || !strings.Contains(err.Error(), "open time") {
			t.Errorf("error = %v, want open time", err)
		}
	})
}

func TestBitstampGetKlines(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v2/ohlc/btcusdt/" {
			t.Errorf("unexpected path %q", r.URL.Path)
		}
		q := r.URL.Query()
		if got := q.Get("step"); got != "3600" {
			t.Errorf("step = %q, want 3600", got)
		}
		if got := q.Get("limit"); got != "1000" {
			t.Errorf("limit = %q, want 1000", got)
		}
		if got := q.Get("start"); got != "1700000000" {
			t.Errorf("start = %q, want 1700000000", got)
		}
		if got := q.Get("end"); got != "1700003600" {
			t.Errorf("end = %q, want 1700003600", got)
		}
		_, _ = w.Write([]byte(`{"data":{"pair":"BTC/USDT","ohlc":[` +
			`{"timestamp":"1700000000","open":"100.0","high":"110.0","low":"90.0","close":"105.0","volume":"12.5"},` +
			`{"timestamp":"1700003600","open":"105.0","high":"115.0","low":"95.0","close":"112.0","volume":"3.5"}]}}`))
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
	if candles[1].Open != 105 || candles[1].High != 115 || candles[1].Low != 95 || candles[1].Close != 112 || candles[1].Volume != 3.5 {
		t.Errorf("unexpected second candle values: %+v", candles[1])
	}
}

func TestBitstampGetKlinesPagination(t *testing.T) {
	start := time.Unix(1700000000, 0).UTC()
	end := start.Add(1001 * time.Hour)
	var starts []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		starts = append(starts, q.Get("start"))
		var rows []ohlcRow
		switch len(starts) {
		case 1:
			for i := 0; i < pageLimit; i++ {
				rows = append(rows, makeRow(start.Add(time.Duration(i)*time.Hour), i))
			}
		case 2:
			rows = append(rows,
				makeRow(start.Add(1000*time.Hour), 1000),
				makeRow(start.Add(1001*time.Hour), 1001),
			)
		default:
			t.Errorf("unexpected extra request: start=%q", q.Get("start"))
		}
		writeOHLC(t, w, rows)
	}))
	defer srv.Close()

	p := New(srv.URL, srv.Client())
	candles, err := p.GetKlines(context.Background(), "BTCUSDT", "1h", start, end)
	if err != nil {
		t.Fatalf("GetKlines: %v", err)
	}
	if len(starts) != 2 {
		t.Fatalf("requests = %d, want 2", len(starts))
	}
	if starts[0] != strconv.FormatInt(start.Unix(), 10) {
		t.Errorf("first start = %q, want %d", starts[0], start.Unix())
	}
	wantSecondStart := strconv.FormatInt(start.Add(999*time.Hour).Add(time.Second).Unix(), 10)
	if starts[1] != wantSecondStart {
		t.Errorf("second start = %q, want %q", starts[1], wantSecondStart)
	}
	if len(candles) != 1002 {
		t.Fatalf("len = %d, want 1002", len(candles))
	}
	if !candles[0].OpenTime.Equal(start) || !candles[len(candles)-1].OpenTime.Equal(end) {
		t.Errorf("range = [%v, %v], want [%v, %v]", candles[0].OpenTime, candles[len(candles)-1].OpenTime, start, end)
	}
}

func TestBitstampGetKlinesUnbounded(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("start") != "" || q.Get("end") != "" {
			t.Errorf("unexpected bounds: start=%q end=%q", q.Get("start"), q.Get("end"))
		}
		writeOHLC(t, w, []ohlcRow{makeRow(time.Unix(1700000000, 0), 0)})
	}))
	defer srv.Close()

	p := New(srv.URL, srv.Client())
	candles, err := p.GetKlines(context.Background(), "BTCUSDT", "1h", time.Time{}, time.Time{})
	if err != nil {
		t.Fatalf("GetKlines: %v", err)
	}
	if len(candles) != 1 || !candles[0].OpenTime.Equal(time.Unix(1700000000, 0)) {
		t.Fatalf("unexpected candles: %+v", candles)
	}
}

func TestBitstampGetKlinesRejectsUnsupportedInput(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
	}))
	defer srv.Close()

	p := New(srv.URL, srv.Client())
	for _, interval := range []string{"", "1w", "1M", "60m", "1H", "d", "3d"} {
		if _, err := p.GetKlines(context.Background(), "BTCUSDT", interval, time.Time{}, time.Time{}); err == nil {
			t.Errorf("interval %q: expected error", interval)
		}
	}
	for _, symbol := range []string{"", "BTC", "???USDT", "BTCUSDTX"} {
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
	for _, interval := range []string{"", "60m", "1H", "d", "3d"} {
		if _, err := mapInterval(interval); err == nil {
			t.Errorf("mapInterval(%q): expected error", interval)
		}
	}
}

func TestMapSymbol(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{"BTCUSDT", "btcusdt"},
		{" ethusd ", "ethusd"},
		{"ETHUSDT", "ethusdt"},
		{"ETHUSDC", "ethusdc"},
		{"SOLBTC", "solbtc"},
		{"BTCEUR", "btceur"},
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
