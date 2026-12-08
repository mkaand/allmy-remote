package media

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"errors"
)

const (
	SecureProtocol       = "allmy.media.v2"
	SecureVersion        = 2
	SecretSize           = 16
	ProofSize            = 32
	TagSize              = 16
	SecureMaxMessageSize = MaxMessageSize + TagSize
)

var ErrCrypto = errors.New("encrypted media authentication failed")

// A fresh independently generated 128-bit secret per local approval. The
// operator transfers its code outside the relay; never use a server ticket,
// password, or short numeric PIN as key material.
func NewMediaSecret() ([SecretSize]byte, error) {
	var secret [SecretSize]byte
	_, err := rand.Read(secret[:])
	return secret, err
}

func MediaCode(secret [SecretSize]byte) string {
	return base64.RawURLEncoding.EncodeToString(secret[:])
}

// SecureSession is owned by one serialized endpoint, never the relay.
// One session/direction per instance. Close drops cryptographic state and
// clears accessible proof bytes; runtime and AES schedule erasure is not guaranteed.
type SecureSession struct {
	aead     cipher.AEAD
	proof    [ProofSize]byte
	sequence Sequence
}

func NewSecureSession(secret []byte, session string) (*SecureSession, error) {
	id, err := base64.RawURLEncoding.Strict().DecodeString(session)
	if len(secret) != SecretSize || err != nil || len(id) != 32 || base64.RawURLEncoding.EncodeToString(id) != session {
		return nil, ErrCrypto
	}
	key, err := hkdf.Key(sha256.New, secret, []byte(session), "allmy.media.v2/frame/aes-256-gcm", 32)
	if err != nil {
		return nil, ErrCrypto
	}
	defer clear(key)
	proofKey, err := hkdf.Key(sha256.New, secret, []byte(session), "allmy.media.v2/viewer/hmac-sha256", 32)
	if err != nil {
		return nil, ErrCrypto
	}
	defer clear(proofKey)
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, ErrCrypto
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, ErrCrypto
	}
	mac := hmac.New(sha256.New, proofKey)
	mac.Write([]byte("allmy.media.v2/viewer-ready/" + session))
	s := &SecureSession{aead: aead}
	copy(s.proof[:], mac.Sum(nil))
	return s, nil
}

func (s *SecureSession) ViewerProof() [ProofSize]byte {
	return s.proof
}

func (s *SecureSession) VerifyViewer(proof []byte) bool {
	return s != nil && s.aead != nil && len(proof) == ProofSize &&
		subtle.ConstantTimeCompare(s.proof[:], proof) == 1
}

func (s *SecureSession) Close() {
	if s != nil {
		clear(s.proof[:])
		s.aead = nil
	}
}

// Outer metadata is visible to the relay but authenticated as GCM AAD.
// Length describes plaintext; ciphertext adds exactly a 16-byte tag.
func ParseSecureHeader(b []byte) (Header, error) {
	if len(b) != HeaderSize || b[2] != SecureVersion {
		return Header{}, ErrFrame
	}
	var v1 [HeaderSize]byte
	copy(v1[:], b)
	v1[2] = Version
	return ParseHeader(v1[:])
}

func ParseSecureFrame(b []byte) (Header, []byte, error) {
	if len(b) < HeaderSize+TagSize || len(b) > SecureMaxMessageSize {
		return Header{}, nil, ErrFrame
	}
	h, err := ParseSecureHeader(b[:HeaderSize])
	if err != nil || int(h.Length)+TagSize != len(b)-HeaderSize {
		return Header{}, nil, ErrFrame
	}
	return h, b[HeaderSize:], nil
}

func frameNonce(sequence uint64) [12]byte {
	var nonce [12]byte
	binary.BigEndian.PutUint64(nonce[4:], sequence)
	return nonce
}

// Seal consumes a strictly increasing nonzero sequence even if a later
// transport write fails. The caller must never resume a session with a new
// instance of the same key. In-place encryption is not required.
func (s *SecureSession) Seal(dst []byte, h Header, jpeg []byte) ([]byte, error) {
	if s == nil || s.aead == nil || len(jpeg) != int(h.Length) {
		return nil, ErrCrypto
	}
	header, err := MarshalHeader(h)
	if err != nil || !s.sequence.Accept(h.Sequence) {
		return nil, ErrCrypto
	}
	header[2] = SecureVersion
	nonce := frameNonce(h.Sequence)
	out := append(dst[:0], header[:]...)
	return s.aead.Seal(out, nonce[:], jpeg, header[:]), nil
}

// Open authenticates before exposing any JPEG bytes; reject replay, version
// downgrade, cross-session keys, malformed lengths and tampering.
func (s *SecureSession) Open(dst, packet []byte) (Header, []byte, error) {
	if s == nil || s.aead == nil {
		return Header{}, nil, ErrCrypto
	}
	h, payload, err := ParseSecureFrame(packet)
	if err != nil || h.Sequence <= s.sequence.last {
		return Header{}, nil, ErrCrypto
	}
	nonce := frameNonce(h.Sequence)
	plain, err := s.aead.Open(dst[:0], nonce[:], payload, packet[:HeaderSize])
	if err != nil {
		return Header{}, nil, ErrCrypto
	}
	s.sequence.Accept(h.Sequence)
	return h, plain, nil
}
