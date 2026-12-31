# btcpeek

`btcpeek` is a lightweight, cross-platform (Linux/Windows) CLI backend written
in Go that fetches, caches, and serves Bitcoin market data from interchangeable
public APIs. It is Bitcoin-first (`BTCUSDT` by default) and accepts any spot
pair supported by the configured provider as a secondary capability. It is
provider-agnostic: exchange-specific logic lives behind a single interface, so
new data sources can be added without touching the rest of the application.

- Pure Go, `CGO_ENABLED=0`, zero external dependencies.
- XDG-compliant paths on Linux and native equivalents on Windows.
- TTL-based local cache for fast, redundant-call-free queries.
- Optional resident daemon with in-memory cache, request coalescing,
  background prefetch, and connection reuse for high-throughput use.
- Failover across multiple providers with strict per-provider rate-limit
  safety.
- Deterministic output for scripts and status bars: human-readable text,
  `--raw`, or `--json`.
- Public Go packages and a local HTTP/JSON API for embedding, custom
  providers, and push-fed low-latency sources.
- MIT licensed.

The default data sources are anonymous public REST polling (Binance primary,
with Bybit, OKX, Kraken, Coinbase Exchange and Bitstamp available for failover). It is
not a tick-by-tick market feed; users with their own low-latency source can
inject a custom provider or push quotes through `service.Service.Ingest`.

## Requirements

- Go 1.22 or newer.
- Outbound HTTPS access to the configured provider for fresh data. All bundled
  providers (Binance, Bybit, OKX, Kraken, Coinbase Exchange and Bitstamp) use public
  endpoints and require no API keys.

## Install

```sh
go install github.com/taodardev/btcpeek/cmd/btcpeek@latest
```

## Build

```sh
go build ./cmd/btcpeek
```

### Cross-compilation

The project has no C dependencies, so static cross-compilation works directly:

```sh
mkdir -p dist
CGO_ENABLED=0 GOOS=linux   GOARCH=amd64 go build -o dist/btcpeek-linux-amd64       ./cmd/btcpeek
CGO_ENABLED=0 GOOS=linux   GOARCH=arm64 go build -o dist/btcpeek-linux-arm64       ./cmd/btcpeek
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -o dist/btcpeek-windows-amd64.exe ./cmd/btcpeek
```

## Usage

```text
btcpeek now [--raw | --json] [--symbol SYMBOL]
btcpeek warm [--strict] [--symbol SYMBOL]...
btcpeek serve
btcpeek status [--json]
```

| Command | Description |
| --- | --- |
| `btcpeek now` | Fetch the current price of the configured pair (uses the daemon when running). |
| `btcpeek warm` | Refresh the configured symbols through the daemon when running, otherwise the disk cache. Add `--strict` to fail when any quote comes from stale cache. |
| `btcpeek serve` | Run the resident daemon until interrupted. |
| `btcpeek status` | Show daemon diagnostics (or report that it is not running/reachable). |
| `btcpeek stats` | Reserved for historical analysis (not implemented yet). |
| `btcpeek sync` | Reserved for historical data synchronization (not implemented yet). |
| `btcpeek help` | Show usage. |

The daemon is optional: `btcpeek now` works as a one-shot command without any
background process or listening socket.

### `btcpeek now`

```sh
# Human-readable text (default)
btcpeek now
# BTCUSDT: 95420.50 (binance)

# Only the scalar value, nothing else
btcpeek now --raw
# 95420.50

# Machine-readable JSON with snake_case keys
btcpeek now --json
# {"symbol":"BTCUSDT","price":95420.50,"timestamp":"2026-01-01T00:00:00Z","provider":"binance","cached":false}

# Override the configured trading pair
btcpeek now --symbol ETHUSDT --raw
```

- `--raw` and `--json` are accepted before or after the `now` subcommand.
  `status` accepts `--json` before or after the command. Other commands reject
  output flags explicitly. `--raw` and `--json` are mutually exclusive;
  passing both exits with code 2.
- Prices print deterministically without exponent notation. Values at or above
  `0.01` keep at least two decimals and up to eight, trimming trailing zeros
  beyond the second decimal. Smaller values use up to ten significant digits
  so low-priced pairs do not collapse to `0.00`. `--raw`, `--json`, and the
  default text output use the same representation.
- Diagnostics and errors are written to `stderr`; `stdout` stays clean.
- A fresh cached quote is served without hitting the network for `cache_ttl`.
  If providers fail and stale data exists, `now` can return that quote with
  `cached` set to `true`; see the output notes in `docs/api.md`.
- `--symbol` is trimmed, uppercased, and accepts any spot pair supported by the
  configured provider (for example `BTCUSDT` or `ETHUSDT`). Invalid pairs are
  reported as provider errors.
- Exit codes: `0` success, `1` runtime/config/daemon error, `2` usage error.

### Resident daemon (`serve`)

`btcpeek serve` runs a foreground daemon that:

