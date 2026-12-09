//go:build windows && amd64

package capture

import (
	"context"
	"errors"
	"testing"
	"time"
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

func TestRemoteRecoveryClassification(t *testing.T) {
	for _, err := range []error{errNoPrimaryOutput, errTopologyChanged, errFirstFrame, hrError("AcquireNextFrame", 0x887a0026), hrError("DuplicateOutput", 0x80070005)} {
		if !recoverableDXGI(err) {
			t.Fatal("expected recoverable capture failure", err)
		}
	}
	for _, err := range []error{ErrProtected, ErrUnsupported, context.Canceled, hrError("Map staging texture", 0x80070005)} {
		if recoverableDXGI(err) {
			t.Fatal("unexpected retry", err)
		}
	}
}

func TestRemoteRecoveryBoundAndConsumerFailure(t *testing.T) {
	attempts := 0
	allowed := func() bool { return true }
	report := func(string) {}
	err := recoverCapture(context.Background(), allowed, func(context.Context) (bool, error) {
		attempts++
		return true, errTopologyChanged
	}, report, time.Nanosecond)
	if attempts != 4 || !errors.Is(err, errTopologyChanged) {
		t.Fatal("recovery must be bounded", attempts, err)
	}
	attempts = 0
	err = recoverCapture(context.Background(), allowed, func(context.Context) (bool, error) {
		attempts++
		return false, errTopologyChanged
	}, report, time.Nanosecond)
	if attempts != 1 || !errors.Is(err, errTopologyChanged) {
		t.Fatal("consumer error must not retry", attempts, err)
	}
	attempts = 0
	err = recoverCapture(context.Background(), func() bool { return false }, func(context.Context) (bool, error) {
		attempts++
		return true, errFirstFrame
	}, report, time.Nanosecond)
	if attempts != 0 || !errors.Is(err, context.Canceled) {
		t.Fatal("capture gate must prevent recovery", attempts, err)
	}
}

func TestAccessDeniedRecoveryStopsWhenDesktopChanges(t *testing.T) {
	allowed := true
	attempts := 0
	err := recoverCapture(context.Background(), func() bool { return allowed }, func(context.Context) (bool, error) {
		attempts++
		allowed = false
		return true, hrError("DuplicateOutput", 0x80070005)
	}, func(string) {}, time.Nanosecond)
	if attempts != 1 || !errors.Is(err, context.Canceled) {
		t.Fatal("desktop gate must stop retries", attempts, err)
	}
}
