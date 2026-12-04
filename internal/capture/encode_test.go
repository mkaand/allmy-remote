package capture

import (
	"bytes"
	"errors"
	"fmt"
	"image/jpeg"
	"math/rand"
	"testing"
)

func TestOutputSize(t *testing.T) {
	for _, tc := range []struct {
		w, h, wantW, wantH int
	}{
		{3840, 2160, 1280, 720},
		{2560, 1440, 1280, 720},
		{1920, 1080, 1280, 720},
		{1920, 1200, 1152, 720},
		{3440, 1440, 1280, 536},
		{1024, 768, 960, 720},
		{640, 480, 640, 480},
		{1, 1, 1, 1},
		{1, 2160, 1, 720},
		{3840, 1, 1280, 1},
	} {
		w, h, err := outputSize(tc.w, tc.h)
		if err != nil || w != tc.wantW || h != tc.wantH || w > tc.w || h > tc.h {
			t.Fatalf("%dx%d: got %dx%d (%v)", tc.w, tc.h, w, h, err)
		}
	}
	if _, _, err := outputSize(0, 1); !errors.Is(err, ErrUnsupported) {
		t.Fatal("accepted invalid geometry")
	}
}

func TestScaleBGRA(t *testing.T) {
	frame := Frame{Width: 2, Height: 2, Pixels: []byte{
		0, 0, 0, 0, 0, 0, 200, 17,
		200, 0, 0, 99, 0, 200, 0, 128,
	}}
	original := bytes.Clone(frame.Pixels)
	dst := make([]byte, 16)
	scaleBGRA(dst, 2, 2, frame)
	want := []byte{0, 0, 0, 255, 200, 0, 0, 255, 0, 0, 200, 255, 0, 200, 0, 255}
	if !bytes.Equal(dst, want) {
		t.Fatalf("wrong BGRA conversion: %v", dst)
	}
	scaleBGRA(dst[:4], 1, 1, frame)
	if !bytes.Equal(dst[:4], []byte{50, 50, 50, 255}) {
		t.Fatalf("wrong bilinear sample: %v", dst[:4])
	}
	if !bytes.Equal(frame.Pixels, original) {
		t.Fatal("mutated borrowed source")
	}
}

func solidFrame(w, h int) Frame {
	return Frame{Width: w, Height: h, Pixels: bytes.Repeat([]byte{20, 80, 220, 0}, w*h)}
}