- keeps a shared HTTP client with connection reuse (TLS is negotiated once),
- caches quotes in memory and on disk, coalesces concurrent identical
  requests, and prefetches `watch_symbols` in the background,
- centralizes per-provider rate-limit state (`X-MBX-USED-WEIGHT-1M`,
  `429`/`418`, `Retry-After`) so concurrent callers never bypass a provider's
  backoff while other healthy providers remain usable,
- generates a random authentication token on start; all endpoints, including
  `/healthz`, require the `X-Btcpeek-Token` header,
- listens on a Unix socket (`$XDG_RUNTIME_DIR/btcpeek/btcpeek.sock`, mode
  `0600`, falling back to the data directory) on Linux, or on loopback TCP
  (`127.0.0.1`) on Windows; holds an exclusive instance lock (`btcpeek.lock`)
  so only one daemon runs per user, and removes its endpoint metadata on clean
  shutdown.

The local API is versioned under `/v1`:

| Endpoint | Description |
| --- | --- |
| `GET /v1/price?symbol=BTCUSDT` | Current quote; add `refresh=1` (or `true`) to force an upstream fetch. |
| `GET /v1/klines?symbol=BTCUSDT&interval=1h&start=<RFC3339>&end=<RFC3339>` | Candlesticks for a symbol and range. |
| `GET /v1/status` | Service diagnostics (`providers`, `ttl`, `symbols`, `cached_entries`, `used_weight`, optional `rate_limited_until`, `cooldowns`, `fresh_until`, `provider_health`). |
| `GET /healthz` | Liveness (`{"ok":true}`); still requires the token. |

See [docs/api.md](docs/api.md) for the complete HTTP contract: transports,
authentication, timeouts, query parameters, response schemas, cache/stale
semantics, error codes, and client caveats.

When the daemon is running, `btcpeek now` is a thin client: it reads from the
daemon over the local socket. It only goes to upstream providers when the
daemon needs a quote that is not fresh in cache. If the daemon is not
reachable, `now` falls back transparently to the disk cache and providers. If
the daemon is reachable but returns an API error (for example `429` or `502`),
the CLI surfaces that error and does not bypass the daemon's rate-limit state.

### Keeping the cache warm (`warm`)

`btcpeek warm` refreshes the configured symbols. When the daemon is running,
it asks the daemon to force-refresh through the same cache and rate-limit
state; otherwise it refreshes the disk cache directly. Because forced
refreshes still fall back to stale data when every provider fails, `warm` can
exit `0` with `cached=true`; check the output if freshness matters, or pass
`--strict` to exit `1` when any quote comes from stale cache.

Without a running daemon, schedule it to avoid a cold network wait, for
example:

```sh
* * * * * btcpeek warm >/dev/null 2>&1
```

If the daemon is running, background prefetch already refreshes
`watch_symbols`, so a frequent `warm` cron job is usually redundant.

### Performance

Indicative results on a Linux amd64 host:

| Path | Latency |
| --- | --- |
| Service in-memory cache hit (`BenchmarkServicePriceCached`) | ~75 ns |
| Daemon request over Unix socket, long-lived client (`BenchmarkClientPriceUnixSocket`) | ~52 µs |

Rerun `go test -bench=. ./service ./client` on your hardware for exact
figures. One-shot `btcpeek now` adds Go process startup to the path, and a
cold or expired cache still requires an upstream request; use the daemon or an
embedded service for long-lived low-latency access.

## Configuration

Configuration is optional. When no file exists, built-in defaults are used.
The file is `config.json` inside the configuration directory:

```json
{
  "default_symbol": "BTCUSDT",
  "watch_symbols": ["BTCUSDT"],
  "providers": ["binance", "bybit", "okx", "kraken", "coinbase", "bitstamp"],
  "cache_ttl": "30s"
}
```

- `default_symbol`: pair used when `--symbol` is not passed.
- `watch_symbols`: optional; defaults to `[default_symbol]`. The daemon
  prefetches these symbols and `warm` refreshes them.
- `providers`: provider priority list. Supported values: `binance`, `bybit`,
  `okx`, `kraken`, `coinbase`, `bitstamp`. The built-in default is `["binance"]`; add
  `"bybit"`, `"okx"`, `"kraken"`, `"coinbase"` and/or `"bitstamp"` for automatic failover.
  An unknown provider name is a configuration error.
- `cache_ttl`: Go duration syntax (for example `30s`, `2m`, `1h`). It must not
  be negative. A value of `0s` disables fresh caching and background
  prefetch; stale cached data may still be used as a last-resort fallback.

Symbols are normalized to uppercase and trimmed; `watch_symbols` entries are
deduplicated.

## Directories

Paths honor `XDG_CONFIG_HOME`, `XDG_CACHE_HOME`, `XDG_DATA_HOME`, and
`XDG_RUNTIME_DIR` first on every platform, falling back to:

