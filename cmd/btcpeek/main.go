// Command btcpeek is a cross-platform CLI backend for Bitcoin market data.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/taodardev/btcpeek/client"
	"github.com/taodardev/btcpeek/daemon"
	"github.com/taodardev/btcpeek/internal/config"
	"github.com/taodardev/btcpeek/internal/paths"
	"github.com/taodardev/btcpeek/internal/storage"
	"github.com/taodardev/btcpeek/provider"
	"github.com/taodardev/btcpeek/provider/binance"
	"github.com/taodardev/btcpeek/provider/bitstamp"
	"github.com/taodardev/btcpeek/provider/bybit"
	"github.com/taodardev/btcpeek/provider/coinbase"
	"github.com/taodardev/btcpeek/provider/kraken"
	"github.com/taodardev/btcpeek/provider/okx"
	"github.com/taodardev/btcpeek/service"
)

var errDaemonUnavailable = errors.New("daemon unavailable")

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	// Accept the output flags both before and after the subcommand.
	var global []string
	for len(args) > 0 && (args[0] == "--raw" || args[0] == "--json") {
		global = append(global, args[0])
		args = args[1:]
	}
	if len(args) == 0 {
		usage(stderr)
		return 2
	}
	switch args[0] {
	case "now":
		sub := make([]string, 0, len(args)-1+len(global))
		sub = append(sub, args[1:]...)
		sub = append(sub, global...)
		return runNow(sub, stdout, stderr)
	case "warm":
		if rejectGlobals(args[0], global, stderr) {
			return 2
		}
		return runWarm(args[1:], stdout, stderr)
	case "serve":
		if rejectGlobals(args[0], global, stderr) {
			return 2
		}
		return runServe(args[1:], stderr)
	case "status":
		sub := make([]string, 0, len(args)-1+len(global))
		sub = append(sub, args[1:]...)
		sub = append(sub, global...)
		return runStatus(sub, stdout, stderr)
	case "probe":
		sub := make([]string, 0, len(args)-1+len(global))
		sub = append(sub, args[1:]...)
		sub = append(sub, global...)
		return runProbe(sub, stdout, stderr)
	case "stats":
		if rejectGlobals(args[0], global, stderr) {
			return 2
		}
		fmt.Fprintln(stderr, "btcpeek: stats is not implemented yet")
		return 1
	case "sync":
		if rejectGlobals(args[0], global, stderr) {
			return 2
		}
		fmt.Fprintln(stderr, "btcpeek: sync is not implemented yet")
		return 1
	case "help", "-h", "--help":
		if rejectGlobals(args[0], global, stderr) {
			return 2
		}
		usage(stdout)
		return 0
	default:
		fmt.Fprintf(stderr, "btcpeek: unknown command %q\n", args[0])
		usage(stderr)
		return 2
	}
}

func rejectGlobals(command string, global []string, stderr io.Writer) bool {
	if len(global) == 0 {
		return false
	}
	fmt.Fprintf(stderr, "btcpeek: output flags are not supported by %q\n", command)
	return true
}

func usage(w io.Writer) {
	fmt.Fprintln(w, "btcpeek - Bitcoin market data CLI backend")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Usage:")
	fmt.Fprintln(w, "  btcpeek now [--raw | --json] [--symbol SYMBOL]")
	fmt.Fprintln(w, "  btcpeek warm [--strict] [--symbol SYMBOL]...")
	fmt.Fprintln(w, "  btcpeek serve")
	fmt.Fprintln(w, "  btcpeek status [--json]")
	fmt.Fprintln(w, "  btcpeek probe [--json] [--symbol SYMBOL]")
	fmt.Fprintln(w, "  btcpeek stats   (not implemented yet)")
	fmt.Fprintln(w, "  btcpeek sync    (not implemented yet)")
	fmt.Fprintln(w, "  btcpeek help")
}

