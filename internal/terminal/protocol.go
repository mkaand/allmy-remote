// Package terminal defines the isolated authenticated terminal wire protocol.
// It does not authorize, start, or expose a shell.
package terminal

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"errors"
)

const (
	Protocol      = "allmy.terminal.v1"
	SecretSize    = 16
	ProofSize     = 32
	HeaderSize    = 16
	TagSize       = 16
	MaxData       = 16 * 1024
	MaxPacketSize = HeaderSize + MaxData + TagSize
	MaxColumns    = 500
	MaxRows       = 250
)

type Direction byte

const (
	BrowserToAgent Direction = 1
	AgentToBrowser Direction = 2
)

type Kind byte

const (
	Ready  Kind = 1
	Input  Kind = 2
	Resize Kind = 3
	Output Kind = 4
	Exit   Kind = 5
)

var ErrProtocol = errors.New("invalid terminal protocol message")

type Header struct {
	Direction Direction
	Kind      Kind
	Sequence  uint64
	Length    uint32
}

func (h Header) valid() bool {
	if h.Sequence == 0 || h.Length > MaxData {
		return false
	}
	switch h.Direction {
	case BrowserToAgent:
		return h.Kind == Ready && h.Length == ProofSize ||
			h.Kind == Input && h.Length > 0 ||
			h.Kind == Resize && h.Length == 4
	case AgentToBrowser:
		return h.Kind == Ready && h.Length == ProofSize ||
			h.Kind == Output && h.Length > 0 ||
			h.Kind == Exit && h.Length == 4
	default:
		return false
	}
}

func marshalHeader(h Header) ([HeaderSize]byte, error) {
	var b [HeaderSize]byte
	if !h.valid() {
		return b, ErrProtocol
	}
	b[0], b[1], b[2], b[3] = 'T', 1, byte(h.Direction), byte(h.Kind)
	binary.BigEndian.PutUint64(b[4:12], h.Sequence)
	binary.BigEndian.PutUint32(b[12:16], h.Length)
	return b, nil
}

// ParsePacket validates bounded visible metadata. The relay cannot use this
// alone as proof of authenticity; only the endpoint may decrypt and act.
func ParsePacket(packet []byte) (Header, error) {
	if len(packet) < HeaderSize+TagSize || len(packet) > MaxPacketSize ||
		packet[0] != 'T' || packet[1] != 1 {
		return Header{}, ErrProtocol
	}
	h := Header{
		Direction: Direction(packet[2]),
		Kind:      Kind(packet[3]),
		Sequence:  binary.BigEndian.Uint64(packet[4:12]),
		Length:    binary.BigEndian.Uint32(packet[12:16]),
	}
	if !h.valid() || len(packet) != HeaderSize+int(h.Length)+TagSize {
		return Header{}, ErrProtocol
	}
	return h, nil
}

func EncodeResize(columns, rows uint16) ([4]byte, error) {
	var b [4]byte
	if columns == 0 || columns > MaxColumns || rows == 0 || rows > MaxRows {
		return b, ErrProtocol
	}
	binary.BigEndian.PutUint16(b[:2], columns)
	binary.BigEndian.PutUint16(b[2:], rows)
	return b, nil
}

func DecodeResize(b []byte) (columns, rows uint16, err error) {
	if len(b) != 4 {
		return 0, 0, ErrProtocol
	}
	columns, rows = binary.BigEndian.Uint16(b[:2]), binary.BigEndian.Uint16(b[2:])
	if _, err = EncodeResize(columns, rows); err != nil {
		return 0, 0, err
	}
	return columns, rows, nil
}

func directionLabel(direction Direction) string {
	switch direction {
	case BrowserToAgent:
		return "browser-to-agent"
	case AgentToBrowser:
		return "agent-to-browser"
	default:
		return ""
	}
}

// Stream is one serialized, single-direction, single-use cryptographic
// context. A distinct key is derived for each direction and purpose. Never
// recreate a stream with the same session ID and secret, or share an instance
// between Seal and Open. Any transport or protocol error is terminal.
type Stream struct {
	aead      cipher.AEAD
	proof     [ProofSize]byte
	direction Direction
	sequence  uint64
	sealing   bool
	finished  bool
}

func NewStream(secret []byte, session string, direction Direction, sealing bool) (*Stream, error) {
	return NewModeStream(secret, session, direction, sealing, ModeStandard)
}

