//go:build windows

package agent

import (
	"encoding/json"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestProtectedWindowsHelperRegistryACL(t *testing.T) {
	for _, tc := range []struct {
		sddl string
		want bool
	}{
		{"O:BAD:P(A;;KA;;;SY)(A;;KA;;;BA)", true},
		{"O:SYD:P(A;;KA;;;BA)(A;;KA;;;SY)", true},
		{"O:BUD:P(A;;KA;;;SY)(A;;KA;;;BA)", false},
		{"O:BAD:(A;;KA;;;SY)(A;;KA;;;BA)", false},
		{"O:BAD:P(A;;KA;;;SY)(A;;KA;;;BA)(A;;KR;;;BU)", false},
		{"O:BAD:P(A;;KA;;;SY)(A;;KA;;;BU)", false},
		{"O:BAD:P(A;;KA;;;SY)(A;;KA;;;SY)", false},
		{"O:BAD:P(A;;KR;;;SY)(A;;KA;;;BA)", false},
		{"O:BAD:P(D;;KA;;;SY)(A;;KA;;;BA)", false},
		{"O:BAD:P", false},
	} {
		sd, err := windows.SecurityDescriptorFromString(tc.sddl)
		if err != nil {
			t.Fatalf("invalid ACL fixture: %v", err)
		}
		if protectedHelperRegistryACL(sd) != tc.want {
			t.Fatalf("unexpected ACL classification: %s", tc.sddl)
		}
	}
	if protectedHelperRegistryACL(nil) {
		t.Fatal("missing ACL accepted")
	}
}

func TestWindowsHelperCredentialDPAPIBinding(t *testing.T) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	sid := user.User.Sid.String()
	state := TerminalHelperState{Origin: "https://example.invalid", Device: testToken(16), Credential: "th1." + testToken(32)}
	encoded, err := encodeWindowsHelperCredential(state, sid)
	if err != nil {
		t.Fatal("native DPAPI encoder failed")
	}
	defer clear(encoded)
	if got, err := decodeWindowsHelperCredential(encoded, state.Origin, state.Device, sid); err != nil || got != state {
		t.Fatal("native encoder roundtrip failed")
	}
	plain, err := json.Marshal(struct {
		State TerminalHelperState `json:"state"`
		SID   string              `json:"sid"`
	}{state, sid})
	if err != nil {
		t.Fatal(err)
	}
	defer clear(plain)
	entropy := helperWindowsEntropy(state.Origin, state.Device, sid)
	in := windows.DataBlob{Size: uint32(len(plain)), Data: &plain[0]}
	extra := windows.DataBlob{Size: uint32(len(entropy)), Data: &entropy[0]}
	var out windows.DataBlob
	if err := windows.CryptProtectData(&in, nil, &extra, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out); err != nil {
		t.Fatal("DPAPI fixture encryption failed")
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(out.Data)))
	raw := unsafe.Slice(out.Data, int(out.Size))
	got, err := decodeWindowsHelperCredential(raw, state.Origin, state.Device, sid)
	if err != nil || got != state {
		t.Fatal("valid DPAPI credential rejected")
	}
	for _, binding := range [][3]string{
		{"https://wrong.invalid", state.Device, sid},
		{state.Origin, testToken(32), sid},
		{state.Origin, state.Device, "S-1-5-18"},
	} {
		if _, err := decodeWindowsHelperCredential(raw, binding[0], binding[1], binding[2]); err == nil {
			t.Fatal("wrong credential binding accepted")
		}
	}
	if _, err := decodeWindowsHelperCredential(plain, state.Origin, state.Device, sid); err == nil {
		t.Fatal("plaintext credential accepted")
	}
	corrupt := append([]byte(nil), raw...)
	defer clear(corrupt)
	corrupt[len(corrupt)/2] ^= 1
	if _, err := decodeWindowsHelperCredential(corrupt, state.Origin, state.Device, sid); err == nil {
		t.Fatal("altered DPAPI blob accepted")
	}
}
