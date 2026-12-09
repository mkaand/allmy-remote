//go:build windows && amd64

package capture

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// COM vtable indices include inherited methods; see the Windows SDK
// dxgi.h, dxgi1_2.h and d3d11.h. Keep calls on the owning OS thread.
const (
	dxgiNotFound     = 0x887a0002
	dxgiStillDrawing = 0x887a000a
	dxgiWaitTimeout  = 0x887a0027
	bgra8UNorm       = 87
	rotationIdentity = 1
	stagingUsage     = 3
	cpuAccessRead    = 0x20000
	mapRead          = 1
	mapDoNotWait     = 0x100000
)

var (
	dxgiDLL    = windows.NewLazySystemDLL("dxgi.dll")
	d3d11DLL   = windows.NewLazySystemDLL("d3d11.dll")
	factoryAPI = dxgiDLL.NewProc("CreateDXGIFactory1")
	deviceAPI  = d3d11DLL.NewProc("D3D11CreateDevice")
	factoryIID = windows.GUID{Data1: 0x770aae78, Data2: 0xf26f, Data3: 0x4dba, Data4: [8]byte{0xa8, 0x29, 0x25, 0x3c, 0x83, 0xd1, 0xb3, 0x87}}
	outputIID  = windows.GUID{Data1: 0x00cddea8, Data2: 0x939b, Data3: 0x4b83, Data4: [8]byte{0xa3, 0x40, 0xa6, 0x85, 0x22, 0x66, 0x66, 0xcc}}
	textureIID = windows.GUID{Data1: 0x6f15aaf2, Data2: 0xd208, Data3: 0x4e89, Data4: [8]byte{0x9a, 0xb4, 0x48, 0x95, 0x35, 0xd3, 0x4f, 0x9c}}
)

type comObject struct {
	vt *[48]uintptr
}

func (o *comObject) release() {
	if o != nil {
		syscall.SyscallN(o.vt[2], uintptr(unsafe.Pointer(o)))
	}
}

type dxgiError struct {
	op   string
	code uint32
}

func (e *dxgiError) Error() string {
	return fmt.Sprintf("%s: HRESULT 0x%08x", e.op, e.code)
}

func hrError(op string, hr uintptr) error {
	if uint32(hr)&0x80000000 != 0 {
		return &dxgiError{op: op, code: uint32(hr)}
	}
	return nil
}

func query(o *comObject, iid *windows.GUID) (*comObject, error) {
	var out *comObject
	hr, _, _ := syscall.SyscallN(o.vt[0], uintptr(unsafe.Pointer(o)), uintptr(unsafe.Pointer(iid)), uintptr(unsafe.Pointer(&out)))
	if err := hrError("QueryInterface", hr); err != nil {
		out.release()
		return nil, err
	}
	if out == nil {
		return nil, ErrUnsupported
	}
	return out, nil
}

type outputDesc struct {
	Name                     [32]uint16
	Left, Top, Right, Bottom int32
	Attached, Rotation       uint32
	Monitor                  uintptr
}

type textureDesc struct {
	Width, Height, MipLevels, ArraySize, Format uint32
	SampleCount, SampleQuality                  uint32
	Usage, BindFlags, CPUAccess, MiscFlags      uint32
}

type frameInfo struct {
	LastPresent, LastMouse int64
	Accumulated, Coalesced uint32
	Protected              uint32
	PointerX, PointerY     int32
	PointerVisible         uint32
	Metadata, PointerShape uint32
}

type duplicationDesc struct {
	Width, Height                        uint32
	RefreshNumerator, RefreshDenominator uint32
	Format, ScanlineOrdering, Scaling    uint32
	Rotation, DesktopImageInSystemMemory uint32
}

type mappedResource struct {
	Data                 *byte
	RowPitch, DepthPitch uint32
}

type engine struct {
	device, immediate, duplication, staging *comObject
	width, height                           int
	pixels                                  []byte
}

func (e *engine) close() {
	clear(e.pixels)
	e.pixels = nil
	e.staging.release()
	e.duplication.release()
	e.immediate.release()
	e.device.release()
	e.staging, e.duplication, e.immediate, e.device = nil, nil, nil, nil
}

func primaryOutput(ctx context.Context, factory *comObject) (*comObject, *comObject, outputDesc, error) {
	for i := uintptr(0); i < 64; i++ {
		if err := ctx.Err(); err != nil {
			return nil, nil, outputDesc{}, err
		}
		var adapter *comObject
		hr, _, _ := syscall.SyscallN(factory.vt[12], uintptr(unsafe.Pointer(factory)), i, uintptr(unsafe.Pointer(&adapter))) // EnumAdapters1
		if uint32(hr) == dxgiNotFound {
			adapter.release()
			break
		}
		if err := hrError("EnumAdapters1", hr); err != nil || adapter == nil {
			adapter.release()
			if err == nil {
				err = ErrUnsupported
			}
			return nil, nil, outputDesc{}, err
		}
		output, desc, err := findOutput(ctx, adapter)
		if err != nil {
			adapter.release()
			return nil, nil, outputDesc{}, err
		}
		if output != nil {
			return adapter, output, desc, nil
		}
		adapter.release()
	}
	return nil, nil, outputDesc{}, errNoPrimaryOutput
}

