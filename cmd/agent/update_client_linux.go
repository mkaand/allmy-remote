//go:build linux && cgo && linuxdesktop

package main

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/mkaand/allmy-remote/internal/agentupdate"
	"golang.org/x/sys/unix"
)

const linuxRestartArg = "--update-restart"

type linuxRestartMode struct {
	hidden  bool
	connect bool
}

func (m linuxRestartMode) args() []string {
	return []string{strconv.FormatBool(m.hidden), strconv.FormatBool(m.connect)}
}

func parseLinuxRestartMode(args []string) (linuxRestartMode, error) {
	var m linuxRestartMode
	if len(args) != 2 || (args[0] != "true" && args[0] != "false") ||
		(args[1] != "true" && args[1] != "false") {
		return m, errors.New("invalid update restart arguments")
	}
	m.hidden, m.connect = args[0] == "true", args[1] == "true"
	return m, nil
}

type linuxUpdateRestart struct {
	mode linuxRestartMode
}

func (*linuxUpdateRestart) Error() string { return "agent update restart" }

func linuxUpdaterClient(ctx context.Context, op byte, prepared *agentupdate.Prepared) (string, error) {
	if op != 'Q' && op != 'R' && op != 'U' || (op == 'U') != (prepared != nil) {
		return "", errors.New("invalid updater request")
	}
	if os.Geteuid() == 0 {
		return "", errors.New("desktop updater must not run as root")
	}
	if err := rootOwnedPath(linuxUpdateSocket, true); err != nil {
		return "", err
	}
	path := filepath.Join(linuxUpdateSocket, strconv.Itoa(os.Geteuid())+".sock")
	var st unix.Stat_t
	if err := unix.Lstat(path, &st); err != nil || st.Mode&unix.S_IFMT != unix.S_IFSOCK ||
		st.Uid != uint32(os.Geteuid()) || st.Mode&0777 != 0600 {
		return "", errors.New("unavailable or unsafe update socket")
	}
	dialer := net.Dialer{Timeout: 5 * time.Second}
	raw, err := dialer.DialContext(ctx, "unix", path)
	if err != nil {
		return "", err
	}
	conn, ok := raw.(*net.UnixConn)
	if !ok {
		raw.Close()
		return "", errors.New("unexpected update transport")
	}
	defer conn.Close()
	if uid, err := linuxPeerUID(conn); err != nil || uid != 0 {
		return "", errors.New("untrusted update service")
	}
	if err := conn.SetDeadline(time.Now().Add(3 * time.Minute)); err != nil {
		return "", err
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	if n, err := conn.Write([]byte{op}); err != nil || n != 1 {
		return "", errors.New("update request failed")
	}
	if prepared != nil {
		key, err := agentupdate.TrustedKey()
		if err != nil {
			return "", err
		}
		if err := agentupdate.TransferPrepared(conn, *prepared, key); err != nil {
			return "", err
		}
	}
	if err := conn.CloseWrite(); err != nil {
		return "", err
	}
	data, err := io.ReadAll(io.LimitReader(conn, 32))
	if err != nil {
		return "", err
	}
	switch string(data) {
	case "idle\n", "pending\n", "installed\n":
		return string(data), nil
	default:
		return "", errors.New("update service did not confirm request")
	}
}

func linuxUserUpdateRoot() (string, error) {
	dir := os.Getenv("XDG_RUNTIME_DIR")
	var st unix.Stat_t
	if !filepath.IsAbs(dir) || unix.Lstat(dir, &st) != nil ||
		st.Mode&unix.S_IFMT != unix.S_IFDIR || st.Mode&0077 != 0 || st.Uid != uint32(os.Geteuid()) {
		return "", errors.New("private XDG runtime directory required")
	}
	root := filepath.Join(dir, "allmy-remote-update")
	if err := os.Mkdir(root, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return "", err
	}
	if unix.Lstat(root, &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFDIR ||
		st.Mode&0077 != 0 || st.Uid != uint32(os.Geteuid()) {
		return "", errors.New("unsafe desktop update staging root")
	}
	return root, nil
}

type linuxUpdateResult struct {
	root     string
	origin   string
	prepared *agentupdate.Prepared
	pending  bool

	retryRecovery bool
}

func (r linuxUpdateResult) discard() {
	if r.prepared != nil {
		_ = r.prepared.Stage.Discard(r.root)
	}
}

func checkLinuxUpdate(ctx context.Context, enabled bool, origin string) linuxUpdateResult {
	var result linuxUpdateResult
	if _, err := agentupdate.TrustedKey(); err != nil {
		return result
	}
	if executable, err := os.Executable(); err != nil || executable != linuxUpdateTargets()["allmy-remote"] {
		return result
	}
	query, cancel := context.WithTimeout(ctx, 20*time.Second)
	answer, err := linuxUpdaterClient(query, 'Q', nil)
	cancel()
	if err != nil {
		// No GitHub requests are made by this local-only recovery retry.
		result.retryRecovery = true
		return result
	}
	if answer == "pending\n" {
		result.pending = true
		return result
	}
	if answer != "idle\n" || !enabled || origin == "" || ctx.Err() != nil {
		return result
	}
	root, err := linuxUserUpdateRoot()
	if err != nil {
		return result
	}
	if err := agentupdate.CleanAbandoned(root); err != nil {
		return result
	}
	prepared, _ := agentupdate.CheckAndPrepare(ctx, origin, agentVersion, linuxUpdatePlatform, root)
	return linuxUpdateResult{root: root, origin: origin, prepared: prepared}
}

func installLinuxUpdate(result linuxUpdateResult) error {
	defer result.discard()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	op := byte('R')
	if !result.pending {
		if result.prepared == nil || !loadLinuxAutoUpdate() {
			return errors.New("update no longer enabled")
		}
		op = 'U'
	}
	answer, err := linuxUpdaterClient(ctx, op, result.prepared)
	if err != nil {
		return err
	}
	if answer != "installed\n" {
		return errors.New("update installation not confirmed")
	}
	return nil
}

// The UI owns the returned cancellation function and drains the single result
// before destroying GTK. A completed worker does not cancel its own context:
// the UI must distinguish a normal result from an explicitly cancelled check.
func startLinuxUpdateCheck(parent context.Context, enabled bool, origin string, wake func()) (context.Context, context.CancelFunc, chan linuxUpdateResult) {
	ctx, cancel := context.WithCancel(parent)
	done := make(chan linuxUpdateResult, 1)
	go func() {
		done <- checkLinuxUpdate(ctx, enabled, origin)
		wake()
	}()
	return ctx, cancel, done
}
