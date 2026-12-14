//go:build windows

package agent

import (
	"fmt"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestHelperWindowsActualPipeProcessIdentity(t *testing.T) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	name := fmt.Sprintf(`\\.\pipe\AllMyRemoteTerminalHelper-test-%d`, windows.GetCurrentProcessId())
	sd, err := windows.SecurityDescriptorFromString("D:P(A;;GA;;;" + user.User.Sid.String() + ")")
	if err != nil {
		t.Fatal(err)
	}
	sa := &windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: sd}
	server, err := createHelperPipeAt(name, sa)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(server)
	if duplicate, err := createHelperPipeAt(name, sa); err == nil {
		windows.CloseHandle(duplicate)
		t.Fatal("existing pipe instance accepted")
	}
	path, err := windows.UTF16PtrFromString(name)
	if err != nil {
		t.Fatal(err)
	}
	client, err := windows.CreateFile(path, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(client)
	// CreateFile has already connected; ConnectNamedPipe must report
	// ERROR_PIPE_CONNECTED in this ordering.
	if err := windows.ConnectNamedPipe(server, nil); err != nil && err != windows.ERROR_PIPE_CONNECTED {
		t.Fatal(err)
	}
	for _, peer := range []struct {
		handle windows.Handle
		client bool
	}{{server, true}, {client, false}} {
		pid, err := verifyHelperPipeProcess(peer.handle, windows.CurrentProcess(), peer.client)
		if err != nil || pid != windows.GetCurrentProcessId() {
			t.Fatal("actual pipe peer identity rejected")
		}
	}
}
