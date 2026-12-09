//go:build linux

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"

	"github.com/mkaand/allmy-remote/internal/credentialbroker"
	"github.com/mkaand/allmy-remote/internal/credentialvault"
)

var brokerVersion = "development"

var errProvisioning = errors.New("credential broker provisioning invalid")

func configuredUID(value string) (uint32, error) {
	n, err := strconv.ParseUint(value, 10, 32)
	if err != nil || n == 0 || n >= 4294967295 || strconv.FormatUint(n, 10) != value {
		return 0, errProvisioning
	}
	return uint32(n), nil
}

// Only the system manager supplies the socket and unsealed key. No key
// argument, environment plaintext, TPM device access or network listener.
func run() error {
	if len(os.Args) != 2 || os.Geteuid() == 0 {
		return errProvisioning
	}
	uid, err := configuredUID(os.Args[1])
	if err != nil || uid == uint32(os.Geteuid()) {
		return errProvisioning
	}
	if os.Getenv("LISTEN_PID") != strconv.Itoa(os.Getpid()) || os.Getenv("LISTEN_FDS") != "1" {
		return errProvisioning
	}
	f := os.NewFile(3, "credential-socket")
	if f == nil {
		return errProvisioning
	}
	raw, err := net.FileListener(f)
	_ = f.Close()
	if err != nil {
		return errProvisioning
	}
	defer raw.Close()
	listener, ok := raw.(*net.UnixListener)
	if !ok || listener.Addr().String() != credentialbroker.SocketPath(uid) {
		return errProvisioning
	}
	listener.SetUnlinkOnClose(false)
	credentials := os.Getenv("CREDENTIALS_DIRECTORY")
	stateDir := os.Getenv("STATE_DIRECTORY")
	if !filepath.IsAbs(credentials) || !filepath.IsAbs(stateDir) {
		return errProvisioning
	}
	keyFile, err := os.Open(filepath.Join(credentials, "vault-key"))
	if err != nil {
		return errProvisioning
	}
	key, err := io.ReadAll(io.LimitReader(keyFile, 33))
	_ = keyFile.Close()
	defer clear(key)
	if err != nil || len(key) != 32 {
		return errProvisioning
	}
	vault, err := credentialvault.Open(stateDir, uid, key)
	clear(key)
	if err != nil {
		return errProvisioning
	}
	defer vault.Close()
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	return credentialbroker.Serve(ctx, listener, uid, vault)
}

func main() {
	if len(os.Args) == 2 && os.Args[1] == "--version" {
		fmt.Println("v" + brokerVersion)
		return
	}
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "AllMy Remote credential broker unavailable")
		os.Exit(1)
	}
}