func TestJPEGRoundTripAndReuse(t *testing.T) {
	var enc Encoder
	var first *byte
	for _, dims := range [][2]int{{1920, 1200}, {640, 480}, {1, 1}} {
		f := solidFrame(dims[0], dims[1])
		w, h, _ := outputSize(f.Width, f.Height)
		err := enc.Encode(f, func(out EncodedFrame) error {
			if out.Width != w || out.Height != h || len(out.JPEG) == 0 || len(out.JPEG) > maxJPEGBytes {
				t.Fatalf("bad encoded frame: %dx%d, %d bytes", out.Width, out.Height, len(out.JPEG))
			}
			if first == nil {
				first = &out.JPEG[0]
			} else if first != &out.JPEG[0] {
				t.Fatal("JPEG storage was not reused")
			}
			img, err := jpeg.Decode(bytes.NewReader(out.JPEG))
			if err != nil {
				return err
			}
			if img.Bounds().Dx() != w || img.Bounds().Dy() != h {
				t.Fatal("decoded geometry mismatch")
			}
			r, g, b, _ := img.At(0, 0).RGBA()
			for i, v := range []int{int(r >> 8), int(g >> 8), int(b >> 8)} {
				expected := []int{220, 80, 20}[i]
				if v < expected-8 || v > expected+8 {
					t.Fatalf("JPEG color mismatch: %d vs %d", v, expected)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(enc.jpeg.data) != 0 || cap(enc.jpeg.data) != maxJPEGBytes || len(enc.rgba) != maxEncodedWidth*maxEncodedHeight*4 {
			t.Fatal("unexpected scratch buffer bounds")
		}
		if !allZero(enc.rgba) || !allZero(enc.jpeg.data[:cap(enc.jpeg.data)]) {
			t.Fatal("pixels retained after callback")
		}
	}
}

func allZero(p []byte) bool {
	for _, b := range p {
		if b != 0 {
			return false
		}
	}
	return true
}

func TestEncodeInvalidAndConsumerError(t *testing.T) {
	var enc Encoder
	called := false
	for _, f := range []Frame{{Width: 0, Height: 1}, {Width: 1, Height: 1, Pixels: make([]byte, 3)}, {Width: 1, Height: 1, Pixels: make([]byte, 5)}, {Width: 3841, Height: 1}} {
		err := enc.Encode(f, func(EncodedFrame) error { called = true; return nil })
		if !errors.Is(err, ErrUnsupported) {
			t.Fatalf("invalid frame accepted: %v", err)
		}
	}
	if called || enc.rgba != nil || enc.jpeg.data != nil {
		t.Fatal("invalid input reached consumer or allocated buffers")
	}
	f := solidFrame(16, 16)
	if enc.Encode(f, nil) == nil {
		t.Fatal("accepted nil consumer")
	}
	stop := errors.New("stop")
	err := enc.Encode(f, func(EncodedFrame) error {
		if err := enc.Encode(f, func(EncodedFrame) error { t.Fatal("reentrant consumer"); return nil }); !errors.Is(err, ErrEncoderBusy) {
			t.Fatalf("reentrant result: %v", err)
		}
		return stop
	})
	if !errors.Is(err, stop) || enc.busy.Load() || !allZero(enc.rgba) || !allZero(enc.jpeg.data[:cap(enc.jpeg.data)]) {
		t.Fatal("consumer error or cleanup failed")
	}
	if err := enc.Encode(f, func(EncodedFrame) error { return nil }); err != nil {
		t.Fatal(err)
	}
}

func TestBoundedJPEG(t *testing.T) {
	w := boundedJPEG{data: make([]byte, 0, maxJPEGBytes)}
	if n, err := w.Write(make([]byte, maxJPEGBytes)); n != maxJPEGBytes || err != nil {
		t.Fatal("exact payload limit rejected")
	}
	if n, err := w.Write([]byte{1}); n != 0 || !errors.Is(err, ErrFrameTooLarge) || len(w.data) != maxJPEGBytes || cap(w.data) != maxJPEGBytes {
		t.Fatal("overflow not rejected")
	}
	// Exercise the actual jpeg.Encode error path with an artificially small
	// private writer capacity, not an oversized allocation.
	enc := Encoder{rgba: make([]byte, maxEncodedWidth*maxEncodedHeight*4), jpeg: boundedJPEG{data: make([]byte, 0, 16)}}
	if err := enc.Encode(solidFrame(16, 16), func(EncodedFrame) error {
		t.Fatal("partial JPEG delivered")
		return nil
	}); !errors.Is(err, ErrFrameTooLarge) {
		t.Fatalf("encoder did not propagate limit: %v", err)
	}
	if len(enc.jpeg.data) != 0 || !allZero(enc.rgba) || !allZero(enc.jpeg.data[:cap(enc.jpeg.data)]) {
		t.Fatal("failed encode retained scratch data")
	}
}

func BenchmarkEncode(b *testing.B) {
	for _, dims := range [][2]int{{1280, 720}, {1920, 1080}, {2560, 1440}, {3840, 2160}} {
		b.Run(fmt.Sprintf("%dx%d", dims[0], dims[1]), func(b *testing.B) {
			f := Frame{Width: dims[0], Height: dims[1], Pixels: make([]byte, dims[0]*dims[1]*4)}
			rng := rand.New(rand.NewSource(1))
			_, _ = rng.Read(f.Pixels)
			var enc Encoder
			var size int
			consume := func(out EncodedFrame) error {
				size = len(out.JPEG)
				return nil
			}
			if err := enc.Encode(f, consume); err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if err := enc.Encode(f, consume); err != nil {
					b.Fatal(err)
				}
			}
			b.StopTimer()
			b.ReportMetric(float64(size), "JPEG-B")
		})
	}
}
