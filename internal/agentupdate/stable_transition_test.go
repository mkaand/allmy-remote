package agentupdate

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestReviewedWindowsTransition(t *testing.T) {
	for _, mode := range []string{"success", "interrupt", "unknown", "bad-source", "unknown-sibling"} {
		t.Run(mode, func(t *testing.T) {
			src, dst := t.TempDir(), t.TempDir()
			old, next := map[string]string{}, map[string]string{}
			for _, name := range []string{"allmy-agent.exe", "allmy-remote.exe"} {
				for _, item := range []struct {
					dir, prefix string
					hashes      map[string]string
				}{{dst, "old-", old}, {src, "new-", next}} {
					path := filepath.Join(item.dir, name)
					if err := os.WriteFile(path, []byte(item.prefix+name), 0600); err != nil {
						t.Fatal(err)
					}
					hash, err := reviewedBinaryHash(path)
					if err != nil {
						t.Fatal(err)
					}
					item.hashes[name] = hash
				}
			}
			switch mode {
			case "unknown":
				if err := os.WriteFile(filepath.Join(dst, "allmy-remote.exe"), []byte("unknown"), 0600); err != nil {
					t.Fatal(err)
				}
			case "bad-source":
				if err := os.WriteFile(filepath.Join(src, "allmy-remote.exe"), []byte("unknown"), 0600); err != nil {
					t.Fatal(err)
				}
			case "unknown-sibling":
				if err := os.WriteFile(replacementPath(filepath.Join(dst, "allmy-remote.exe")), []byte("unknown"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			count := 0
			err := reviewedWindowsTransition(src, dst, old, next, func(from, to string) error {
				count++
				if mode == "interrupt" && count == 2 {
					return errors.New("interrupted")
				}
				return durableRename(from, to)
			})
			if mode != "success" && err == nil {
				t.Fatal("invalid transition accepted")
			}
			if mode != "success" && mode != "interrupt" {
				if count != 0 {
					t.Fatal("preflight failure changed installed files")
				}
				return
			}
			if mode == "interrupt" {
				if err := ReviewedWindowsTransition(src, dst, old, next); err != nil {
					t.Fatal(err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
			for name, want := range next {
				if got, err := reviewedBinaryHash(filepath.Join(dst, name)); err != nil || got != want {
					t.Fatal("wrong installed content")
				}
			}
			if err := ReviewedWindowsTransition(src, dst, old, next); err != nil {
				t.Fatal("same reviewed transition did not verify idempotently")
			}
			entries, err := os.ReadDir(dst)
			if err != nil || len(entries) != 2 {
				t.Fatal("unexpected replacement or backup files")
			}
		})
	}
}
