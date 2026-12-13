//go:build linux

package agent

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

func TestProtectedLinuxHelperCredential(t *testing.T) {
	if os.Getuid() != 0 || os.Geteuid() != 0 || os.Getgid() != 0 || os.Getegid() != 0 {
		if _, err := loadLinuxHelperCredential("https://example.invalid", testToken(16)); err == nil {
			t.Fatal("ordinary user accessed helper credential")
		}
		t.Log("non-root denial verified")
		return
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	fd, err := unix.Open(dir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(fd)
	state := TerminalHelperState{Origin: "https://example.invalid", Device: testToken(16), Credential: "th1." + testToken(32)}
	raw, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, linuxHelperCredentialName)
	write := func(data []byte, mode os.FileMode) {
		t.Helper()
		_ = os.Remove(path)
		if err := os.WriteFile(path, data, mode); err != nil {
			t.Fatal(err)
		}
	}
	reject := func() {
		t.Helper()
		if _, err := readLinuxHelperCredentialAt(fd, state.Origin, state.Device); err == nil {
			t.Fatal("unsafe credential accepted")
		}
	}
	reject()
	write(raw, 0400)
	if got, err := readLinuxHelperCredentialAt(fd, state.Origin, state.Device); err != nil || got != state {
		t.Fatal("valid private credential rejected")
	}
	if _, err := readLinuxHelperCredentialAt(fd, "https://wrong.invalid", state.Device); err == nil {
		t.Fatal("incorrect server binding accepted")
	}
	if _, err := readLinuxHelperCredentialAt(fd, state.Origin, testToken(32)); err == nil {
		t.Fatal("incorrect device binding accepted")
	}
	write(raw, 0444)
	reject()
	write(raw, 0600)
	reject()
	write(append(raw, []byte("{}")...), 0400)
	reject()
	write(make([]byte, maxLinuxHelperCredential+1), 0400)
	reject()
	write(raw, 0400)
	if err := os.Link(path, filepath.Join(dir, "other")); err != nil {
		t.Fatal(err)
	}
	reject()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("other", path); err != nil {
		t.Fatal(err)
	}
	reject()
	write(raw, 0400)
	if err := os.Chmod(dir, 0755); err != nil {
		t.Fatal(err)
	}
	reject()
}
