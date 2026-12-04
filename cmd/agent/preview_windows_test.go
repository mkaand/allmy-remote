package main

import (
	"bytes"
	"context"
	"image"
	"image/jpeg"
	"testing"
	"time"

	"github.com/mkaand/allmy-remote/internal/capture"
)

func TestPreviewDecodeAndClear(t *testing.T) {
	var b bytes.Buffer
	if err := jpeg.Encode(&b, image.NewRGBA(image.Rect(0, 0, 16, 8)), nil); err != nil {
		t.Fatal(err)
	}
	out := capture.EncodedFrame{Width: 16, Height: 8, JPEG: b.Bytes()}
	var p localPreview
	if err := p.accept(context.Background(), out, time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if p.stats.count != 1 || p.frame.width != 16 || p.frame.height != 8 || len(p.frame.pixels) != 128 {
		t.Fatal("preview did not accept complete frame")
	}
	first := &p.frame.pixels[0]
	if err := p.accept(context.Background(), out, time.Millisecond); err != nil || first != &p.frame.pixels[0] {
		t.Fatal("preview did not reuse raster")
	}
	out.Width = 17
	if _, err := previewDecode(out); err == nil {
		t.Fatal("accepted mismatched JPEG dimensions")
	}
	out.Width = 16
	out.JPEG = make([]byte, (1<<20)+1)
	if _, err := previewDecode(out); err == nil {
		t.Fatal("accepted oversized JPEG")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := p.accept(ctx, out, 0); err == nil || p.stats.count != 2 {
		t.Fatal("canceled preview published a frame")
	}
	p.clearFrame()
	if p.frame.pixels != nil {
		t.Fatal("preview retained pixels")
	}
}

func TestPreviewFitAndCPU(t *testing.T) {
	if w, h := previewFit(1280, 720, 640, 640); w != 640 || h != 360 {
		t.Fatalf("incorrect preview fit: %dx%d", w, h)
	}
	if w, h := previewFit(640, 480, 0, 100); w != 0 || h != 0 {
		t.Fatal("accepted zero display size")
	}
	if cpu, ok := processCPU(0, 10000000, time.Second, 4); !ok || cpu != 25 {
		t.Fatalf("incorrect normalized CPU: %v %v", cpu, ok)
	}
	if _, ok := processCPU(2, 1, time.Second, 4); ok {
		t.Fatal("accepted reversed CPU counter")
	}
}
