//go:build linux && cgo && linuxdesktop

package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"time"

	"github.com/mkaand/allmy-remote/internal/agentupdate"
	"golang.org/x/sys/unix"
)

const (
	linuxInstallRoot    = "/var/lib/allmy-remote-install"
	linuxUpdatePlatform = "linux/amd64"
	linuxUpdateSocket   = "/run/allmy-remote-update"
	linuxUpdateService  = "--update-service"
)

type linuxInstallRecord struct {
	UID     string            `json:"uid"`
	State   string            `json:"state"`
	Version string            `json:"version"`
	Files   map[string]string `json:"files"`
}

func linuxUpdateTargets() map[string]string {
	return map[string]string{
		"allmy-agent":             "/usr/local/bin/allmy-agent",
		"allmy-remote":            "/usr/local/bin/allmy-remote",
		"allmy-credential-broker": "/usr/local/libexec/allmy-credential-broker",
	}
}

func validInstallUID(value string) (uint32, error) {
	n, err := strconv.ParseUint(value, 10, 32)
	if err != nil || n < 1000 || n == 65534 || strconv.FormatUint(n, 10) != value {
		return 0, errors.New("invalid installer UID")
	}
	return uint32(n), nil
}

// Check every ancestor, not just the leaf. The privileged service never
// traverses a directory writable by the desktop account.
func rootOwnedPath(path string, directory bool) error {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return errors.New("invalid protected path")
	}
	for p := path; ; p = filepath.Dir(p) {
		var st unix.Stat_t
		if err := unix.Lstat(p, &st); err != nil {
			return err
		}
		wantDir := directory || p != path
		if st.Uid != 0 || st.Mode&0022 != 0 ||
			(wantDir && st.Mode&unix.S_IFMT != unix.S_IFDIR) ||
			(!wantDir && (st.Mode&unix.S_IFMT != unix.S_IFREG || st.Nlink != 1)) {
			return errors.New("unprotected installation path")
		}
		if filepath.Dir(p) == p {
			return nil
		}
	}
}

func readLinuxInstallRecord(path string) (linuxInstallRecord, error) {
	var record linuxInstallRecord
	if err := rootOwnedPath(path, false); err != nil {
		return record, err
	}
	data, err := readOwnedFile(path, 64*1024)
	if err != nil {
		return record, err
	}
	if err := json.Unmarshal(data, &record); err != nil || record.State != "installed" || record.Files == nil {
		return record, errors.New("invalid installation record")
	}
	if _, err := validInstallUID(record.UID); err != nil {
		return record, err
	}
	if _, err := agentupdate.ParseVersion(record.Version); err != nil {
		return record, errors.New("installation record requires updater bootstrap")
	}
	return record, nil
}

func verifyLinuxInstalledRecord(record linuxInstallRecord, targets map[string]string) error {
	for name, path := range targets {
		if err := rootOwnedPath(path, false); err != nil {
			return err
		}
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		h := sha256.New()
		n, copyErr := io.Copy(h, io.LimitReader(f, agentupdate.MaxBinary+1))
		closeErr := f.Close()
		if copyErr != nil || closeErr != nil || n <= 0 || n > agentupdate.MaxBinary ||
			hex.EncodeToString(h.Sum(nil)) != record.Files[name] {
			return errors.New("installed binary differs from installer record")
		}
	}
	return nil
}