func findOutput(ctx context.Context, adapter *comObject) (*comObject, outputDesc, error) {
	for j := uintptr(0); j < 64; j++ {
		if err := ctx.Err(); err != nil {
			return nil, outputDesc{}, err
		}
		var output *comObject
		hr, _, _ := syscall.SyscallN(adapter.vt[7], uintptr(unsafe.Pointer(adapter)), j, uintptr(unsafe.Pointer(&output))) // EnumOutputs
		if uint32(hr) == dxgiNotFound {
			output.release()
			return nil, outputDesc{}, nil
		}
		if err := hrError("EnumOutputs", hr); err != nil || output == nil {
			output.release()
			if err == nil {
				err = ErrUnsupported
			}
			return nil, outputDesc{}, err
		}
		var desc outputDesc
		hr, _, _ = syscall.SyscallN(output.vt[7], uintptr(unsafe.Pointer(output)), uintptr(unsafe.Pointer(&desc))) // GetDesc
		if err := hrError("Get output description", hr); err != nil {
			output.release()
			return nil, outputDesc{}, err
		}
		if desc.Attached != 0 && desc.Monitor != 0 && desc.Left == 0 && desc.Top == 0 {
			return output, desc, nil
		}
		output.release()
	}
	return nil, outputDesc{}, ErrUnsupported
}

func openEngine(ctx context.Context) (*engine, error) {
	if err := factoryAPI.Find(); err != nil {
		return nil, err
	}
	if err := deviceAPI.Find(); err != nil {
		return nil, err
	}
	var factory *comObject
	hr, _, _ := factoryAPI.Call(uintptr(unsafe.Pointer(&factoryIID)), uintptr(unsafe.Pointer(&factory)))
	defer factory.release()
	if err := hrError("CreateDXGIFactory1", hr); err != nil {
		return nil, err
	}
	if factory == nil {
		return nil, ErrUnsupported
	}
	adapter, output, desc, err := primaryOutput(ctx, factory)
	if err != nil {
		return nil, err
	}
	defer adapter.release()
	defer output.release()
	if desc.Rotation != rotationIdentity {
		return nil, ErrUnsupported
	}
	out1, err := query(output, &outputIID)
	if err != nil {
		return nil, err
	}
	defer out1.release()
	e := &engine{}
	ready := false
	defer func() {
		if !ready {
			e.close()
		}
	}()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// Explicit adapter requires D3D_DRIVER_TYPE_UNKNOWN. SDK version is 7.
	hr, _, _ = deviceAPI.Call(uintptr(unsafe.Pointer(adapter)), 0, 0, 0, 0, 0, 7, uintptr(unsafe.Pointer(&e.device)), 0, uintptr(unsafe.Pointer(&e.immediate)))
	if err := hrError("D3D11CreateDevice", hr); err != nil {
		return nil, err
	}
	if e.device == nil || e.immediate == nil {
		return nil, ErrUnsupported
	}
	hr, _, _ = syscall.SyscallN(out1.vt[22], uintptr(unsafe.Pointer(out1)), uintptr(unsafe.Pointer(e.device)), uintptr(unsafe.Pointer(&e.duplication))) // IDXGIOutput1::DuplicateOutput (19 inherited slots + 3 preceding Output1 methods)
	if err := hrError("DuplicateOutput", hr); err != nil {
		return nil, err
	}
	if e.duplication == nil {
		return nil, ErrUnsupported
	}
	// Duplication mode reports physical pixels, unlike DPI-virtualized output coordinates.
	var mode duplicationDesc
	syscall.SyscallN(e.duplication.vt[7], uintptr(unsafe.Pointer(e.duplication)), uintptr(unsafe.Pointer(&mode))) // GetDesc
	if mode.Rotation != rotationIdentity || mode.Format != bgra8UNorm {
		return nil, ErrUnsupported
	}
	width, height := int(mode.Width), int(mode.Height)
	n, err := frameSize(width, height)
	if err != nil {
		return nil, err
	}
	e.width, e.height = width, height
	td := textureDesc{Width: uint32(width), Height: uint32(height), MipLevels: 1, ArraySize: 1, Format: bgra8UNorm, SampleCount: 1, Usage: stagingUsage, CPUAccess: cpuAccessRead}
	hr, _, _ = syscall.SyscallN(e.device.vt[5], uintptr(unsafe.Pointer(e.device)), uintptr(unsafe.Pointer(&td)), 0, uintptr(unsafe.Pointer(&e.staging))) // CreateTexture2D
	if err := hrError("Create staging texture", hr); err != nil {
		return nil, err
	}
	if e.staging == nil {
		return nil, ErrUnsupported
	}
	e.pixels = make([]byte, n)
	ready = true
	return e, nil
}

