// Package daemon exposes the btcpeek service over a local HTTP/JSON API on a
// Unix socket (Linux) or loopback TCP with a token (Windows).
package daemon

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/taodardev/btcpeek/api"
	"github.com/taodardev/btcpeek/provider"
	"github.com/taodardev/btcpeek/service"
)

// Handler returns the HTTP handler for the daemon API. When token is not
// empty every request must carry it in the configured header.
func Handler(svc *service.Service, token string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc(api.PathHealth, handleHealth)
	mux.HandleFunc(api.PathPrice, handlePrice(svc))
	mux.HandleFunc(api.PathKlines, handleKlines(svc))
	mux.HandleFunc(api.PathStatus, handleStatus(svc))

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed")
			return
		}
		if token != "" && !constantTimeEqual(r.Header.Get(api.TokenHeader), token) {
			writeError(w, http.StatusUnauthorized, "unauthorized", "unauthorized")
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// constantTimeEqual compares two token strings in constant time. Length is
// checked first (length leaks are acceptable for this local token); the
// comparison itself uses crypto/subtle.
func constantTimeEqual(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

func handlePrice(svc *service.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		symbol := q.Get("symbol")
		var (
			t      provider.Ticker
			cached bool
			err    error
		)
		if refresh := strings.ToLower(strings.TrimSpace(q.Get(api.QueryRefresh))); refresh == "1" || refresh == "true" {
			t, cached, err = svc.Refresh(r.Context(), symbol)
		} else {
			t, cached, err = svc.Price(r.Context(), symbol)
		}
		if err != nil {
			status, code := statusForError(err)
			writeError(w, status, code, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, api.PriceResponse{
			Symbol:    t.Symbol,
			Price:     t.Price,
			Timestamp: t.Timestamp,
			Provider:  t.Provider,
			Cached:    cached,
		})
	}
}

func handleKlines(svc *service.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		interval := strings.TrimSpace(q.Get("interval"))
		if interval == "" {
			writeError(w, http.StatusBadRequest, "invalid_request", "missing interval")
			return
		}
		if !provider.IsCanonicalInterval(interval) {
			writeError(w, http.StatusBadRequest, "invalid_request", "unsupported interval")
			return
		}
		var start, end time.Time
		var err error
		if v := q.Get("start"); v != "" {
			start, err = time.Parse(time.RFC3339, v)
			if err != nil {
				writeError(w, http.StatusBadRequest, "invalid_request", "invalid start timestamp")
				return
			}
		}
		if v := q.Get("end"); v != "" {
			end, err = time.Parse(time.RFC3339, v)
			if err != nil {
				writeError(w, http.StatusBadRequest, "invalid_request", "invalid end timestamp")
				return
			}
		}
		if !start.IsZero() && !end.IsZero() && start.After(end) {
			writeError(w, http.StatusBadRequest, "invalid_request", "start must not be after end")
			return
		}
		symbol := provider.NormalizeSymbol(q.Get("symbol"))
		if symbol == "" {
			symbol = svc.DefaultSymbol()
		}
		candles, err := svc.Klines(r.Context(), symbol, interval, start, end)
		if err != nil {
			status, code := statusForError(err)
			writeError(w, status, code, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, api.KlinesResponse{
			Symbol:   symbol,
			Interval: interval,
			Candles:  candles,
		})
	}
}

func handleStatus(svc *service.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, svc.Status())
	}
}

func statusForError(err error) (int, string) {
	var rl *provider.RateLimitError
	if errors.As(err, &rl) {
		return http.StatusTooManyRequests, "rate_limited"
	}
	var allRL *provider.AllRateLimitedError
	if errors.As(err, &allRL) {
		return http.StatusTooManyRequests, "rate_limited"
	}
	return http.StatusBadGateway, "upstream_error"
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, api.ErrorResponse{Error: api.ErrorBody{Code: code, Message: msg}})
}
