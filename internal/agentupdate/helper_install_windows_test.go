//go:build windows

package agentupdate

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/mkaand/allmy-remote/internal/terminal"

	"golang.org/x/sys/windows"
)

func TestProtectedWindowsHelperFileACL(t *testing.T) {
	for _, tc := range []struct {
		sddl string
		want bool
	}{
		{"O:BAD:P(A;;FA;;;SY)(A;;FA;;;BA)", true},
		{"O:SYD:P(A;;FA;;;BA)(A;;FA;;;SY)", true},
		{"O:BUD:P(A;;FA;;;SY)(A;;FA;;;BA)", false},
		{"O:BAD:(A;;FA;;;SY)(A;;FA;;;BA)", false},
		{"O:BAD:P(A;;FA;;;SY)(A;;FA;;;BA)(A;;FR;;;BU)", false},
		{"O:BAD:P(A;;FA;;;SY)(A;;FA;;;BU)", false},
		{"O:BAD:P(A;;FA;;;SY)(A;;FA;;;SY)", false},
		{"O:BAD:P(A;;FR;;;SY)(A;;FA;;;BA)", false},
		{"O:BAD:P(D;;FA;;;SY)(A;;FA;;;BA)", false},
	} {
		sd, err := windows.SecurityDescriptorFromString(tc.sddl)
		if err != nil {
			t.Fatal(err)
		}
		if protectedHelperFileACL(sd) != tc.want {
			t.Fatalf("unexpected ACL classification: %s", tc.sddl)
		}
	}
	if protectedHelperFileACL(nil) {
		t.Fatal("missing ACL accepted")
	}
}

func TestWindowsHelperParentACL(t *testing.T) {
	for _, tc := range []struct {
		sddl        string
		allowCreate bool
		want        bool
	}{
		{"O:BAD:(A;;FA;;;SY)(A;;FA;;;BA)(A;;FRFX;;;BU)", false, true},
		{"O:BAD:(A;;FA;;;SY)(A;;FA;;;BA)(A;;0x2;;;BU)", true, true},
		{"O:BAD:(A;;FA;;;SY)(A;;FA;;;BA)(A;;0x2;;;BU)", false, false},
		{"O:BAD:(A;;FA;;;SY)(A;;FA;;;BA)(A;;0x40;;;BU)", true, false},
		{"O:BAD:(A;;FA;;;SY)(A;;FA;;;BA)(A;;FW;;;BU)", false, false},
		{"O:BUD:(A;;FA;;;SY)(A;;FA;;;BA)", false, false},
		{"O:BAD:(A;;FA;;;SY)(A;;FA;;;BA)(A;OICIIO;FA;;;CO)", false, true},
	} {
		sd, err := windows.SecurityDescriptorFromString(tc.sddl)
		if err != nil {
			t.Fatal(err)
		}
		if protectedHelperParentACL(sd, tc.allowCreate) != tc.want {
			t.Fatalf("unexpected parent ACL classification: %s", tc.sddl)
		}
	}
}

func TestWindowsHelperFirstInstall(t *testing.T) {
	if terminal.WindowsAdministratorIdentity() != nil {
		t.Skip("interactive Administrator fixture unavailable")
	}
	m, pub, priv := helperFixture(t)
	raw, sig := signedHelperFixture(t, m, priv)
	v, err := VerifyHelperRelease(raw, sig, pub, m.Version, m.Revision, m.ServerSequence, "windows/amd64")
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "protected")
	name, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		t.Fatal(err)
	}
	sa, err := helperSecurityAttributes()
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.CreateDirectory(name, sa); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, v.binary.Name)
	if installWindowsHelperAt(dir, v, []byte("altered")) == nil {
		t.Fatal("unverified payload installed")
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatal("invalid payload created executable")
	}
	if err := installWindowsHelperAt(dir, v, []byte("windows fixture")); err != nil {
		t.Fatal(err)
	}
	if err := installWindowsHelperAt(dir, v, []byte("windows fixture")); err != nil {
		t.Fatal("identical retry failed")
	}
	if err := os.WriteFile(path, []byte("different"), 0600); err != nil {
		t.Fatal(err)
	}
	if installWindowsHelperAt(dir, v, []byte("windows fixture")) == nil {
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

func TestWindowsHelperFileIdentity(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "one.exe")
	other := filepath.Join(dir, "two.exe")
	for _, name := range []string{path, other} {
		if err := os.WriteFile(name, []byte("same content"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	a, err := openHelperPath(path, false)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(a)
	b, err := openHelperPath(path, false)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(b)
	c, err := openHelperPath(other, false)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(c)
	if !sameWindowsHelperFile(a, b) || sameWindowsHelperFile(a, c) || sameWindowsHelperFile(a, 0) {
		t.Fatal("incorrect native file identity comparison")
	}
}
