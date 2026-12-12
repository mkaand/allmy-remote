//go:build linux && cgo && linuxdesktop

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// Called only under the normal exclusive agent lock after explicit server
// revocation. Never remove another application's keyring or permission store.
func wipeLinuxLocal(ctx context.Context) error {
	current, exists, err := loadLinuxEnrollmentContext(ctx)
	if err != nil {
		return err
	}
	if credentialMode == modeBroker {
		legacy, present, err := loadKeyringEnrollmentContext(ctx)
		if err != nil && err != keyringMissing {
			return err
		}
		if present {
			if exists && legacy != current {
				return errors.New("legacy enrollment differs; revoke and reconcile separately")
			}
			if _, err := takeKeyringRestore(ctx, legacy); err != nil {
				return err
			}
			if err := clearKeyringEnrollment(); err != nil {
				return err
			}
		}
	}
	if exists {
		if _, err := takeLinuxRestore(ctx, current); err != nil {
			return err
		}
	}
	if err := setLinuxStartup(false); err != nil {
		return err
	}
	if err := setLinuxX11Consent(current, false); err != nil {
		return err
	}
	if err := setLinuxReadyMode(current, false); err != nil {
		return err
	}
	dir, err := linuxConfigRoot()
	if err != nil {
		return err
	}
	for _, name := range []string{"theme", "auto-update"} {
		path := filepath.Join(dir, "allmy-remote", name)
		if _, err := readOwnedFile(path, 16); err == nil {
			if err := os.Remove(path); err != nil {
				return err
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	if err := clearLinuxEnrollment(); err != nil {
		return err
	}
	fmt.Println("Local application enrollment, restore token and known preferences removed. Shared keyring and portal store retained.")
	return nil
}
