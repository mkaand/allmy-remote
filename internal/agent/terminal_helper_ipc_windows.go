//go:build windows

package agent

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

// Verify the actual named-pipe peer against a process HANDLE held by the
// trusted launcher, not a PID claimed in an IPC record. The caller owns
// that handle and must have PROCESS_QUERY_LIMITED_INFORMATION|SYNCHRONIZE.
// It must additionally verify protected pipe ACLs, endpoint ownership and
// the installed executable before using the peer for local UI control.
func verifyHelperPipePeer(pipe, expectedProcess windows.Handle, clientPeer bool, principal string, session uint32, elevated bool) error {
	if pipe == 0 || expectedProcess == 0 || session == 0 || !validHelperPrincipal(principal) {
		return ErrDenied
	}
	kind, err := windows.GetFileType(pipe)
	if err != nil || kind != windows.FILE_TYPE_PIPE {
		return ErrDenied
	}
	var pid uint32
	if clientPeer {
		err = windows.GetNamedPipeClientProcessId(pipe, &pid)
	} else {
		err = windows.GetNamedPipeServerProcessId(pipe, &pid)
	}
	expectedPID, pidErr := windows.GetProcessId(expectedProcess)
	if err != nil || pidErr != nil || pid == 0 || pid != expectedPID {
		return ErrDenied
	}
	if result, err := windows.WaitForSingleObject(expectedProcess, 0); err != nil || result != uint32(windows.WAIT_TIMEOUT) {
		return ErrDenied
	}
	var actualSession uint32
	if windows.ProcessIdToSessionId(pid, &actualSession) != nil || actualSession != session ||
		session != windows.WTSGetActiveConsoleSessionId() {
		return ErrDenied
	}
	var tok windows.Token
	if err := windows.OpenProcessToken(expectedProcess, windows.TOKEN_QUERY, &tok); err != nil {
		return ErrDenied
	}
	defer tok.Close()
	user, err := tok.GetTokenUser()
	if err != nil || user == nil || user.User.Sid == nil || user.User.Sid.String() != principal {
		return ErrDenied
	}
	var elevation, returned uint32
	if err := windows.GetTokenInformation(tok, windows.TokenElevation,
		(*byte)(unsafe.Pointer(&elevation)), 4, &returned); err != nil || returned != 4 ||
		elevation > 1 || (elevation == 1) != elevated {
		return ErrDenied
	}
	if result, err := windows.WaitForSingleObject(expectedProcess, 0); err != nil || result != uint32(windows.WAIT_TIMEOUT) {
		return ErrDenied
	}
	return nil
}
