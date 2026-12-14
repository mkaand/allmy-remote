//go:build windows

package agentupdate

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unsafe"

	"github.com/mkaand/allmy-remote/internal/terminal"
	"golang.org/x/sys/windows"
)

const helperDirectoryName = "AllMyRemoteTerminalHelper"
const helperFileAllAccess = 0x1f01ff

var errProtectedHelper = errors.New("protected installed helper verification failed")

func protectedHelperFileACL(sd *windows.SECURITY_DESCRIPTOR) bool {
	if sd == nil || !sd.IsValid() {
		return false
	}
	owner, _, err := sd.Owner()
	if err != nil || owner == nil || (!owner.IsWellKnown(windows.WinLocalSystemSid) &&
		!owner.IsWellKnown(windows.WinBuiltinAdministratorsSid)) {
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
			ace.Mask != helperFileAllAccess {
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

// Do not follow junctions or other reparse points. Hold the handles without
// write/delete sharing while checking the installed directory and file.
func openHelperPath(path string, directory bool) (windows.Handle, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, errProtectedHelper
	}
	flags := uint32(windows.FILE_FLAG_OPEN_REPARSE_POINT | windows.FILE_FLAG_BACKUP_SEMANTICS)
	access := uint32(windows.READ_CONTROL | windows.FILE_READ_ATTRIBUTES)
	if !directory {
		access |= windows.GENERIC_READ
	}
	h, err := windows.CreateFile(name, access, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, flags, 0)
	if err != nil {
		return 0, errProtectedHelper
	}
	var info windows.ByHandleFileInformation
	if windows.GetFileInformationByHandle(h, &info) != nil ||
		info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 ||
		(info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0) != directory {
		_ = windows.CloseHandle(h)
		return 0, errProtectedHelper
	}
	return h, nil
}

func verifyHelperACL(h windows.Handle) bool {
	sd, err := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	return err == nil && protectedHelperFileACL(sd)
}

// VerifyInstalledWindowsHelper verifies only the fixed machine installation,
// never a binary in the ordinary agent directory. This read-only preflight
// does not create a task, elevate a caller or launch an executable.
func VerifyInstalledWindowsHelper(v VerifiedHelper) error {
	return withWindowsHelperDirectory(v, false, func(dir string) error {
		return verifyWindowsHelperFile(filepath.Join(dir, helperBinaryName(v.platform)), v)
	})
}

// Parent directories may allow ordinary read/traverse, but no ordinary
// principal may delete or modify an ancestor or its security descriptor.
// Only the final Program Files directory must also deny creating children;
// a volume root can legitimately allow creating unrelated directories.
func protectedHelperParentACL(sd *windows.SECURITY_DESCRIPTOR, allowCreate bool) bool {
	if sd == nil || !sd.IsValid() {
		return false
	}
	owner, _, err := sd.Owner()
	if err != nil || !trustedHelperFilePrincipal(owner) {
		return false
	}
	acl, _, err := sd.DACL()
	if err != nil || acl == nil {
		return false
	}
	const deleteChild = 0x40
	mask := windows.ACCESS_MASK(windows.DELETE | windows.WRITE_DAC | windows.WRITE_OWNER |
		windows.FILE_WRITE_ATTRIBUTES | windows.FILE_WRITE_EA | deleteChild | windows.GENERIC_ALL | windows.GENERIC_WRITE)
	if !allowCreate {
		mask |= windows.FILE_WRITE_DATA | windows.FILE_APPEND_DATA
	}
	for i := uint32(0); i < uint32(acl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if windows.GetAce(acl, i, &ace) != nil || ace == nil {
			return false
		}
		if ace.Header.AceType == windows.ACCESS_DENIED_ACE_TYPE || ace.Header.AceFlags&windows.INHERIT_ONLY_ACE != 0 {
			continue
		}
		if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE {
			return false
		}
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		if !trustedHelperFilePrincipal(sid) && ace.Mask&mask != 0 {
			return false
		}
	}
	runtime.KeepAlive(sd)
	return true
}

func trustedHelperFilePrincipal(sid *windows.SID) bool {
	// Windows Modules Installer (TrustedInstaller) owns protected OS paths.
	return sid != nil && (sid.IsWellKnown(windows.WinLocalSystemSid) ||
		sid.IsWellKnown(windows.WinBuiltinAdministratorsSid) ||
		sid.String() == "S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464")
}

func verifyHelperParent(h windows.Handle, allowCreate bool) bool {
	sd, err := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	return err == nil && protectedHelperParentACL(sd, allowCreate)
}

func helperSecurityAttributes() (*windows.SecurityAttributes, error) {
	sd, err := windows.SecurityDescriptorFromString("O:BAD:P(A;;FA;;;SY)(A;;FA;;;BA)")
	if err != nil {
		return nil, err
	}
	return &windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: sd}, nil
}

func withWindowsHelperDirectory(v VerifiedHelper, create bool, action func(string) error) error {
	if v.platform != "windows/amd64" || terminal.WindowsAdministratorIdentity() != nil {
		return errProtectedHelper
	}
	programFiles, err := windows.KnownFolderPath(windows.FOLDERID_ProgramFilesX64, windows.KF_FLAG_DEFAULT_PATH)
	if err != nil || !filepath.IsAbs(programFiles) || filepath.Clean(programFiles) != programFiles ||
		len(filepath.VolumeName(programFiles)) != 2 || strings.Contains(programFiles, "/") {
		return errProtectedHelper
	}
	root := filepath.VolumeName(programFiles) + `\`
	drive, err := windows.UTF16PtrFromString(root)
	if err != nil || windows.GetDriveType(drive) != 3 {
		return errProtectedHelper
	}
	// Hold every ancestor handle while verifying the fixed directory.
	rootHandle, err := openHelperPath(root, true)
	if err != nil {
		return errProtectedHelper
	}
	defer windows.CloseHandle(rootHandle)
	if !verifyHelperParent(rootHandle, true) {
		return errProtectedHelper
	}
	var parents []string
	for p := programFiles; p != root; p = filepath.Dir(p) {
		if filepath.Dir(p) == p {
			return errProtectedHelper
		}
		parents = append(parents, p)
	}
	for i := len(parents) - 1; i >= 0; i-- {
		h, err := openHelperPath(parents[i], true)
		if err != nil {
			return errProtectedHelper
		}
		defer windows.CloseHandle(h)
		if !verifyHelperParent(h, i != 0) {
			return errProtectedHelper
		}
	}
	dir := filepath.Join(programFiles, helperDirectoryName)
	if create {
		name, err := windows.UTF16PtrFromString(dir)
		if err != nil {
			return errProtectedHelper
		}
		sa, err := helperSecurityAttributes()
		if err != nil {
			return errProtectedHelper
		}
		if err := windows.CreateDirectory(name, sa); err != nil && !errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
			return errProtectedHelper
		}
	}
	h, err := openHelperPath(dir, true)
	if err != nil {
		return errProtectedHelper
	}
	defer windows.CloseHandle(h)
	if !verifyHelperACL(h) {
		return errProtectedHelper
	}
	return action(dir)
}

// WithRunningWindowsHelper verifies the current process's kernel-reported
// executable path and file identity against the protected signed file.
// Hold non-write/non-delete-sharing handles during the local action.
// This is a preflight, not a guarantee of in-memory image integrity or an
// independent trusted process launcher.
func WithRunningWindowsHelper(v VerifiedHelper, action func() error) error {
	if action == nil {
		return errProtectedHelper
	}
	return withWindowsHelperDirectory(v, false, func(dir string) error {
		path := filepath.Join(dir, helperBinaryName(v.platform))
		return withVerifiedWindowsHelperFile(path, v, func(installed windows.Handle) error {
			process, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, windows.GetCurrentProcessId())
			if err != nil {
				return errProtectedHelper
			}
			defer windows.CloseHandle(process)
			buf := make([]uint16, 32768)
			size := uint32(len(buf))
			if windows.QueryFullProcessImageName(process, 0, &buf[0], &size) != nil || size == 0 || size >= uint32(len(buf)) {
				return errProtectedHelper
			}
			runningPath := windows.UTF16ToString(buf[:size])
			if !filepath.IsAbs(runningPath) || !strings.EqualFold(filepath.Clean(runningPath), path) {
				return errProtectedHelper
			}
			running, err := openHelperPath(runningPath, false)
			if err != nil {
				return errProtectedHelper
			}
			defer windows.CloseHandle(running)
			if !sameWindowsHelperFile(installed, running) {
				return errProtectedHelper
			}
			return action()
		})
	})
}

func sameWindowsHelperFile(installed, running windows.Handle) bool {
	var a, b windows.ByHandleFileInformation
	return installed != 0 && running != 0 &&
		windows.GetFileInformationByHandle(installed, &a) == nil &&
		windows.GetFileInformationByHandle(running, &b) == nil &&
		a.FileAttributes&(windows.FILE_ATTRIBUTE_DIRECTORY|windows.FILE_ATTRIBUTE_REPARSE_POINT) == 0 &&
		b.FileAttributes&(windows.FILE_ATTRIBUTE_DIRECTORY|windows.FILE_ATTRIBUTE_REPARSE_POINT) == 0 &&
		a.VolumeSerialNumber == b.VolumeSerialNumber && a.FileIndexHigh == b.FileIndexHigh &&
		a.FileIndexLow == b.FileIndexLow && (a.FileIndexHigh != 0 || a.FileIndexLow != 0) &&
		a.NumberOfLinks == 1 && b.NumberOfLinks == 1 &&
		a.FileSizeHigh == b.FileSizeHigh && a.FileSizeLow == b.FileSizeLow
}

func verifyWindowsHelperFile(path string, v VerifiedHelper) error {
	return withVerifiedWindowsHelperFile(path, v, func(windows.Handle) error { return nil })
}

func withVerifiedWindowsHelperFile(path string, v VerifiedHelper, action func(windows.Handle) error) error {
	if v.platform != "windows/amd64" || v.binary.Name != helperBinaryName(v.platform) ||
		filepath.Base(path) != v.binary.Name {
		return errProtectedHelper
	}
	h, err := openHelperPath(path, false)
	if err != nil {
		return errProtectedHelper
	}
	f := os.NewFile(uintptr(h), path)
	defer f.Close()
	var info windows.ByHandleFileInformation
	if windows.GetFileInformationByHandle(h, &info) != nil || info.NumberOfLinks != 1 ||
		(uint64(info.FileSizeHigh)<<32|uint64(info.FileSizeLow)) != uint64(v.binary.Bytes) ||
		!verifyHelperACL(h) || v.VerifyBinary(f) != nil {
		return errProtectedHelper
	}
	return action(h)
}

func installNativeHelper(v VerifiedHelper, data []byte) error {
	if v.VerifyBinary(bytes.NewReader(data)) != nil {
		return errProtectedHelper
	}
	return withWindowsHelperDirectory(v, true, func(dir string) error {
		return installWindowsHelperAt(dir, v, data)
	})
}

func installWindowsHelperAt(dir string, v VerifiedHelper, data []byte) error {
	if v.platform != "windows/amd64" || v.VerifyBinary(bytes.NewReader(data)) != nil {
		return errProtectedHelper
	}
	dirHandle, err := openHelperPath(dir, true)
	if err != nil {
		return errProtectedHelper
	}
	defer windows.CloseHandle(dirHandle)
	if !verifyHelperACL(dirHandle) {
		return errProtectedHelper
	}
	target := filepath.Join(dir, helperBinaryName(v.platform))
	if _, err := os.Lstat(target); err == nil {
		return verifyWindowsHelperFile(target, v)
	} else if !errors.Is(err, os.ErrNotExist) {
		return errProtectedHelper
	}
	stageName, err := helperStageName()
	if err != nil {
		return errProtectedHelper
	}
	stage := filepath.Join(dir, stageName)
	from, err := windows.UTF16PtrFromString(stage)
	if err != nil {
		return errProtectedHelper
	}
	to, err := windows.UTF16PtrFromString(target)
	if err != nil {
		return errProtectedHelper
	}
	sa, err := helperSecurityAttributes()
	if err != nil {
		return errProtectedHelper
	}
	h, err := windows.CreateFile(from, windows.GENERIC_WRITE, 0, sa, windows.CREATE_NEW,
		windows.FILE_ATTRIBUTE_NORMAL|windows.FILE_FLAG_WRITE_THROUGH, 0)
	if err != nil {
		return errProtectedHelper
	}
	defer os.Remove(stage)
	file := os.NewFile(uintptr(h), stage)
	n, writeErr := file.Write(data)
	syncErr := file.Sync()
	closeErr := file.Close()
	if n != len(data) || errors.Join(writeErr, syncErr, closeErr) != nil {
		return errProtectedHelper
	}
	// MOVEFILE_REPLACE_EXISTING is deliberately not set.
	if err := windows.MoveFileEx(from, to, windows.MOVEFILE_WRITE_THROUGH); err != nil {
		return verifyWindowsHelperFile(target, v)
	}
	return verifyWindowsHelperFile(target, v)
}
