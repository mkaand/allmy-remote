//go:build linux

package agent

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"

	"golang.org/x/sys/unix"
)

// This reader is a native provisioning prerequisite, not an installer or
// service. systemd must unseal the encrypted credential into this fixed
// service directory. No user-controlled path, environment, plaintext
// persistent file, broker vault or fallback is accepted.
const linuxHelperCredentialDir = "/run/credentials/allmy-remote-terminal.service"
const linuxHelperCredentialName = "helper-state"
const maxLinuxHelperCredential = 4096

var errLinuxHelperCredential = errors.New("protected terminal helper credential unavailable")

func protectedLinuxDirectory(fd int, private bool) bool {
	var st unix.Stat_t
	return unix.Fstat(fd, &st) == nil && st.Mode&unix.S_IFMT == unix.S_IFDIR &&
		st.Uid == 0 && st.Gid == 0 && st.Mode&0022 == 0 &&
		(!private || st.Mode&0077 == 0)
}

func loadLinuxHelperCredential(expectedOrigin, expectedDevice string) (TerminalHelperState, error) {
	if os.Getuid() != 0 || os.Geteuid() != 0 || os.Getgid() != 0 || os.Getegid() != 0 {
		return TerminalHelperState{}, errLinuxHelperCredential
	}
	fd, err := unix.Open("/", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return TerminalHelperState{}, errLinuxHelperCredential
	}
	defer func() { _ = unix.Close(fd) }()
	if !protectedLinuxDirectory(fd, false) {
		return TerminalHelperState{}, errLinuxHelperCredential
	}
	parts := strings.Split(strings.TrimPrefix(linuxHelperCredentialDir, "/"), "/")
	for i, name := range parts {
		next, err := unix.Openat(fd, name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		if err != nil {
			return TerminalHelperState{}, errLinuxHelperCredential
		}
		_ = unix.Close(fd)
		fd = next
		if !protectedLinuxDirectory(fd, i == len(parts)-1) {
			return TerminalHelperState{}, errLinuxHelperCredential
		}
	}
	return readLinuxHelperCredentialAt(fd, expectedOrigin, expectedDevice)
}

func readLinuxHelperCredentialAt(dir int, expectedOrigin, expectedDevice string) (TerminalHelperState, error) {
	var state TerminalHelperState
	if !protectedLinuxDirectory(dir, true) {
		return state, errLinuxHelperCredential
	}
	fd, err := unix.Openat(dir, linuxHelperCredentialName, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return state, errLinuxHelperCredential
	}
	f := os.NewFile(uintptr(fd), linuxHelperCredentialName)
	defer f.Close()
	var st unix.Stat_t
	if unix.Fstat(fd, &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFREG ||
		st.Uid != 0 || st.Gid != 0 || st.Nlink != 1 || st.Mode&07777 != 0400 ||
		st.Size <= 0 || st.Size > maxLinuxHelperCredential {
		return state, errLinuxHelperCredential
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxLinuxHelperCredential+1))
	defer clear(raw)
	if err != nil || int64(len(raw)) != st.Size {
		return state, errLinuxHelperCredential
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(&state) != nil || dec.Decode(new(any)) != io.EOF || !state.Valid() ||
		state.Origin != expectedOrigin || state.Device != expectedDevice {
		return TerminalHelperState{}, errLinuxHelperCredential
	}
	return state, nil
}
