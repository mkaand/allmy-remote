//go:build linux || windows

package agentupdate

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"runtime"
)

// InstallNativeHelper is the first-install commit primitive for an already
// trusted, locally elevated installer. It independently authenticates the
// exact release identity and payload using the embedded release key. It
// accepts bytes, not requester-selected destination paths or commands.
// It never elevates, registers a service/task, enables remote access or
// replaces a different installed executable. The caller must supply its
// independently established expected release identity.
func InstallNativeHelper(raw, signature []byte, version, revision string, sequence uint64, payload io.Reader) error {
	key, err := TrustedKey()
	if err != nil {
		return err
	}
	v, err := VerifyHelperRelease(raw, signature, key, version, revision, sequence, runtime.GOOS+"/"+runtime.GOARCH)
	if err != nil {
		return err
	}
	data, err := readVerifiedHelper(v, payload)
	if err != nil {
		return err
	}
	return installNativeHelper(v, data)
}

func readVerifiedHelper(v VerifiedHelper, payload io.Reader) ([]byte, error) {
	if payload == nil || helperBinaryName(v.platform) == "" ||
		v.binary.Name != helperBinaryName(v.platform) || !validFile(v.binary.File, MaxBinary) {
		return nil, errors.New("invalid helper install payload")
	}
	data, err := io.ReadAll(io.LimitReader(payload, v.binary.Bytes+1))
	if err != nil || v.VerifyBinary(bytes.NewReader(data)) != nil {
		return nil, errors.New("helper install payload authentication failed")
	}
	return data, nil
}

func helperStageName() (string, error) {
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return "", err
	}
	return ".allmy-helper-new-" + hex.EncodeToString(nonce[:]), nil
}
