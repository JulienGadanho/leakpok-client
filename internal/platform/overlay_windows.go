//go:build windows

package platform

import (
	"errors"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Fenêtre posée au-dessus des tables, et raccourci clavier global. Rien ici ne regarde ni ne touche les
// fenêtres des rooms : la nôtre se place, et Windows nous prévient d'UNE combinaison de touches
// (RegisterHotKey). Aucun « hook » clavier : l'app ne voit pas ce qui est tapé ailleurs.

var (
	user32                = windows.NewLazySystemDLL("user32.dll")
	pGetWindowLongPtr     = user32.NewProc("GetWindowLongPtrW")
	pSetWindowLongPtr     = user32.NewProc("SetWindowLongPtrW")
	pCallWindowProc       = user32.NewProc("CallWindowProcW")
	pSetWindowPos         = user32.NewProc("SetWindowPos")
	pGetForegroundWindow  = user32.NewProc("GetForegroundWindow")
	pSetForegroundWindow  = user32.NewProc("SetForegroundWindow")
	pIsIconic             = user32.NewProc("IsIconic")
	pShowWindow           = user32.NewProc("ShowWindow")
	pGetWindowRect        = user32.NewProc("GetWindowRect")
	pGetCursorPos         = user32.NewProc("GetCursorPos")
	pMonitorFromWindow    = user32.NewProc("MonitorFromWindow")
	pGetMonitorInfo       = user32.NewProc("GetMonitorInfoW")
	pMonitorFromRect      = user32.NewProc("MonitorFromRect")
	pSystemParametersInfo = user32.NewProc("SystemParametersInfoW")
	pRegisterHotKey       = user32.NewProc("RegisterHotKey")
	pUnregisterHotKey     = user32.NewProc("UnregisterHotKey")
	pGetMessage           = user32.NewProc("GetMessageW")
	pPeekMessage          = user32.NewProc("PeekMessageW")
	pPostThreadMessage    = user32.NewProc("PostThreadMessageW")
)

type (
	point struct{ X, Y int32 }
	rect  struct{ Left, Top, Right, Bottom int32 }
	msg   struct {
		Wnd     windows.HWND
		Message uint32
		WParam  uintptr
		LParam  uintptr
		Time    uint32
		Pt      point
		_       uint32
	}
)

const (
	gwlExStyle      = ^uintptr(19) // -20
	gwlWndProc      = ^uintptr(3)  // -4
	exTopmost       = 0x00000008
	exToolWindow    = 0x00000080
	exAppWindow     = 0x00040000
	exNoActivate    = 0x08000000
	hwndTopmost     = ^uintptr(0) // -1
	swpNoSize       = 0x0001
	swpNoMove       = 0x0002
	swpNoZOrder     = 0x0004
	swpNoActivate   = 0x0010
	swpFrameChanged = 0x0020
	swHide          = 0
	swShowNA        = 8
	swRestore       = 9
	spiGetWorkArea  = 0x0030
	wmMouseActivate = 0x0021
	maNoActivate    = 3
	wmHotkey        = 0x0312
	wmQuit          = 0x0012
	modNoRepeat     = 0x4000
)

// MakeOverlay : toujours au-dessus, absente de la barre des tâches, et un clic dedans laisse le clavier
// à la fenêtre qui l'avait.
func MakeOverlay(hwnd uintptr) {
	// Coins arrondis de Windows 11 ; sans effet avant.
	round := uint32(2)
	windows.DwmSetWindowAttribute(windows.HWND(hwnd), 33, unsafe.Pointer(&round), 4)
	pShowWindow.Call(hwnd, swHide) // la barre des tâches n'oublie une fenêtre que si elle est cachée
	ex, _, _ := pGetWindowLongPtr.Call(hwnd, gwlExStyle)
	pSetWindowLongPtr.Call(hwnd, gwlExStyle, (ex|exTopmost|exToolWindow|exNoActivate)&^exAppWindow)
	pSetWindowPos.Call(hwnd, hwndTopmost, 0, 0, 0, 0, swpNoMove|swpNoSize|swpNoActivate|swpFrameChanged)
	overlayProcs.once.Do(func() { overlayProcs.callback = windows.NewCallback(overlayProc) })
	old, _, _ := pGetWindowLongPtr.Call(hwnd, gwlWndProc)
	overlayProcs.before.Store(hwnd, old) // connue avant que la nouvelle reçoive un message
	pSetWindowLongPtr.Call(hwnd, gwlWndProc, overlayProcs.callback)
	pShowWindow.Call(hwnd, swShowNA)
}

var overlayProcs struct {
	once     sync.Once
	callback uintptr
	before   sync.Map // hwnd : procédure d'origine
}

// overlayProc répond « ne pas activer » à un clic, et laisse tout le reste à la procédure d'origine. Le
// style WS_EX_NOACTIVATE seul ne suffit pas : celle de la fenêtre répond « activer ».
func overlayProc(hwnd, message, wparam, lparam uintptr) uintptr {
	if message == wmMouseActivate {
		return maNoActivate
	}
	old, ok := overlayProcs.before.Load(hwnd)
	if !ok {
		return 0
	}
	r, _, _ := pCallWindowProc.Call(old.(uintptr), hwnd, message, wparam, lparam)
	return r
}

// KeepOnTop repasse devant une autre fenêtre « toujours visible » ouverte depuis.
func KeepOnTop(hwnd uintptr) {
	pSetWindowPos.Call(hwnd, hwndTopmost, 0, 0, 0, 0, swpNoMove|swpNoSize|swpNoActivate)
}

func windowRect(hwnd uintptr) rect {
	var r rect
	pGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&r)))
	return r
}

