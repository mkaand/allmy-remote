//go:build linux && cgo && linuxdesktop

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"

	"github.com/mkaand/allmy-remote/internal/agent"
	"github.com/mkaand/allmy-remote/internal/credentialbroker"
	"golang.org/x/sys/unix"
)

type linuxCredentialMode uint8

const (
	modeKeyring linuxCredentialMode = iota
	modeMigration
	modeBroker
)

// Set exactly once before normal GUI or CLI operations.
var credentialMode linuxCredentialMode

var errCredentialPolicy = errors.New("invalid system credential policy; contact administrator")

func parseCredentialMode(value string) (linuxCredentialMode, error) {
	switch value {
	case "migration-v1\n":
		return modeMigration, nil
	case "broker-v1\n":
		return modeBroker, nil
	default:
		return modeKeyring, errCredentialPolicy
	}
}

// Only root-controlled provisioning selects the backend. A missing marker
// selects the legacy provider; a malformed or unsafe marker fails closed.
// No user environment variable or runtime socket presence switches providers.
func provisionedCredentialMode() (linuxCredentialMode, error) {
	dirs := []string{"/etc", "/etc/allmy-remote", "/etc/allmy-remote/credentials"}
	for _, dir := range dirs {
		var st unix.Stat_t
		err := unix.Lstat(dir, &st)
		if errors.Is(err, unix.ENOENT) && dir != "/etc" {
			return modeKeyring, nil
		}
		if err != nil || st.Uid != 0 || st.Mode&unix.S_IFMT != unix.S_IFDIR || st.Mode&0022 != 0 {
			return modeKeyring, errCredentialPolicy
		}
	}
	path := filepath.Join(dirs[len(dirs)-1], strconv.Itoa(os.Geteuid())+".mode")
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if errors.Is(err, unix.ENOENT) {
		return modeKeyring, nil
	}
	if err != nil {
		return modeKeyring, errCredentialPolicy
	}
	f := os.NewFile(uintptr(fd), path)
	defer f.Close()
	var st unix.Stat_t
	if unix.Fstat(fd, &st) != nil || st.Uid != 0 || st.Mode&unix.S_IFMT != unix.S_IFREG || st.Mode&07777 != 0644 || st.Nlink != 1 || st.Size > 32 {
		return modeKeyring, errCredentialPolicy
	}
	data, err := io.ReadAll(io.LimitReader(f, 33))
	if err != nil || int64(len(data)) != st.Size {
		return modeKeyring, errCredentialPolicy
	}
	return parseCredentialMode(string(data))
}

func brokerCall(ctx context.Context, operation string, state agent.State, restore string) (credentialbroker.Response, error) {
	return credentialbroker.CallProvisioned(ctx, credentialbroker.Request{
		Operation: operation, Enrollment: state, Restore: restore,
	})
}

func brokerEnrollment(ctx context.Context) (agent.State, bool, error) {
	response, err := brokerCall(ctx, "get", agent.State{}, "")
	if err != nil {
		return agent.State{}, false, err
	}
	if response.Enrollment == (agent.State{}) {
		return agent.State{}, false, nil
	}
	if !response.Enrollment.Valid() {
		return agent.State{}, false, credentialbroker.ErrUnavailable
	}
	return response.Enrollment, true, nil
}

func loadLinuxEnrollmentContext(ctx context.Context) (agent.State, bool, error) {
	switch credentialMode {
	case modeBroker:
		return brokerEnrollment(ctx)
	case modeKeyring:
		return loadKeyringEnrollmentContext(ctx)
	default:
		return agent.State{}, false, errCredentialPolicy
	}
}

func saveLinuxEnrollment(state agent.State) error {
	switch credentialMode {
	case modeBroker:
		_, err := brokerCall(context.Background(), "import", state, "")
		return err
	case modeKeyring:
		return saveKeyringEnrollment(state)
	default:
		return errCredentialPolicy
	}
}

func clearLinuxEnrollment() error {
	switch credentialMode {
	case modeBroker:
		state, exists, err := brokerEnrollment(context.Background())
		if err != nil || !exists {
			return err
		}
		_, err = brokerCall(context.Background(), "clear", state, "")
		return err
	case modeKeyring:
		return clearKeyringEnrollment()
	default:
		return errCredentialPolicy
	}
}

func takeLinuxRestore(ctx context.Context, state agent.State) (string, error) {
	switch credentialMode {
	case modeBroker:
		response, err := brokerCall(ctx, "take-restore", state, "")
		return response.Restore, err
	case modeKeyring:
		return takeKeyringRestore(ctx, state)
	default:
		return "", errCredentialPolicy
	}
}

func saveLinuxRestore(ctx context.Context, state agent.State, token string) error {
	switch credentialMode {
	case modeBroker:
		_, err := brokerCall(ctx, "save-restore", state, token)
		return err
	case modeKeyring:
		return saveKeyringRestore(ctx, state, token)
	default:
		return errCredentialPolicy
	}
}

// Migration is explicit, runs under the existing exclusive agent lock,
// requires an administrator's migration marker, and does not switch modes.
// Enrollment remains available for rollback until explicit finalization.
func migrateLinuxCredentials(ctx context.Context) error {
	if credentialMode != modeMigration {
		return errCredentialPolicy
	}
	state, exists, err := loadKeyringEnrollmentContext(ctx)
	if err != nil {
		return err
	}
	if !exists {
		return errors.New("No legacy enrollment to migrate.")
	}
	current, present, err := brokerEnrollment(ctx)
	if err != nil {
		return err
	}
	if present && current != state {
		return errors.New("Broker enrollment conflicts with legacy enrollment.")
	}
	if _, err = brokerCall(ctx, "import", state, ""); err != nil {
		return err
	}
	current, present, err = brokerEnrollment(ctx)
	if err != nil || !present || current != state {
		return errors.New("Broker enrollment verification failed; legacy enrollment retained.")
	}
	token, err := takeKeyringRestore(ctx, state)
	if err != nil {
		return errors.New("Legacy screen permission transfer failed; enrollment retained.")
	}
	if token != "" {
		if _, err := brokerCall(ctx, "save-restore", state, token); err != nil {
			// A failed acknowledgement is ambiguous. Never reinsert a token
			// that may already have been saved to the broker.
			return errors.New("Screen permission transfer uncertain; do not switch provider until reconciled.")
		}
	}
	fmt.Println("Enrollment verified in broker. Legacy enrollment retained. Administrator must select broker mode.")
	return nil
}

// Explicitly called after a successful broker-backed connection, not on
// boot. No legacy enrollment is deleted unless the broker has the same one.
func finalizeLinuxCredentials(ctx context.Context) error {
	if credentialMode != modeBroker {
		return errCredentialPolicy
	}
	state, exists, err := brokerEnrollment(ctx)
	if err != nil || !exists {
		return errors.New("Broker enrollment unavailable; legacy enrollment retained.")
	}
	legacy, present, err := loadKeyringEnrollmentContext(ctx)
	if err != nil {
		return err
	}
	if !present {
		return nil
	}
	if state != legacy {
		return errors.New("Legacy enrollment differs; refusing deletion.")
	}
	if _, err := takeKeyringRestore(ctx, state); err != nil {
		return errors.New("Cannot clear legacy screen permission.")
	}
	if err := clearKeyringEnrollment(); err != nil {
		return err
	}
	fmt.Println("Legacy enrollment removed after broker verification.")
	return nil
}
