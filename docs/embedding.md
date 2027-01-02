# Embedding and custom providers

`btcpeek` is designed to stay small and dependency-free while exposing its
core as importable Go packages and a local HTTP/JSON API.

Module path: `github.com/taodardev/btcpeek` (Go 1.22+).

## Packages

- `github.com/taodardev/btcpeek/provider`: provider contract, normalized
  types, canonical symbol/interval helpers, rate-limit error and failover with
  per-provider cooldowns.
- `github.com/taodardev/btcpeek/provider/binance`: default Binance public
  market-data implementation.
- `github.com/taodardev/btcpeek/provider/bybit`: Bybit public market-data
  implementation for failover.
- `github.com/taodardev/btcpeek/provider/okx`: OKX public market-data
  implementation for failover.
- `github.com/taodardev/btcpeek/provider/kraken`: Kraken public market-data
  implementation for failover.
- `github.com/taodardev/btcpeek/provider/coinbase`: Coinbase Exchange public
  market-data implementation for failover.
- `github.com/taodardev/btcpeek/provider/bitstamp`: Bitstamp public
  market-data implementation for failover.
- `github.com/taodardev/btcpeek/service`: shared cache, singleflight,
  failover, prefetch and push ingestion.
- `github.com/taodardev/btcpeek/daemon`: local HTTP/JSON handler and
  Unix-socket/loopback transport.
- `github.com/taodardev/btcpeek/client`: thin client for the local daemon.
- `github.com/taodardev/btcpeek/api`: versioned wire types and paths.

## Custom provider

Implement `provider.MarketProvider` and pass it to the service. This is the
path for users with a low-latency WebSocket or direct market-data adapter.
The default Binance provider uses anonymous public REST polling, and
`provider/bybit`, `provider/okx`, `provider/kraken`, `provider/coinbase` and
`provider/bitstamp` are available for failover; custom providers can use any source available to
the embedding program.

```go
package main

import (
	"context"
	"time"

	"github.com/taodardev/btcpeek/provider"
	"github.com/taodardev/btcpeek/service"
)

type MyFeed struct{}

func (MyFeed) Name() string { return "my-feed" }

func (MyFeed) GetCurrentPrice(ctx context.Context, symbol string) (provider.Ticker, error) {
	return provider.Ticker{
		Symbol:    symbol,
		Price:     95420.50,
		Timestamp: time.Now().UTC(),
		Provider:  "my-feed",
	}, nil
}

func (MyFeed) GetKlines(ctx context.Context, symbol, interval string, start, end time.Time) ([]provider.Candle, error) {
	return nil, nil
}

func main() {
	svc := service.New(service.Options{
		Providers:     []provider.MarketProvider{MyFeed{}},
		TTL:           30 * time.Second,
		DefaultSymbol: "BTCUSDT",
	})
	_ = svc
}
```

`GetCurrentPrice` receives symbols normalized to canonical form (uppercase,
via `provider.NormalizeSymbol`). `GetKlines` receives canonical symbols and
intervals from `provider.CanonicalIntervals()` (`1m`, `3m`, `5m`, `15m`,
`30m`, `1h`, `2h`, `4h`, `6h`, `12h`, `1d`, `1w`, `1M`); providers translate
them to their native representation internally and reject unsupported
intervals. Use `provider.IsCanonicalInterval` to validate the set. Providers
that cannot map a symbol to their native market representation return an error
wrapping `provider.ErrUnsupportedSymbol`; callers can identify that case with
`errors.Is` instead of matching error text. The `btcpeek probe` command uses
this classification, but its benchmarking implementation is internal;
embedding programs can measure `MarketProvider.GetCurrentPrice` directly.

Providers return normalized `provider.Ticker` and `provider.Candle` values and
wrap upstream or parsing errors with context using
`fmt.Errorf("...: %w", err)`. When a provider receives HTTP `429`, `418`, or a
provider-specific ban response, it returns a `*provider.RateLimitError` with
the parsed `RetryAfter` and aborts immediately without retry loops.
`FallbackProvider` skips that provider until the cooldown expires and
continues with the next one. If every provider is skipped or fails because of
rate limiting, `FallbackProvider` returns `*provider.AllRateLimitedError`
wrapping the combined provider error. A provider that exposes exchange
rate-limit weight headers (for Binance, `X-MBX-USED-WEIGHT-1M`) exposes them
through `UsedWeight() int64`; `btcpeek status` reports the highest observed
value.

To expose a new provider in the CLI, register its name in `buildProviders` in
`cmd/btcpeek/main.go` and add that name to `providers` in `config.json`.
External programs can inject providers directly through
`service.Options.Providers` without registering them.

