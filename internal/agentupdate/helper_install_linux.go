//go:build linux

package agentupdate

import (
	"bytes"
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
	return withLinuxHelperDirectory(v, func(fd int) error {
		return verifyLinuxHelperAt(fd, v)
	})
}

func withLinuxHelperDirectory(v VerifiedHelper, action func(int) error) error {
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
	return action(fd)
}

// WithRunningLinuxHelper holds the independently verified fixed installed
// executable and the kernel's running executable reference during a local
// privileged preflight or maintenance action. No process is launched.
func WithRunningLinuxHelper(v VerifiedHelper, action func() error) error {
	if action == nil {
		return errProtectedHelper
	}
	return withLinuxHelperDirectory(v, func(dir int) error {
		return withVerifiedLinuxHelperAt(dir, v, func(installed *os.File) error {
			running, err := os.Open("/proc/self/exe")
			if err != nil {
				return errProtectedHelper
			}
			defer running.Close()
			if !sameLinuxHelperImage(installed, running) {
				return errProtectedHelper
			}
			return action()
		})
	})
}

func sameLinuxHelperImage(installed, running *os.File) bool {
	var a, b unix.Stat_t
	return installed != nil && running != nil &&
		unix.Fstat(int(installed.Fd()), &a) == nil &&
		unix.Fstat(int(running.Fd()), &b) == nil &&
		a.Mode&unix.S_IFMT == unix.S_IFREG && b.Mode&unix.S_IFMT == unix.S_IFREG &&
		a.Dev == b.Dev && a.Ino == b.Ino && a.Nlink == 1 && b.Nlink == 1 &&
		a.Size == b.Size
}

func verifyLinuxHelperAt(dir int, v VerifiedHelper) error {
	return withVerifiedLinuxHelperAt(dir, v, func(*os.File) error { return nil })
}

func withVerifiedLinuxHelperAt(dir int, v VerifiedHelper, action func(*os.File) error) error {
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
	return action(f)
}

func installNativeHelper(v VerifiedHelper, data []byte) error {
	return withLinuxHelperDirectory(v, func(fd int) error {
		return installLinuxHelperAt(fd, v, data)
	})
}

// Only called with the trusted install directory held open. A successful
// retry is idempotent; replacement of a different binary needs a distinct
// reviewed update transaction. No backup or old executable is created.
func installLinuxHelperAt(dir int, v VerifiedHelper, data []byte) error {
	if v.platform != "linux/amd64" || !rootControlledHelperDir(dir) ||
		v.VerifyBinary(bytes.NewReader(data)) != nil {
		return errProtectedHelper
	}
	name := helperBinaryName(v.platform)
	var existing unix.Stat_t
	if err := unix.Fstatat(dir, name, &existing, unix.AT_SYMLINK_NOFOLLOW); err == nil {
		return verifyLinuxHelperAt(dir, v)
	} else if !errors.Is(err, unix.ENOENT) {
		return errProtectedHelper
	}
	stage, err := helperStageName()
	if err != nil {
		return errProtectedHelper
	}
	fd, err := unix.Openat(dir, stage, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
	if err != nil {
		return errProtectedHelper
	}
	defer unix.Unlinkat(dir, stage, 0)
	file := os.NewFile(uintptr(fd), stage)
	n, writeErr := file.Write(data)
	modeErr := unix.Fchmod(fd, 0700)
	syncErr := file.Sync()
	closeErr := file.Close()
	if n != len(data) || errors.Join(writeErr, modeErr, syncErr, closeErr) != nil {
		return errProtectedHelper
	}
	// No replacement even if another installer raced the initial check.
	if err := unix.Renameat2(dir, stage, dir, name, unix.RENAME_NOREPLACE); err != nil {
		if errors.Is(err, unix.EEXIST) {
			return verifyLinuxHelperAt(dir, v)
		}
		return errProtectedHelper
	}
	if unix.Fsync(dir) != nil {
		return errProtectedHelper
	}
	return verifyLinuxHelperAt(dir, v)
}
