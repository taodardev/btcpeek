package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/taodardev/btcpeek/internal/providerbench"
)

func TestProbeTargets(t *testing.T) {
	targets := probeTargets()
	if len(targets) != len(supportedProviderNames) {
		t.Fatalf("targets = %d, want %d", len(targets), len(supportedProviderNames))
	}
	for i, target := range targets {
		if target.Name != supportedProviderNames[i] {
			t.Errorf("target %d = %q, want %q", i, target.Name, supportedProviderNames[i])
		}
		p, err := target.New(&http.Client{})
		if err != nil {
			t.Errorf("build %s: %v", target.Name, err)
			continue
		}
		if p.Name() != target.Name {
			t.Errorf("provider name = %q, want %q", p.Name(), target.Name)
		}
	}
}

func TestWriteProbeJSON(t *testing.T) {
	report := providerbench.Report{
		Symbol:  "BTCUSDT",
		Samples: 5,
		Results: []providerbench.Result{
			{
				Provider: "coinbase", Status: providerbench.StatusOK,
				Attempts: 5, Successes: 5,
				Min: 40 * time.Millisecond, Median: 45 * time.Millisecond, Max: 60 * time.Millisecond,
			},
			{
				Provider: "kraken", Status: providerbench.StatusFailed,
				Attempts: 5, LastError: "connection failed",
			},
		},
		RecommendedProviders: []string{"coinbase", "binance"},
	}
	var out bytes.Buffer
	if err := writeProbeJSON(&out, report); err != nil {
		t.Fatalf("writeProbeJSON: %v", err)
	}
	var decoded struct {
		Symbol  string `json:"symbol"`
		Results []struct {
			Provider  string `json:"provider"`
			Status    string `json:"status"`
			Median    string `json:"median"`
			LastError string `json:"last_error"`
		} `json:"results"`
		Recommended []string `json:"recommended_providers"`
	}
	if err := json.Unmarshal(out.Bytes(), &decoded); err != nil {
		t.Fatalf("invalid JSON %q: %v", out.String(), err)
	}
	if decoded.Symbol != "BTCUSDT" || len(decoded.Results) != 2 {
		t.Errorf("decoded = %+v", decoded)
	}
	if decoded.Results[0].Median != "45ms" {
		t.Errorf("median = %q, want 45ms", decoded.Results[0].Median)
	}
	if decoded.Results[1].LastError != "connection failed" {
		t.Errorf("last error = %q", decoded.Results[1].LastError)
	}
	if len(decoded.Recommended) != 2 || decoded.Recommended[1] != "binance" {
		t.Errorf("recommended = %v", decoded.Recommended)
	}
}

func TestWriteProbeHuman(t *testing.T) {
	report := providerbench.Report{
		Symbol:  "BTCUSDT",
		Samples: 5,
		Results: []providerbench.Result{{
			Provider: "coinbase", Status: providerbench.StatusPartial,
			Attempts: 5, Successes: 4,
			Min: time.Millisecond, Median: 2 * time.Millisecond, Max: 3 * time.Millisecond,
			LastError: "temporary failure",
		}},
		RecommendedProviders: []string{"coinbase", "binance"},
	}
	var out bytes.Buffer
	if err := writeProbeHuman(&out, report); err != nil {
		t.Fatalf("writeProbeHuman: %v", err)
	}
	for _, want := range []string{
		"samples_per_provider: 5 (cold connections)",
		"coinbase", "partial", "4/5", "2ms",
		"error coinbase: temporary failure",
		`recommended_providers: ["coinbase","binance"]`,
		"Binance is retained for interval coverage",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output does not contain %q:\n%s", want, out.String())
		}
	}

	out.Reset()
	report.RecommendedProviders = nil
	if err := writeProbeHuman(&out, report); err != nil {
		t.Fatalf("writeProbeHuman without recommendation: %v", err)
	}
	if strings.Contains(out.String(), "Binance is retained") {
		t.Errorf("unexpected Binance note without recommendation:\n%s", out.String())
	}
}

func TestProbeRejectsUnexpectedArgument(t *testing.T) {
	var out, errOut bytes.Buffer
	if got := run([]string{"probe", "unexpected"}, &out, &errOut); got != 2 {
		t.Errorf("exit = %d, want 2", got)
	}
	if out.Len() != 0 || !strings.Contains(errOut.String(), "unexpected argument") {
		t.Errorf("stdout/stderr = %q/%q", out.String(), errOut.String())
	}
}
