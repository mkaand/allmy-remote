//go:build linux

// Package credentialvault implements the private, encrypted storage layer of
// a future local credential broker. It does not provision or access a TPM.
package credentialvault

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"unicode/utf8"
)

const (
	fileName      = "vault.v1"
	magic         = "AMV1"
	maxEnrollment = 16384
	maxRestore    = 4096
	maxEnvelope   = 65536
)

var (
	ErrUnavailable = errors.New("credential vault unavailable")
	ErrInvalid     = errors.New("invalid credential vault state")
	ErrConflict    = errors.New("credential vault enrollment mismatch")
)

type record struct {
	Enrollment []byte `json:"enrollment"`
	Restore    string `json:"restore"`
}

func validRecord(r record) bool {
	return len(r.Enrollment) <= maxEnrollment &&
		(len(r.Enrollment) == 0 && r.Restore == "" || json.Valid(r.Enrollment)) &&
		len(r.Restore) <= maxRestore && utf8.ValidString(r.Restore) && !strings.ContainsRune(r.Restore, 0)
}

// Vault holds an exclusive lock on a pre-provisioned private directory. The
// broker must validate enrollment semantics and authenticate its peer before
// calling these methods. UID binds the encrypted record to the provisioned
// desktop user, not the service UID that owns the directory.
type Vault struct {
	mu     sync.Mutex
	dir    *os.File
	aead   cipher.AEAD
	aad    []byte
	broken bool
}

func Open(directory string, uid uint32, key []byte) (*Vault, error) {
	if uid == 0 || !filepath.IsAbs(directory) || len(key) != 32 || bytes.Equal(key, make([]byte, 32)) {
		return nil, ErrInvalid
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, ErrInvalid
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, ErrInvalid
	}
	fd, err := syscall.Open(directory, syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, ErrUnavailable
	}
	var st syscall.Stat_t
	if syscall.Fstat(fd, &st) != nil || st.Uid != uint32(os.Geteuid()) || st.Mode&07777 != 0700 || syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		_ = syscall.Close(fd)
		return nil, ErrUnavailable
	}
	v := &Vault{dir: os.NewFile(uintptr(fd), directory), aead: aead, aad: binary.BigEndian.AppendUint32([]byte("allmy-remote:credential-vault:"+magic), uid)}
	if r, err := v.read(); err != nil {
		_ = v.Close()
		return nil, err
	} else {
		clear(r.Enrollment)
	}
	return v, nil
}

func (v *Vault) Close() error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.dir == nil {
		return nil
	}
	err := v.dir.Close()
	v.dir = nil
	v.aead = nil
	return err
}

func (v *Vault) read() (record, error) {
	var r record
	if v.dir == nil || v.broken {
		return r, ErrUnavailable
	}
	fd, err := syscall.Openat(int(v.dir.Fd()), fileName, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC|syscall.O_NONBLOCK, 0)
	if errors.Is(err, syscall.ENOENT) {
		return r, nil
	}
	if err != nil {
		return r, ErrUnavailable
	}
	f := os.NewFile(uintptr(fd), fileName)
	defer f.Close()
	var st syscall.Stat_t
	min := len(magic) + v.aead.NonceSize() + v.aead.Overhead()
	if syscall.Fstat(fd, &st) != nil || st.Uid != uint32(os.Geteuid()) || st.Mode&syscall.S_IFMT != syscall.S_IFREG || st.Mode&07777 != 0600 || st.Nlink != 1 || st.Size < int64(min) || st.Size > maxEnvelope {
		return r, ErrInvalid
	}
	data, err := io.ReadAll(io.LimitReader(f, maxEnvelope+1))
	if err != nil || int64(len(data)) != st.Size || len(data) < min || string(data[:len(magic)]) != magic {
		return r, ErrInvalid
	}
	n := len(magic) + v.aead.NonceSize()
	plain, err := v.aead.Open(nil, data[len(magic):n], data[n:], v.aad)
	if err != nil {
		return r, ErrInvalid
	}
	defer clear(plain)
	if json.Unmarshal(plain, &r) != nil || !validRecord(r) {
		clear(r.Enrollment)
		return record{}, ErrInvalid
	}
	return r, nil
}

