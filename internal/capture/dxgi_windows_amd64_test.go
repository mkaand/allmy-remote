//go:build windows && amd64

package capture

import (
	"context"
	"errors"
	"testing"
	"unsafe"
)

// Verify the ABI layouts independently of GPU or an interactive desktop.
func TestNativeLayout(t *testing.T) {
	var out outputDesc
	var info frameInfo
	var mapped mappedResource
	var mode duplicationDesc
	if unsafe.Sizeof(out) != 96 || unsafe.Offsetof(out.Monitor) != 88 {
		t.Fatal("DXGI_OUTPUT_DESC layout mismatch")
	}
	if unsafe.Sizeof(info) != 48 || unsafe.Offsetof(info.Protected) != 24 || unsafe.Offsetof(info.PointerVisible) != 36 {
		t.Fatal("DXGI_OUTDUPL_FRAME_INFO layout mismatch")
	}
	if unsafe.Sizeof(mode) != 36 || unsafe.Offsetof(mode.Rotation) != 28 {
		t.Fatal("DXGI_OUTDUPL_DESC layout mismatch")
	}
	if unsafe.Sizeof(textureDesc{}) != 44 || unsafe.Sizeof(mapped) != 16 || unsafe.Offsetof(mapped.RowPitch) != 8 {
		t.Fatal("D3D11 texture or mapped resource layout mismatch")
	}
}

func TestTextureValidation(t *testing.T) {
	d := textureDesc{Width: 1920, Height: 1080, MipLevels: 1, ArraySize: 1, Format: bgra8UNorm, SampleCount: 1}
	if !validTexture(d, 1920, 1080) {
		t.Fatal("rejected valid texture")
	}
	if validTexture(d, 1280, 720) {
		t.Fatal("accepted changed geometry")
	}
	d.Format = 28
	if validTexture(d, 1920, 1080) {
		t.Fatal("accepted unsupported pixel format")
	}
}

func TestCanceledRunDoesNotCapture(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	called := false
	err := RunPrimary(ctx, func(Frame) error {
		called = true
		return nil
	})
	if called || !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled invocation: %v, callback=%v", err, called)
	}
	if RunPrimary(context.Background(), nil) == nil {
		t.Fatal("accepted nil consumer")
	}
}

func TestHRESULT(t *testing.T) {
	if hrError("test", 0) != nil || hrError("test", 1) != nil || hrError("test", 0x887a0026) == nil {
		t.Fatal("incorrect HRESULT classification")
	}
}
