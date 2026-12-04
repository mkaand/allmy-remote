package capture

import (
	"errors"
	"image"
	"image/jpeg"
	"sync/atomic"
)

const (
	maxEncodedWidth  = 1280
	maxEncodedHeight = 720
	maxJPEGBytes     = 1 << 20
	jpegQuality      = 75
)

var (
	ErrFrameTooLarge = errors.New("JPEG exceeds frame payload limit")
	ErrEncoderBusy   = errors.New("encoder is already in use")
)

// EncodedFrame is a complete JPEG borrowed for the synchronous consumer call.
// The consumer must not retain or mutate JPEG. Width and Height are the actual
// encoded dimensions; the capture's pointer metadata remains separate.
type EncodedFrame struct {
	Width, Height int
	JPEG          []byte
}

type boundedJPEG struct {
	data []byte
}

func (b *boundedJPEG) Write(p []byte) (int, error) {
	if len(p) > cap(b.data)-len(b.data) {
		return 0, ErrFrameTooLarge
	}
	b.data = append(b.data, p...)
	return len(p), nil
}

func outputSize(width, height int) (int, int, error) {
	if _, err := frameSize(width, height); err != nil {
		return 0, 0, err
	}
	if width <= maxEncodedWidth && height <= maxEncodedHeight {
		return width, height, nil
	}
	if width*maxEncodedHeight >= height*maxEncodedWidth {
		return maxEncodedWidth, max(1, (height*maxEncodedWidth+width/2)/width), nil
	}
	return max(1, (width*maxEncodedHeight+height/2)/height), maxEncodedHeight, nil
}

type sample struct {
	lo, hi, weight int
}

// sampleAt maps destination pixel centers to source centers using 8-bit
// fractional weights. Clamp edges rather than extrapolating.
func sampleAt(i, source, dest int) sample {
	pos := (2*i+1)*source*128/dest - 128
	if pos <= 0 {
		return sample{}
	}
	if pos >= (source-1)*256 {
		return sample{lo: source - 1, hi: source - 1}
	}
	lo := pos / 256
	return sample{lo: lo, hi: lo + 1, weight: pos % 256}
}

func blend(a, b, c, d byte, x, y int) byte {
	top := int(a)*(256-x) + int(b)*x
	bottom := int(c)*(256-x) + int(d)*x
	return byte((top*(256-y) + bottom*y + 32768) >> 16)
}

// scaleBGRA fills opaque RGBA, ignoring the desktop surface's alpha byte.
// Source and destination geometry and buffer lengths are validated by Encode.
func scaleBGRA(dst []byte, width, height int, src Frame) {
	if width == src.Width && height == src.Height {
		for i := 0; i < len(dst); i += 4 {
			dst[i], dst[i+1], dst[i+2], dst[i+3] = src.Pixels[i+2], src.Pixels[i+1], src.Pixels[i], 255
		}
		return
	}
	var xs [maxEncodedWidth]sample
	for x := 0; x < width; x++ {
		xs[x] = sampleAt(x, src.Width, width)
	}
	for y := 0; y < height; y++ {
		sy := sampleAt(y, src.Height, height)
		top, bottom := sy.lo*src.Width*4, sy.hi*src.Width*4
		for x := 0; x < width; x++ {
			sx := xs[x]
			a, b := top+sx.lo*4, top+sx.hi*4
			c, d := bottom+sx.lo*4, bottom+sx.hi*4
			i := (y*width + x) * 4
			for channel := 0; channel < 3; channel++ {
				k := 2 - channel
				dst[i+channel] = blend(src.Pixels[a+k], src.Pixels[b+k], src.Pixels[c+k], src.Pixels[d+k], sx.weight, sy.weight)
			}
			dst[i+3] = 255
		}
	}
}

// Encoder is a reusable, local-only JPEG processor. Its zero value is ready.
// Do not copy it after use. Concurrent or reentrant Encode calls are rejected.
// Scratch buffers are allocated lazily and cleared after every call. Keep one
// encoder per local capture session and discard it when the session ends.
type Encoder struct {
	busy atomic.Bool
	rgba []byte
	jpeg boundedJPEG
}

// Encode validates and processes a borrowed BGRA frame without modifying it.
// A complete JPEG is delivered only on success, synchronously; oversized output
// is rejected, not truncated or retried. No I/O beyond the in-memory writer is
// performed by the encoder. A consumer error is returned unchanged.
func (e *Encoder) Encode(frame Frame, consume func(EncodedFrame) error) error {
	if consume == nil {
		return errors.New("JPEG encoding requires a consumer")
	}
	n, err := frameSize(frame.Width, frame.Height)
	if err != nil || len(frame.Pixels) != n {
		return ErrUnsupported
	}
	if !e.busy.CompareAndSwap(false, true) {
		return ErrEncoderBusy
	}
	defer e.busy.Store(false)
	width, height, err := outputSize(frame.Width, frame.Height)
	if err != nil {
		return err
	}
	if e.rgba == nil {
		e.rgba = make([]byte, maxEncodedWidth*maxEncodedHeight*4)
		e.jpeg.data = make([]byte, 0, maxJPEGBytes)
	}
	defer func() {
		clear(e.rgba)
		clear(e.jpeg.data)
		e.jpeg.data = e.jpeg.data[:0]
	}()
	pixels := e.rgba[:width*height*4]
	scaleBGRA(pixels, width, height, frame)
	img := image.RGBA{Pix: pixels, Stride: width * 4, Rect: image.Rect(0, 0, width, height)}
	if err := jpeg.Encode(&e.jpeg, &img, &jpeg.Options{Quality: jpegQuality}); err != nil {
		return err
	}
	return consume(EncodedFrame{Width: width, Height: height, JPEG: e.jpeg.data[:len(e.jpeg.data):len(e.jpeg.data)]})
}
