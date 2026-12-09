//go:build windows

package platform

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// ErrStillRunning : une instance lancée depuis cet exe ne s'est pas fermée dans le délai.
var ErrStillRunning = errors.New("LeakPok is still running from this location")

// runningFrom : les processus (autres que celui-ci) dont l'exe est path. Poignées ouvertes avec
// SYNCHRONIZE, à fermer par l'appelant.
func runningFrom(path string) []windows.Handle {
	want := filepath.Clean(path)
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil
	}
	defer windows.CloseHandle(snap)
	self := uint32(os.Getpid())
	var out []windows.Handle
	e := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
	for err = windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		if e.ProcessID == self || !strings.EqualFold(windows.UTF16ToString(e.ExeFile[:]), filepath.Base(want)) {
			continue
		}
		h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE, false, e.ProcessID)
		if err != nil {
			continue
		}
		buf := make([]uint16, windows.MAX_LONG_PATH)
		n := uint32(len(buf))
		if windows.QueryFullProcessImageName(h, 0, &buf[0], &n) == nil &&
			strings.EqualFold(filepath.Clean(windows.UTF16ToString(buf[:n])), want) {
			out = append(out, h)
			continue
		}
		windows.CloseHandle(h)
	}
	return out
}

// CloseInstancesOf ferme les instances de LeakPok lancées depuis exe avant qu'on le remplace :
// demande d'arrêt (l'instance GUI l'écoute, cf. ListenQuit), puis attente de leur fin, au plus
// wait. ErrStillRunning si l'une tourne encore (ancienne version sans écoute, ligne de commande).
func CloseInstancesOf(exe string, wait time.Duration) error {
	procs := runningFrom(exe)
	if len(procs) == 0 {
		return nil
	}
	defer func() {
		for _, h := range procs {
			windows.CloseHandle(h)
		}
	}()
	signalQuit()
	deadline := time.Now().Add(wait)
	for _, h := range procs {
		left := time.Until(deadline)
		if left < 0 {
			left = 0
		}
		if ev, _ := windows.WaitForSingleObject(h, uint32(left/time.Millisecond)); ev != windows.WAIT_OBJECT_0 {
			return ErrStillRunning
		}
	}
	return nil
}
