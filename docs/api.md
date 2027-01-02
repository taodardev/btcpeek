# Local HTTP API

`btcpeek` can serve its shared market-data service over a local HTTP/JSON API.
The API is versioned under `/v1` and is the contract used by the `client`
package and by the CLI when the resident daemon is running.

The daemon is optional. `btcpeek now` and `btcpeek warm` work without it, and
Go programs can embed the `service` package without exposing HTTP at all.

## Transport and authentication

Linux (and other non-Windows platforms):

- Unix socket: `$XDG_RUNTIME_DIR/btcpeek/btcpeek.sock`. If `XDG_RUNTIME_DIR`
  is unset, the socket is placed in the data directory
  (`$XDG_DATA_HOME/btcpeek` or `~/.local/share/btcpeek`).
- Socket permissions are `0600`; the metadata directory is created with
  `0700`.
- The shared token is stored next to the socket in `btcpeek.token`. An instance
  lock `btcpeek.lock` guarantees a single daemon per user.

Windows:

- Loopback TCP listener on `127.0.0.1:<random port>`.
- A single endpoint metadata file `btcpeek.endpoint` (JSON holding the token
  and loopback address) lives in the data directory (`$XDG_DATA_HOME/btcpeek`
  if set, otherwise `%LocalAppData%\btcpeek\data`). An instance lock
  `btcpeek.lock` guarantees a single daemon per user.

`daemon.ListenAndServe` takes an exclusive instance lock on every start,
generates a random token, publishes the endpoint metadata atomically, and
removes it on shutdown.

The lock is advisory and crash-safe. On Unix it is a `flock` released by the
kernel if the daemon is killed, so the (empty) `btcpeek.lock` file persists and
is reused by the next start; on Windows a stale lock left by a crash is
reclaimed on the next start by checking the recorded owner PID. A daemon still
running an older binary does not take the lock and is therefore not detected:
during a binary upgrade, stop the running daemon first.

Every `GET` request, including `/healthz`, must send:

```text
X-Btcpeek-Token: <token>
```

When embedding `daemon.Handler(svc, token)`, a non-empty token enables the
same check. An empty token disables authentication and is intended only for
an existing server that applies its own access controls.

All endpoints accept `GET` only. Other methods return
`405 method_not_allowed`.

## Timeouts

- Upstream HTTP requests use a 10-second timeout (Binance, Bybit, OKX,
  Kraken, Coinbase Exchange and Bitstamp providers).
- The daemon HTTP server sets `ReadHeaderTimeout` to 5 seconds, `ReadTimeout`
  to 15 seconds and `IdleTimeout` to 60 seconds, and allows up to 3 seconds
  for graceful shutdown. It does not set a global write timeout.
- The Go `client` uses a 5-second HTTP timeout, keeps up to 8 idle connections
  per client with a 60-second idle timeout, and resolves endpoint metadata and
  token once in `client.New()`.
- CLI calls to the daemon use a 2-second timeout for `now` and `status`, and a
  5-second timeout per symbol for `warm`.

## Endpoints

### `GET /v1/price`

Query parameters:

| Parameter | Required | Description |
| --- | --- | --- |
| `symbol` | No | Trading pair. Defaults to the configured `default_symbol`; trimmed and uppercased before lookup. |
| `refresh` | No | `1` or `true` (case-insensitive) forces an upstream fetch, bypassing fresh memory and disk cache entries. |

Example response:

```json
{
  "symbol": "BTCUSDT",
  "price": 95420.5,
  "timestamp": "2026-01-01T00:00:00Z",
  "provider": "binance",
  "cached": false
}
```

Fields:

- `symbol`: normalized trading pair.
- `price`: numeric quote price.
- `timestamp`: quote observation time in UTC, encoded as RFC 3339 (with
  fractional seconds when present).
- `provider`: source name (`binance`, `bybit`, `okx`, `kraken`, `coinbase`,
  `bitstamp`, or a custom provider name).
- `cached`: `true` when no successful upstream fetch happened in this call.
  This includes memory cache hits, fresh disk cache hits, and stale fallback
  data.

Cache and stale behavior:

- `GET /v1/price` returns a fresh in-memory entry, then a fresh disk cache
  entry, then asks providers in priority order.
- If every provider fails and a stale entry exists in memory or on disk, the
  endpoint returns `200` with the stale quote and `"cached": true`. Its
  `timestamp` remains the original observation time.
- The same stale behavior applies to `refresh=1`: forcing a refresh attempts
  upstream providers first, but still falls back to stale data when all
  providers fail. Callers that need to guarantee freshness must check
  `cached` and/or `timestamp` against their own threshold.
- Provider rate limits (`429`/`418` on Binance, `429`/`403` on Bybit, OKX,
  Kraken, Coinbase Exchange and Bitstamp, with `Retry-After`) apply
  per-provider cooldown; a limited
  provider is skipped until the cooldown expires while other providers remain
  usable.

### `GET /v1/klines`

Query parameters:

| Parameter | Required | Description |
| --- | --- | --- |
| `symbol` | No | Trading pair. Defaults to the configured `default_symbol`; trimmed and uppercased to canonical form (`BTCUSDT`). |
| `interval` | Yes | Canonical interval: one of `1m`, `3m`, `5m`, `15m`, `30m`, `1h`, `2h`, `4h`, `6h`, `12h`, `1d`, `1w`, `1M` (case-sensitive: `1m` minutes, `1M` months). |
| `start` | No | Inclusive range start in RFC 3339 format. |
| `end` | No | Range end in RFC 3339 format. |

Example response:

```json
{
  "symbol": "BTCUSDT",
  "interval": "1h",
  "candles": [
    {
      "open_time": "2026-01-01T00:00:00Z",
      "open": 100,
      "high": 110,
      "low": 90,
      "close": 105,
      "volume": 12.5
    }
  ]
}
```

