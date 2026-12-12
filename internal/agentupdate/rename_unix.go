//go:build !windows

package agentupdate

import (
	"errors"
	"os"
	"path/filepath"
)

func syncDirectory(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}

func durableRename(source, target string) error {
	if err := os.Rename(source, target); err != nil {
		return err
	}
	from, to := filepath.Dir(source), filepath.Dir(target)
	if from == to {
		return syncDirectory(to)
	}
	return errors.Join(syncDirectory(from), syncDirectory(to))
}
