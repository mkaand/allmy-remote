package agentupdate

import (
	"archive/zip"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// Stage holds only the new verified binaries. It contains no backup or old
// executable. Its directory must stay private to the installing principal.
type Stage struct {
	Dir string
}

// Prepare stages a bounded authenticated download in a newly created directory
// under a caller-controlled private root. A privileged installer must choose
// its own root and independently authenticate the release candidate.
func (s Source) Prepare(ctx context.Context, root string, candidate Candidate) (stage Stage, err error) {
	if !filepath.IsAbs(root) {
		return Stage{}, errors.New("absolute private staging root required")
	}
	if ctx.Err() != nil {
		return Stage{}, ctx.Err()
	}
	dir, err := os.MkdirTemp(root, ".allmy-update-")
	if err != nil {
		return Stage{}, err
	}
	defer func() {
		if err != nil {
			_ = os.RemoveAll(dir)
		}
	}()
	archivePath := filepath.Join(dir, "package.zip")
	f, err := os.OpenFile(archivePath, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err != nil {
		return Stage{}, err
	}
	defer f.Close()
	if err := s.Download(ctx, candidate, f); err != nil {
		return Stage{}, err
	}
	if err := f.Sync(); err != nil {
		return Stage{}, err
	}
	if err := stageArchive(ctx, f, candidate, dir); err != nil {
		return Stage{}, err
	}
	if err := f.Close(); err != nil {
		return Stage{}, err
	}
	if err := os.Remove(archivePath); err != nil {
		return Stage{}, err
	}
	if err := VerifyStage(dir, candidate.Package, candidate.Platform); err != nil {
		return Stage{}, err
	}
	if err := ctx.Err(); err != nil {
		return Stage{}, err
	}
	return Stage{Dir: dir}, nil
}

func stageArchive(ctx context.Context, archive io.ReaderAt, candidate Candidate, dir string) error {
	p := candidate.Package
	if err := VerifyPackage(archive, p.Bytes, p, candidate.Platform); err != nil {
		return err
	}
	z, err := zip.NewReader(archive, p.Bytes)
	if err != nil {
		return err
	}
	for _, member := range z.File {
		if err := ctx.Err(); err != nil {
			return err
		}
		r, err := member.Open()
		if err != nil {
			return err
		}
		dst, err := os.OpenFile(filepath.Join(dir, member.Name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			r.Close()
			return err
		}
		expected := p.Binaries[member.Name]
		n, copyErr := io.Copy(dst, io.LimitReader(r, expected.Bytes+1))
		readCloseErr := r.Close()
		syncErr := dst.Sync()
		closeErr := dst.Close()
		if copyErr != nil || readCloseErr != nil || syncErr != nil || closeErr != nil || n != expected.Bytes {
			return errors.New("staged binary write failed")
		}
	}
	return nil
}

// VerifyStage checks exact membership and on-disk bytes again before the caller
// enters the installation commit boundary. No unverified member is executed.
func VerifyStage(dir string, p Package, platform string) error {
	names := expectedBinaries(platform)
	if len(names) == 0 || p.Asset != expectedAsset(platform) || len(p.Binaries) != len(names) {
		return errors.New("invalid stage identity")
	}
	for _, name := range names {
		if !validFile(p.Binaries[name], MaxBinary) {
			return errors.New("invalid stage descriptor")
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	if len(entries) != len(names) {
		return errors.New("unexpected staged file count")
	}
	for _, entry := range entries {
		expected, ok := p.Binaries[entry.Name()]
		if !ok {
			return errors.New("unexpected staged member")
		}
		path := filepath.Join(dir, entry.Name())
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() || info.Size() != expected.Bytes {
			return errors.New("unsafe staged member")
		}
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		err = verifyReader(f, expected, MaxBinary)
		closeErr := f.Close()
		if err != nil || closeErr != nil {
			return errors.New("staged file verification failed")
		}
	}
	return nil
}

// Discard removes only a prepared staging directory within the private root.
// A committed pending transaction is never discarded here.
func (s Stage) Discard(root string) error {
	if err := privateDirectory(root); err != nil {
		return err
	}
	if filepath.Dir(s.Dir) != root || !strings.HasPrefix(filepath.Base(s.Dir), ".allmy-update-") {
		return errors.New("invalid stage cleanup path")
	}
	if _, err := os.Lstat(s.Dir); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err := privateDirectory(s.Dir); err != nil {
		return err
	}
	return os.RemoveAll(s.Dir)
}
