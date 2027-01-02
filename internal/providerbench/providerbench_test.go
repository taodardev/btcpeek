package providerbench

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"testing"
	"time"

	"github.com/taodardev/btcpeek/provider"
)

type fakeClock struct{ now time.Time }

func (c *fakeClock) Now() time.Time          { return c.now }
func (c *fakeClock) Advance(d time.Duration) { c.now = c.now.Add(d) }

type fakeProvider struct {
	name string
	get  func(context.Context, string) (provider.Ticker, error)
}

func (p *fakeProvider) Name() string { return p.name }
func (p *fakeProvider) GetCurrentPrice(ctx context.Context, symbol string) (provider.Ticker, error) {
	return p.get(ctx, symbol)
}
func (p *fakeProvider) GetKlines(context.Context, string, string, time.Time, time.Time) ([]provider.Candle, error) {
	return nil, nil
}

func scriptedTarget(name string, clock *fakeClock, latency time.Duration, outcomes []error, calls *int) Target {
	return Target{
		Name: name,
		New: func(*http.Client) (provider.MarketProvider, error) {
			return &fakeProvider{name: name, get: func(context.Context, string) (provider.Ticker, error) {
				index := *calls
				*calls++
				var err error
				if index < len(outcomes) {
					err = outcomes[index]
				}
				if err == nil {
					clock.Advance(latency)
				}
				return provider.Ticker{}, err
			}}, nil
		},
	}
}

func testOptions(clock *fakeClock) Options {
	return Options{
		Samples: 5,
		Now:     clock.Now,
		NewClient: func() (*http.Client, func()) {
			return &http.Client{}, func() {}
		},
	}
}

func TestRunUsesRoundRobinColdClients(t *testing.T) {
	clock := &fakeClock{now: time.Now()}
	var order []string
	clients, cleanups := 0, 0
	target := func(name string, latency time.Duration) Target {
		return Target{Name: name, New: func(*http.Client) (provider.MarketProvider, error) {
			return &fakeProvider{name: name, get: func(context.Context, string) (provider.Ticker, error) {
				order = append(order, name)
				clock.Advance(latency)
				return provider.Ticker{}, nil
			}}, nil
		}}
	}
	opts := testOptions(clock)
	opts.NewClient = func() (*http.Client, func()) {
		clients++
		return &http.Client{}, func() { cleanups++ }
	}
	report, err := Run(context.Background(), []Target{
		target("fast", 10*time.Millisecond),
		target("slow", 30*time.Millisecond),
	}, " btcusdt ", opts)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if report.Symbol != "BTCUSDT" || report.Samples != 5 {
		t.Fatalf("report metadata = %+v", report)
	}
	wantOrder := []string{"fast", "slow", "fast", "slow", "fast", "slow", "fast", "slow", "fast", "slow"}
	if !reflect.DeepEqual(order, wantOrder) {
		t.Errorf("call order = %v, want %v", order, wantOrder)
	}
	if clients != 10 || cleanups != 10 {
		t.Errorf("clients/cleanups = %d/%d, want 10/10", clients, cleanups)
	}
	for i, want := range []time.Duration{10 * time.Millisecond, 30 * time.Millisecond} {
		result := report.Results[i]
		if result.Status != StatusOK || result.Attempts != 5 || result.Successes != 5 {
			t.Errorf("result %d = %+v", i, result)
		}
		if result.Min != want || result.Median != want || result.Max != want {
			t.Errorf("latencies %d = %s/%s/%s, want %s", i, result.Min, result.Median, result.Max, want)
		}
	}
	if want := []string{"fast", "slow"}; !reflect.DeepEqual(report.RecommendedProviders, want) {
		t.Errorf("recommendation = %v, want %v", report.RecommendedProviders, want)
	}
}

func TestRunRecommendationAndOutcomes(t *testing.T) {
	clock := &fakeClock{now: time.Now()}
	var fullCalls, fastCalls, slowCalls, unsupportedCalls, binanceCalls int
	targets := []Target{
		scriptedTarget("slow-full", clock, 50*time.Millisecond, nil, &fullCalls),
		scriptedTarget("fast-partial", clock, 10*time.Millisecond, []error{nil, errors.New("boom"), nil, nil, nil}, &fastCalls),
		scriptedTarget("slow-partial", clock, 20*time.Millisecond, []error{nil, nil, errors.New("boom"), errors.New("boom")}, &slowCalls),
		scriptedTarget("unsupported", clock, 0, []error{provider.ErrUnsupportedSymbol}, &unsupportedCalls),
		scriptedTarget("binance", clock, 0, []error{errors.New("down"), errors.New("down"), errors.New("down"), errors.New("down"), errors.New("down")}, &binanceCalls),
	}
	report, err := Run(context.Background(), targets, "BTCUSDT", testOptions(clock))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	want := []string{"slow-full", "fast-partial", "slow-partial", "binance"}
	if !reflect.DeepEqual(report.RecommendedProviders, want) {
		t.Errorf("recommendation = %v, want %v", report.RecommendedProviders, want)
	}
	unsupported := report.Results[3]
	if unsupported.Status != StatusUnsupported || unsupported.Attempts != 1 || unsupported.Successes != 0 {
		t.Errorf("unsupported = %+v", unsupported)
	}
	if report.Results[1].Status != StatusPartial || report.Results[1].Successes != 4 {
		t.Errorf("partial = %+v", report.Results[1])
	}
	if report.Results[4].Status != StatusFailed || report.Results[4].Attempts != 5 {
		t.Errorf("failed = %+v", report.Results[4])
	}
}