func runNow(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("now", flag.ContinueOnError)
	fs.SetOutput(stderr)
	raw := fs.Bool("raw", false, "print only the price with no extra text")
	asJSON := fs.Bool("json", false, "print the result as JSON")
	symbol := fs.String("symbol", "", "override the configured trading pair")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: btcpeek now [--raw | --json] [--symbol SYMBOL]")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "btcpeek: unexpected argument %q\n", fs.Arg(0))
		return 2
	}
	if *raw && *asJSON {
		fmt.Fprintln(stderr, "btcpeek: --raw and --json cannot be used together")
		return 2
	}

	cfg, err := loadConfig()
	if err != nil {
		fmt.Fprintf(stderr, "btcpeek: %v\n", err)
		return 1
	}
	if *symbol != "" {
		cfg.DefaultSymbol = provider.NormalizeSymbol(*symbol)
	}

	// Hybrid path: prefer the resident daemon when it is reachable.
	if quote, cached, err := queryDaemon(cfg.DefaultSymbol); err == nil {
		if err := writeQuote(stdout, quote, cached, *raw, *asJSON); err != nil {
			fmt.Fprintf(stderr, "btcpeek: %v\n", err)
			return 1
		}
		return 0
	} else if !errors.Is(err, errDaemonUnavailable) {
		fmt.Fprintf(stderr, "btcpeek: %v\n", err)
		return 1
	}

	svc, err := buildService(cfg, stderr)
	if err != nil {
		fmt.Fprintf(stderr, "btcpeek: %v\n", err)
		return 1
	}

	quote, cached, err := svc.Price(context.Background(), cfg.DefaultSymbol)
	if err != nil {
		fmt.Fprintf(stderr, "btcpeek: %v\n", err)
		return 1
	}
	if err := writeQuote(stdout, quote, cached, *raw, *asJSON); err != nil {
		fmt.Fprintf(stderr, "btcpeek: %v\n", err)
		return 1
	}
	return 0
}

// queryDaemon returns errDaemonUnavailable when the daemon cannot be reached,
// so the caller may fall back to the direct path. A reachable daemon that
// reports an error is surfaced as-is: bypassing it would ignore its
// centralized rate-limit state.
func queryDaemon(symbol string) (provider.Ticker, bool, error) {
	cl, err := client.New()
	if err != nil {
		return provider.Ticker{}, false, errDaemonUnavailable
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	quote, cached, err := cl.Price(ctx, symbol)
	if err == nil {
		return quote, cached, nil
	}
	var apiErr *client.APIError
	if errors.As(err, &apiErr) {
		return provider.Ticker{}, false, err
	}
	return provider.Ticker{}, false, errDaemonUnavailable
}

func runWarm(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("warm", flag.ContinueOnError)
	fs.SetOutput(stderr)
	strict := fs.Bool("strict", false, "exit non-zero when any quote comes from stale cache")
	var symbols stringList
	fs.Var(&symbols, "symbol", "symbol to warm (repeatable, comma-separated)")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: btcpeek warm [--strict] [--symbol SYMBOL]...")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "btcpeek: unexpected argument %q\n", fs.Arg(0))
		return 2
	}

	cfg, err := loadConfig()
	if err != nil {
		fmt.Fprintf(stderr, "btcpeek: %v\n", err)
		return 1
	}
	targets := []string(symbols)
	if len(targets) == 0 {
		targets = cfg.WarmSymbols()
	}

	// Prefer the resident daemon so warm shares its cache and rate-limit state.
	if cl, err := client.New(); err == nil {
		failed, stale, handled := warmVia(stdout, stderr, targets, func(sym string) (provider.Ticker, bool, error) {
			return daemonRefresh(cl, sym)
		})
		if handled {
			return warmResult(failed, stale, *strict, stderr)
		}
	}

	svc, err := buildService(cfg, stderr)
	if err != nil {
		fmt.Fprintf(stderr, "btcpeek: %v\n", err)
		return 1
	}

	failed, stale, _ := warmVia(stdout, stderr, targets, func(sym string) (provider.Ticker, bool, error) {
		return svc.Refresh(context.Background(), sym)
	})
	return warmResult(failed, stale, *strict, stderr)
}

// warmVia refreshes each target through do, printing progress and failures.
// It returns handled=false when do reports the daemon as unavailable
// (errDaemonUnavailable), so the caller can fall back to the direct path.
func warmVia(w, errW io.Writer, targets []string, do func(string) (provider.Ticker, bool, error)) (failed, stale, handled bool) {
	handled = true
	for _, sym := range targets {
		quote, cached, err := do(sym)
		if errors.Is(err, errDaemonUnavailable) {
			return failed, stale, false
		}
		if err != nil {
			fmt.Fprintf(errW, "btcpeek: warm %s: %v\n", sym, err)
			failed = true
			continue
		}
		writeWarm(w, quote, cached)
		if cached {
			stale = true
		}
	}
	return failed, stale, handled
}