func WindowPos(hwnd uintptr) (x, y int) {
	r := windowRect(hwnd)
	return int(r.Left), int(r.Top)
}

func MoveWindow(hwnd uintptr, x, y int) {
	pSetWindowPos.Call(hwnd, 0, uintptr(x), uintptr(y), 0, 0, swpNoSize|swpNoZOrder|swpNoActivate)
}

// PlaceWindow remet la fenêtre à sa place, ou en haut à droite de l'écran principal si cette place
// n'existe plus (écran débranché) ou n'a jamais été choisie.
func PlaceWindow(hwnd uintptr, x, y int, chosen bool) {
	r := windowRect(hwnd)
	w, h := r.Right-r.Left, r.Bottom-r.Top
	if chosen {
		// Un quart de la fenêtre doit rester attrapable.
		want := rect{int32(x) + w/4, int32(y), int32(x) + w*3/4, int32(y) + h/2}
		if m, _, _ := pMonitorFromRect.Call(uintptr(unsafe.Pointer(&want)), 0); m != 0 {
			MoveWindow(hwnd, x, y)
			return
		}
	}
	var area rect
	if ok, _, _ := pSystemParametersInfo.Call(spiGetWorkArea, 0, uintptr(unsafe.Pointer(&area)), 0); ok != 0 {
		MoveWindow(hwnd, int(area.Right-w-24), int(area.Top+24))
	}
}

func WindowSize(hwnd uintptr) (w, h int) {
	r := windowRect(hwnd)
	return int(r.Right - r.Left), int(r.Bottom - r.Top)
}

// WorkArea : l'écran où se trouve la fenêtre, barre des tâches exclue. Zéros si inconnu.
func WorkArea(hwnd uintptr) (left, top, right, bottom int) {
	info := struct {
		size          uint32
		monitor, work rect
		flags         uint32
	}{size: 40}
	m, _, _ := pMonitorFromWindow.Call(hwnd, 2) // 2 : le plus proche
	if ok, _, _ := pGetMonitorInfo.Call(m, uintptr(unsafe.Pointer(&info))); ok == 0 {
		return
	}
	return int(info.work.Left), int(info.work.Top), int(info.work.Right), int(info.work.Bottom)
}

