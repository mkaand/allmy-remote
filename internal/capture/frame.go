// Package capture contains the local-only Windows desktop capture prototype.
// It is not connected to the agent, server, or any network transport.
package capture

import (
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"time"
)

const (
	maxWidth     = 3840
	maxHeight    = 2160
	framePeriod  = 100 * time.Millisecond
	maxRowStride = 64 * 1024
)

var (
	ErrUnsupported = errors.New("unsupported capture output or texture")
	ErrProtected   = errors.New("protected desktop content")
)

// Frame is a tightly packed native-resolution BGRA desktop image. Pixels are
// borrowed only for the duration of the synchronous consumer call; do not retain
// or mutate them. No cursor overlay or orientation conversion is performed.
type Frame struct {
	Width, Height  int
	Pixels         []byte
	PointerVisible bool
}

// Fingerprint identifies an exact borrowed frame, including its geometry.
// Retain only the digest within the current authorized sender session, not
// a second full-resolution pixel buffer. Never log or persist this digest.
func (f Frame) Fingerprint() ([32]byte, error) {
	var digest [32]byte
	n, err := frameSize(f.Width, f.Height)
	if err != nil || len(f.Pixels) != n {
		return digest, ErrUnsupported
	}
	var geometry [8]byte
	binary.BigEndian.PutUint32(geometry[:4], uint32(f.Width))
	binary.BigEndian.PutUint32(geometry[4:], uint32(f.Height))
	h := sha256.New()
	_, _ = h.Write(geometry[:])
	_, _ = h.Write(f.Pixels)
	h.Sum(digest[:0])
	return digest, nil
}

func frameSize(width, height int) (int, error) {
	if width <= 0 || width > maxWidth || height <= 0 || height > maxHeight {
		return 0, ErrUnsupported
	}
	return width * height * 4, nil
}

// mappedSize validates dimensions and the pitch before accessing native memory.
// Include only the bytes actually read from the last row.
func mappedSize(width, height, pitch int) (int, error) {
	if _, err := frameSize(width, height); err != nil {
		return 0, err
	}
	if pitch < width*4 || pitch > maxRowStride {
		return 0, ErrUnsupported
	}
	return (height-1)*pitch + width*4, nil
}

func copyRows(dst, src []byte, width, height, pitch int) error {
	n, err := frameSize(width, height)
	if err != nil {
		return err
	}
	m, err := mappedSize(width, height, pitch)
	if err != nil || len(dst) != n || len(src) < m {
		return ErrUnsupported
	}
	row := width * 4
	for y := 0; y < height; y++ {
		copy(dst[y*row:(y+1)*row], src[y*pitch:y*pitch+row])
	}
	return nil
}
