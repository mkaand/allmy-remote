//go:build linux && cgo && linuxdesktop

package main

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

func TestLinuxAgentLock(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_RUNTIME_DIR", dir)
	fd, err := lockLinuxAgent()
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(fd)
	if second, err := lockLinuxAgent(); err == nil {
		unix.Close(second)
		t.Fatal("duplicate agent lock accepted")
	}
}

func TestLinuxAgentLockRejectsSymlink(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_RUNTIME_DIR", dir)
	target := filepath.Join(dir, "other")
	if err := os.WriteFile(target, []byte("unchanged"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(dir, "allmy-remote.lock")); err != nil {
		t.Fatal(err)
	}
	if fd, err := lockLinuxAgent(); err == nil {
		unix.Close(fd)
		t.Fatal("symlink accepted")
	}
	data, err := os.ReadFile(target)
	if err != nil || string(data) != "unchanged" {
		t.Fatal("unrelated file changed")
	}
}
