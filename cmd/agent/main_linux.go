//go:build linux && cgo && linuxdesktop

package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/mkaand/allmy-remote/internal/agent"
	"github.com/mkaand/allmy-remote/internal/telemetry"
	"golang.org/x/sys/unix"
)

var agentVersion = "development"

func lockLinuxAgent() (int, error) {
	dir := os.Getenv("XDG_RUNTIME_DIR")
	if !filepath.IsAbs(dir) {
		return -1, errors.New("private XDG runtime directory required")
	}
	var st unix.Stat_t
	if unix.Lstat(dir, &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFDIR || st.Mode&0077 != 0 || st.Uid != uint32(os.Geteuid()) {
		return -1, errors.New("unsafe XDG runtime directory")
	}
	fd, err := unix.Open(filepath.Join(dir, "allmy-remote.lock"), unix.O_CREAT|unix.O_RDWR|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0600)
	if err != nil {
		return -1, errors.New("agent lock unavailable")
	}
	if unix.Fstat(fd, &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFREG || st.Mode&0077 != 0 || st.Uid != uint32(os.Geteuid()) || st.Nlink != 1 || unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB) != nil {
		_ = unix.Close(fd)
		return -1, errors.New("another agent operation is running or lock is unsafe")
	}
	return fd, nil
}

func readLinuxGrant(ctx context.Context) (string, error) {
	fd := int(os.Stdin.Fd())
	original, err := unix.IoctlGetTermios(fd, unix.TCGETS)
	if err != nil {
		return "", errors.New("interactive terminal required")
	}
	hidden := *original
	hidden.Lflag &^= unix.ECHO
	if err := unix.IoctlSetTermios(fd, unix.TCSETS, &hidden); err != nil {
		return "", errors.New("cannot disable terminal echo")
	}
	defer func() {
		_ = unix.IoctlSetTermios(fd, unix.TCSETS, original)
		fmt.Fprintln(os.Stderr)
	}()
	fmt.Fprint(os.Stderr, "One-time enrollment grant: ")
	var buffer [128]byte
	defer clear(buffer[:])
	for ctx.Err() == nil {
		poll := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
		n, err := unix.Poll(poll, 200)
		if err == unix.EINTR {
			continue
		}
		if err != nil {
			return "", errors.New("cannot read enrollment grant")
		}
		if n == 0 {
			continue
		}
		count, err := unix.Read(fd, buffer[:])
		if err == unix.EINTR {
			continue
		}
		if err != nil || count == 0 || count == len(buffer) {
			return "", errors.New("invalid enrollment grant input")
		}
		return strings.TrimSuffix(strings.TrimSuffix(string(buffer[:count]), "\n"), "\r"), nil
	}
	return "", ctx.Err()
}

func runLinux() error {
	if len(os.Args) == 3 && os.Args[1] == linuxUpdateService {
		return runLinuxUpdateService(os.Args[2])
	}
	if len(os.Args) == 2 && os.Args[1] == "--version" {
		fmt.Println("v" + agentVersion)
		return nil
	}
	if os.Geteuid() == 0 {
		return errors.New("run the agent as the logged-in user, not root")
	}
	var err error
	credentialMode, err = provisionedCredentialMode()
	if err != nil {
		return err
	}
	if credentialMode == modeMigration && (len(os.Args) != 2 || os.Args[1] != "migrate-credentials") {
		return errors.New("Credential migration in progress; complete provisioning first.")
	}
	if guiBuild == "1" {
		var restart *linuxRestartMode
		if len(os.Args) > 1 && os.Args[1] == linuxRestartArg {
			mode, err := parseLinuxRestartMode(os.Args[2:])
			if err != nil {
				return err
			}
			restart = &mode
		}
		if restart != nil || len(os.Args) == 1 || len(os.Args) == 2 && os.Args[1] == "--autostart" {
			err := runLinuxDesktop(restart == nil && len(os.Args) == 2, restart)
			var next *linuxUpdateRestart
			if errors.As(err, &next) {
				exe := linuxUpdateTargets()["allmy-remote"]
				args := append([]string{exe, linuxRestartArg}, next.mode.args()...)
				return unix.Exec(exe, args, os.Environ())
			}
			return err
		}
	}
	if len(os.Args) < 2 {
		return errors.New("usage: allmy-agent pair --server HTTPS_ORIGIN | run | unpair | migrate-credentials | finalize-credentials | wipe-local --confirm-revoked | --version")
	}
	var origin string
	switch os.Args[1] {
	case "pair":
		fs := flag.NewFlagSet("pair", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		server := fs.String("server", "", "HTTPS server origin")
		if fs.Parse(os.Args[2:]) != nil || fs.NArg() != 0 {
			return errors.New("usage: allmy-agent pair --server HTTPS_ORIGIN")
		}
		var err error
		origin, err = agent.Origin(*server)
		if err != nil {
			return err
		}
	case "wipe-local":
		if len(os.Args) != 3 || os.Args[2] != "--confirm-revoked" {
			return errors.New("revoke this device in the dashboard first; use wipe-local --confirm-revoked")
		}
	case "run", "unpair", "migrate-credentials", "finalize-credentials", "verify-empty-broker":
		if len(os.Args) != 2 {
			return errors.New("unexpected arguments")
		}
	default:
		return errors.New("unknown operation")
	}
	lock, err := lockLinuxAgent()
	if err != nil {
		return err
	}
	defer unix.Close(lock)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	switch os.Args[1] {
	case "verify-empty-broker":
		if credentialMode != modeBroker {
			return errCredentialPolicy
		}
		_, exists, err := brokerEnrollment(ctx)
		if err != nil || exists {
			return errors.New("broker enrollment not verified empty")
		}
		fmt.Println("Broker enrollment verified empty.")
		return nil
	case "wipe-local":
		return wipeLinuxLocal(ctx)
	case "migrate-credentials":
		return migrateLinuxCredentials(ctx)
	case "finalize-credentials":
		return finalizeLinuxCredentials(ctx)
	case "pair":
		_, exists, err := loadLinuxEnrollmentContext(ctx)
		if err != nil {
			return err
		}
		if exists {
			return errors.New("existing enrollment; revoke in dashboard and unpair first")
		}
		fmt.Println("Pairing authorizes device presence only. No remote control or clipboard.")
		fmt.Println("Server:", origin)
		grant, err := readLinuxGrant(ctx)
		if err != nil {
			return err
		}
		state, err := agent.EnrollPlatform(ctx, origin, grant, "linux", http.DefaultClient)
		if err != nil {
			return err
		}
		if err := saveLinuxEnrollment(state); err != nil {
			return errors.New("enrollment issued but secure storage failed; revoke the new device in the dashboard")
		}
		fmt.Println("Paired. Run the agent explicitly to connect.")
	case "run":
		state, exists, err := loadLinuxEnrollmentContext(ctx)
		if err != nil {
			return err
		}
		if !exists {
			return errors.New("no saved enrollment; pair first")
		}
		fmt.Println("AllMy Remote agent v" + agentVersion + ": presence only. Ctrl+C disconnects.")
		return agent.RunWithTelemetry(ctx, state, http.DefaultClient, func(message string) { fmt.Println(message) }, telemetry.LinuxCollector())
	case "unpair":
		current, exists, err := loadLinuxEnrollmentContext(ctx)
		if err != nil {
			return err
		}
		if exists {
			if _, err := takeLinuxRestore(ctx, current); err != nil {
				return errors.New("cannot clear protected screen sharing permission")
			}
		}
		if err := setLinuxStartup(false); err != nil {
			return errors.New("cannot disable local autostart; enrollment not removed")
		}
		if err := clearLinuxEnrollment(); err != nil {
			return err
		}
		fmt.Println("Local enrollment removed. Revoke the device in the dashboard.")
	}
	return nil
}

func main() {
	if err := runLinux(); err != nil && !errors.Is(err, context.Canceled) {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
