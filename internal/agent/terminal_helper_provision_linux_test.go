//go:build linux

package agent

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

func TestLinuxHelperConsentCommitAndRevocation(t *testing.T) {
	if os.Getuid() != 0 || os.Geteuid() != 0 || os.Getgid() != 0 || os.Getegid() != 0 {
		t.Skip("root-only isolated provisioning fixture")
	}
	for _, interrupted := range []bool{false, true} {
		dir := t.TempDir()
		fd, err := unix.Open(dir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer unix.Close(fd)
		c := helperLocalConsent{Version: 1, Enabled: true, Origin: "https://example.invalid", Device: testToken(16), Principal: "1000"}
		raw, _ := json.Marshal(c)
		// Inert fixture: the real sealing function requires actual TPM.
		sealed := []byte("synthetic encrypted fixture")
		calls := 0
		check := func() error {
			calls++
			if interrupted && calls == 2 {
				return errors.New("login changed")
			}
			return nil
		}
		err = commitLinuxHelperConsent(fd, c, raw, sealed, check)
		if interrupted {
			if err == nil {
				t.Fatal("interrupted consent commit succeeded")
			}
			if _, err := readLinuxHelperConsentAt(fd); err == nil {
				t.Fatal("interrupted commit authorized helper")
			}
		} else {
			if err != nil {
				t.Fatal(err)
			}
			if got, err := readLinuxHelperConsentAt(fd); err != nil || got != c {
				t.Fatal("valid consent missing")
			}
		}
		if info, err := os.Stat(filepath.Join(dir, linuxHelperSealedName)); err != nil || info.Mode().Perm() != 0400 {
			t.Fatal("invalid sealed fixture permissions")
		}
		if commitLinuxHelperConsent(fd, c, raw, sealed, func() error { return nil }) == nil {
			t.Fatal("existing provisioning overwritten")
		}
		if err := revokeLinuxHelperConsentAt(fd); err != nil {
			t.Fatal(err)
		}
		if err := revokeLinuxHelperConsentAt(fd); err != nil {
			t.Fatal("revocation retry failed")
		}
		if _, err := readLinuxHelperConsentAt(fd); err == nil {
			t.Fatal("revoked consent accepted")
		}
		if data, err := os.ReadFile(filepath.Join(dir, linuxHelperSealedName)); err != nil || string(data) != string(sealed) {
			t.Fatal("revocation changed sealed credential")
		}
	}
}
