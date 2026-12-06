//go:build linux && cgo && linuxdesktop

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLinuxDesktopSmoke(t *testing.T) {
	if os.Getenv("ALLMY_LINUX_GUI_SMOKE") != "1" {
		t.Skip("requires an isolated X display")
	}
	if err := linuxDesktopSmoke(); err != nil {
		t.Fatal(err)
	}
}

func TestLinuxStartupEntry(t *testing.T) {
	data, err := linuxStartupEntry("/home/user/AllMy Remote/allmy-remote")
	if err != nil || !strings.Contains(string(data), "Exec=\"/home/user/AllMy Remote/allmy-remote\" --autostart\n") {
		t.Fatal("invalid desktop entry")
	}
	for _, value := range []string{"relative", "/tmp/%f", "/tmp/\"quoted", "/tmp/\nExec=other", "/tmp/$HOME"} {
		if _, err := linuxStartupEntry(value); err == nil {
			t.Fatal("unsafe startup path accepted")
		}
	}
}

func TestLinuxPreferences(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if loadLinuxTheme() != "auto" {
		t.Fatal("unexpected default appearance")
	}
	if err := saveLinuxTheme("dark"); err != nil || loadLinuxTheme() != "dark" {
		t.Fatal("appearance persistence failed")
	}
	if err := saveLinuxTheme("other"); err == nil {
		t.Fatal("invalid appearance accepted")
	}
	if enabled, err := linuxStartupEnabled(); err != nil || enabled {
		t.Fatal("startup should default to disabled")
	}
	if err := setLinuxStartup(true); err != nil {
		t.Fatal(err)
	}
	if enabled, err := linuxStartupEnabled(); err != nil || !enabled {
		t.Fatal("startup opt-in failed")
	}
	if err := setLinuxStartup(false); err != nil {
		t.Fatal(err)
	}
	if enabled, err := linuxStartupEnabled(); err != nil || enabled {
		t.Fatal("startup opt-out failed")
	}
	path, err := linuxStartupPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("unrelated"), 0600); err != nil {
		t.Fatal(err)
	}
	if setLinuxStartup(true) == nil || setLinuxStartup(false) == nil {
		t.Fatal("unrelated entry modified")
	}
}
