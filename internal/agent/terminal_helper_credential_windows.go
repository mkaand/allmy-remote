//go:build windows

package agent

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"runtime"
	"unsafe"

	"github.com/mkaand/allmy-remote/internal/terminal"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// Native prerequisite only. No production caller, registry writer,
// automatic elevation, task or service is installed by this package.
const windowsHelperKey = `SOFTWARE\AllMyRemoteTerminalHelper`
const windowsHelperValue = "ProtectedState"
const maxWindowsHelperBlob = 16384
const maxWindowsHelperPlain = 4096

var errWindowsHelperCredential = errors.New("protected terminal helper credential unavailable")

func trustedHelperOwner(sid *windows.SID) bool {
	return sid != nil && (sid.IsWellKnown(windows.WinLocalSystemSid) || sid.IsWellKnown(windows.WinBuiltinAdministratorsSid))
}

// Require an explicit protected DACL with only SYSTEM and Administrators.
// A user's own SID, including the enrolled user's SID, is never sufficient.
func protectedHelperRegistryACL(sd *windows.SECURITY_DESCRIPTOR) bool {
	if sd == nil {
		return false
	}
	owner, _, err := sd.Owner()
	if err != nil || !trustedHelperOwner(owner) {
		return false
	}
	control, _, err := sd.Control()
	if err != nil || control&windows.SE_DACL_PROTECTED == 0 {
		return false
	}
	acl, _, err := sd.DACL()
	if err != nil || acl == nil || acl.AceCount != 2 {
		return false
	}
	var system, administrators bool
	for i := uint32(0); i < uint32(acl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if windows.GetAce(acl, i, &ace) != nil || ace == nil ||
			ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE || ace.Header.AceFlags != 0 ||
			ace.Mask != windows.ACCESS_MASK(registry.ALL_ACCESS) {
			return false
		}
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		switch {
		case sid.IsWellKnown(windows.WinLocalSystemSid):
			system = true
		case sid.IsWellKnown(windows.WinBuiltinAdministratorsSid):
			administrators = true
		default:
			return false
		}
	}
	runtime.KeepAlive(sd)
	return system && administrators
}

func helperWindowsEntropy(origin, device, sid string) [32]byte {
	return sha256.Sum256([]byte("allmy-remote:terminal-helper:windows:v1\n" + origin + "\n" + device + "\n" + sid))
}

// The encrypted blob uses current-user DPAPI. This is defense in depth,
// not a substitute for the administrator-only registry ACL. The encrypted
// blob must never be readable by the ordinary process of the same user.
func decodeWindowsHelperCredential(raw []byte, origin, device, sid string) (TerminalHelperState, error) {
	var state TerminalHelperState
	if len(raw) == 0 || len(raw) > maxWindowsHelperBlob || sid == "" {
		return state, errWindowsHelperCredential
	}
	entropy := helperWindowsEntropy(origin, device, sid)
	in := windows.DataBlob{Size: uint32(len(raw)), Data: &raw[0]}
	extra := windows.DataBlob{Size: uint32(len(entropy)), Data: &entropy[0]}
	var out windows.DataBlob
	err := windows.CryptUnprotectData(&in, nil, &extra, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out)
	runtime.KeepAlive(raw)
	runtime.KeepAlive(entropy)
	if err != nil || out.Data == nil {
		return state, errWindowsHelperCredential
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(out.Data)))
	plain := unsafe.Slice(out.Data, int(out.Size))
	defer clear(plain)
	if len(plain) == 0 || len(plain) > maxWindowsHelperPlain {
		return state, errWindowsHelperCredential
	}
	var record struct {
		State TerminalHelperState `json:"state"`
		SID   string              `json:"sid"`
	}
	dec := json.NewDecoder(bytes.NewReader(plain))
	dec.DisallowUnknownFields()
	if dec.Decode(&record) != nil || dec.Decode(new(any)) != io.EOF ||
		record.SID != sid || !record.State.Valid() || record.State.Origin != origin || record.State.Device != device {
		return state, errWindowsHelperCredential
	}
	return record.State, nil
}

func loadWindowsHelperCredential(expectedOrigin, expectedDevice, expectedSID string) (TerminalHelperState, error) {
	if terminal.WindowsAdministratorIdentity() != nil {
		return TerminalHelperState{}, errWindowsHelperCredential
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil || user == nil || user.User.Sid == nil || user.User.Sid.String() != expectedSID {
		return TerminalHelperState{}, errWindowsHelperCredential
	}
	key, err := registry.OpenKey(registry.LOCAL_MACHINE, windowsHelperKey, registry.READ|registry.WOW64_64KEY)
	if err != nil {
		return TerminalHelperState{}, errWindowsHelperCredential
	}
	defer key.Close()
	sd, err := windows.GetSecurityInfo(windows.Handle(key), windows.SE_REGISTRY_KEY, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil || !protectedHelperRegistryACL(sd) {
		return TerminalHelperState{}, errWindowsHelperCredential
	}
	raw := make([]byte, maxWindowsHelperBlob)
	defer clear(raw)
	n, typ, err := key.GetValue(windowsHelperValue, raw)
	if err != nil || typ != registry.BINARY || n <= 0 || n > len(raw) {
		return TerminalHelperState{}, errWindowsHelperCredential
	}
	return decodeWindowsHelperCredential(raw[:n], expectedOrigin, expectedDevice, expectedSID)
}
