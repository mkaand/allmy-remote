package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWindowsUpdateFixedTargets(t *testing.T) {
	root := t.TempDir()
	gui := filepath.Join(root, "allmy-remote.exe")
	cli := filepath.Join(root, "allmy-agent.exe")
	for _, path := range []string{gui, cli} {
		if err := os.WriteFile(path, []byte("fixture"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if targets, err := windowsUpdateTargets(gui); err != nil || targets["allmy-agent.exe"] != cli {
		t.Fatalf("fixed targets rejected: %v", err)
	}
	if _, err := windowsUpdateTargets(cli); err == nil {
		t.Fatal("unexpected GUI path accepted")
	}
	if err := os.Remove(cli); err != nil {
		t.Fatal(err)
	}
	if _, err := windowsUpdateTargets(gui); err == nil {
		t.Fatal("incomplete installation accepted")
	}
}

func TestWindowsUpdateRestartMode(t *testing.T) {
	for _, m := range []windowsRestartMode{{false, false}, {true, false}, {false, true}, {true, true}} {
		got, err := parseWindowsRestartMode(m.args())
		if err != nil || got != m {
			t.Fatalf("restart mode round trip: %v", err)
		}
	}
	if _, err := parseWindowsRestartMode([]string{"1", "true"}); err == nil {
		t.Fatal("invalid restart arguments accepted")
	}
}
