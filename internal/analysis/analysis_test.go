package analysis

import (
	"math"
	"testing"

	"github.com/taodardev/btcpeek/provider"
)

func almostEqual(a, b float64) bool {
	return math.Abs(a-b) < 1e-9
}

func TestPercentChange(t *testing.T) {
	tests := []struct {
		name    string
		prev    float64
		curr    float64
		want    float64
		wantErr bool
	}{
		{"increase", 100, 110, 10, false},
		{"decrease", 200, 150, -25, false},
		{"zero previous", 0, 10, 0, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := PercentChange(tt.prev, tt.curr)
			if tt.wantErr {
				if err == nil {
					t.Fatal("expected error, got nil")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !almostEqual(got, tt.want) {
				t.Errorf("got %v, want %v", got, tt.want)
			}
		})
	}
}

func TestPercentChangeCandles(t *testing.T) {
	candles := []provider.Candle{
		{Open: 100, Close: 105},
		{Open: 105, Close: 110},
	}
	got, err := PercentChangeCandles(candles)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !almostEqual(got, 10) {
		t.Errorf("got %v, want 10", got)
	}
	if _, err := PercentChangeCandles(nil); err == nil {
		t.Error("expected error for empty series")
	}
}

func TestHighLowRange(t *testing.T) {
	candles := []provider.Candle{
		{High: 10, Low: 5},
		{High: 12, Low: 4},
		{High: 11, Low: 6},
	}
	high, ok := High(candles)
	if !ok || !almostEqual(high, 12) {
		t.Errorf("High = %v, %v; want 12, true", high, ok)
	}
	low, ok := Low(candles)
	if !ok || !almostEqual(low, 4) {
		t.Errorf("Low = %v, %v; want 4, true", low, ok)
	}
	rng, ok := Range(candles)
	if !ok || !almostEqual(rng, 8) {
		t.Errorf("Range = %v, %v; want 8, true", rng, ok)
	}

	if _, ok := High(nil); ok {
		t.Error("High(nil) should report no value")
	}
	if _, ok := Low(nil); ok {
		t.Error("Low(nil) should report no value")
	}
	if _, ok := Range(nil); ok {
		t.Error("Range(nil) should report no value")
	}
}

func TestMeanAndStdDev(t *testing.T) {
	values := []float64{2, 4, 4, 4, 5, 5, 7, 9}
	mean, err := Mean(values)
	if err != nil {
		t.Fatalf("Mean: %v", err)
	}
	if !almostEqual(mean, 5) {
		t.Errorf("Mean = %v, want 5", mean)
	}
	std, err := StdDev(values)
	if err != nil {
		t.Fatalf("StdDev: %v", err)
	}
	if !almostEqual(std, 2) {
		t.Errorf("StdDev = %v, want 2", std)
	}
	if _, err := Mean(nil); err == nil {
		t.Error("Mean(nil) expected error")
	}
	if _, err := StdDev(nil); err == nil {
		t.Error("StdDev(nil) expected error")
	}
}

func TestSMA(t *testing.T) {
	tests := []struct {
		name    string
		values  []float64
		period  int
		want    []float64
		wantErr bool
	}{
		{"period 3", []float64{1, 2, 3, 4, 5}, 3, []float64{2, 3, 4}, false},
		{"period 1 identity", []float64{2, 4, 6}, 1, []float64{2, 4, 6}, false},
		{"shorter than period", []float64{1, 2}, 3, []float64{}, false},
		{"invalid period", []float64{1, 2}, 0, nil, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := SMA(tt.values, tt.period)
			if tt.wantErr {
				if err == nil {
					t.Fatal("expected error, got nil")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if len(got) != len(tt.want) {
				t.Fatalf("len = %d, want %d (%v)", len(got), len(tt.want), got)
			}
			for i := range got {
				if !almostEqual(got[i], tt.want[i]) {
					t.Errorf("index %d: got %v, want %v", i, got[i], tt.want[i])
				}
			}
		})
	}
}
