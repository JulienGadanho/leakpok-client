//go:build windows

package install

import (
	"fmt"
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Raccourci .lnk par l'objet ShellLink de Windows (COM), comme le ferait un installateur.
// Appels directs à la vtable : pas de dépendance COM supplémentaire pour cinq méthodes.

var (
	ole32                = windows.NewLazySystemDLL("ole32.dll")
	procCoCreateInstance = ole32.NewProc("CoCreateInstance")

	clsidShellLink  = windows.GUID{Data1: 0x00021401, Data4: [8]byte{0xC0, 0, 0, 0, 0, 0, 0, 0x46}}
	iidIShellLinkW  = windows.GUID{Data1: 0x000214F9, Data4: [8]byte{0xC0, 0, 0, 0, 0, 0, 0, 0x46}}
	iidIPersistFile = windows.GUID{Data1: 0x0000010B, Data4: [8]byte{0xC0, 0, 0, 0, 0, 0, 0, 0x46}}
)

// Index des méthodes dans les vtables (IUnknown occupe 0 à 2).
const (
	vtQueryInterface  = 0
	vtRelease         = 2
	slSetDescription  = 7
	slSetWorkingDir   = 9
	slSetArguments    = 11
	slSetIconLocation = 17
	slSetPath         = 20
	pfSave            = 6
)

type comObject struct{ vtbl *[32]uintptr }

func (o *comObject) call(method int, args ...uintptr) error {
	all := append([]uintptr{uintptr(unsafe.Pointer(o))}, args...)
	hr, _, _ := syscall.SyscallN(o.vtbl[method], all...)
	if int32(hr) < 0 {
		return fmt.Errorf("COM method %d: HRESULT 0x%08X", method, uint32(hr))
	}
	return nil
}

func (o *comObject) release() { syscall.SyscallN(o.vtbl[vtRelease], uintptr(unsafe.Pointer(o))) }

func str(s string) uintptr {
	p, _ := windows.UTF16PtrFromString(s)
	return uintptr(unsafe.Pointer(p))
}

// createShortcut écrit le raccourci link vers target.
func createShortcut(link, target, args, workDir, description string) error {
	// COM exige un thread fixe et initialisé.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED); err != nil {
		// S_FALSE (déjà initialisé) est une réussite.
		if e, ok := err.(syscall.Errno); !ok || e != 1 {
			return err
		}
	}
	defer windows.CoUninitialize()

	var sl *comObject
	hr, _, _ := procCoCreateInstance.Call(uintptr(unsafe.Pointer(&clsidShellLink)), 0,
		windows.CLSCTX_INPROC_SERVER, uintptr(unsafe.Pointer(&iidIShellLinkW)), uintptr(unsafe.Pointer(&sl)))
	if int32(hr) < 0 || sl == nil {
		return fmt.Errorf("CoCreateInstance(ShellLink): HRESULT 0x%08X", uint32(hr))
	}
	defer sl.release()
	for _, c := range []struct {
		m int
		v string
	}{{slSetPath, target}, {slSetArguments, args}, {slSetWorkingDir, workDir}, {slSetDescription, description}} {
		if err := sl.call(c.m, str(c.v)); err != nil {
			return err
		}
	}
	if err := sl.call(slSetIconLocation, str(target), 0); err != nil {
		return err
	}
	var pf *comObject
	if err := sl.call(vtQueryInterface, uintptr(unsafe.Pointer(&iidIPersistFile)), uintptr(unsafe.Pointer(&pf))); err != nil {
		return err
	}
	defer pf.release()
	return pf.call(pfSave, str(link), 1)
}
