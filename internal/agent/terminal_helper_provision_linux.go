//go:build linux

package agent

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"time"

	"golang.org/x/sys/unix"
)

// This is separate from the normal credential broker. Do not change its
// PCR policy or reuse its vault. No host-only or plaintext fallback.
const linuxHelperSealedName = "terminal-helper-state.cred"
const maxSealedHelperState = 32 * 1024

func sealLinuxHelperState(ctx context.Context, state TerminalHelperState) ([]byte, error) {
	if !state.Valid() {
		return nil, errHelperConsent
	}
	plain, err := json.Marshal(state)
	if err != nil || len(plain) > maxLinuxHelperCredential {
		return nil, errHelperConsent
	}
	defer clear(plain)
	run := func(input []byte, limit int64, args ...string) ([]byte, error) {
		work, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		cmd := exec.CommandContext(work, "/usr/bin/systemd-creds", args...)
		cmd.Env = []string{"PATH=/usr/bin:/usr/sbin", "LANG=C", "LC_ALL=C"}
		cmd.Dir = "/"
		cmd.Stdin = bytes.NewReader(input)
		pipe, err := cmd.StdoutPipe()
		if err != nil || cmd.Start() != nil {
			return nil, errHelperConsent
		}
		out, readErr := io.ReadAll(io.LimitReader(pipe, limit+1))
		if int64(len(out)) > limit || readErr != nil {
			cancel()
		}
		waitErr := cmd.Wait()
		if readErr != nil || waitErr != nil || len(out) == 0 || int64(len(out)) > limit {
			clear(out)
			return nil, errHelperConsent
		}
		return out, nil
	}
	sealed, err := run(plain, maxSealedHelperState, "encrypt", "--with-key=host+tpm2",
		"--tpm2-pcrs=7", "--name=helper-state", "-", "-")
	if err != nil {
		return nil, err
	}
	decoded, err := run(sealed, maxLinuxHelperCredential, "decrypt", "--name=helper-state", "-", "-")
	defer clear(decoded)
	if err != nil || !bytes.Equal(decoded, plain) {
		clear(sealed)
		return nil, errHelperConsent
	}
	return sealed, nil
}

func missingLinuxHelperFile(dir int, name string) bool {
	var st unix.Stat_t
	return errors.Is(unix.Fstatat(dir, name, &st, unix.AT_SYMLINK_NOFOLLOW), unix.ENOENT)
}

// Caller holds the protected directory and lock. Publish exactly once.
func createLinuxHelperFile(dir int, name string, data []byte, mode uint32) error {
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return err
	}
	stage := ".terminal-helper-new-" + hex.EncodeToString(nonce[:])
	fd, err := unix.Openat(dir, stage, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
	if err != nil {
		return errHelperConsent
	}
	defer unix.Unlinkat(dir, stage, 0)
	file := os.NewFile(uintptr(fd), stage)
	n, writeErr := file.Write(data)
	modeErr := unix.Fchmod(fd, mode)
	syncErr := file.Sync()
	closeErr := file.Close()
	if n != len(data) || errors.Join(writeErr, modeErr, syncErr, closeErr) != nil {
		return errHelperConsent
	}
	if unix.Renameat2(dir, stage, dir, name, unix.RENAME_NOREPLACE) != nil {
		return errHelperConsent
	}
	return unix.Fsync(dir)
}

func commitLinuxHelperConsent(dir int, c helperLocalConsent, raw, sealed []byte, check func() error) error {
	decoded, err := decodeHelperConsent(raw)
	if err != nil || decoded != c || len(sealed) == 0 || len(sealed) > maxSealedHelperState ||
		!protectedLinuxDirectory(dir, false) || check == nil {
		return errHelperConsent
	}
	if err := unix.Flock(dir, unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return errHelperConsent
	}
	defer unix.Flock(dir, unix.LOCK_UN)
	if !missingLinuxHelperFile(dir, linuxHelperConsentName) || !missingLinuxHelperFile(dir, linuxHelperSealedName) {
		return errHelperConsent
	}
	if err := check(); err != nil {
		return err
	}
	if err := createLinuxHelperFile(dir, linuxHelperSealedName, sealed, 0400); err != nil {
		return err
	}
	// An interrupted commit may leave the encrypted blob, never consent
	// without the blob. Require explicit recovery rather than overwrite.
	if err := check(); err != nil {
		return err
	}
	return createLinuxHelperFile(dir, linuxHelperConsentName, raw, 0600)
}

func nativeHelperProvisionAvailable() error {
	return withLinuxHelperConsentDirectory(func(dir int) error {
		if !missingLinuxHelperFile(dir, linuxHelperConsentName) || !missingLinuxHelperFile(dir, linuxHelperSealedName) {
			return errHelperConsent
		}
		return nil
	})
}

func provisionNativeHelper(ctx context.Context, c helperLocalConsent, state TerminalHelperState, raw []byte, session string) error {
	return withLinuxHelperConsentDirectory(func(dir int) error {
		if !missingLinuxHelperFile(dir, linuxHelperConsentName) || !missingLinuxHelperFile(dir, linuxHelperSealedName) {
			return errHelperConsent
		}
		sealed, err := sealLinuxHelperState(ctx, state)
		if err != nil {
			return err
		}
		defer clear(sealed)
		return commitLinuxHelperConsent(dir, c, raw, sealed, func() error {
			return checkProvisionBinding(ctx, c, session)
		})
	})
}

func revokeLinuxHelperConsentAt(dir int) error {
	if !protectedLinuxDirectory(dir, false) {
		return errHelperConsent
	}
	if err := unix.Flock(dir, unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return errHelperConsent
	}
	defer unix.Flock(dir, unix.LOCK_UN)
	// Remove the permission name itself, never follow a symlink.
	if err := unix.Unlinkat(dir, linuxHelperConsentName, 0); err != nil && !errors.Is(err, unix.ENOENT) {
		return errHelperConsent
	}
	return unix.Fsync(dir)
}

func revokeNativeHelperConsent() error {
	return withLinuxHelperConsentDirectory(revokeLinuxHelperConsentAt)
}
