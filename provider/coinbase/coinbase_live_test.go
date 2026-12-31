//go:build live

package coinbase

import (
	"context"
	"testing"
	"time"
)

func TestLiveCoinbase(t *testing.T) {
	p := New("", nil)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	ticker, err := p.GetCurrentPrice(ctx, "BTCUSDT")
	if err != nil {
		t.Fatalf("GetCurrentPrice: %v", err)
	}
	if ticker.Symbol != "BTCUSDT" || ticker.Price <= 0 || ticker.Provider != "coinbase" || ticker.Timestamp.IsZero() {
		t.Fatalf("unexpected ticker: %+v", ticker)
	}

	end := time.Now().UTC().Truncate(time.Hour).Add(-time.Hour)
	start := end.Add(-2 * time.Hour)
	candles, err := p.GetKlines(ctx, "BTCUSDT", "1h", start, end)
	if err != nil {
		t.Fatalf("GetKlines: %v", err)
	}
	if len(candles) == 0 {
		t.Fatal("GetKlines returned no candles")
	}
	for i, c := range candles {
		if c.High < c.Low || c.Volume < 0 {
			t.Fatalf("invalid candle %d: %+v", i, c)
		}
		if i > 0 && !c.OpenTime.After(candles[i-1].OpenTime) {
			t.Fatalf("candles not chronological at %d: %v then %v", i, candles[i-1].OpenTime, c.OpenTime)
		}
	}
}