// warmResult maps a warm outcome to an exit code.
func warmResult(failed, stale, strict bool, stderr io.Writer) int {
	if warmFailed(failed, stale, strict) {
		if !failed {
			fmt.Fprintln(stderr, "btcpeek: warm: one or more quotes came from stale cache")
		}
		return 1
	}
	return 0
}

func warmFailed(failed, stale, strict bool) bool {
	if failed {
		return true
	}
	return strict && stale
}

func daemonRefresh(cl *client.Client, symbol string) (provider.Ticker, bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	quote, cached, err := cl.Refresh(ctx, symbol)
	if err == nil {
		return quote, cached, nil
	}
	var apiErr *client.APIError
	if errors.As(err, &apiErr) {
		return provider.Ticker{}, false, err
	}
	return provider.Ticker{}, false, errDaemonUnavailable
}

func writeWarm(w io.Writer, quote provider.Ticker, cached bool) {
	fmt.Fprintf(w, "%s: %s (%s, cached=%t)\n", quote.Symbol, formatPrice(quote.Price), quote.Provider, cached)
}

func runServe(args []string, stderr io.Writer) int {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: btcpeek serve")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "btcpeek: unexpected argument %q\n", fs.Arg(0))
		return 2
	}

	cfg, err := loadConfig()
	if err != nil {
		fmt.Fprintf(stderr, "btcpeek: %v\n", err)
		return 1
	}
	svc, err := buildService(cfg, stderr)
	if err != nil {
		fmt.Fprintf(stderr, "btcpeek: %v\n", err)
		return 1
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := daemon.ListenAndServe(ctx, svc, stderr); err != nil {
		fmt.Fprintf(stderr, "btcpeek: %v\n", err)
		return 1
	}
	return 0
}

func runStatus(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "print the status as JSON")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: btcpeek status [--json]")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "btcpeek: unexpected argument %q\n", fs.Arg(0))
		return 2
	}

	cl, err := client.New()
	if err != nil {
		fmt.Fprintln(stderr, "btcpeek: daemon is not running")
		return 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	st, err := cl.Status(ctx)
	if err != nil {
		var apiErr *client.APIError
		if errors.As(err, &apiErr) {
			fmt.Fprintf(stderr, "btcpeek: %v\n", err)
		} else {
			fmt.Fprintf(stderr, "btcpeek: daemon is not reachable: %v\n", err)
		}
		return 1
	}
	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(st); err != nil {
			fmt.Fprintf(stderr, "btcpeek: %v\n", err)
			return 1
		}
		return 0
	}
	fmt.Fprintf(stdout, "providers: %s\n", strings.Join(st.Providers, ", "))
	fmt.Fprintf(stdout, "ttl: %s\n", st.TTL)
	fmt.Fprintf(stdout, "symbols: %s\n", strings.Join(st.Symbols, ", "))
	fmt.Fprintf(stdout, "cached_entries: %d\n", st.CachedEntries)
	fmt.Fprintf(stdout, "used_weight: %d\n", st.UsedWeight)
	if st.FreshUntil != "" {
		fmt.Fprintf(stdout, "fresh_until: %s\n", st.FreshUntil)
	}
	if st.RateLimitedUntil != "" {
		fmt.Fprintf(stdout, "rate_limited_until: %s\n", st.RateLimitedUntil)
	}
	if len(st.Cooldowns) > 0 {
		names := make([]string, 0, len(st.Cooldowns))
		for name := range st.Cooldowns {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			fmt.Fprintf(stdout, "cooldown_%s: %s\n", name, st.Cooldowns[name])
		}
	}
	if len(st.ProviderHealth) > 0 {
		names := make([]string, 0, len(st.ProviderHealth))
		for name := range st.ProviderHealth {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			h := st.ProviderHealth[name]
			if h.OK {
				fmt.Fprintf(stdout, "provider_health %s: ok (last_seen %s)\n", name, h.LastSeen)
			} else {
				fmt.Fprintf(stdout, "provider_health %s: error: %s (last_seen %s)\n", name, h.LastError, h.LastSeen)
			}
		}
	}
	return 0
}

// stringList is a repeatable, comma-separated flag value.
type stringList []string

func (s *stringList) String() string { return strings.Join(*s, ",") }

