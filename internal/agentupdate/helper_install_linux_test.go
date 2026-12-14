//go:build linux

package agentupdate

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

func TestProtectedLinuxHelperExecutable(t *testing.T) {
	m, pub, priv := helperFixture(t)
	raw, sig := signedHelperFixture(t, m, priv)
	v, err := VerifyHelperRelease(raw, sig, pub, m.Version, m.Revision, m.ServerSequence, "linux/amd64")
	if err != nil {
		t.Fatal(err)
	}
	if os.Getuid() != 0 || os.Geteuid() != 0 || os.Getgid() != 0 || os.Getegid() != 0 {
		if VerifyInstalledLinuxHelper(v) == nil {
			t.Fatal("ordinary caller passed privileged preflight")
		}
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
	path := filepath.Join(dir, v.binary.Name)
	write := func(data string, mode os.FileMode) {
		t.Helper()
		_ = os.Remove(path)
		if err := os.WriteFile(path, []byte(data), mode); err != nil {
			t.Fatal(err)
		}
	}
	reject := func() {
		t.Helper()
		if verifyLinuxHelperAt(fd, v) == nil {
			t.Fatal("unsafe installed helper accepted")
		}
	}
	reject()
	write("linux fixture", 0700)
	if err := verifyLinuxHelperAt(fd, v); err != nil {
		t.Fatal(err)
	}
	write("linux fixture", 0755)
	reject()
	write("linux fixture", 0777)
	reject()
	write("wrong fixture", 0700)
	reject()
	write("linux fixture", 0700)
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
	write("linux fixture", 0700)
	if err := os.Chmod(dir, 0777); err != nil {
		t.Fatal(err)
	}
	reject()
}

func TestLinuxHelperFirstInstall(t *testing.T) {
	if os.Getuid() != 0 || os.Geteuid() != 0 || os.Getgid() != 0 || os.Getegid() != 0 {
		t.Skip("root-only isolated installation fixture")
	}
	m, pub, priv := helperFixture(t)
	raw, sig := signedHelperFixture(t, m, priv)
	v, err := VerifyHelperRelease(raw, sig, pub, m.Version, m.Revision, m.ServerSequence, "linux/amd64")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	fd, err := unix.Open(dir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(fd)
	path := filepath.Join(dir, v.binary.Name)
	if installLinuxHelperAt(fd, v, []byte("altered")) == nil {
		t.Fatal("unverified payload installed")
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatal("invalid payload created executable")
	}
	if err := installLinuxHelperAt(fd, v, []byte("linux fixture")); err != nil {
		t.Fatal(err)
	}
	if err := installLinuxHelperAt(fd, v, []byte("linux fixture")); err != nil {
		t.Fatal("identical retry failed")
	}
	if err := os.WriteFile(path, []byte("different"), 0700); err != nil {
		t.Fatal(err)
	}
	if installLinuxHelperAt(fd, v, []byte("linux fixture")) == nil {
		t.Fatal("different installed file replaced")
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "different" {
		t.Fatal("existing executable changed")
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 {
		t.Fatal("unexpected installation residue")
	}
}

func TestLinuxHelperRunningImageIdentity(t *testing.T) {
	running, err := os.Open("/proc/self/exe")
	if err != nil {
		t.Fatal(err)
	}
	defer running.Close()
	again, err := os.Open("/proc/self/exe")
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	if !sameLinuxHelperImage(running, again) {
		t.Fatal("same running image rejected")
	}
	other, err := os.CreateTemp(t.TempDir(), "other-")
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	if sameLinuxHelperImage(running, other) || sameLinuxHelperImage(running, nil) {
		t.Fatal("unrelated image accepted")
	}
}
