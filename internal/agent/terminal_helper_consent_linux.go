//go:build linux

package agent

import (
	"context"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

const linuxHelperConsentDirectory = "/etc/allmy-remote"
const linuxHelperConsentName = "terminal-helper-consent.json"

func validHelperPrincipal(value string) bool {
	uid, err := strconv.ParseUint(value, 10, 32)
	return err == nil && uid != 0 && uid != 4294967295 && strconv.FormatUint(uid, 10) == value
}

func readNativeHelperConsent() (consent helperLocalConsent, err error) {
	err = withLinuxHelperConsentDirectory(func(fd int) error {
		var readErr error
		consent, readErr = readLinuxHelperConsentAt(fd)
		return readErr
	})
	return consent, err
}

func withLinuxHelperConsentDirectory(action func(int) error) error {
	if os.Getuid() != 0 || os.Geteuid() != 0 || os.Getgid() != 0 || os.Getegid() != 0 {
		return errHelperConsent
	}
	fd, err := unix.Open("/", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return errHelperConsent
	}
	defer func() { _ = unix.Close(fd) }()
	if !protectedLinuxDirectory(fd, false) {
		return errHelperConsent
	}
	for _, name := range strings.Split(strings.TrimPrefix(linuxHelperConsentDirectory, "/"), "/") {
		next, err := unix.Openat(fd, name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		if err != nil {
			return errHelperConsent
		}
		_ = unix.Close(fd)
		fd = next
		if !protectedLinuxDirectory(fd, false) {
			return errHelperConsent
		}
	}
	return action(fd)
}

func readLinuxHelperConsentAt(dir int) (helperLocalConsent, error) {
	if !protectedLinuxDirectory(dir, false) {
		return helperLocalConsent{}, errHelperConsent
	}
	fd, err := unix.Openat(dir, linuxHelperConsentName, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return helperLocalConsent{}, errHelperConsent
	}
	f := os.NewFile(uintptr(fd), linuxHelperConsentName)
	defer f.Close()
	var st unix.Stat_t
	if unix.Fstat(fd, &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFREG ||
		st.Uid != 0 || st.Gid != 0 || st.Nlink != 1 || st.Mode&07777 != 0600 ||
		st.Size <= 0 || st.Size > maxHelperConsent {
		return helperLocalConsent{}, errHelperConsent
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxHelperConsent+1))
	if err != nil || int64(len(raw)) != st.Size {
		return helperLocalConsent{}, errHelperConsent
	}
	return decodeHelperConsent(raw)
}

func nativeHelperCredential(c helperLocalConsent) (TerminalHelperState, error) {
	return loadLinuxHelperCredential(c.Origin, c.Device)
}

func validHelperSessionID(id string) bool {
	if len(id) == 0 || len(id) > 128 {
		return false
	}
	for _, ch := range id {
		if !(ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || ch >= '0' && ch <= '9' || ch == '_') {
			return false
		}
	}
	return true
}

// Parse only the requested machine-readable logind properties. Lock state
// does not disqualify the active graphical login; remote and inactive do.
func eligibleLinuxHelperSession(raw, principal, id string) bool {
	if !validHelperPrincipal(principal) || !validHelperSessionID(id) || len(raw) > 4096 {
		return false
	}
	props := make(map[string]string)
	for _, line := range strings.Split(strings.TrimSuffix(raw, "\n"), "\n") {
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			return false
		}
		if _, exists := props[key]; exists {
			return false
		}
		props[key] = value
	}
	return len(props) == 7 && props["Id"] == id && props["User"] == principal &&
		props["Active"] == "yes" && props["Remote"] == "no" &&
		props["Seat"] == "seat0" && props["Class"] == "user" &&
		(props["Type"] == "x11" || props["Type"] == "wayland")
}

func helperLoginctl(args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/bin/loginctl", args...)
	cmd.Env = []string{"PATH=/usr/bin:/usr/sbin", "LANG=C", "LC_ALL=C", "SYSTEMD_PAGER=cat", "SYSTEMD_COLORS=0"}
	cmd.Dir = "/"
	out, err := cmd.Output()
	if err != nil || len(out) > 4096 {
		return "", errHelperConsent
	}
	return string(out), nil
}

func nativeHelperSession(principal string) (string, error) {
	if !validHelperPrincipal(principal) {
		return "", errHelperConsent
	}
	readSeat := func() (string, error) {
		raw, err := helperLoginctl("show-seat", "seat0", "--property=ActiveSession", "--value", "--no-pager")
		id := strings.TrimSuffix(raw, "\n")
		if err != nil || !validHelperSessionID(id) {
			return "", errHelperConsent
		}
		return id, nil
	}
	id, err := readSeat()
	if err != nil {
		return "", err
	}
	raw, err := helperLoginctl("show-session", "--property=Id", "--property=User",
		"--property=Active", "--property=Remote", "--property=Seat", "--property=Class", "--property=Type", "--no-pager", "--", id)
	if err != nil || !eligibleLinuxHelperSession(raw, principal, id) {
		return "", errHelperConsent
	}
	if current, err := readSeat(); err != nil || current != id {
		return "", errHelperConsent
	}
	return id, nil
}
