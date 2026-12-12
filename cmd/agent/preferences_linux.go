//go:build linux && cgo && linuxdesktop

package main

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/mkaand/allmy-remote/internal/agent"
	"golang.org/x/sys/unix"
)

const startupMarker = "X-AllMy-Remote=true\n"

func linuxConfigRoot() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil || !filepath.IsAbs(dir) {
		return "", errors.New("user configuration directory unavailable")
	}
	return dir, nil
}

func readOwnedFile(path string, limit int) ([]byte, error) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(fd), path)
	defer file.Close()
	var st unix.Stat_t
	if unix.Fstat(fd, &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFREG || st.Uid != uint32(os.Geteuid()) || st.Mode&0022 != 0 || st.Nlink != 1 || st.Size < 0 || st.Size > int64(limit) {
		return nil, errors.New("unsafe configuration file")
	}
	data := make([]byte, limit+1)
	n, err := file.Read(data)
	if err != nil || n > limit || int64(n) != st.Size {
		return nil, errors.New("cannot read configuration file")
	}
	return data[:n], nil
}

func writeLinuxConfig(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	var st unix.Stat_t
	if unix.Lstat(dir, &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFDIR || st.Uid != uint32(os.Geteuid()) || st.Mode&0022 != 0 {
		return errors.New("unsafe configuration directory")
	}
	tmp, err := os.CreateTemp(dir, ".allmy-remote-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, writeErr := tmp.Write(data)
	syncErr := tmp.Sync()
	closeErr := tmp.Close()
	if writeErr != nil || syncErr != nil || closeErr != nil {
		return errors.New("cannot save configuration")
	}
	return os.Rename(tmp.Name(), path)
}

func validLinuxTheme(mode string) bool {
	return mode == "light" || mode == "auto" || mode == "dark"
}

func loadLinuxTheme() string {
	dir, err := linuxConfigRoot()
	if err != nil {
		return "auto"
	}
	data, err := readOwnedFile(filepath.Join(dir, "allmy-remote", "theme"), 16)
	mode := strings.TrimSpace(string(data))
	if err != nil || !validLinuxTheme(mode) {
		return "auto"
	}
	return mode
}

func saveLinuxTheme(mode string) error {
	if !validLinuxTheme(mode) {
		return errors.New("invalid theme")
	}
	dir, err := linuxConfigRoot()
	if err != nil {
		return err
	}
	path := filepath.Join(dir, "allmy-remote", "theme")
	if _, err := readOwnedFile(path, 16); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return writeLinuxConfig(path, []byte(mode+"\n"))
}

func linuxStartupPath() (string, error) {
	dir, err := linuxConfigRoot()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "autostart", "com.allmy.Remote.desktop"), nil
}

func linuxStartupEntry(executable string) ([]byte, error) {
	// Keep the Desktop Entry Exec field unambiguous. Ordinary absolute
	// paths and spaces are supported; reject metacharacters instead of
	// introducing a shell or expanding desktop-entry field codes.
	if !filepath.IsAbs(executable) || strings.ContainsAny(executable, "\r\n\t\x00\"\\`$%") {
		return nil, errors.New("unsupported executable path for autostart")
	}
	return []byte("[Desktop Entry]\nType=Application\nName=AllMy Remote\nExec=\"" + executable + "\" --autostart\nTerminal=false\nX-GNOME-Autostart-enabled=true\n" + startupMarker), nil
}

func linuxStartupEnabled() (bool, error) {
	path, err := linuxStartupPath()
	if err != nil {
		return false, err
	}
	data, err := readOwnedFile(path, 4096)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !bytes.HasPrefix(data, []byte("[Desktop Entry]\n")) || !bytes.HasSuffix(data, []byte(startupMarker)) {
		return false, errors.New("unrelated autostart entry; refusing modification")
	}
	executable, err := os.Executable()
	if err != nil {
		return false, err
	}
	expected, err := linuxStartupEntry(executable)
	return err == nil && bytes.Equal(expected, data), err
}

func setLinuxStartup(enabled bool) error {
	path, err := linuxStartupPath()
	if err != nil {
		return err
	}
	data, err := readOwnedFile(path, 4096)
	if err == nil {
		if !bytes.HasPrefix(data, []byte("[Desktop Entry]\n")) || !bytes.HasSuffix(data, []byte(startupMarker)) {
			return errors.New("unrelated autostart entry; refusing modification")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if !enabled {
		if err == nil {
			return os.Remove(path)
		}
		return nil
	}
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	entry, err := linuxStartupEntry(executable)
	if err != nil {
		return err
	}
	return writeLinuxConfig(path, entry)
}

func x11ConsentValue(state agent.State) string {
	// Local policy is scoped to an enrollment, never a reusable secret.
	sum := sha256.Sum256([]byte(state.Origin + "\n" + state.ID))
	return fmt.Sprintf("x11-v1:%x\n", sum)
}

func x11ConsentPath() (string, error) {
	dir, err := linuxConfigRoot()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "allmy-remote", "x11-consent"), nil
}

func linuxX11Consent(state agent.State) bool {
	path, err := x11ConsentPath()
	if err != nil || !state.Valid() {
		return false
	}
	data, err := readOwnedFile(path, 128)
	return err == nil && string(data) == x11ConsentValue(state)
}

func setLinuxX11Consent(state agent.State, enabled bool) error {
	path, err := x11ConsentPath()
	if err != nil {
		return err
	}
	if _, err := readOwnedFile(path, 128); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if !enabled {
		err := os.Remove(path)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if !state.Valid() {
		return errors.New("valid enrollment required")
	}
	return writeLinuxConfig(path, []byte(x11ConsentValue(state)))
}

func readyModePath() (string, error) {
	dir, err := linuxConfigRoot()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "allmy-remote", "ready-mode"), nil
}

func readyModeValue(state agent.State) string {
	sum := sha256.Sum256([]byte(state.Origin + "\n" + state.ID))
	return fmt.Sprintf("gnome-ready-v1:%x\n", sum)
}

func linuxReadyMode(state agent.State) bool {
	path, err := readyModePath()
	if err != nil || !state.Valid() {
		return false
	}
	data, err := readOwnedFile(path, 128)
	return err == nil && string(data) == readyModeValue(state)
}

func setLinuxReadyMode(state agent.State, enabled bool) error {
	path, err := readyModePath()
	if err != nil {
		return err
	}
	if _, err := readOwnedFile(path, 128); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if !enabled {
		err := os.Remove(path)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if !state.Valid() {
		return errors.New("valid enrollment required")
	}
	return writeLinuxConfig(path, []byte(readyModeValue(state)))
}

func linuxTerminalPath() (string, error) {
	dir, err := linuxConfigRoot()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "allmy-remote", "terminal-consent"), nil
}

func linuxTerminalValue(state agent.State) string {
	sum := sha256.Sum256([]byte(state.Origin + "\n" + state.ID))
	return fmt.Sprintf("terminal-v1:%x\n", sum)
}

func linuxTerminalEnabled(state agent.State) bool {
	path, err := linuxTerminalPath()
	if err != nil || !state.Valid() {
		return false
	}
	data, err := readOwnedFile(path, 128)
	return err == nil && string(data) == linuxTerminalValue(state)
}

func setLinuxTerminal(state agent.State, enabled bool) error {
	path, err := linuxTerminalPath()
	if err != nil {
		return err
	}
	if _, err := readOwnedFile(path, 128); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if !enabled {
		err := os.Remove(path)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if !state.Valid() {
		return errors.New("valid enrollment required")
	}
	return writeLinuxConfig(path, []byte(linuxTerminalValue(state)))
}