func (v *Vault) write(r record) error {
	if v.dir == nil || v.broken {
		return ErrUnavailable
	}
	if !validRecord(r) {
		return ErrInvalid
	}
	plain, err := json.Marshal(r)
	if err != nil {
		return ErrInvalid
	}
	defer clear(plain)
	nonce := make([]byte, v.aead.NonceSize())
	if _, err = rand.Read(nonce); err != nil {
		return ErrUnavailable
	}
	data := append([]byte(magic), nonce...)
	data = v.aead.Seal(data, nonce, plain, v.aad)
	if len(data) > maxEnvelope {
		return ErrInvalid
	}
	var random [16]byte
	if _, err = rand.Read(random[:]); err != nil {
		return ErrUnavailable
	}
	tmp := ".vault-" + hex.EncodeToString(random[:])
	dirfd := int(v.dir.Fd())
	fd, err := syscall.Openat(dirfd, tmp, syscall.O_WRONLY|syscall.O_CREAT|syscall.O_EXCL|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0600)
	if err != nil {
		return ErrUnavailable
	}
	defer syscall.Unlinkat(dirfd, tmp)
	f := os.NewFile(uintptr(fd), tmp)
	_, writeErr := f.Write(data)
	syncErr := f.Sync()
	closeErr := f.Close()
	if writeErr != nil || syncErr != nil || closeErr != nil {
		return ErrUnavailable
	}
	if syscall.Renameat(dirfd, tmp, dirfd, fileName) != nil {
		return ErrUnavailable
	}
	if v.dir.Sync() != nil {
		// A rename whose durability is uncertain must not acknowledge a
		// consumed token or continue to serve potentially ambiguous state.
		v.broken = true
		return ErrUnavailable
	}
	return nil
}

func (v *Vault) Enrollment() ([]byte, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	r, err := v.read()
	return r.Enrollment, err
}

// Import is idempotent for the identical canonical enrollment and never
// silently overwrites a different device identity.
func (v *Vault) Import(enrollment []byte) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if len(enrollment) == 0 || !validRecord(record{Enrollment: enrollment}) {
		return ErrInvalid
	}
	r, err := v.read()
	if err != nil {
		return err
	}
	defer clear(r.Enrollment)
	if len(r.Enrollment) != 0 {
		if bytes.Equal(r.Enrollment, enrollment) {
			return nil
		}
		return ErrConflict
	}
	return v.write(record{Enrollment: enrollment})
}

func (v *Vault) SaveRestore(enrollment []byte, token string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	r, err := v.read()
	if err != nil {
		return err
	}
	defer clear(r.Enrollment)
	if len(enrollment) == 0 || !bytes.Equal(r.Enrollment, enrollment) {
		return ErrConflict
	}
	if token == "" {
		return ErrInvalid
	}
	r.Restore = token
	return v.write(r)
}

// TakeRestore returns a token only after its removal is durable.
func (v *Vault) TakeRestore(enrollment []byte) (string, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	r, err := v.read()
	if err != nil {
		return "", err
	}
	defer clear(r.Enrollment)
	if len(enrollment) == 0 || !bytes.Equal(r.Enrollment, enrollment) {
		return "", ErrConflict
	}
	if r.Restore == "" {
		return "", nil
	}
	token := r.Restore
	r.Restore = ""
	if err := v.write(r); err != nil {
		return "", err
	}
	return token, nil
}

// Clear persists an empty record rather than deleting the encrypted file.
func (v *Vault) Clear(enrollment []byte) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	r, err := v.read()
	if err != nil {
		return err
	}
	defer clear(r.Enrollment)
	if len(enrollment) == 0 || !bytes.Equal(r.Enrollment, enrollment) {
		return ErrConflict
	}
	return v.write(record{})
}
