package agentupdate

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCleanAbandonedPreservesPendingAndOtherFiles(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{".allmy-update-123", ".allmy-transaction-456", "completed", "pending", "unrelated", ".allmy-update-custom"} {
		dir := filepath.Join(root, name)
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "fixture"), []byte("test"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := CleanAbandoned(root); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{".allmy-update-123", ".allmy-transaction-456", "completed"} {
		if _, err := os.Lstat(filepath.Join(root, name)); !os.IsNotExist(err) {
			t.Fatalf("abandoned staging retained: %s", name)
		}
	}
	for _, name := range []string{"pending", "unrelated", ".allmy-update-custom"} {
		if _, err := os.Stat(filepath.Join(root, name, "fixture")); err != nil {
			t.Fatalf("unexpected removal: %s", name)
		}
	}
}
