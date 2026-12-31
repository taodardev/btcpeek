// Package analysis provides pure math helpers over price series and OHLCV
// candles. It performs no network calls, file I/O, or printing.
package analysis

import (
	"errors"
	"math"

	"github.com/taodardev/btcpeek/provider"
)

// PercentChange returns the percentage change from prev to curr.
func PercentChange(prev, curr float64) (float64, error) {
	if prev == 0 {
		return 0, errors.New("analysis: previous value must be non-zero")
	}
	return (curr - prev) / prev * 100, nil
}

// PercentChangeCandles returns the percentage change from the first open to
// the last close of the series.
func PercentChangeCandles(candles []provider.Candle) (float64, error) {
	if len(candles) == 0 {
		return 0, errors.New("analysis: empty candle series")
	}
	return PercentChange(candles[0].Open, candles[len(candles)-1].Close)
}

// High returns the highest candle high in the series.
func High(candles []provider.Candle) (float64, bool) {
	if len(candles) == 0 {
		return 0, false
	}
	high := candles[0].High
	for _, c := range candles[1:] {
		if c.High > high {
			high = c.High
		}
	}
	return high, true
}

// Low returns the lowest candle low in the series.
func Low(candles []provider.Candle) (float64, bool) {
	if len(candles) == 0 {
		return 0, false
	}
	low := candles[0].Low
	for _, c := range candles[1:] {
		if c.Low < low {
			low = c.Low
		}
	}
	return low, true
}

// Range returns the difference between the highest high and the lowest low.
func Range(candles []provider.Candle) (float64, bool) {
	high, ok := High(candles)
	if !ok {
		return 0, false
	}
	low, _ := Low(candles)
	return high - low, true
}

// Mean returns the arithmetic mean of values.
func Mean(values []float64) (float64, error) {
	if len(values) == 0 {
		return 0, errors.New("analysis: empty series")
	}
	var sum float64
	for _, v := range values {
		sum += v
	}
	return sum / float64(len(values)), nil
}

// StdDev returns the population standard deviation of values.
func StdDev(values []float64) (float64, error) {
	mean, err := Mean(values)
	if err != nil {
		return 0, err
	}
	var sum float64
	for _, v := range values {
		d := v - mean
		sum += d * d
	}
	return math.Sqrt(sum / float64(len(values))), nil
}

// SMA returns the simple moving average of values over the given period.
// It returns an empty slice when fewer than period values are available.
func SMA(values []float64, period int) ([]float64, error) {
	if period <= 0 {
		return nil, errors.New("analysis: period must be positive")
	}
	if len(values) < period {
		return []float64{}, nil
	}
	out := make([]float64, 0, len(values)-period+1)
	var sum float64
	for i, v := range values {
		sum += v
		if i >= period {
			sum -= values[i-period]
		}
		if i >= period-1 {
			out = append(out, sum/float64(period))
		}
	}
	return out, nil
}