func (s *stringList) Set(value string) error {
	for _, part := range strings.Split(value, ",") {
		if symbol := provider.NormalizeSymbol(part); symbol != "" {
			*s = append(*s, symbol)
		}
	}
	return nil
}

func loadConfig() (*config.Config, error) {
	dir, err := paths.EnsureConfigDir()
	if err != nil {
		return nil, err
	}
	return config.Load(filepath.Join(dir, config.FileName))
}

var supportedProviderNames = [...]string{"binance", "bybit", "okx", "kraken", "coinbase", "bitstamp"}

func newProvider(name string, client *http.Client) (provider.MarketProvider, error) {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "binance":
		return binance.New("", client), nil
	case "bybit":
		return bybit.New("", client), nil
	case "okx":
		return okx.New("", client), nil
	case "kraken":
		return kraken.New("", client), nil
	case "coinbase":
		return coinbase.New("", client), nil
	case "bitstamp":
		return bitstamp.New("", client), nil
	default:
		return nil, fmt.Errorf("unknown provider %q in configuration", name)
	}
}

func buildProviders(cfg *config.Config) ([]provider.MarketProvider, error) {
	var providers []provider.MarketProvider
	for _, name := range cfg.Providers {
		p, err := newProvider(name, nil)
		if err != nil {
			return nil, err
		}
		providers = append(providers, p)
	}
	if len(providers) == 0 {
		return nil, errors.New("no providers configured")
	}
	return providers, nil
}

func buildService(cfg *config.Config, stderr io.Writer) (*service.Service, error) {
	cacheDir, err := paths.EnsureCacheDir()
	if err != nil {
		return nil, err
	}
	cache, err := storage.NewCache(cacheDir, cfg.CacheTTL)
	if err != nil {
		return nil, err
	}
	providers, err := buildProviders(cfg)
	if err != nil {
		return nil, err
	}
	return service.New(service.Options{
		Providers:     providers,
		TTL:           cfg.CacheTTL,
		Symbols:       cfg.WarmSymbols(),
		DefaultSymbol: cfg.DefaultSymbol,
		Cache:         cache,
		Log:           stderr,
	}), nil
}

// formatPrice renders prices deterministically without exponent notation.
// Values >= 0.01 keep the original contract (at least two decimals and up to
// eight, trimming trailing zeros beyond the second decimal). Smaller positive
// or negative values use up to ten significant digits so low-priced assets do
// not collapse to 0.00.
func formatPrice(price float64) string {
	abs := math.Abs(price)
	if abs > 0 && abs < 0.01 {
		decimals := 10 - int(math.Floor(math.Log10(abs))) - 1
		if decimals < 2 {
			decimals = 2
		}
		if decimals > 18 {
			decimals = 18
		}
		s := strconv.FormatFloat(price, 'f', decimals, 64)
		s = strings.TrimRight(s, "0")
		if strings.HasSuffix(s, ".") {
			return s + "00"
		}
		return s
	}
	s := strconv.FormatFloat(price, 'f', 8, 64)
	s = strings.TrimRight(s, "0")
	if strings.HasSuffix(s, ".") {
		return s + "00"
	}
	if dot := strings.IndexByte(s, '.'); dot >= 0 && len(s)-dot-1 < 2 {
		s += strings.Repeat("0", 2-(len(s)-dot-1))
	}
	return s
}

type jsonQuote struct {
	Symbol    string          `json:"symbol"`
	Price     json.RawMessage `json:"price"`
	Timestamp string          `json:"timestamp"`
	Provider  string          `json:"provider"`
	Cached    bool            `json:"cached"`
}

func writeQuote(w io.Writer, quote provider.Ticker, cached, raw, asJSON bool) error {
	price := formatPrice(quote.Price)
	switch {
	case raw:
		_, err := fmt.Fprintf(w, "%s\n", price)
		return err
	case asJSON:
		out := jsonQuote{
			Symbol:    quote.Symbol,
			Price:     json.RawMessage(price),
			Timestamp: quote.Timestamp.UTC().Format(time.RFC3339),
			Provider:  quote.Provider,
			Cached:    cached,
		}
		enc := json.NewEncoder(w)
		enc.SetEscapeHTML(false)
		return enc.Encode(out)
	default:
		status := ""
		if cached {
			status = " (cached)"
		}
		_, err := fmt.Fprintf(w, "%s: %s (%s)%s\n", quote.Symbol, price, quote.Provider, status)
		return err
	}
}
