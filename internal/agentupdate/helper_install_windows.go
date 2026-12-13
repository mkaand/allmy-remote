//go:build windows

package agentupdate

import (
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
	// Open every directory in root-to-leaf order. The installed directory
	// and executable have explicit administrator-only ACLs. The installer
	// must separately establish the protected parent and task boundary.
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
	}
	dir := filepath.Join(programFiles, helperDirectoryName)
	h, err := openHelperPath(dir, true)
	if err != nil {
		return errProtectedHelper
	}
	defer windows.CloseHandle(h)
	if !verifyHelperACL(h) {
		return errProtectedHelper
	}
	return verifyWindowsHelperFile(filepath.Join(dir, helperBinaryName(v.platform)), v)
}

func verifyWindowsHelperFile(path string, v VerifiedHelper) error {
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
	return nil
}
