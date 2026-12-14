//go:build windows

package agent

import (
	"context"
	"encoding/json"
	"runtime"
	"unsafe"

	"github.com/mkaand/allmy-remote/internal/terminal"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

var (
	helperRegCreate = windows.NewLazySystemDLL("advapi32.dll").NewProc("RegCreateKeyExW")
	helperRegFlush  = windows.NewLazySystemDLL("advapi32.dll").NewProc("RegFlushKey")
)

func encodeWindowsHelperCredential(state TerminalHelperState, sid string) ([]byte, error) {
	if !state.Valid() || !validHelperPrincipal(sid) {
		return nil, errHelperConsent
	}
	plain, err := json.Marshal(struct {
		State TerminalHelperState `json:"state"`
		SID   string              `json:"sid"`
	}{state, sid})
	if err != nil || len(plain) == 0 || len(plain) > maxWindowsHelperPlain {
		return nil, errHelperConsent
	}
	defer clear(plain)
	entropy := helperWindowsEntropy(state.Origin, state.Device, sid)
	in := windows.DataBlob{Size: uint32(len(plain)), Data: &plain[0]}
	extra := windows.DataBlob{Size: uint32(len(entropy)), Data: &entropy[0]}
	var out windows.DataBlob
	err = windows.CryptProtectData(&in, nil, &extra, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out)
	runtime.KeepAlive(plain)
	runtime.KeepAlive(entropy)
	if err != nil || out.Data == nil {
		return nil, errHelperConsent
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(out.Data)))
	if out.Size == 0 || out.Size > maxWindowsHelperBlob {
		return nil, errHelperConsent
	}
	raw := append([]byte(nil), unsafe.Slice(out.Data, int(out.Size))...)
	got, err := decodeWindowsHelperCredential(raw, state.Origin, state.Device, sid)
	if err != nil || got != state {
		clear(raw)
		return nil, errHelperConsent
	}
	return raw, nil
}

// Security descriptor is passed at creation, never applied after creating
// a permissive key. Refuse an existing key, even if its ACL is valid.
func createWindowsHelperKey(parent registry.Key, name string) (registry.Key, error) {
	sd, err := windows.SecurityDescriptorFromString("O:BAD:P(A;;KA;;;SY)(A;;KA;;;BA)")
	if err != nil {
		return 0, errHelperConsent
	}
	path, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return 0, errHelperConsent
	}
	sa := windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: sd}
	var handle windows.Handle
	var disposition uint32
	result, _, _ := helperRegCreate.Call(uintptr(parent), uintptr(unsafe.Pointer(path)), 0, 0, 0,
		uintptr(registry.ALL_ACCESS|registry.WOW64_64KEY), uintptr(unsafe.Pointer(&sa)),
		uintptr(unsafe.Pointer(&handle)), uintptr(unsafe.Pointer(&disposition)))
	runtime.KeepAlive(sd)
	runtime.KeepAlive(path)
	runtime.KeepAlive(sa)
	if result != 0 {
		return 0, errHelperConsent
	}
	key := registry.Key(handle)
	if disposition != 1 { // REG_CREATED_NEW_KEY
		key.Close()
		return 0, errHelperConsent
	}
	actual, err := windows.GetSecurityInfo(handle, windows.SE_REGISTRY_KEY, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil || !protectedHelperRegistryACL(actual) {
		key.Close()
		return 0, errHelperConsent
	}
	return key, nil
}

func flushWindowsHelperKey(key registry.Key) error {
	result, _, _ := helperRegFlush.Call(uintptr(key))
	if result != 0 {
		return errHelperConsent
	}
	return nil
}

func nativeHelperProvisionAvailable() error {
	if terminal.WindowsAdministratorIdentity() != nil {
		return errHelperConsent
	}
	key, err := registry.OpenKey(registry.LOCAL_MACHINE, windowsHelperKey, registry.READ|registry.WOW64_64KEY)
	if err == registry.ErrNotExist {
		return nil
	}
	if err == nil {
		key.Close()
	}
	return errHelperConsent
}

func provisionNativeHelper(ctx context.Context, c helperLocalConsent, state TerminalHelperState, raw []byte, session string) error {
	if terminal.WindowsAdministratorIdentity() != nil || checkProvisionBinding(ctx, c, session) != nil {
		return errHelperConsent
	}
	blob, err := encodeWindowsHelperCredential(state, c.Principal)
	if err != nil {
		return err
	}
	defer clear(blob)
	key, err := createWindowsHelperKey(registry.LOCAL_MACHINE, windowsHelperKey)
	if err != nil {
		return err
	}
	defer key.Close()
	if err := key.SetBinaryValue(windowsHelperValue, blob); err != nil {
		return errHelperConsent
	}
	if err := flushWindowsHelperKey(key); err != nil {
		return err
	}
	if err := checkProvisionBinding(ctx, c, session); err != nil {
		return err
	}
	if err := key.SetBinaryValue(windowsHelperConsentValue, raw); err != nil {
		return errHelperConsent
	}
	return flushWindowsHelperKey(key)
}

func revokeNativeHelperConsent() error {
	if terminal.WindowsAdministratorIdentity() != nil {
		return errHelperConsent
	}
	key, err := registry.OpenKey(registry.LOCAL_MACHINE, windowsHelperKey, registry.READ|registry.SET_VALUE|registry.WOW64_64KEY)
	if err == registry.ErrNotExist {
		return nil
	}
	if err != nil {
		return errHelperConsent
	}
	defer key.Close()
	sd, err := windows.GetSecurityInfo(windows.Handle(key), windows.SE_REGISTRY_KEY, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil || !protectedHelperRegistryACL(sd) {
		return errHelperConsent
	}
	if err := key.DeleteValue(windowsHelperConsentValue); err != nil && err != registry.ErrNotExist {
		return errHelperConsent
	}
	return flushWindowsHelperKey(key)
}