| Purpose | Linux | Windows |
| --- | --- | --- |
| Config | `~/.config/btcpeek` | `%AppData%\btcpeek` |
| Cache | `~/.cache/btcpeek` | `%LocalAppData%\btcpeek\cache` |
| Data | `~/.local/share/btcpeek` | `%LocalAppData%\btcpeek\data` |
| Daemon runtime | `$XDG_RUNTIME_DIR/btcpeek` or data directory | data directory |

Config and cache directories are created on first use. The data directory is
created when historical storage is used (future feature) or when the daemon
places its socket/token/endpoint metadata and instance lock there because
`XDG_RUNTIME_DIR` is not set (Linux) or on Windows. On Linux the daemon writes
`btcpeek.sock`, `btcpeek.token` and `btcpeek.lock` in the runtime directory; on
Windows it writes `btcpeek.endpoint` and `btcpeek.lock` in the data directory.

## Embedding

The public packages (`provider`, `provider/binance`, `provider/bybit`,
`provider/okx`, `provider/kraken`, `provider/coinbase`, `provider/bitstamp`, `service`, `daemon`,
`client`, `api`) can
be imported by other Go programs. See
[docs/embedding.md](docs/embedding.md) for a custom provider, push ingestion,
starting the daemon in-process, and using the client. The HTTP contract is in
[docs/api.md](docs/api.md).

## Adding a new provider

All market data sources implement the `MarketProvider` interface defined in
`provider/provider.go` (`github.com/taodardev/btcpeek/provider`):

```go
type MarketProvider interface {
	Name() string
	GetCurrentPrice(ctx context.Context, symbol string) (Ticker, error)
	GetKlines(ctx context.Context, symbol, interval string, startTime, endTime time.Time) ([]Candle, error)
}
```

To add a provider:

1. Create `provider/<name>/` with a struct that implements `MarketProvider`
   and returns the normalized `provider.Ticker` and `provider.Candle` types.
2. Accept canonical inputs: symbols are uppercase (`provider.NormalizeSymbol`,
   for example `BTCUSDT`) and `GetKlines` receives intervals from
   `provider.CanonicalIntervals()` (`1m`, `3m`, `5m`, `15m`, `30m`, `1h`,
   `2h`, `4h`, `6h`, `12h`, `1d`, `1w`, `1M`). Translate them to the
   exchange's native representation inside the provider package and reject
   unsupported intervals.
3. Wrap errors with context using `fmt.Errorf("...: %w", err)`.
4. On HTTP `429`, `418` or provider-specific ban responses, return a
   `*provider.RateLimitError` (including any parsed `Retry-After`) and abort
   immediately. Never retry in a loop.
5. Inspect the exchange's rate-limit header (for Binance,
   `X-MBX-USED-WEIGHT-1M`) and expose it with a `UsedWeight() int64` method;
   `status` reports the highest observed value.
6. Register the provider name in `buildProviders` in `cmd/btcpeek/main.go` for
   the CLI; external programs can inject providers directly through
   `service.Options.Providers`.
7. Add the name to the `providers` priority list in the user's `config.json`.

Requests always flow through `FallbackProvider`, which tries providers in
order, skips providers whose per-provider rate-limit cooldown is active, and
falls back to stale cache data when every provider fails. Custom feeds can
bypass polling through `service.Service.Ingest`; see
[docs/embedding.md](docs/embedding.md).

## Project layout

```text
btcpeek/
├── api/                Versioned local HTTP/JSON wire types and paths
├── client/             Thin client for the local daemon
├── cmd/btcpeek/        CLI entrypoint and output formatting
├── daemon/             Resident HTTP server, Unix socket and TCP transport
├── provider/           MarketProvider contract, fallback, cooldown state
│   ├── binance/        Binance public market-data provider
│   ├── bitstamp/       Bitstamp public market-data provider
│   ├── bybit/          Bybit public market-data provider
│   ├── okx/            OKX public market-data provider
│   ├── kraken/         Kraken public market-data provider
│   └── coinbase/       Coinbase Exchange public market-data provider
├── service/            Shared cache, singleflight, prefetch and ingestion
├── internal/
│   ├── analysis/       Pure math over price series and candles
│   ├── config/         User configuration loading with defaults
│   ├── local/          Local transport metadata resolution
│   ├── paths/          XDG/Windows path resolution and directory creation
│   └── storage/        TTL cache and historical storage contract
├── docs/
│   ├── api.md          Complete local HTTP API contract
│   └── embedding.md    Embedding, custom providers, ingestion and client
├── LICENSE             MIT license
├── go.mod
└── README.md
```

## Testing

```sh
gofmt -l .
go vet ./...
go test -race ./...
go test -bench=. ./service ./client
```

Optional live smoke tests hit the public Binance, Bybit, OKX, Kraken,
Coinbase Exchange and Bitstamp endpoints and are excluded from the default test run:

```sh
go test -tags=live ./provider/...
```

## Releases

Versioning follows Semantic Versioning. Each release is published manually with
a `vX.Y.Z` tag and a GitHub release carrying the cross-compiled binaries.

## License

MIT. See [LICENSE](LICENSE).
