//go:build linux

package credentialvault

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func fixture(t *testing.T) (string, []byte, *Vault) {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	key := bytes.Repeat([]byte{7}, 32)
	v, err := Open(dir, 1000, key)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = v.Close() })
	return dir, key, v
}

func TestVaultLifecycle(t *testing.T) {
	dir, key, v := fixture(t)
	enrollment := []byte(`{"credential":"synthetic-secret"}`)
	other := []byte(`{"credential":"other"}`)
	if err := v.Import(enrollment); err != nil {
		t.Fatal(err)
	}
	if err := v.Import(enrollment); err != nil {
		t.Fatal(err)
	}
	if err := v.Import(other); !errors.Is(err, ErrConflict) {
		t.Fatal("identity overwritten", err)
	}
	if err := v.SaveRestore(enrollment, "synthetic-token"); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, fileName))
	if err != nil || bytes.Contains(data, enrollment) || bytes.Contains(data, []byte("synthetic-token")) {
		t.Fatal("plaintext or missing ciphertext", err)
	}
	if _, err := Open(dir, 1000, key); !errors.Is(err, ErrUnavailable) {
		t.Fatal("second writer allowed", err)
	}
	if err := v.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(dir, 1001, key); !errors.Is(err, ErrInvalid) {
		t.Fatal("wrong UID accepted", err)
	}
	if _, err := Open(dir, 1000, bytes.Repeat([]byte{8}, 32)); !errors.Is(err, ErrInvalid) {
		t.Fatal("wrong key accepted", err)
	}
	v, err = Open(dir, 1000, key)
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	got, err := v.Enrollment()
	if err != nil || !bytes.Equal(got, enrollment) {
		t.Fatal("enrollment lost", err)
	}
	if _, err := v.TakeRestore(other); !errors.Is(err, ErrConflict) {
		t.Fatal("wrong binding accepted", err)
	}
	var wg sync.WaitGroup
	results := make(chan string, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			token, err := v.TakeRestore(enrollment)
			if err != nil {
				t.Error(err)
			}
			results <- token
		}()
	}
	wg.Wait()
	close(results)
	count := 0
	for token := range results {
		if token == "synthetic-token" {
			count++
		} else if token != "" {
			t.Fatal("unexpected token")
		}
	}
	if count != 1 {
		t.Fatal("token not single use", count)
	}
	if err := v.SaveRestore(enrollment, "replacement"); err != nil {
		t.Fatal(err)
	}
	if err := v.Clear(enrollment); err != nil {
		t.Fatal(err)
	}
	if got, err := v.Enrollment(); err != nil || len(got) != 0 {
		t.Fatal("clear failed", err)
	}
	if err := v.Import(other); err != nil {
		t.Fatal(err)
	}
	if token, err := v.TakeRestore(other); err != nil || token != "" {
		t.Fatal("old token survived unpair", err)
	}
}

func TestVaultRejectsTampering(t *testing.T) {
	dir, key, v := fixture(t)
	if err := v.Import([]byte(`{"id":"test"}`)); err != nil {
		t.Fatal(err)
	}
	if err := v.Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, fileName)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	data[len(data)-1] ^= 1
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(dir, 1000, key); !errors.Is(err, ErrInvalid) {
		t.Fatal("tampered record accepted", err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/dev/null", path); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(dir, 1000, key); err == nil {
		t.Fatal("symlink accepted")
	}
}
