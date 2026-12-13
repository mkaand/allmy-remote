//go:build linux

package agent

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

func TestLinuxHelperSessionBinding(t *testing.T) {
	raw := "Id=2\nUser=1000\nActive=yes\nRemote=no\nSeat=seat0\nClass=user\nType=wayland\n"
	if !eligibleLinuxHelperSession(raw, "1000", "2") ||
		!eligibleLinuxHelperSession(strings.Replace(raw, "wayland", "x11", 1), "1000", "2") {
		t.Fatal("active local graphical login rejected")
	}
	for _, pair := range [][2]string{{"Active=yes", "Active=no"}, {"Remote=no", "Remote=yes"},
		{"Seat=seat0", "Seat=seat1"}, {"Class=user", "Class=greeter"}, {"Type=wayland", "Type=tty"},
		{"User=1000", "User=1001"}, {"Id=2", "Id=3"}} {
		if eligibleLinuxHelperSession(strings.Replace(raw, pair[0], pair[1], 1), "1000", "2") {
			t.Fatal("ineligible login accepted")
		}
	}
	if eligibleLinuxHelperSession(raw+"Active=yes\n", "1000", "2") ||
		eligibleLinuxHelperSession(raw, "0", "2") || eligibleLinuxHelperSession(raw, "1000", "--help") {
		t.Fatal("invalid login binding accepted")
	}
}

func TestProtectedLinuxHelperConsent(t *testing.T) {
	if os.Getuid() != 0 || os.Geteuid() != 0 || os.Getgid() != 0 || os.Getegid() != 0 {
		if VerifyNativeHelperAuthorization() == nil {
			t.Fatal("ordinary caller obtained helper authorization")
		}
		return
	}
	dir := t.TempDir()
	fd, err := unix.Open(dir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(fd)
	path := filepath.Join(dir, linuxHelperConsentName)
	c := helperLocalConsent{Version: 1, Enabled: true, Origin: "https://example.invalid", Device: testToken(16), Principal: "1000"}
	raw, _ := json.Marshal(c)
	if _, err := readLinuxHelperConsentAt(fd); err == nil {
		t.Fatal("missing consent accepted")
	}
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if got, err := readLinuxHelperConsentAt(fd); err != nil || got != c {
		t.Fatal("protected consent rejected")
	}
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := readLinuxHelperConsentAt(fd); err == nil {
		t.Fatal("public consent accepted")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("other", path); err != nil {
		t.Fatal(err)
	}
	if _, err := readLinuxHelperConsentAt(fd); err == nil {
		t.Fatal("symlink consent accepted")
	}
}
