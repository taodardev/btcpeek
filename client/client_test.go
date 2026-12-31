package client

import (
	"context"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/taodardev/btcpeek/daemon"
	"github.com/taodardev/btcpeek/internal/local"
	"github.com/taodardev/btcpeek/provider"
	"github.com/taodardev/btcpeek/service"
)

type staticProvider struct {
	price float64
	calls int
}

func (s *staticProvider) Name() string { return "static" }

func (s *staticProvider) GetCurrentPrice(ctx context.Context, symbol string) (provider.Ticker, error) {
	s.calls++
	return provider.Ticker{
		Symbol:    symbol,
		Price:     s.price,
		Timestamp: time.Unix(1700000000, 0),
		Provider:  "static",
	}, nil
}

func (s *staticProvider) GetKlines(ctx context.Context, symbol, interval string, start, end time.Time) ([]provider.Candle, error) {
	return nil, nil
}

func newTestClient(tb testing.TB) (*Client, *staticProvider) {
	tb.Helper()
	if local.IsWindows() {
		tb.Skip("unix socket test")
	}
	tb.Setenv("XDG_RUNTIME_DIR", tb.TempDir())
	tb.Setenv("XDG_DATA_HOME", tb.TempDir())

	dir, err := local.EnsureDir()
	if err != nil {
		tb.Fatalf("EnsureDir: %v", err)
	}
	prov := &staticProvider{price: 42.5}
	svc := service.New(service.Options{
		Providers:     []provider.MarketProvider{prov},
		TTL:           30 * time.Second,
		DefaultSymbol: "BTCUSDT",
	})
	token := "test-token"
	if err := os.WriteFile(filepath.Join(dir, "btcpeek.token"), []byte(token), 0o600); err != nil {
		tb.Fatalf("write token: %v", err)
	}
	ln, err := net.Listen("unix", filepath.Join(dir, "btcpeek.sock"))
	if err != nil {
		tb.Fatalf("listen: %v", err)
	}
	srv := &http.Server{Handler: daemon.Handler(svc, token)}
	go func() { _ = srv.Serve(ln) }()
	tb.Cleanup(func() {
		_ = srv.Close()
		_ = ln.Close()
	})

	cl, err := New()
	if err != nil {
		tb.Fatalf("New: %v", err)
	}
	return cl, prov
}

func TestClientPriceOverUnixSocket(t *testing.T) {
	cl, prov := newTestClient(t)

	ticker, cached, err := cl.Price(context.Background(), "BTCUSDT")
	if err != nil {
		t.Fatalf("Price: %v", err)
	}
	if ticker.Price != 42.5 || cached {
		t.Errorf("ticker=%+v cached=%v, want 42.5/false", ticker, cached)
	}
	ticker, cached, err = cl.Price(context.Background(), "BTCUSDT")
	if err != nil {
		t.Fatalf("Price (cached): %v", err)
	}
	if !cached {
		t.Errorf("second call cached = %v, want true", cached)
	}
	if prov.calls != 1 {
		t.Errorf("provider calls = %d, want 1", prov.calls)
	}
	if _, cached, err := cl.Refresh(context.Background(), "BTCUSDT"); err != nil {
		t.Fatalf("Refresh: %v", err)
	} else if cached {
		t.Error("Refresh returned cached=true, want false")
	}
	if prov.calls != 2 {
		t.Errorf("provider calls after refresh = %d, want 2", prov.calls)
	}
	st, err := cl.Status(context.Background())
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if len(st.Providers) != 1 || st.Providers[0] != "static" {
		t.Errorf("providers = %v, want [static]", st.Providers)
	}
	if err := cl.Ping(context.Background()); err != nil {
		t.Errorf("Ping: %v", err)
	}
}

func BenchmarkClientPriceUnixSocket(b *testing.B) {
	cl, _ := newTestClient(b)
	ctx := context.Background()
	if _, _, err := cl.Price(ctx, "BTCUSDT"); err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, _, err := cl.Price(ctx, "BTCUSDT"); err != nil {
			b.Fatal(err)
		}
	}
}
