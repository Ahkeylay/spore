//go:build windows

package hw

import (
	"strings"
	"syscall"
	"unsafe"
)

// comObject models a standard Windows COM object whose first field points to
// its method vtable. Keeping it as a Go pointer (rather than uintptr) satisfies
// both Go GC rules and `go vet` unsafe.Pointer checks.
type comObject struct {
	vtbl *[16]uintptr
}

// DXGI_ADAPTER_DESC1 mirrors the Windows 64-bit DXGI_ADAPTER_DESC1 struct.
type dxgiAdapterDesc1 struct {
	Description           [128]uint16
	VendorId              uint32
	DeviceId              uint32
	SubSysId              uint32
	Revision              uint32
	DedicatedVideoMemory  uintptr
	DedicatedSystemMemory uintptr
	SharedSystemMemory    uintptr
	AdapterLuidLow        uint32
	AdapterLuidHigh       int32
	Flags                 uint32
}

const (
	dxgiAdapterFlagSoftware = 2
	dxgiVendorMicrosoft     = 0x1414
)

// IID_IDXGIFactory1 = {770aae78-f26f-4dba-a829-253c83d1b387}
var iidIDXGIFactory1 = [16]byte{
	0x78, 0xae, 0x0a, 0x77,
	0x6f, 0xf2,
	0xba, 0x4d,
	0xa8, 0x29, 0x25, 0x3c, 0x83, 0xd1, 0xb3, 0x87,
}

// detectOSGPUs enumerates GPUs directly via Windows DXGI (dxgi.dll) using
// 64-bit DedicatedVideoMemory so AMD Radeon, Intel Arc, and NVIDIA GPUs with
// >4 GB VRAM (8/12/16/24 GB+) are detected accurately in <2ms with zero CGO.
func detectOSGPUs() []GPU {
	dxgi := syscall.NewLazyDLL("dxgi.dll")
	createFactory := dxgi.NewProc("CreateDXGIFactory1")
	if err := createFactory.Find(); err != nil {
		return nil
	}

	var factory *comObject
	hr, _, _ := createFactory.Call(
		uintptr(unsafe.Pointer(&iidIDXGIFactory1[0])),
		uintptr(unsafe.Pointer(&factory)),
	)
	if hr != 0 || factory == nil || factory.vtbl == nil {
		return nil
	}
	defer comRelease(factory)

	// IDXGIFactory1 vtable:
	//   0: QueryInterface, 1: AddRef, 2: Release,
	//   3..6: IDXGIObject,
	//   7: EnumAdapters, 8..11: MakeWindowAssociation..CreateSoftwareAdapter,
	//   12: EnumAdapters1
	enumAdapters1 := factory.vtbl[12]

	var discrete []GPU
	var integrated []GPU

	for i := uintptr(0); i < 16; i++ {
		var adapter *comObject
		r, _, _ := syscall.SyscallN(
			enumAdapters1,
			uintptr(unsafe.Pointer(factory)),
			i,
			uintptr(unsafe.Pointer(&adapter)),
		)
		if r != 0 || adapter == nil || adapter.vtbl == nil {
			break
		}

		// IDXGIAdapter1 vtable:
		//   0..2: IUnknown, 3..6: IDXGIObject,
		//   7: EnumOutputs, 8: GetDesc, 9: CheckInterfaceSupport, 10: GetDesc1
		var desc dxgiAdapterDesc1
		gr, _, _ := syscall.SyscallN(
			adapter.vtbl[10],
			uintptr(unsafe.Pointer(adapter)),
			uintptr(unsafe.Pointer(&desc)),
		)
		comRelease(adapter)
		if gr != 0 {
			continue
		}
		if desc.Flags&dxgiAdapterFlagSoftware != 0 || desc.VendorId == dxgiVendorMicrosoft {
			continue
		}

		name := strings.Join(strings.Fields(syscall.UTF16ToString(desc.Description[:])), " ")
		if name == "" {
			continue
		}
		vramGB := float64(desc.DedicatedVideoMemory) / (1024 * 1024 * 1024)
		sharedGB := float64(desc.SharedSystemMemory) / (1024 * 1024 * 1024)

		if vramGB >= 1.5 {
			discrete = append(discrete, GPU{
				Name:   name,
				VRAMGB: round1(vramGB),
			})
		} else if sharedGB >= 2.0 {
			// Integrated GPU / APU (e.g. Ryzen APU with UMA): usable GPU memory is
			// dedicated + shared graphics aperture (capped conservatively).
			eff := vramGB + sharedGB*0.75
			integrated = append(integrated, GPU{
				Name:   name,
				VRAMGB: round1(eff),
			})
		}
	}

	if len(discrete) > 0 {
		return discrete
	}
	return integrated
}

func comRelease(obj *comObject) {
	if obj == nil || obj.vtbl == nil {
		return
	}
	_, _, _ = syscall.SyscallN(obj.vtbl[2], uintptr(unsafe.Pointer(obj)))
}
