package provider

import (
	"reflect"
	"testing"
)

func TestCanonicalIntervals(t *testing.T) {
	want := []string{
		"1m", "3m", "5m", "15m", "30m",
		"1h", "2h", "4h", "6h", "12h",
		"1d", "1w", "1M",
	}
	got := CanonicalIntervals()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("CanonicalIntervals() = %v, want %v", got, want)
	}
	got[0] = "mutated"
	if CanonicalIntervals()[0] != "1m" {
		t.Error("CanonicalIntervals returned a shared slice")
	}
}

func TestIsCanonicalInterval(t *testing.T) {
	cases := []struct {
		interval string
		want     bool
	}{
		{"1m", true},
		{"1h", true},
		{"1d", true},
		{"1w", true},
		{"1M", true},
		{"", false},
		{"60m", false},
		{"1H", false},
		{"d", false},
		{" 1h", false},
		{"1s", false},
	}
	for _, tc := range cases {
		t.Run(tc.interval, func(t *testing.T) {
			if got := IsCanonicalInterval(tc.interval); got != tc.want {
				t.Errorf("IsCanonicalInterval(%q) = %v, want %v", tc.interval, got, tc.want)
			}
		})
	}
}

func TestNormalizeSymbol(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{"btcusdt", "BTCUSDT"},
		{" ethusdt ", "ETHUSDT"},
		{"", ""},
		{"   ", ""},
	}
	for _, tc := range cases {
		if got := NormalizeSymbol(tc.in); got != tc.want {
			t.Errorf("NormalizeSymbol(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