// RestoreWindow rouvre une fenêtre réduite dans la barre des tâches.
func RestoreWindow(hwnd uintptr) {
	if r, _, _ := pIsIconic.Call(hwnd); r != 0 {
		pShowWindow.Call(hwnd, swRestore)
	}
}

// KeepOnScreen ramène dans l'écran une fenêtre qui en dépasse.
func KeepOnScreen(hwnd uintptr) {
	l, t, r, b := WorkArea(hwnd)
	if r <= l {
		return
	}
	x, y := WindowPos(hwnd)
	w, h := WindowSize(hwnd)
	MoveWindow(hwnd, max(l, min(x, r-w)), max(t, min(y, b-h)))
}

// TakeKeyboard donne le clavier à la fenêtre, après un clic du joueur dedans. Rend celle qui l'avait, 0 si
// c'était déjà elle.
func TakeKeyboard(hwnd uintptr) (before uintptr) {
	before, _, _ = pGetForegroundWindow.Call()
	if hwnd == 0 || before == hwnd {
		return 0
	}
	pSetForegroundWindow.Call(hwnd)
	return before
}

// GiveKeyboard rend le clavier à to, sauf si le joueur est déjà passé ailleurs.
func GiveKeyboard(hwnd, to uintptr) {
	if now, _, _ := pGetForegroundWindow.Call(); now == hwnd && hwnd != 0 && to != 0 {
		pSetForegroundWindow.Call(to)
	}
}

func CursorPos() (x, y int) {
	var p point
	pGetCursorPos.Call(uintptr(unsafe.Pointer(&p)))
	return int(p.X), int(p.Y)
}

func CursorOver(hwnd uintptr) bool {
	x, y := CursorPos()
	r := windowRect(hwnd)
	return int32(x) >= r.Left && int32(x) < r.Right && int32(y) >= r.Top && int32(y) < r.Bottom
}

// ErrHotkeyTaken : une autre application a déjà pris ce raccourci.
var ErrHotkeyTaken = errors.New("this shortcut is already used by another application")

// RegisterHotkey appelle pressed à chaque appui sur la combinaison, où que soit le clavier. mods : somme de
// ModAlt, ModCtrl, ModShift ; key : code de touche virtuelle Windows. stop rend la combinaison.
func RegisterHotkey(mods, key uint32, pressed func()) (stop func(), err error) {
	type started struct {
		thread uint32
		err    error
	}
	ready := make(chan started)
	done := make(chan struct{})
	go func() {
		defer close(done)
		// Le raccourci appartient au thread qui l'a demandé : c'est lui qui reçoit les messages.
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		var m msg
		pPeekMessage.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0, 0) // crée la file de messages du thread
		if ok, _, _ := pRegisterHotKey.Call(0, 1, uintptr(mods|modNoRepeat), uintptr(key)); ok == 0 {
			ready <- started{err: ErrHotkeyTaken}
			return
		}
		defer pUnregisterHotKey.Call(0, 1)
		ready <- started{thread: windows.GetCurrentThreadId()}
		for {
			r, _, _ := pGetMessage.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
			if int32(r) <= 0 {
				return
			}
			if m.Message == wmHotkey {
				pressed()
			}
		}
	}()
	s := <-ready
	if s.err != nil {
		return nil, s.err
	}
	return func() {
		pPostThreadMessage.Call(uintptr(s.thread), wmQuit, 0, 0)
		<-done
	}, nil
}

// ProgramRunning : un programme de ce nom (« PokerStars.exe ») est ouvert.
func ProgramRunning(exe string) bool {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return false
	}
	defer windows.CloseHandle(snap)
	e := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
	for err = windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		if strings.EqualFold(filepath.Base(windows.UTF16ToString(e.ExeFile[:])), exe) {
			return true
		}
	}
	return false
}
