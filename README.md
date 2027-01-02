# btcpeek

`btcpeek` reads spot prices and candlesticks from public exchange APIs and
serves them to scripts, status bars, and other local programs. It is a pure Go
binary with no C dependencies or external modules, so it cross-compiles to
Linux and Windows without extra libraries. Binance is the default source and
`BTCUSDT` the default pair. Any spot pair supported by the configured provider
can be requested, and new exchanges are isolated behind the `MarketProvider`
interface.

The default mode is a one-shot command with no background service:

```sh
btcpeek now --raw
# 95420.50
```

The optional daemon (`btcpeek serve`) keeps a shared HTTP client, caches quotes
in memory and on disk, coalesces concurrent identical requests, prefetches the
configured symbols, and centralizes per-provider rate-limit state. Bundled
providers poll anonymous public REST endpoints and need no API keys; this is
not a tick-by-tick feed. Sources that push updates can call
`service.Service.Ingest` or inject a custom provider as described in
[docs/embedding.md](docs/embedding.md).

## Install and build

Go 1.22 or newer is required, along with outbound HTTPS access to the
configured provider for fresh data.

Prebuilt binaries are published on the
[releases page](https://github.com/taodardev/btcpeek/releases), or install from
source:

```sh
go install github.com/taodardev/btcpeek/cmd/btcpeek@latest
```

Build locally with:

```sh
go build ./cmd/btcpeek
```

Static cross-compilation works directly because the project has no C
dependencies:

```sh
mkdir -p dist
CGO_ENABLED=0 GOOS=linux   GOARCH=amd64 go build -o dist/btcpeek-linux-amd64       ./cmd/btcpeek
CGO_ENABLED=0 GOOS=linux   GOARCH=arm64 go build -o dist/btcpeek-linux-arm64       ./cmd/btcpeek
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -o dist/btcpeek-windows-amd64.exe ./cmd/btcpeek
```

Usage guides with examples are available in
[tutorial/tutorial.en.html](tutorial/tutorial.en.html) and
[tutorial/tutorial.es.html](tutorial/tutorial.es.html).

## Usage

```text
btcpeek now [--raw | --json] [--symbol SYMBOL]
btcpeek warm [--strict] [--symbol SYMBOL]...
btcpeek serve
btcpeek status [--json]
btcpeek probe [--json] [--symbol SYMBOL]
```

| Command | Description |
| --- | --- |
| `btcpeek now` | Fetch the current price of the configured pair (uses the daemon when running). |
| `btcpeek warm` | Refresh the configured symbols through the daemon when running, otherwise the disk cache. Add `--strict` to fail when any quote comes from stale cache. |
| `btcpeek serve` | Run the resident daemon until interrupted. |
| `btcpeek status` | Show daemon diagnostics (or report that it is not running/reachable). |
| `btcpeek probe` | Measure cold price-request latency across all bundled providers and suggest a local provider order. |
| `btcpeek stats` | Reserved for historical analysis (not implemented yet). |
| `btcpeek sync` | Reserved for historical data synchronization (not implemented yet). |
| `btcpeek help` | Show usage. |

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

`--raw` and `--json` are accepted before or after the `now` subcommand; `status`
and `probe` accept `--json` before or after the command. Other commands reject
output flags explicitly. `--raw` and `--json` are mutually exclusive for `now`;
passing both exits with code 2.

Prices print deterministically without exponent notation. Values at or above
`0.01` keep at least two decimals and up to eight, trimming trailing zeros
beyond the second decimal. Smaller values use up to ten significant digits so
low-priced pairs do not collapse to `0.00`. `--raw`, `--json`, and the default
text output use the same representation.

Diagnostics and errors are written to `stderr`; `stdout` stays clean. A fresh
cached quote is served without hitting the network for `cache_ttl`. If
providers fail and stale data exists, `now` can return that quote with `cached`
set to `true`; see the output notes in [docs/api.md](docs/api.md).

`--symbol` is trimmed, uppercased, and accepts any spot pair supported by the
configured provider (for example `BTCUSDT` or `ETHUSDT`). Invalid pairs are
reported as provider errors. Exit codes are `0` for success, `1` for a
runtime, configuration, or daemon error, and `2` for a usage error.

### Provider network probe (`probe`)

`btcpeek probe` helps choose a provider order for the current network. It uses
the configured `default_symbol`, or the pair passed with `--symbol`:

```sh
btcpeek probe
btcpeek probe --json
btcpeek probe --symbol ETHUSDT
```

The probe makes five price requests to each bundled provider in round-robin
order, up to 30 public requests in total. Every request uses a new HTTP
transport to approximate the cold DNS/TLS path of a one-shot invocation. Each
attempt has a 5-second timeout and the whole probe is limited to 3 minutes;
Ctrl+C cancels it. A rate-limited provider is not sampled again during that
run. The probe bypasses the daemon, cache and fallback orchestrator, and never
writes configuration or provider-health state.

The report includes attempts, successes, minimum/median/maximum latency, status
and the last error. Statuses distinguish complete (`ok`), partial, failed,
unsupported-symbol and rate-limited outcomes. Fully successful providers are
recommended first, followed by partially successful ones; each group is sorted
by median latency with provider-name tie-breaking. Rate-limited providers and
providers without a successful request are omitted. When at least one provider
responds, Binance is retained at the end if necessary to preserve a fallback
with complete canonical-interval coverage, unless it was rate-limited or did
not support the probed symbol. This recommendation optimizes cold price
requests, not kline latency or candle coverage.

The default output is a table followed by a `recommended_providers` array to
copy manually into `providers` in `config.json`. `--json` emits `symbol`,
`samples`, `results` and `recommended_providers`; durations use Go duration
strings and provider errors appear as `last_error`. Exit code is `0` when at
least one provider responds, `1` when every provider fails or the probe cannot
complete, and `2` for usage errors.

### Resident daemon (`serve`)

`btcpeek serve` runs a foreground daemon that keeps a shared HTTP client with
connection reuse (TLS is negotiated once), caches quotes in memory and on disk,
coalesces concurrent identical requests, and prefetches `watch_symbols` in the
background. It centralizes per-provider rate-limit state (for example
`X-MBX-USED-WEIGHT-1M`, HTTP `429`/`418`, and `Retry-After`) so concurrent
callers never bypass a provider's backoff while other healthy providers remain
usable.

On start the daemon generates a random authentication token; all endpoints,
including `/healthz`, require the `X-Btcpeek-Token` header. On Linux it listens
on a Unix socket (`$XDG_RUNTIME_DIR/btcpeek/btcpeek.sock`, mode `0600`, falling
back to the data directory); on Windows it listens on loopback TCP
(`127.0.0.1`). It holds an exclusive instance lock (`btcpeek.lock`) so only one
daemon runs per user, and removes its endpoint metadata on clean shutdown.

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

When the daemon is running, `btcpeek now` is a thin client that reads from the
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

On 2027-01-02, running the benchmarks with Go 1.22.2 on Linux amd64 produced
these figures.

| Path | Latency |
| --- | --- |
| Service in-memory cache hit (`BenchmarkServicePriceCached`) | ~77 ns |
| Daemon request over Unix socket, long-lived client (`BenchmarkClientPriceUnixSocket`) | ~54 us |

Rerun `go test -bench=. ./service ./client` on your hardware for exact
figures. One-shot `btcpeek now` adds Go process startup to the path, and a
cold or expired cache still requires an upstream request; use the daemon or an
embedded service for long-lived low-latency access. These are in-process Go
benchmarks; use `btcpeek probe` to compare upstream provider network latency.

## Providers

All bundled providers use anonymous public REST endpoints and require no API
keys. The built-in `providers` configuration is `["binance"]`; add the others
in priority order for automatic failover.

| Name | Package | Role |
| --- | --- | --- |
| `binance` | `provider/binance` | Default source |
| `bybit` | `provider/bybit` | Failover |
| `okx` | `provider/okx` | Failover |
| `kraken` | `provider/kraken` | Failover |
| `coinbase` | `provider/coinbase` | Failover |
| `bitstamp` | `provider/bitstamp` | Failover |

Requests flow through `FallbackProvider`, which tries providers in order, skips
providers whose per-provider rate-limit cooldown is active, and falls back to
stale cache data when every provider fails. An unknown provider name is a
configuration error. Per-provider symbol mapping, interval support, and candle
limits are documented in [docs/api.md](docs/api.md).

## Configuration and directories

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

| Field | Meaning |
| --- | --- |
| `default_symbol` | Pair used when `--symbol` is not passed. |
| `watch_symbols` | Optional; defaults to `[default_symbol]`. The daemon prefetches these symbols and `warm` refreshes them. |
| `providers` | Provider priority list. Supported values are the names in the table above. Built-in default is `["binance"]`; an unknown name is a configuration error. |
| `cache_ttl` | Go duration syntax (for example `30s`, `2m`, `1h`). It must not be negative. `0s` disables fresh caching and background prefetch; stale cached data may still be used as a last-resort fallback. |

Symbols are normalized to uppercase and trimmed; `watch_symbols` entries are
deduplicated.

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
places its socket, token, endpoint metadata, and instance lock there because
`XDG_RUNTIME_DIR` is not set (Linux) or on Windows. On Linux the daemon writes
`btcpeek.sock`, `btcpeek.token`, and `btcpeek.lock` in the runtime directory;
on Windows it writes `btcpeek.endpoint` and `btcpeek.lock` in the data
directory.

## Embedding and custom providers

The public packages (`provider`, `provider/binance`, `provider/bybit`,
`provider/okx`, `provider/kraken`, `provider/coinbase`, `provider/bitstamp`,
`service`, `daemon`, `client`, and `api`) can be imported by other Go
programs. All market data sources implement the `MarketProvider` interface
defined in `provider/provider.go`:

```go
type MarketProvider interface {
	Name() string
	GetCurrentPrice(ctx context.Context, symbol string) (Ticker, error)
	GetKlines(ctx context.Context, symbol, interval string, startTime, endTime time.Time) ([]Candle, error)
}
```

See [docs/embedding.md](docs/embedding.md) for the provider authoring
checklist (canonical symbols and intervals, error handling, rate-limit
reporting, and CLI registration), push ingestion, starting the daemon
in-process, and using the client. The HTTP contract is in
[docs/api.md](docs/api.md).

## Project layout

```text
btcpeek/
|-- api/                Versioned local HTTP/JSON wire types and paths
|-- client/             Thin client for the local daemon
|-- cmd/btcpeek/        CLI entrypoint and output formatting
|-- daemon/             Resident HTTP server, Unix socket and TCP transport
|-- provider/           MarketProvider contract, fallback, cooldown state
|   |-- binance/        Binance public market-data provider
|   |-- bitstamp/       Bitstamp public market-data provider
|   |-- bybit/          Bybit public market-data provider
|   |-- okx/            OKX public market-data provider
|   |-- kraken/         Kraken public market-data provider
|   |-- coinbase/       Coinbase Exchange public market-data provider
|   `-- internal/
|       `-- httpjson/   Shared provider HTTP/JSON helpers
|-- service/            Shared cache, singleflight, prefetch and ingestion
|-- internal/
|   |-- analysis/       Pure math over price series and candles
|   |-- config/         User configuration loading with defaults
|   |-- fileutil/       Atomic file-writing helpers
|   |-- local/          Local transport metadata resolution
|   |-- paths/          XDG/Windows path resolution and directory creation
|   `-- storage/        TTL cache and historical storage contract
|-- docs/
|   |-- api.md          Complete local HTTP API contract
|   `-- embedding.md    Embedding, custom providers, ingestion and client
|-- tutorial/
|   `-- tutorial.*.html English and Spanish usage guides
|-- LICENSE             MIT license
|-- go.mod
`-- README.md
```

## Testing

```sh
gofmt -l .
go vet ./...
go test -race ./...
go test -bench=. ./service ./client
```

Optional live smoke tests hit the public Binance, Bybit, OKX, Kraken,
Coinbase Exchange, and Bitstamp endpoints and are excluded from the default
test run:

```sh
go test -tags=live ./provider/...
```

## Releases and license

Versioning follows Semantic Versioning. Each release is published manually
with a `vX.Y.Z` tag and a GitHub release carrying the cross-compiled binaries,
and btcpeek is distributed under the MIT License; see [LICENSE](LICENSE) for
the full text.
