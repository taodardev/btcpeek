package httpjson

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/taodardev/btcpeek/provider"
)

func TestParseRetryAfter(t *testing.T) {
	cases := []struct {
		in   string
		want time.Duration
	}{
		{"120", 120 * time.Second},
		{"0", 0},
		{"-5", 0},
		{"", 0},
		{"invalid", 0},
	}
	for _, c := range cases {
		if got := ParseRetryAfter(c.in); got != c.want {
			t.Errorf("ParseRetryAfter(%q) = %v, want %v", c.in, got, c.want)
		}
	}
}

func TestParseRetryAfterHTTPDate(t *testing.T) {
	future := time.Now().Add(90 * time.Second).UTC().Format(http.TimeFormat)
	if got := ParseRetryAfter(future); got <= 0 {
		t.Errorf("ParseRetryAfter(%q) = %v, want > 0", future, got)
	}
}

func TestGetRateLimit(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "30")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()

	_, err := Get(context.Background(), srv.Client(), srv.URL, "test", GetOptions{
		RateLimitStatuses: []int{http.StatusTooManyRequests},
	})
	var rl *provider.RateLimitError
	if !errors.As(err, &rl) {
		t.Fatalf("err = %v, want *RateLimitError", err)
	}
	if rl.StatusCode != http.StatusTooManyRequests {
		t.Errorf("StatusCode = %d, want 429", rl.StatusCode)
	}
	if rl.RetryAfter != 30*time.Second {
		t.Errorf("RetryAfter = %v, want 30s", rl.RetryAfter)
	}
}

func TestGetNon2xx(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer srv.Close()

	if _, err := Get(context.Background(), srv.Client(), srv.URL, "test", GetOptions{}); err == nil {
		t.Fatal("Get = nil error, want error for non-2xx")
	}
}

func TestGetBodyAndOnHeader(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Weight", "7")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	var weight string
	body, err := Get(context.Background(), srv.Client(), srv.URL, "test", GetOptions{
		OnHeader: func(h http.Header) { weight = h.Get("X-Weight") },
	})
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if string(body) != `{"ok":true}` {
		t.Errorf("body = %q, want {\"ok\":true}", string(body))
	}
	if weight != "7" {
		t.Errorf("OnHeader weight = %q, want 7", weight)
	}
}

func TestParseJSONNumberForms(t *testing.T) {
	if got, err := ParseJSONFloat(json.RawMessage(`"12.5"`)); err != nil || got != 12.5 {
		t.Errorf("ParseJSONFloat(string) = %v, %v; want 12.5, nil", got, err)
	}
	if got, err := ParseJSONFloat(json.RawMessage(`12.5`)); err != nil || got != 12.5 {
		t.Errorf("ParseJSONFloat(number) = %v, %v; want 12.5, nil", got, err)
	}
	if got, err := ParseJSONInt(json.RawMessage(`"7"`)); err != nil || got != 7 {
		t.Errorf("ParseJSONInt(string) = %v, %v; want 7, nil", got, err)
	}
	if got, err := ParseJSONInt(json.RawMessage(`7`)); err != nil || got != 7 {
		t.Errorf("ParseJSONInt(number) = %v, %v; want 7, nil", got, err)
	}
}

func TestParseKlineRowSeconds(t *testing.T) {
	row := []json.RawMessage{
		json.RawMessage(`1700000000`),
		json.RawMessage(`"100"`),
		json.RawMessage(`"110"`),
		json.RawMessage(`"90"`),
		json.RawMessage(`"105"`),
		json.RawMessage(`"12.3"`),
		json.RawMessage(`"12.5"`),
	}
	c, err := ParseKlineRow(row, false, 6)
	if err != nil {
		t.Fatalf("ParseKlineRow: %v", err)
	}
	if want := time.Unix(1700000000, 0).UTC(); !c.OpenTime.Equal(want) {
		t.Errorf("OpenTime = %v, want %v", c.OpenTime, want)
	}
	if c.Volume != 12.5 {
		t.Errorf("Volume = %v, want 12.5", c.Volume)
	}
}

func TestParseKlineRowMillis(t *testing.T) {
	row := []json.RawMessage{
		json.RawMessage(`1700000000000`),
		json.RawMessage(`"100"`),
		json.RawMessage(`"110"`),
		json.RawMessage(`"90"`),
		json.RawMessage(`"105"`),
		json.RawMessage(`"12.5"`),
	}
	c, err := ParseKlineRow(row, true, 5)
	if err != nil {
		t.Fatalf("ParseKlineRow: %v", err)
	}
	if want := time.UnixMilli(1700000000000).UTC(); !c.OpenTime.Equal(want) {
		t.Errorf("OpenTime = %v, want %v", c.OpenTime, want)
	}
	if c.Volume != 12.5 {
		t.Errorf("Volume = %v, want 12.5", c.Volume)
	}
}
