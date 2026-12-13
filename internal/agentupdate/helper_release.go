package agentupdate

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"io"
	"strings"
)

const HelperReleasePurpose = "allmy.remote.terminal-helper.v1"

type HelperBinary struct {
	Name string `json:"name"`
	File
}

type HelperManifest struct {
	Schema         int                     `json:"schema"`
	Purpose        string                  `json:"purpose"`
	Version        string                  `json:"version"`
	Revision       string                  `json:"revision"`
	ServerSequence uint64                  `json:"server_sequence"`
	Binaries       map[string]HelperBinary `json:"binaries"`
}

// VerifiedHelper is only constructed from the independently authenticated
// helper manifest. It is not an ordinary-agent update candidate.
type VerifiedHelper struct {
	binary   HelperBinary
	platform string
}

func helperBinaryName(platform string) string {
	switch platform {
	case "linux/amd64":
		return "allmy-terminal-helper"
	case "windows/amd64":
		return "allmy-terminal-helper.exe"
	default:
		return ""
	}
}

// VerifyHelperRelease requires the exact independently verified release
// identity supplied by the privileged installer, never an identity chosen by
// an ordinary requester. The installer must separately enforce monotonic
// upgrade eligibility and protected destination/activation policy.
func VerifyHelperRelease(raw, signature []byte, key ed25519.PublicKey, version, revision string, sequence uint64, platform string) (VerifiedHelper, error) {
	var m HelperManifest
	if len(raw) == 0 || len(raw) > MaxManifest || len(key) != ed25519.PublicKeySize ||
		len(signature) != ed25519.SignatureSize || !ed25519.Verify(key, raw, signature) {
		return VerifiedHelper{}, errors.New("helper manifest authentication failed")
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(&m) != nil || d.Decode(new(any)) != io.EOF {
		return VerifiedHelper{}, errors.New("invalid helper manifest")
	}
	v, err := ParseVersion(m.Version)
	if err != nil || v.Patch == 0 || !strings.HasPrefix(m.Version, "v") ||
		m.Schema != 1 || m.Purpose != HelperReleasePurpose ||
		m.Version != version || m.Revision != revision || !revisionPattern.MatchString(m.Revision) ||
		m.ServerSequence == 0 || m.ServerSequence != sequence || len(m.Binaries) != 2 {
		return VerifiedHelper{}, errors.New("helper release identity mismatch")
	}
	for _, p := range []string{"linux/amd64", "windows/amd64"} {
		binary, ok := m.Binaries[p]
		if !ok || binary.Name != helperBinaryName(p) || !validFile(binary.File, MaxBinary) {
			return VerifiedHelper{}, errors.New("invalid helper binary descriptor")
		}
	}
	if helperBinaryName(platform) == "" {
		return VerifiedHelper{}, errors.New("unsupported helper platform")
	}
	return VerifiedHelper{binary: m.Binaries[platform], platform: platform}, nil
}

// VerifyBinary checks the exact bounded bytes. No file is installed or
// executed by this method. The caller must hold the protected open file
// or independently reverify it at its final installation boundary.
func (v VerifiedHelper) VerifyBinary(r io.Reader) error {
	if r == nil || v.platform == "" || v.binary.Name != helperBinaryName(v.platform) {
		return errors.New("unverified helper identity")
	}
	return verifyReader(r, v.binary.File, MaxBinary)
}
