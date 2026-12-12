package agentupdate

import (
	"crypto/ed25519"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"path/filepath"
)

// TransferPrepared sends signed metadata followed by exact, fixed-order
// binary bytes. No path, executable argument or URL crosses the privilege
// boundary. The receiving installer must authenticate everything again.
func TransferPrepared(w io.Writer, prepared Prepared, key ed25519.PublicKey) error {
	c := prepared.Candidate
	m, err := VerifyManifest(c.rawManifest, c.signature, key)
	if err != nil {
		return err
	}
	if c.Platform != "linux/amd64" {
		return errors.New("unsupported privileged transfer platform")
	}
	p := m.Platforms[c.Platform]
	if err := VerifyStage(prepared.Stage.Dir, p, c.Platform); err != nil {
		return err
	}
	var header [12]byte
	binary.BigEndian.PutUint32(header[:4], uint32(len(c.rawManifest)))
	binary.BigEndian.PutUint64(header[4:], prepared.ServerSequence)
	for _, data := range [][]byte{header[:], c.rawManifest, c.signature} {
		n, err := w.Write(data)
		if err != nil || n != len(data) {
			return errors.New("update metadata transfer failed")
		}
	}
	for _, name := range expectedBinaries(c.Platform) {
		f, err := os.Open(filepath.Join(prepared.Stage.Dir, name))
		if err != nil {
			return err
		}
		n, err := io.CopyN(w, f, p.Binaries[name].Bytes)
		closeErr := f.Close()
		if err != nil || closeErr != nil || n != p.Binaries[name].Bytes {
			return errors.New("update binary transfer failed")
		}
	}
	return nil
}

// ReceivePrepared authenticates the manifest before creating staging files.
// The receiver supplies its own private root, trusted key and current version.
// The peer's server sequence is a compatibility hint, not a trust credential.
func ReceivePrepared(r io.Reader, root, current string, key ed25519.PublicKey) (prepared Prepared, err error) {
	const platform = "linux/amd64"
	if err := privateDirectory(root); err != nil {
		return Prepared{}, err
	}
	var header [12]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return Prepared{}, err
	}
	length := binary.BigEndian.Uint32(header[:4])
	sequence := binary.BigEndian.Uint64(header[4:])
	if length == 0 || length > MaxManifest {
		return Prepared{}, errors.New("invalid transfer manifest size")
	}
	raw := make([]byte, length)
	sig := make([]byte, ed25519.SignatureSize)
	if _, err := io.ReadFull(r, raw); err != nil {
		return Prepared{}, err
	}
	if _, err := io.ReadFull(r, sig); err != nil {
		return Prepared{}, err
	}
	m, err := VerifyManifest(raw, sig, key)
	if err != nil {
		return Prepared{}, err
	}
	p, err := m.Candidate(current, platform, sequence)
	if err != nil {
		return Prepared{}, err
	}
	dir, err := os.MkdirTemp(root, ".allmy-update-")
	if err != nil {
		return Prepared{}, err
	}
	defer func() {
		if err != nil {
			_ = os.RemoveAll(dir)
		}
	}()
	for _, name := range expectedBinaries(platform) {
		expected := p.Binaries[name]
		f, err := os.OpenFile(filepath.Join(dir, name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return Prepared{}, err
		}
		n, copyErr := io.CopyN(f, r, expected.Bytes)
		syncErr := f.Sync()
		closeErr := f.Close()
		if copyErr != nil || syncErr != nil || closeErr != nil || n != expected.Bytes {
			return Prepared{}, errors.New("incomplete transferred binary")
		}
	}
	var tail [1]byte
	if n, err := io.ReadFull(r, tail[:]); n != 0 || err != io.EOF {
		return Prepared{}, errors.New("unexpected transfer suffix")
	}
	if err := VerifyStage(dir, p, platform); err != nil {
		return Prepared{}, err
	}
	return Prepared{
		Candidate: Candidate{
			Tag: tagPrefix + m.Version, Manifest: m, Package: p, Platform: platform,
			rawManifest: raw, signature: sig,
		},
		Stage: Stage{Dir: dir}, ServerSequence: sequence,
	}, nil
}

// InstalledDigests returns a copy of the authenticated new binary hashes
// after platform-specific installation bookkeeping has verified the files.
func (p *Pending) InstalledDigests(targets map[string]string) (map[string]string, error) {
	if err := p.VerifyInstalled(targets); err != nil {
		return nil, err
	}
	out := make(map[string]string, len(p.pkg.Binaries))
	for name, file := range p.pkg.Binaries {
		out[name] = file.SHA256
	}
	return out, nil
}