func writeLinuxInstallRecord(path string, record linuxInstallRecord) error {
	if err := rootOwnedPath(path, false); err != nil {
		return err
	}
	raw, err := json.Marshal(record)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".installation-update-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, writeErr := f.Write(append(raw, '\n'))
	syncErr := f.Sync()
	closeErr := f.Close()
	if err := errors.Join(writeErr, syncErr, closeErr); err != nil {
		return err
	}
	if err := os.Rename(f.Name(), path); err != nil {
		return err
	}
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

func linuxPeerUID(conn *net.UnixConn) (uint32, error) {
	raw, err := conn.SyscallConn()
	if err != nil {
		return 0, err
	}
	var cred *unix.Ucred
	var socketErr error
	if err := raw.Control(func(fd uintptr) {
		cred, socketErr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
	}); err != nil {
		return 0, err
	}
	if socketErr != nil || cred == nil || cred.Pid <= 0 {
		return 0, errors.New("update peer identity unavailable")
	}
	return cred.Uid, nil
}

func linuxUpdateListener(uid string) (*net.UnixListener, error) {
	if os.Getenv("LISTEN_PID") != strconv.Itoa(os.Getpid()) || os.Getenv("LISTEN_FDS") != "1" {
		return nil, errors.New("systemd update socket activation required")
	}
	f := os.NewFile(3, "update-listener")
	if f == nil {
		return nil, errors.New("missing activation descriptor")
	}
	defer f.Close()
	listener, err := net.FileListener(f)
	if err != nil {
		return nil, err
	}
	l, ok := listener.(*net.UnixListener)
	if !ok || l.Addr().String() != filepath.Join(linuxUpdateSocket, uid+".sock") {
		listener.Close()
		return nil, errors.New("unexpected update socket")
	}
	l.SetUnlinkOnClose(false)
	return l, nil
}

func linuxUpdaterSystemctl(ctx context.Context, args ...string) error {
	cmd := exec.CommandContext(ctx, "/usr/bin/systemctl", args...)
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LANG=C", "SYSTEMD_PAGER=cat"}
	return cmd.Run()
}

func linuxUpdatePending(root string) (bool, error) {
	path := filepath.Join(root, "pending")
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	return true, rootOwnedPath(path, true)
}

func linuxEndOfRequest(r io.Reader) error {
	var extra [1]byte
	if n, err := io.ReadFull(r, extra[:]); n != 0 || err != io.EOF {
		return errors.New("invalid update request suffix")
	}
	return nil
}

func handleLinuxUpdate(conn *net.UnixConn, uid string) error {
	peer, err := linuxPeerUID(conn)
	want, uidErr := validInstallUID(uid)
	if err != nil || uidErr != nil || peer != want {
		return errors.New("unauthorized update peer")
	}
	if err := rootOwnedPath(linuxInstallRoot, true); err != nil {
		return err
	}
	lock, err := unix.Open(linuxInstallRoot, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer unix.Close(lock)
	if err := unix.Flock(lock, unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return errors.New("installation operation already active")
	}
	recordPath := filepath.Join(linuxInstallRoot, "installation.json")
	record, err := readLinuxInstallRecord(recordPath)
	if err != nil || record.UID != uid {
		return errors.New("update installer ownership mismatch")
	}
	key, err := agentupdate.TrustedKey()
	if err != nil {
		return err
	}
	var op [1]byte
	if _, err := io.ReadFull(conn, op[:]); err != nil {
		return err
	}
	if op[0] != 'Q' && op[0] != 'R' && op[0] != 'U' {
		return errors.New("unknown update request")
	}
	root := filepath.Join(linuxInstallRoot, "agent-update")
	if _, err := os.Lstat(root); errors.Is(err, os.ErrNotExist) {
		if op[0] != 'U' {
			if err := linuxEndOfRequest(conn); err != nil {
				return err
			}
			_, err := conn.Write([]byte("idle\n"))
			return err
		}
		if err := os.Mkdir(root, 0700); err != nil {
			return err
		}
	}
	if err := rootOwnedPath(root, true); err != nil {
		return err
	}
	exists, err := linuxUpdatePending(root)
	if err != nil {
		return err
	}
	if op[0] == 'Q' || (op[0] == 'R' && !exists) {
		if err := linuxEndOfRequest(conn); err != nil {
			return err
		}
		answer := "idle\n"
		if exists {
			answer = "pending\n"
		}
		_, err := conn.Write([]byte(answer))
		return err
	}
	targets := linuxUpdateTargets()
	for _, path := range targets {
		if err := rootOwnedPath(path, false); err != nil {
			return err
		}
	}
	if err := agentupdate.CleanCompleted(root); err != nil {
		return err
	}
	recordVersion, _ := agentupdate.ParseVersion(record.Version)
	runningVersion, err := agentupdate.ParseVersion(agentVersion)
	if err != nil || recordVersion.NewerThan(runningVersion) {
		return errors.New("installed helper version mismatch")
	}
	if op[0] == 'U' {
		if exists || runningVersion != recordVersion {
			return errors.New("pending update requires recovery")
		}
		if err := verifyLinuxInstalledRecord(record, targets); err != nil {
			return err
		}
		prepared, err := agentupdate.ReceivePrepared(conn, root, record.Version, key)
		if err != nil {
			return err
		}
		defer prepared.Stage.Discard(root)
		if err := agentupdate.BeginPending(root, prepared.Stage, prepared.Candidate, record.Version, prepared.ServerSequence, key); err != nil {
			return err
		}
	} else if err := linuxEndOfRequest(conn); err != nil {
		return err
	}
	pending, err := agentupdate.OpenPending(root, agentVersion, linuxUpdatePlatform, key)
	if err != nil {
		return err
	}
	if err := pending.Install(targets); err != nil {
		return err
	}
	hashes, err := pending.InstalledDigests(targets)
	if err != nil {
		return err
	}
	for name, digest := range hashes {
		record.Files[name] = digest
	}
	record.Version = pending.Version()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	// The broker retains its existing isolated account, socket, vault, TPM
	// credentials and service policy. Restart only its already-active service.
	if err := linuxUpdaterSystemctl(ctx, "try-restart", "allmy-remote-credential@"+uid+".service"); err != nil {
		return err
	}
	if err := linuxUpdaterSystemctl(ctx, "is-active", "--quiet", "allmy-remote-credential@"+uid+".socket"); err != nil {
		return err
	}
	if err := writeLinuxInstallRecord(recordPath, record); err != nil {
		return err
	}
	if err := pending.Finish(targets); err != nil {
		return err
	}
	_, err = conn.Write([]byte("installed\n"))
	return err
}

func runLinuxUpdateService(uid string) error {
	if os.Geteuid() != 0 || guiBuild != "0" {
		return errors.New("installer service requires root socket activation")
	}
	if _, err := validInstallUID(uid); err != nil {
		return err
	}
	listener, err := linuxUpdateListener(uid)
	if err != nil {
		return err
	}
	defer listener.Close()
	if err := listener.SetDeadline(time.Now().Add(15 * time.Second)); err != nil {
		return err
	}
	conn, err := listener.AcceptUnix()
	if err != nil {
		return err
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(2 * time.Minute)); err != nil {
		return err
	}
	if err := handleLinuxUpdate(conn, uid); err != nil {
		_, _ = conn.Write([]byte("failed\n"))
		return err
	}
	return nil
}
