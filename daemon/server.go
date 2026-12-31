package daemon

import (
	"context"
	cryptorand "crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/taodardev/btcpeek/internal/fileutil"
	"github.com/taodardev/btcpeek/internal/local"
	"github.com/taodardev/btcpeek/service"
)

// ListenAndServe runs the daemon until ctx is cancelled. It publishes the
// endpoint metadata needed by clients and removes it on shutdown.
func ListenAndServe(ctx context.Context, svc *service.Service, log io.Writer) error {
	if log == nil {
		log = io.Discard
	}
	if _, err := local.EnsureDir(); err != nil {
		return err
	}
	token, err := newToken()
	if err != nil {
		return err
	}
	ln, cleanup, err := listen(token)
	if err != nil {
		return err
	}
	defer cleanup()

	srv := &http.Server{
		Handler:           Handler(svc, token),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	pfCtx, cancelPrefetch := context.WithCancel(ctx)
	defer cancelPrefetch()
	go svc.Prefetch(pfCtx)

	errCh := make(chan error, 1)
	go func() { errCh <- srv.Serve(ln) }()

	fmt.Fprintf(log, "btcpeek: daemon listening on %s (%s)\n", ln.Addr().String(), ln.Addr().Network())

	select {
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			fmt.Fprintf(log, "btcpeek: shutdown: %v\n", err)
		}
		return nil
	case err := <-errCh:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	}
}

func listen(token string) (net.Listener, func(), error) {
	noop := func() {}

	lockFile, err := local.LockFile()
	if err != nil {
		return nil, noop, err
	}
	release, err := acquireInstanceLock(lockFile)
	if errors.Is(err, errAlreadyRunning) && recoverStaleLock(lockFile) {
		release, err = acquireInstanceLock(lockFile)
	}
	if errors.Is(err, errAlreadyRunning) {
		return nil, noop, fmt.Errorf("daemon: already running")
	}
	if err != nil {
		return nil, noop, fmt.Errorf("daemon: acquire instance lock: %w", err)
	}

	// The instance lock is now held; release it on every remaining return.
	fail := func(err error) (net.Listener, func(), error) {
		release()
		return nil, noop, err
	}

	if local.IsWindows() {
		endpointFile, err := local.EndpointFile()
		if err != nil {
			return fail(err)
		}
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return fail(fmt.Errorf("daemon: listen: %w", err))
		}
		payload, err := local.MarshalEndpoint(token, ln.Addr().String())
		if err != nil {
			ln.Close()
			return fail(err)
		}
		if err := fileutil.WriteAtomic(endpointFile, payload); err != nil {
			ln.Close()
			return fail(err)
		}
		info, err := os.Stat(endpointFile)
		if err != nil {
			ln.Close()
			return fail(err)
		}
		return ln, func() {
			removeIfSame(endpointFile, info)
			release()
		}, nil
	}

	sock, err := local.SocketPath()
	if err != nil {
		return fail(err)
	}
	// Holding the instance lock guarantees no live daemon, so any pre-existing
	// socket is stale (left by a crashed daemon) and safe to remove.
	if err := os.Remove(sock); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fail(fmt.Errorf("daemon: remove stale socket %s: %w", sock, err))
	}
	ln, err := net.Listen("unix", sock)
	if err != nil {
		return fail(fmt.Errorf("daemon: listen: %w", err))
	}
	if err := os.Chmod(sock, 0o600); err != nil {
		ln.Close()
		return fail(err)
	}
	sockInfo, err := os.Stat(sock)
	if err != nil {
		ln.Close()
		return fail(err)
	}
	tokenFile, err := local.TokenFile()
	if err != nil {
		ln.Close()
		return fail(err)
	}
	if err := fileutil.WriteAtomic(tokenFile, []byte(token)); err != nil {
		ln.Close()
		return fail(err)
	}
	tokenInfo, err := os.Stat(tokenFile)
	if err != nil {
		ln.Close()
		os.Remove(tokenFile)
		return fail(err)
	}
	return ln, func() {
		removeIfSame(sock, sockInfo)
		removeIfSame(tokenFile, tokenInfo)
		release()
	}, nil
}

// removeIfSame removes path only when it still refers to the same file as fi.
// This prevents a daemon's shutdown from deleting metadata published by a
// newer daemon that has taken over the same path.
func removeIfSame(path string, fi os.FileInfo) {
	cur, err := os.Stat(path)
	if err != nil {
		return
	}
	if os.SameFile(fi, cur) {
		_ = os.Remove(path)
	}
}

func newToken() (string, error) {
	buf := make([]byte, 32)
	if _, err := cryptorand.Read(buf); err != nil {
		return "", fmt.Errorf("daemon: generate token: %w", err)
	}
	return hex.EncodeToString(buf), nil
}
