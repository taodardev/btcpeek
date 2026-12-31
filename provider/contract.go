package provider

import "strings"

// canonicalIntervals is the canonical kline interval set accepted by
// MarketProvider.GetKlines, in ascending duration order. Providers translate
// these values to their native interval strings.
var canonicalIntervals = []string{
	"1m", "3m", "5m", "15m", "30m",
	"1h", "2h", "4h", "6h", "12h",
	"1d", "1w", "1M",
}

// CanonicalIntervals returns a copy of the canonical kline interval set.
func CanonicalIntervals() []string {
	return append([]string(nil), canonicalIntervals...)
}

// IsCanonicalInterval reports whether interval is one of the canonical kline
// intervals. The comparison is case-sensitive ("1m" is minutes, "1M" months).
func IsCanonicalInterval(interval string) bool {
	for _, candidate := range canonicalIntervals {
		if interval == candidate {
			return true
		}
	}
	return false
}

// NormalizeSymbol returns the canonical symbol form: trimmed and uppercased.
func NormalizeSymbol(symbol string) string {
	return strings.ToUpper(strings.TrimSpace(symbol))
}
