//go:build linux && cgo && linuxdesktop

package main

import (
	"errors"
	"os"
	"path/filepath"
)

func linuxAutoUpdatePath() (string, error) {
	dir, err := linuxConfigRoot()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "allmy-remote", "auto-update"), nil
}

func loadLinuxAutoUpdate() bool {
	path, err := linuxAutoUpdatePath()
	if err != nil {
		return false
	}
	data, err := readOwnedFile(path, 16)
	return err == nil && string(data) == "on\n"
}

func saveLinuxAutoUpdate(enabled bool) error {
	path, err := linuxAutoUpdatePath()
	if err != nil {
		return err
	}
	if _, err := readOwnedFile(path, 16); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	value := "off\n"
	if enabled {
		value = "on\n"
	}
	return writeLinuxConfig(path, []byte(value))
}