### Service options and cache semantics

`service.Options` fields:

- `Providers`: pull providers in priority order, wrapped in
  `provider.FallbackProvider`.
- `TTL`: freshness window for memory and disk cache entries. `0` disables
  fresh caching and background prefetch; stale data can still be used as a
  last-resort fallback.
- `Symbols`: symbols prefetched in the background while the service runs.
- `DefaultSymbol`: symbol used when a caller passes an empty symbol.
- `Cache`: optional persistence implementing `service.Cache` (for example
  `internal/storage.Cache` used by the CLI). `nil` keeps cache in memory only.
- `Log`: destination for warnings and prefetch errors; defaults to
  `io.Discard`.
- `Now`: clock function; defaults to `time.Now`.

`Service.Price(ctx, symbol)` returns `(provider.Ticker, cached bool, error)`.
`cached` is `true` for memory hits, fresh disk hits, and stale fallback. If
every provider fails and a cached quote exists, `Price` returns that stale
quote with `cached=true` and a nil error. `Service.Refresh` bypasses fresh
caches and forces an upstream fetch, but still falls back to stale data when
all providers fail.

Concurrent identical price fetches are coalesced (singleflight). The shared
fetch uses the first caller's context; if that caller cancels, waiting
callers receive the cancellation error.

## Push ingestion

A feed that pushes updates can bypass polling and update the shared cache
directly. Using the `svc` from the previous example:

```go
if err := svc.Ingest(provider.Ticker{
	Symbol:    "BTCUSDT",
	Price:     95420.50,
	Timestamp: time.Now().UTC(),
	Provider:  "my-feed",
}); err != nil {
	return err
}

quote, cached, err := svc.Price(context.Background(), "BTCUSDT")
```

`Ingest` updates the in-memory cache immediately and persists to the configured
`Cache` when one is set. It normalizes the symbol to uppercase/trimmed form,
requires a non-empty symbol, and does not validate the price or timestamp. It
does not call upstream providers. Freshness is measured from the time of
ingestion, while `Ticker.Timestamp` remains whatever timestamp the feed
supplied.

## Local API and embedded daemon

The full HTTP/JSON contract, authentication, timeouts and error codes are
documented in [api.md](api.md).

Start the daemon in-process:

```go
package main

import (
	"context"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/taodardev/btcpeek/daemon"
	"github.com/taodardev/btcpeek/provider"
	"github.com/taodardev/btcpeek/provider/binance"
	"github.com/taodardev/btcpeek/service"
)

func main() {
	svc := service.New(service.Options{
		Providers:     []provider.MarketProvider{binance.New("", nil)},
		TTL:           30 * time.Second,
		DefaultSymbol: "BTCUSDT",
	})

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := daemon.ListenAndServe(ctx, svc, os.Stderr); err != nil {
		log.Fatal(err)
	}
}
```

Replace `binance.New("", nil)` with `bybit.New("", nil)`, `okx.New("", nil)`,
`kraken.New("", nil)`, `coinbase.New("", nil)`, `bitstamp.New("", nil)` or a custom provider such as
`MyFeed{}` from the first
example if needed. `daemon.ListenAndServe` generates and publishes
the authentication token and endpoint metadata, starts background prefetch,
serves the API, and removes the metadata on shutdown.

Or call `daemon.Handler(svc, token)` from an existing HTTP server. A non-empty
token requires `X-Btcpeek-Token` on every request; an empty token disables
authentication. `Handler` does not start prefetch or write metadata files.

## Client usage

```go
package main

import (
	"context"
	"fmt"
	"time"

	"github.com/taodardev/btcpeek/client"
)

func main() {
	cl, err := client.New()
	if err != nil {
		panic(err) // daemon metadata missing or unreadable
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	quote, cached, err := cl.Price(ctx, "BTCUSDT")
	if err != nil {
		panic(err)
	}
	fmt.Println(quote.Symbol, quote.Price, quote.Provider, cached)

	status, err := cl.Status(ctx)
	if err != nil {
		panic(err)
	}
	fmt.Println(status.Providers)
}
```

The client supports `Price`, `Refresh`, `Klines`, `Status` and `Ping`.
Non-200 responses are returned as `*client.APIError` with `StatusCode`,
`Code` and `Message`.

Keep these current limitations in mind:

- `client.New()` resolves endpoint metadata and token once. If the daemon
  restarts, create a new client; an existing client will receive
  `401 unauthorized` or a connection error.
- The HTTP timeout is fixed at 5 seconds and the client does not retry
  automatically.
- The daemon must already be running when `client.New()` is called.
