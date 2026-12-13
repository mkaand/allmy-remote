//go:build windows

package agent

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

const helperPipeName = `\\.\pipe\AllMyRemoteTerminalHelper-v1`

// The protected elevated caller creates a single first instance in the
// local pipe namespace. The enrolled SID receives only data, attributes,
// read-control and synchronize rights, never FILE_CREATE_PIPE_INSTANCE,
// WRITE_DAC or WRITE_OWNER. No remote clients or inherited handles.
func newWindowsHelperPipe() (windows.Handle, error) {
	consent, err := readNativeHelperConsent()
	if err != nil {
		return 0, ErrDenied
	}
	if _, err := nativeHelperSession(consent.Principal); err != nil {
		return 0, ErrDenied
	}
	sd, err := windows.SecurityDescriptorFromString("O:BAD:P(A;;GA;;;SY)(A;;GA;;;BA)(A;;0x120183;;;" + consent.Principal + ")")
	if err != nil {
		return 0, ErrDenied
	}
	sa := &windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: sd}
	return createHelperPipeAt(helperPipeName, sa)
}

// Only the fixed production name is used by the native entry. The private
// name parameter supports collision-free actual named-pipe CI tests.
// The launcher must verify the peer and provide bounded overlapped I/O
// before transferring a connected stream to the IPC protocol.
func createHelperPipeAt(name string, sa *windows.SecurityAttributes) (windows.Handle, error) {
	path, err := windows.UTF16PtrFromString(name)
	if err != nil || sa == nil || sa.SecurityDescriptor == nil || sa.InheritHandle != 0 {
		return 0, ErrDenied
	}
	const (
		duplex        = 0x00000003
		firstInstance = 0x00080000
		overlapped    = 0x40000000
		rejectRemote  = 0x00000008
	)
	h, err := windows.CreateNamedPipe(path, duplex|firstInstance|overlapped, rejectRemote, 1, 4096, 4096, 0, sa)
	if err != nil || h == windows.InvalidHandle || h == 0 {
		return 0, ErrDenied
	}
	return h, nil
}
