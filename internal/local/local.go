// Package local defines the transport metadata and wire types shared by the
// resident daemon and its thin clients.
package local

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/taodardev/btcpeek/internal/paths"
)

// goos is a variable so tests can exercise the Windows metadata layout.
var goos = runtime.GOOS

// Endpoint describes how to reach a running daemon.
type Endpoint struct {
	Network string
	Address string
	Token   string
}

// IsWindows reports whether the endpoint layout uses TCP metadata files.
func IsWindows() bool { return goos == "windows" }

func runtimeDir() (string, error) {
	if goos != "windows" {
		if rt := os.Getenv("XDG_RUNTIME_DIR"); rt != "" {
			return filepath.Join(rt, "btcpeek"), nil
		}
	}
	return paths.DataDir()
}

// EnsureDir creates the directory holding daemon metadata.
func EnsureDir() (string, error) {
	dir, err := runtimeDir()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("local: create runtime directory %q: %w", dir, err)
	}
	return dir, nil
}

// LockFile returns the path of the instance lock file. The daemon holds an
// exclusive advisory lock on it for its lifetime so at most one instance runs.
func LockFile() (string, error) {
	dir, err := runtimeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "btcpeek.lock"), nil
}

// SocketPath returns the Unix socket path (non-Windows platforms).
func SocketPath() (string, error) {
	dir, err := runtimeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "btcpeek.sock"), nil
}

// EndpointFile returns the path of the endpoint metadata file (Windows). It
// holds the token and loopback address in a single atomic JSON document.
func EndpointFile() (string, error) {
	dir, err := runtimeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "btcpeek.endpoint"), nil
}

// TokenFile returns the path of the shared authentication token file
// (non-Windows platforms).
func TokenFile() (string, error) {
	dir, err := runtimeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "btcpeek.token"), nil
}

// endpointMetadata is the Windows daemon endpoint persisted to disk.
type endpointMetadata struct {
	Token   string `json:"token"`
	Address string `json:"address"`
}

// MarshalEndpoint encodes the Windows endpoint metadata for the given token
// and loopback address.
func MarshalEndpoint(token, address string) ([]byte, error) {
	return json.Marshal(endpointMetadata{Token: token, Address: address})
}

// Resolve reads the daemon metadata. It returns an error when the daemon is
// not running.
func Resolve() (Endpoint, error) {
	if goos == "windows" {
		path, err := EndpointFile()
		if err != nil {
			return Endpoint{}, err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return Endpoint{}, err
		}
		var m endpointMetadata
		if err := json.Unmarshal(data, &m); err != nil {
			return Endpoint{}, err
		}
		if m.Token == "" {
			return Endpoint{}, errors.New("local: empty endpoint token")
		}
		if m.Address == "" {
			return Endpoint{}, errors.New("local: empty endpoint address")
		}
		return Endpoint{Network: "tcp", Address: m.Address, Token: m.Token}, nil
	}

	tokenFile, err := TokenFile()
	if err != nil {
		return Endpoint{}, err
	}
	tokenData, err := os.ReadFile(tokenFile)
	if err != nil {
		return Endpoint{}, err
	}
	token := strings.TrimSpace(string(tokenData))
	if token == "" {
		return Endpoint{}, errors.New("local: empty token file")
	}
	socket, err := SocketPath()
	if err != nil {
		return Endpoint{}, err
	}
	return Endpoint{Network: "unix", Address: socket, Token: token}, nil
}
