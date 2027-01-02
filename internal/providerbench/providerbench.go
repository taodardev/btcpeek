// Package providerbench measures cold price-request latency across providers.
package providerbench

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"time"

	"github.com/taodardev/btcpeek/provider"
)

const (
	// DefaultSamples is the number of cold requests made to each provider.
	DefaultSamples = 5
	// DefaultAttemptTimeout limits each upstream request.
	DefaultAttemptTimeout = 5 * time.Second
)

// Status classifies the outcome for a provider.
type Status string

const (
	StatusOK          Status = "ok"
	StatusPartial     Status = "partial"
	StatusFailed      Status = "failed"
	StatusUnsupported Status = "unsupported"
	StatusRateLimited Status = "rate_limited"
)

// Target constructs a provider using the supplied cold HTTP client.
type Target struct {
	Name string
	New  func(*http.Client) (provider.MarketProvider, error)
}

// ClientFactory returns a client and a cleanup function for one measurement.
type ClientFactory func() (*http.Client, func())

// Options configures a run. Zero values select production defaults.
type Options struct {
	Samples        int
	AttemptTimeout time.Duration
	NewClient      ClientFactory
	Now            func() time.Time
}

// Result summarizes all attempts made to one provider.
type Result struct {
	Provider  string
	Status    Status
	Attempts  int
	Successes int
	Min       time.Duration
	Median    time.Duration
	Max       time.Duration
	LastError string
}

// Report contains measurements in target order and a separate recommendation.
type Report struct {
	Symbol               string
	Samples              int
	Results              []Result
	RecommendedProviders []string
}

// HasSuccess reports whether any provider completed a request successfully.
func (r Report) HasSuccess() bool {
	for _, result := range r.Results {
		if result.Successes > 0 {
			return true
		}
	}
	return false
}

// Run measures providers in round-robin order using a new HTTP transport for
// every request, approximating the cold network path of a one-shot process.
func Run(ctx context.Context, targets []Target, symbol string, opts Options) (Report, error) {
	symbol = provider.NormalizeSymbol(symbol)
	if symbol == "" {
		return Report{}, errors.New("providerbench: symbol is required")
	}
	if len(targets) == 0 {
		return Report{}, errors.New("providerbench: no providers configured")
	}
	samples := opts.Samples
	if samples == 0 {
		samples = DefaultSamples
	}
	if samples < 0 {
		return Report{}, errors.New("providerbench: samples must not be negative")
	}
	attemptTimeout := opts.AttemptTimeout
	if attemptTimeout == 0 {
		attemptTimeout = DefaultAttemptTimeout
	}
	if attemptTimeout < 0 {
		return Report{}, errors.New("providerbench: attempt timeout must not be negative")
	}
	newClient := opts.NewClient
	if newClient == nil {
		newClient = coldClient
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}

	results := make([]Result, len(targets))
	latencies := make([][]time.Duration, len(targets))
	for i, target := range targets {
		results[i] = Result{Provider: target.Name, Status: StatusFailed}
	}

	for round := 0; round < samples; round++ {
		for i, target := range targets {
			result := results[i]
			if result.Status == StatusUnsupported || result.Status == StatusRateLimited {
				continue
			}
			if err := ctx.Err(); err != nil {
				return Report{}, err
			}

			result.Attempts++
			client, cleanup := newClient()
			p, err := target.New(client)
			if err != nil {
				cleanup()
				return Report{}, fmt.Errorf("providerbench: build %s: %w", target.Name, err)
			}
			attemptCtx, cancel := context.WithTimeout(ctx, attemptTimeout)
			started := now()
			_, err = p.GetCurrentPrice(attemptCtx, symbol)
			elapsed := now().Sub(started)
			cancel()
			cleanup()

			if err != nil {
				result.LastError = err.Error()
				switch {
				case errors.Is(err, provider.ErrUnsupportedSymbol):
					result.Status = StatusUnsupported
				case isRateLimited(err):
					result.Status = StatusRateLimited
				}
			} else {
				result.Successes++
				latencies[i] = append(latencies[i], elapsed)
			}
			results[i] = result
			if err := ctx.Err(); err != nil {
				return Report{}, err
			}
		}
	}

	for i := range results {
		finalize(&results[i], latencies[i], samples)
	}
	report := Report{
		Symbol:  symbol,
		Samples: samples,
		Results: results,
	}
	report.RecommendedProviders = recommend(results, samples)
	return report, nil
}

func coldClient() (*http.Client, func()) {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	return &http.Client{Transport: transport}, transport.CloseIdleConnections
}

func isRateLimited(err error) bool {
	var rateLimit *provider.RateLimitError
	return errors.As(err, &rateLimit)
}

func finalize(result *Result, latencies []time.Duration, samples int) {
	if result.Status != StatusUnsupported && result.Status != StatusRateLimited {
		switch {
		case result.Successes == samples && result.Attempts == samples:
			result.Status = StatusOK
		case result.Successes > 0:
			result.Status = StatusPartial
		default:
			result.Status = StatusFailed
		}
	}
	if len(latencies) == 0 {
		return
	}
	ordered := append([]time.Duration(nil), latencies...)
	sort.Slice(ordered, func(i, j int) bool { return ordered[i] < ordered[j] })
	result.Min = ordered[0]
	result.Max = ordered[len(ordered)-1]
	middle := len(ordered) / 2
	if len(ordered)%2 == 1 {
		result.Median = ordered[middle]
		return
	}
	lower, upper := ordered[middle-1], ordered[middle]
	result.Median = lower + (upper-lower)/2
}

func recommend(results []Result, samples int) []string {
	candidates := make([]Result, 0, len(results))
	binanceEligible := false
	for _, result := range results {
		if result.Provider == "binance" && result.Status != StatusUnsupported && result.Status != StatusRateLimited {
			binanceEligible = true
		}
		if result.Successes > 0 && result.Status != StatusUnsupported && result.Status != StatusRateLimited {
			candidates = append(candidates, result)
		}
	}
	if len(candidates) == 0 {
		return []string{}
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		iFull := candidates[i].Successes == samples
		jFull := candidates[j].Successes == samples
		if iFull != jFull {
			return iFull
		}
		if candidates[i].Median != candidates[j].Median {
			return candidates[i].Median < candidates[j].Median
		}
		return candidates[i].Provider < candidates[j].Provider
	})
	names := make([]string, 0, len(candidates)+1)
	hasBinance := false
	for _, candidate := range candidates {
		names = append(names, candidate.Provider)
		if candidate.Provider == "binance" {
			hasBinance = true
		}
	}
	if !hasBinance && binanceEligible {
		names = append(names, "binance")
	}
	return names
}