func validTexture(d textureDesc, width, height int) bool {
	return d.Width == uint32(width) && d.Height == uint32(height) && d.Format == bgra8UNorm &&
		d.MipLevels == 1 && d.ArraySize == 1 && d.SampleCount == 1 && d.SampleQuality == 0
}

func (e *engine) next(ctx context.Context) (frame Frame, available bool, err error) {
	if err = ctx.Err(); err != nil {
		return
	}
	var info frameInfo
	var resource *comObject
	hr, _, _ := syscall.SyscallN(e.duplication.vt[8], uintptr(unsafe.Pointer(e.duplication)), 50, uintptr(unsafe.Pointer(&info)), uintptr(unsafe.Pointer(&resource))) // AcquireNextFrame
	if uint32(hr) == dxgiWaitTimeout {
		resource.release()
		return Frame{}, false, nil
	}
	if err = hrError("AcquireNextFrame", hr); err != nil {
		resource.release()
		return
	}
	// Every successful acquire gets exactly one release, even on errors.
	defer func() {
		hr, _, _ := syscall.SyscallN(e.duplication.vt[14], uintptr(unsafe.Pointer(e.duplication)))
		if releaseErr := hrError("ReleaseFrame", hr); releaseErr != nil {
			err = errors.Join(err, releaseErr)
			frame, available = Frame{}, false
		}
	}()
	defer resource.release()
	if info.Protected != 0 {
		return Frame{}, false, ErrProtected
	}
	if resource == nil {
		return Frame{}, false, ErrUnsupported
	}
	if info.LastPresent == 0 {
		return Frame{}, false, nil // pointer-only update; overlay is not implemented
	}
	texture, err := query(resource, &textureIID)
	if err != nil {
		return Frame{}, false, err
	}
	defer texture.release()
	var desc textureDesc
	syscall.SyscallN(texture.vt[10], uintptr(unsafe.Pointer(texture)), uintptr(unsafe.Pointer(&desc))) // GetDesc
	if !validTexture(desc, e.width, e.height) {
		return Frame{}, false, ErrUnsupported // do not silently change output geometry
	}
	syscall.SyscallN(e.immediate.vt[47], uintptr(unsafe.Pointer(e.immediate)), uintptr(unsafe.Pointer(e.staging)), uintptr(unsafe.Pointer(texture))) // CopyResource
	var mapped mappedResource
	deadline := time.Now().Add(50 * time.Millisecond)
	for {
		if err := ctx.Err(); err != nil {
			return Frame{}, false, err
		}
		hr, _, _ = syscall.SyscallN(e.immediate.vt[14], uintptr(unsafe.Pointer(e.immediate)), uintptr(unsafe.Pointer(e.staging)), 0, mapRead, mapDoNotWait, uintptr(unsafe.Pointer(&mapped)))
		if uint32(hr) != dxgiStillDrawing {
			break
		}
		if !time.Now().Before(deadline) {
			return Frame{}, false, errors.New("GPU staging read timed out")
		}
		if err := pause(ctx, 2*time.Millisecond); err != nil {
			return Frame{}, false, err
		}
	}
	if err := hrError("Map staging texture", hr); err != nil {
		return Frame{}, false, err
	}
	defer syscall.SyscallN(e.immediate.vt[15], uintptr(unsafe.Pointer(e.immediate)), uintptr(unsafe.Pointer(e.staging)), 0) // Unmap
	n, err := mappedSize(e.width, e.height, int(mapped.RowPitch))
	if err != nil || mapped.Data == nil {
		return Frame{}, false, ErrUnsupported
	}
	if err := copyRows(e.pixels, unsafe.Slice(mapped.Data, n), e.width, e.height, int(mapped.RowPitch)); err != nil {
		return Frame{}, false, err
	}
	return Frame{Width: e.width, Height: e.height, Pixels: e.pixels, PointerVisible: info.PointerVisible != 0}, true, nil
}

func pause(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return ctx.Err()
	}
}

// RunPrimary is a synchronous, local-only engine entry point for a future
// explicitly approved interactive capture session. Invoke on a dedicated worker
// only after local consent, with a visible indicator and lock/session-event
// cancellation supplied by the caller. The native local preview is its only caller.
// The consumer must return promptly, must not retain the borrowed frame, and
// must not access any network or disk. A consumer error ends capture.
// DXGI access loss or other native errors terminate instead of auto-restarting.
func RunPrimary(ctx context.Context, consume func(Frame) error) error {
	if ctx == nil || consume == nil {
		return errors.New("capture requires a context and local consumer")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	e, err := openEngine(ctx)
	if err != nil {
		return err
	}
	defer e.close()
	for {
		started := time.Now()
		frame, available, err := e.next(ctx)
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if available {
			err := consume(frame)
			clear(e.pixels)
			if err != nil {
				return err
			}
		}
		if delay := framePeriod - time.Since(started); delay > 0 {
			if err := pause(ctx, delay); err != nil {
				return err
			}
		}
	}
}
