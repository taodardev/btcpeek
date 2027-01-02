package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/taodardev/btcpeek/internal/providerbench"
	"github.com/taodardev/btcpeek/provider"
)

const probeOverallTimeout = 3 * time.Minute

func runProbe(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("probe", flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "print the probe results as JSON")
	symbol := fs.String("symbol", "", "override the configured trading pair")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: btcpeek probe [--json] [--symbol SYMBOL]")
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
	if *symbol != "" {
		cfg.DefaultSymbol = provider.NormalizeSymbol(*symbol)
		if cfg.DefaultSymbol == "" {
			fmt.Fprintln(stderr, "btcpeek: probe: symbol is required")
			return 2
		}
	}

	signalCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(signalCtx, probeOverallTimeout)
	defer cancel()
	report, err := providerbench.Run(ctx, probeTargets(), cfg.DefaultSymbol, providerbench.Options{})
	if err != nil {
		fmt.Fprintf(stderr, "btcpeek: probe: %v\n", err)
		return 1
	}
	if *asJSON {
		err = writeProbeJSON(stdout, report)
	} else {
		err = writeProbeHuman(stdout, report)
	}
	if err != nil {
		fmt.Fprintf(stderr, "btcpeek: %v\n", err)
		return 1
	}
	if !report.HasSuccess() {
		return 1
	}
	return 0
}

func probeTargets() []providerbench.Target {
	targets := make([]providerbench.Target, 0, len(supportedProviderNames))
	for _, name := range supportedProviderNames {
		targets = append(targets, providerbench.Target{
			Name: name,
			New: func(client *http.Client) (provider.MarketProvider, error) {
				return newProvider(name, client)
			},
		})
	}
	return targets
}

type probeJSONResult struct {
	Provider  string               `json:"provider"`
	Status    providerbench.Status `json:"status"`
	Attempts  int                  `json:"attempts"`
	Successes int                  `json:"successes"`
	Min       string               `json:"min,omitempty"`
	Median    string               `json:"median,omitempty"`
	Max       string               `json:"max,omitempty"`
	LastError string               `json:"last_error,omitempty"`
}

type probeJSONReport struct {
	Symbol               string            `json:"symbol"`
	Samples              int               `json:"samples"`
	Results              []probeJSONResult `json:"results"`
	RecommendedProviders []string          `json:"recommended_providers"`
}

func writeProbeJSON(w io.Writer, report providerbench.Report) error {
	out := probeJSONReport{
		Symbol:               report.Symbol,
		Samples:              report.Samples,
		Results:              make([]probeJSONResult, 0, len(report.Results)),
		RecommendedProviders: report.RecommendedProviders,
	}
	for _, result := range report.Results {
		item := probeJSONResult{
			Provider:  result.Provider,
			Status:    result.Status,
			Attempts:  result.Attempts,
			Successes: result.Successes,
			LastError: result.LastError,
		}
		if result.Successes > 0 {
			item.Min = result.Min.String()
			item.Median = result.Median.String()
			item.Max = result.Max.String()
		}
		out.Results = append(out.Results, item)
	}
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	return enc.Encode(out)
}

func writeProbeHuman(w io.Writer, report providerbench.Report) error {
	if _, err := fmt.Fprintf(w, "symbol: %s\nsamples_per_provider: %d (cold connections)\n\n", report.Symbol, report.Samples); err != nil {
		return err
	}
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	if _, err := fmt.Fprintln(tw, "provider\tstatus\tsuccesses\tmin\tmedian\tmax"); err != nil {
		return err
	}
	for _, result := range report.Results {
		min, median, max := "-", "-", "-"
		if result.Successes > 0 {
			min = result.Min.String()
			median = result.Median.String()
			max = result.Max.String()
		}
		if _, err := fmt.Fprintf(tw, "%s\t%s\t%d/%d\t%s\t%s\t%s\n",
			result.Provider, result.Status, result.Successes, result.Attempts, min, median, max); err != nil {
			return err
		}
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	for _, result := range report.Results {
		if result.LastError != "" {
			if _, err := fmt.Fprintf(w, "error %s: %s\n", result.Provider, result.LastError); err != nil {
				return err
			}
		}
	}
	recommended, err := json.Marshal(report.RecommendedProviders)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "\nrecommended_providers: %s\n", recommended); err != nil {
		return err
	}
	note := "note: cold price latency only"
	for _, name := range report.RecommendedProviders {
		if name == "binance" {
			note += "; Binance is retained for interval coverage"
			break
		}
	}
	_, err = fmt.Fprintln(w, note)
	return err
}
