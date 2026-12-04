// Package media defines the isolated view-only session and wire contract.
// The relay is isolated from production routes and never captures a display.
package media

import (
	"encoding/binary"
	"errors"
)

const (
	Version        = 1
	HeaderSize     = 20
	MaxWidth       = 1280
	MaxHeight      = 720
	MaxPayload     = 1 << 20
	MaxMessageSize = HeaderSize + MaxPayload
	MaxFPS         = 10
)

var ErrFrame = errors.New("invalid media frame")

// Header describes one complete JPEG. All integers are unsigned big endian.
// Version 1 has no defined flags; both reserved flag and unknown version fail closed.
type Header struct {
	Sequence uint64
	Width    uint16
	Height   uint16
	Length   uint32
}

func (h Header) valid() bool {
	return h.Sequence != 0 && h.Width > 0 && h.Width <= MaxWidth &&
		h.Height > 0 && h.Height <= MaxHeight && h.Length > 0 && h.Length <= MaxPayload
}

// MarshalHeader returns only the fixed header, not the JPEG.
func MarshalHeader(h Header) ([HeaderSize]byte, error) {
	var b [HeaderSize]byte
	if !h.valid() {
		return b, ErrFrame
	}
	b[0], b[1], b[2] = 'A', 'M', Version
	binary.BigEndian.PutUint64(b[4:12], h.Sequence)
	binary.BigEndian.PutUint16(b[12:14], h.Width)
	binary.BigEndian.PutUint16(b[14:16], h.Height)
	binary.BigEndian.PutUint32(b[16:20], h.Length)
	return b, nil
}

// ParseHeader validates metadata before a caller allocates a payload buffer.
// The transport must also bound its WebSocket read before reading the header.
func ParseHeader(b []byte) (Header, error) {
	if len(b) != HeaderSize || b[0] != 'A' || b[1] != 'M' || b[2] != Version || b[3] != 0 {
		return Header{}, ErrFrame
	}
	h := Header{
		Sequence: binary.BigEndian.Uint64(b[4:12]),
		Width:    binary.BigEndian.Uint16(b[12:14]),
		Height:   binary.BigEndian.Uint16(b[14:16]),
		Length:   binary.BigEndian.Uint32(b[16:20]),
	}
	if !h.valid() {
		return Header{}, ErrFrame
	}
	return h, nil
}

// ParseFrame returns a borrowed opaque payload without allocating or decoding.
// The receiver must validate actual JPEG geometry before decoding. Header
// validation alone does not establish JPEG validity or safe decoded dimensions.
func ParseFrame(b []byte) (Header, []byte, error) {
	if len(b) < HeaderSize || len(b) > MaxMessageSize {
		return Header{}, nil, ErrFrame
	}
	h, err := ParseHeader(b[:HeaderSize])
	if err != nil || int(h.Length) != len(b)-HeaderSize {
		return Header{}, nil, ErrFrame
	}
	return h, b[HeaderSize:], nil
}

// Sequence belongs to exactly one authenticated session/direction and one
// serialized reader. Gaps are allowed; zero, replay and wraparound are not.
type Sequence struct {
	last uint64
}

func (s *Sequence) Accept(n uint64) bool {
	if n <= s.last {
		return false
	}
	s.last = n
	return true
}