// NewModeStream separates elevated and standard cryptographic contexts,
// including Ready proofs, even if the same test secret and session are used.
// It is not an authorization mechanism; a privileged endpoint must obtain
// its secret independently from the ordinary agent.
func NewModeStream(secret []byte, session string, direction Direction, sealing bool, mode Mode) (*Stream, error) {
	prefix := Protocol
	switch mode {
	case ModeStandard:
	case ModeElevated:
		prefix += "/elevated"
	default:
		return nil, ErrProtocol
	}
	id, err := base64.RawURLEncoding.Strict().DecodeString(session)
	label := directionLabel(direction)
	if len(secret) != SecretSize || err != nil || len(id) != 32 ||
		base64.RawURLEncoding.EncodeToString(id) != session || label == "" {
		return nil, ErrProtocol
	}
	key, err := hkdf.Key(sha256.New, secret, []byte(session), prefix+"/"+label+"/aes-256-gcm", 32)
	if err != nil {
		return nil, ErrProtocol
	}
	defer clear(key)
	proofKey, err := hkdf.Key(sha256.New, secret, []byte(session), prefix+"/"+label+"/ready/hmac-sha256", 32)
	if err != nil {
		return nil, ErrProtocol
	}
	defer clear(proofKey)
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, ErrProtocol
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, ErrProtocol
	}
	mac := hmac.New(sha256.New, proofKey)
	mac.Write([]byte(prefix + "/" + label + "/ready/" + session))
	s := &Stream{aead: aead, direction: direction, sealing: sealing}
	copy(s.proof[:], mac.Sum(nil))
	return s, nil
}

func (s *Stream) Close() {
	if s != nil {
		clear(s.proof[:])
		s.aead = nil
		s.finished = true
	}
}

func nonce(sequence uint64) [12]byte {
	var b [12]byte
	binary.BigEndian.PutUint64(b[4:], sequence)
	return b
}

func (s *Stream) validPayload(kind Kind, payload []byte) bool {
	if (s.sequence == 0) != (kind == Ready) {
		return false
	}
	switch kind {
	case Ready:
		return subtle.ConstantTimeCompare(s.proof[:], payload) == 1
	case Resize:
		_, _, err := DecodeResize(payload)
		return err == nil
	default:
		return true
	}
}

// SealReady is the only public way to emit the directional key-confirmation
// proof. The shell may start only after the browser's proof is authenticated,
// the local authorization gate passes, and both attachment roles are bound.
func (s *Stream) SealReady() ([]byte, error) {
	if s == nil {
		return nil, ErrProtocol
	}
	return s.Seal(Ready, s.proof[:])
}

func (s *Stream) Seal(kind Kind, payload []byte) ([]byte, error) {
	if s == nil || s.aead == nil || !s.sealing || s.finished ||
		s.sequence == ^uint64(0) || len(payload) > MaxData ||
		!s.validPayload(kind, payload) {
		return nil, ErrProtocol
	}
	h := Header{Direction: s.direction, Kind: kind, Sequence: s.sequence + 1, Length: uint32(len(payload))}
	raw, err := marshalHeader(h)
	if err != nil {
		return nil, err
	}
	n := nonce(h.Sequence)
	s.sequence = h.Sequence
	s.finished = kind == Exit
	return s.aead.Seal(raw[:], n[:], payload, raw[:]), nil
}

// Open authenticates header and content before exposing bytes. Strict
// consecutive sequence numbers reject loss, replay and reordering. The caller
// must close both streams and the whole terminal on any returned error.
func (s *Stream) Open(packet []byte) (Kind, []byte, error) {
	if s == nil || s.aead == nil || s.sealing || s.finished || s.sequence == ^uint64(0) {
		return 0, nil, ErrProtocol
	}
	h, err := ParsePacket(packet)
	if err != nil || h.Direction != s.direction || h.Sequence != s.sequence+1 {
		return 0, nil, ErrProtocol
	}
	n := nonce(h.Sequence)
	plain, err := s.aead.Open(nil, n[:], packet[HeaderSize:], packet[:HeaderSize])
	if err != nil || !s.validPayload(h.Kind, plain) {
		clear(plain)
		return 0, nil, ErrProtocol
	}
	s.sequence = h.Sequence
	s.finished = h.Kind == Exit
	if h.Kind == Ready {
		clear(plain)
		return Ready, nil, nil
	}
	return h.Kind, plain, nil
}
