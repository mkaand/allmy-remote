package capture

import (
	"bytes"
	"errors"
	"testing"
)

func TestCopyRows(t *testing.T) {
	src := []byte{1, 2, 3, 4, 5, 6, 7, 8, 99, 99, 9, 10, 11, 12, 13, 14, 15, 16}
	dst := make([]byte, 16)
	if err := copyRows(dst, src, 2, 2, 10); err != nil {
		t.Fatal(err)
	}
	want := []byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16}
	if !bytes.Equal(dst, want) {
		t.Fatal("row padding was not removed")
	}
}

func TestFrameBounds(t *testing.T) {
	for _, dims := range [][2]int{{0, 1}, {1, 0}, {-1, 1}, {3841, 2160}, {3840, 2161}} {
		if _, err := frameSize(dims[0], dims[1]); !errors.Is(err, ErrUnsupported) {
			t.Fatalf("accepted dimensions %v", dims)
		}
	}
	if n, err := frameSize(3840, 2160); err != nil || n != 33177600 {
		t.Fatalf("4K limit: %d %v", n, err)
	}
	for _, pitch := range []int{-1, 0, 7, maxRowStride + 1} {
		if _, err := mappedSize(2, 2, pitch); !errors.Is(err, ErrUnsupported) {
			t.Fatalf("accepted pitch %d", pitch)
		}
	}
	for _, tc := range []struct {
		dst, src int
	}{{15, 18}, {16, 17}, {17, 18}} {
		if err := copyRows(make([]byte, tc.dst), make([]byte, tc.src), 2, 2, 10); !errors.Is(err, ErrUnsupported) {
			t.Fatal("accepted invalid buffer lengths")
		}
	}
}

func TestFrameFingerprint(t *testing.T) {
	pixels := make([]byte, 16)
	frame := Frame{Width: 2, Height: 2, Pixels: pixels}
	first, err := frame.Fingerprint()
	if err != nil {
		t.Fatal(err)
	}
	same, err := frame.Fingerprint()
	if err != nil || first != same {
		t.Fatal("identical frame changed fingerprint")
	}
	pixels[0] = 1
	changed, err := frame.Fingerprint()
	if err != nil || first == changed {
		t.Fatal("pixel change missed")
	}
	frame.Width, frame.Height = 1, 4
	geometry, err := frame.Fingerprint()
	if err != nil || changed == geometry {
		t.Fatal("geometry change missed")
	}
	frame.Pixels = pixels[:15]
	if _, err := frame.Fingerprint(); !errors.Is(err, ErrUnsupported) {
		t.Fatal("invalid frame fingerprinted")
	}
}
