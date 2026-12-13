//go:build windows

package agent

import (
	"strconv"
	"strings"
	"unsafe"

	"github.com/mkaand/allmy-remote/internal/terminal"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const windowsHelperConsentValue = "ProtectedConsent"

func validHelperPrincipal(value string) bool {
	if len(value) == 0 || len(value) > 184 {
		return false
	}
	sid, err := windows.StringToSid(value)
	return err == nil && sid.IsValid() && sid.String() == value &&
		!sid.IsWellKnown(windows.WinLocalSystemSid) &&
		!sid.IsWellKnown(windows.WinLocalServiceSid) &&
		!sid.IsWellKnown(windows.WinNetworkServiceSid)
}

func readNativeHelperConsent() (helperLocalConsent, error) {
	if terminal.WindowsAdministratorIdentity() != nil {
		return helperLocalConsent{}, errHelperConsent
	}
	key, err := registry.OpenKey(registry.LOCAL_MACHINE, windowsHelperKey, registry.READ|registry.WOW64_64KEY)
	if err != nil {
		return helperLocalConsent{}, errHelperConsent
	}
	defer key.Close()
	sd, err := windows.GetSecurityInfo(windows.Handle(key), windows.SE_REGISTRY_KEY, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil || !protectedHelperRegistryACL(sd) {
		return helperLocalConsent{}, errHelperConsent
	}
	raw := make([]byte, maxHelperConsent)
	n, typ, err := key.GetValue(windowsHelperConsentValue, raw)
	if err != nil || typ != registry.BINARY || n <= 0 || n > len(raw) {
		return helperLocalConsent{}, errHelperConsent
	}
	return decodeHelperConsent(raw[:n])
}

func nativeHelperCredential(c helperLocalConsent) (TerminalHelperState, error) {
	return loadWindowsHelperCredential(c.Origin, c.Device, c.Principal)
}

var helperWTSQuery = windows.NewLazySystemDLL("wtsapi32.dll").NewProc("WTSQuerySessionInformationW")

func helperWTSString(session, class uint32) (string, error) {
	var ptr uintptr
	var size uint32
	ok, _, _ := helperWTSQuery.Call(0, uintptr(session), uintptr(class),
		uintptr(unsafe.Pointer(&ptr)), uintptr(unsafe.Pointer(&size)))
	if ptr != 0 {
		defer windows.WTSFreeMemory(ptr)
	}
	if ok == 0 || ptr == 0 || size < 2 || size > 2048 || size%2 != 0 {
		return "", errHelperConsent
	}
	buf := unsafe.Slice((*uint16)(unsafe.Pointer(ptr)), int(size/2))
	if buf[len(buf)-1] != 0 {
		return "", errHelperConsent
	}
	for _, c := range buf[:len(buf)-1] {
		if c == 0 {
			return "", errHelperConsent
		}
	}
	value := windows.UTF16ToString(buf)
	if value == "" || strings.ContainsAny(value, "\\/\r\n") {
		return "", errHelperConsent
	}
	return value, nil
}

func nativeHelperSession(principal string) (string, error) {
	if !validHelperPrincipal(principal) || terminal.WindowsAdministratorIdentity() != nil {
		return "", errHelperConsent
	}
	var session uint32
	if windows.ProcessIdToSessionId(windows.GetCurrentProcessId(), &session) != nil ||
		session == 0 || session != windows.WTSGetActiveConsoleSessionId() {
		return "", errHelperConsent
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil || user == nil || user.User.Sid == nil || user.User.Sid.String() != principal {
		return "", errHelperConsent
	}
	// Query the actual logged-in console account, not the elevated token
	// alone: over-the-shoulder UAC with another account must not authorize it.
	name, err := helperWTSString(session, 5) // WTSUserName
	if err != nil {
		return "", err
	}
	domain, err := helperWTSString(session, 7) // WTSDomainName
	if err != nil {
		return "", err
	}
	sid, _, _, err := windows.LookupSID("", domain+`\`+name)
	if err != nil || sid == nil || sid.String() != principal ||
		session != windows.WTSGetActiveConsoleSessionId() {
		return "", errHelperConsent
	}
	return strconv.FormatUint(uint64(session), 10), nil
}
