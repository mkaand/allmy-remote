//go:build linux

package agentupdate

import (
	"errors"
	"os"
	"strings"

	"golang.org/x/sys/unix"
)

const linuxHelperDirectory = "/usr/local/libexec"

var errProtectedHelper = errors.New("protected installed helper verification failed")

func rootControlledHelperDir(fd int) bool {
	var st unix.Stat_t
	return unix.Fstat(fd, &st) == nil && st.Mode&unix.S_IFMT == unix.S_IFDIR &&
		st.Uid == 0 && st.Gid == 0 && st.Mode&0022 == 0
}

// VerifyInstalledLinuxHelper is a root-only preflight of the fixed installed
// executable. It neither installs nor starts it. All path components are
// checked without following symlinks. Hash and ownership refer to the same
// open file, rather than a subsequent path lookup.
func VerifyInstalledLinuxHelper(v VerifiedHelper) error {
	if v.platform != "linux/amd64" || os.Getuid() != 0 || os.Geteuid() != 0 ||
		os.Getgid() != 0 || os.Getegid() != 0 {
		return errProtectedHelper
	}
	fd, err := unix.Open("/", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return errProtectedHelper
	}
	defer func() { _ = unix.Close(fd) }()
	if !rootControlledHelperDir(fd) {
		return errProtectedHelper
	}
	for _, part := range strings.Split(strings.TrimPrefix(linuxHelperDirectory, "/"), "/") {
		next, err := unix.Openat(fd, part, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		if err != nil {
			return errProtectedHelper
		}
		_ = unix.Close(fd)
		fd = next
		if !rootControlledHelperDir(fd) {
			return errProtectedHelper
		}
	}
	return verifyLinuxHelperAt(fd, v)
}

func verifyLinuxHelperAt(dir int, v VerifiedHelper) error {
	if v.platform != "linux/amd64" || v.binary.Name != helperBinaryName(v.platform) ||
		!rootControlledHelperDir(dir) {
		return errProtectedHelper
	}
	fd, err := unix.Openat(dir, helperBinaryName(v.platform), unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return errProtectedHelper
	}
	f := os.NewFile(uintptr(fd), v.binary.Name)
	defer f.Close()
	var st unix.Stat_t
	if unix.Fstat(fd, &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFREG ||
		st.Uid != 0 || st.Gid != 0 || st.Nlink != 1 || st.Mode&07777 != 0700 ||
		st.Size != v.binary.Bytes || v.VerifyBinary(f) != nil {
		return errProtectedHelper
	}
	return nil
}