Behavior and validation:

- The canonical `interval` set is listed above. A missing or unsupported
  interval returns `400 invalid_request`.
- Invalid `start` or `end` formatting returns `400 invalid_request`. When both
  are provided, `start` after `end` also returns `400 invalid_request`.
- Each provider translates the canonical symbol and interval to its native
  representation internally, so the request and response contract does not
  depend on the configured provider.
- The Binance, Bybit and Bitstamp providers request up to 1000 candles per
  call, OKX up to 100, and Coinbase Exchange returns at most 300 candles per
  bounded call (unbounded requests return the latest candles); Kraken returns
  at most the last 720 candles for the requested interval. Binance, Bybit,
  OKX, Coinbase Exchange and Bitstamp paginate when `start` and/or `end` are
  provided (Coinbase Exchange in backwards windows of up to 300 candles;
  Bitstamp forward from `start`). Bybit, OKX and Coinbase Exchange return
  candles newest-first (reversed by the provider into chronological order);
  Kraken and Bitstamp rows are already chronological, and a wider Kraken range
  may be truncated to the most recent 720 candles.
- Providers translate canonical symbols and intervals internally (OKX and
  Coinbase Exchange `BTCUSDT` → `BTC-USDT`, Kraken `BTCUSDT` → `XBTUSDT`,
  Bitstamp `BTCUSDT` → `btcusdt`); unsupported symbols or intervals return an
  upstream error. Kraken does not natively support `2h`, `6h` or `1M`
  intervals; Coinbase Exchange only supports `1m`, `5m`, `15m`, `1h`, `6h` and
  `1d`; Bitstamp does not support `1w` or `1M`.

The `btcpeek probe` CLI command measures cold price-request latency directly
against each bundled provider. It does not use the daemon, its cache, its
cooldown state or this HTTP API. When at least one provider responds, its
recommendation retains Binance as the full canonical-interval fallback unless
Binance was rate-limited or did not support the probed symbol. Probe results do
not measure kline latency or provider-specific candle coverage.

### `GET /v1/status`

Returns service diagnostics as JSON:

```json
{
  "providers": ["binance"],
  "ttl": "30s",
  "symbols": ["BTCUSDT"],
  "cached_entries": 1,
  "used_weight": 7,
  "rate_limited_until": "2026-01-01T00:05:00Z",
  "cooldowns": {"binance": "2026-01-01T00:05:00Z"},
  "fresh_until": "2026-01-01T00:00:30Z",
  "provider_health": {
    "binance": {"ok": false, "last_error": "rate limited (HTTP 429, retry after 5m0s)", "last_seen": "2026-01-01T00:00:01Z"},
    "bybit": {"ok": true, "last_seen": "2026-01-01T00:00:02Z"}
  }
}
```

Fields:

- `providers`: configured provider names in priority order.
- `ttl`: configured cache TTL string.
- `symbols`: configured symbols the daemon prefetches.
- `cached_entries`: number of price entries currently held in memory (disk
  entries are not counted).
- `used_weight`: highest last observed rate-limit weight across providers that
  expose `UsedWeight()` (Binance exposes `X-MBX-USED-WEIGHT-1M`); `0` when no
  value has been observed.
- `rate_limited_until`: latest active provider cooldown in UTC RFC 3339;
  omitted when no provider is cooling down.
- `cooldowns`: active per-provider cooldown deadlines in UTC RFC 3339, keyed
  by provider name; omitted when no provider is cooling down.
- `fresh_until`: latest expiry timestamp among in-memory cache entries (most
  recent entry time plus `ttl`) in UTC RFC 3339; omitted when no entries are
  cached or `ttl` is `0s`. Disk cache entries are not included.
- `provider_health`: last observed outcome per provider (`ok`, optional
  `last_error`, `last_seen` RFC 3339), updated on every actual price or kline
  attempt. Providers skipped because of a cooldown keep their last recorded
  error, and providers not yet attempted are omitted.

The status payload does not perform active reachability probes and does not
report historical data range.

### `GET /healthz`

Returns liveness:

```json
{"ok": true}
```

When authentication is enabled, `/healthz` also requires the token header.

## Errors

Errors from the API use a stable JSON envelope:

```json
{"error":{"code":"rate_limited","message":"all providers failed: ..."}}
```

| HTTP status | `code` | Meaning |
| --- | --- | --- |
| `400` | `invalid_request` | Missing or unsupported `interval`, invalid RFC 3339 `start`/`end`, or `start` after `end` on `/v1/klines`. |
| `401` | `unauthorized` | Missing or incorrect `X-Btcpeek-Token`. |
| `405` | `method_not_allowed` | Method other than `GET`. |
| `429` | `rate_limited` | Upstream rate limiting or every provider skipped because of an active cooldown. |
| `502` | `upstream_error` | Providers failed for non-rate-limit reasons (network error, invalid upstream symbol, etc.) or the service rejected the request. |

Clients should branch on the HTTP status and `code`, not on `message`, which
may contain wrapped provider details.

Known exception: an unknown path is handled by Go's HTTP mux and returns a
plain-text `404 page not found`, not the JSON error envelope.

## Client notes

- `client.New()` fails when daemon metadata is missing (daemon not running).
- Endpoint and token are cached for the lifetime of a `Client`. If the daemon
  restarts, create a new client; an old client will receive `401 unauthorized`
  or a connection error.
- `client.Client` does not automatically retry requests.
- CLI timestamps use RFC 3339 seconds; API timestamps use Go's JSON time
  encoding (RFC 3339 with fractional seconds when present). Both are UTC.