func TestRunStopsRateLimitedProvider(t *testing.T) {
	clock := &fakeClock{now: time.Now()}
	var limitedCalls, healthyCalls, cleanups int
	limited := scriptedTarget("coinbase", clock, time.Millisecond, []error{
		nil,
		&provider.RateLimitError{Provider: "coinbase", StatusCode: http.StatusTooManyRequests},
	}, &limitedCalls)
	healthy := scriptedTarget("kraken", clock, 2*time.Millisecond, nil, &healthyCalls)
	opts := testOptions(clock)
	opts.NewClient = func() (*http.Client, func()) {
		return &http.Client{}, func() { cleanups++ }
	}
	report, err := Run(context.Background(), []Target{limited, healthy}, "BTCUSDT", opts)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	limitedResult := report.Results[0]
	if limitedResult.Status != StatusRateLimited || limitedResult.Attempts != 2 || limitedResult.Successes != 1 {
		t.Errorf("rate limited = %+v", limitedResult)
	}
	if healthyCalls != 5 || cleanups != 7 {
		t.Errorf("healthy calls/cleanups = %d/%d, want 5/7", healthyCalls, cleanups)
	}
	if want := []string{"kraken"}; !reflect.DeepEqual(report.RecommendedProviders, want) {
		t.Errorf("recommendation = %v, want %v", report.RecommendedProviders, want)
	}
}

func TestRunCancellationStopsSampling(t *testing.T) {
	clock := &fakeClock{now: time.Now()}
	ctx, cancel := context.WithCancel(context.Background())
	calls := 0
	target := Target{Name: "binance", New: func(*http.Client) (provider.MarketProvider, error) {
		return &fakeProvider{name: "binance", get: func(context.Context, string) (provider.Ticker, error) {
			calls++
			cancel()
			return provider.Ticker{}, nil
		}}, nil
	}}
	if _, err := Run(ctx, []Target{target}, "BTCUSDT", testOptions(clock)); !errors.Is(err, context.Canceled) {
		t.Fatalf("Run error = %v, want context.Canceled", err)
	}
	if calls != 1 {
		t.Errorf("calls = %d, want 1", calls)
	}
}

func TestRunAllFailedHasNoRecommendation(t *testing.T) {
	clock := &fakeClock{now: time.Now()}
	calls := 0
	target := scriptedTarget("binance", clock, 0, []error{errors.New("down"), errors.New("down"), errors.New("down"), errors.New("down"), errors.New("down")}, &calls)
	report, err := Run(context.Background(), []Target{target}, "BTCUSDT", testOptions(clock))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if report.HasSuccess() || len(report.RecommendedProviders) != 0 {
		t.Errorf("report = %+v, want no success and no recommendation", report)
	}
}

func TestRecommendBreaksTiesByName(t *testing.T) {
	results := []Result{
		{Provider: "zeta", Successes: 5, Median: 10},
		{Provider: "partial", Successes: 4, Median: 1},
		{Provider: "alpha", Successes: 5, Median: 10},
	}
	want := []string{"alpha", "zeta", "partial"}
	if got := recommend(results, 5); !reflect.DeepEqual(got, want) {
		t.Errorf("recommendation = %v, want %v", got, want)
	}
}

func TestRecommendRejectsIneligibleBinance(t *testing.T) {
	for _, status := range []Status{StatusUnsupported, StatusRateLimited} {
		t.Run(string(status), func(t *testing.T) {
			results := []Result{
				{Provider: "healthy", Status: StatusOK, Successes: 5, Median: 10},
				{Provider: "binance", Status: status, Successes: 1, Median: 1},
			}
			want := []string{"healthy"}
			if got := recommend(results, 5); !reflect.DeepEqual(got, want) {
				t.Errorf("recommendation = %v, want %v", got, want)
			}
		})
	}
}

func TestFinalizeEvenMedian(t *testing.T) {
	result := Result{Attempts: 5, Successes: 4}
	finalize(&result, []time.Duration{40, 10, 30, 20}, 5)
	if result.Status != StatusPartial {
		t.Errorf("status = %q, want %q", result.Status, StatusPartial)
	}
	if result.Min != 10 || result.Median != 25 || result.Max != 40 {
		t.Errorf("latencies = %s/%s/%s, want 10ns/25ns/40ns", result.Min, result.Median, result.Max)
	}
}

func TestRunValidation(t *testing.T) {
	if _, err := Run(context.Background(), []Target{{Name: "binance"}}, "", Options{}); err == nil {
		t.Error("empty symbol: expected error")
	}
	if _, err := Run(context.Background(), nil, "BTCUSDT", Options{}); err == nil {
		t.Error("empty targets: expected error")
	}
}
