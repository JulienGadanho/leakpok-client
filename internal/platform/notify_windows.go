//go:build windows

package platform

import (
	"errors"
	"net/url"
	"os"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Notifications Windows natives.
//
// Fyne affiche ses notifications en écrivant un script PowerShell dans %TEMP% puis en le lançant
// avec « -ExecutionPolicy Bypass » : précisément ce que les antivirus repèrent chez les
// téléchargeurs malveillants (Avast : IDP.HELU.PSE97). Ici, la notification passe par l'icône que
// l'app a déjà dans la zone de notification (Shell_NotifyIcon, NIF_INFO) : Windows l'affiche comme
// une notification ordinaire de l'app, sans script ni processus supplémentaire.

var (
	shell32          = windows.NewLazySystemDLL("shell32.dll")
	pShellNotifyIcon = shell32.NewProc("Shell_NotifyIconW")
)

// notifyIconData : NOTIFYICONDATAW (version Vista et suivantes).
type notifyIconData struct {
	Size             uint32
	Wnd              windows.HWND
	ID               uint32
	Flags            uint32
	CallbackMessage  uint32
	Icon             windows.Handle
	Tip              [128]uint16
	State, StateMask uint32
	Info             [256]uint16
	Version          uint32 // union uTimeout / uVersion
	InfoTitle        [64]uint16
	InfoFlags        uint32
	GUIDItem         windows.GUID
	BalloonIcon      windows.Handle
}

const (
	nimModify              = 0x1
	nifInfo                = 0x10
	niifUser               = 0x4  // icône de l'app
	niifRespectQuietTime   = 0x80 // pas pendant une présentation, un jeu en plein écran…
	trayClassName          = "SystrayClass"
	trayIconID             = 100 // identifiant de l'icône posée par fyne.io/systray
	maxNotifyTitle, maxMsg = 63, 255
)

// ErrNoTrayIcon : l'icône de la zone de notification n'est pas (encore) là.
var ErrNoTrayIcon = errors.New("notification area icon not found")

var (
	enumOnce sync.Once
	enumCB   uintptr
	enumMu   sync.Mutex
	enumHit  windows.HWND
)

// trayWindow : la fenêtre cachée de l'icône de CE processus (fyne.io/systray). Le nom de classe
// est commun à toutes les apps Fyne : on filtre sur le numéro de processus.
func trayWindow() windows.HWND {
	enumOnce.Do(func() {
		enumCB = windows.NewCallback(func(h windows.HWND, _ uintptr) uintptr {
			var pid uint32
			windows.GetWindowThreadProcessId(h, &pid)
			if pid != uint32(os.Getpid()) {
				return 1
			}
			buf := make([]uint16, 64)
			if n, err := windows.GetClassName(h, &buf[0], int32(len(buf))); err == nil &&
				windows.UTF16ToString(buf[:n]) == trayClassName {
				enumHit = h
				return 0
			}
			return 1
		})
	})
	enumMu.Lock()
	defer enumMu.Unlock()
	enumHit = 0
	windows.EnumWindows(enumCB, nil)
	return enumHit
}

func copyUTF16(dst []uint16, s string, max int) {
	r := []rune(s)
	if len(r) > max {
		r = append(r[:max-1], '…')
	}
	u, _ := windows.UTF16FromString(string(r))
	copy(dst[:len(dst)-1], u)
}

// Notify affiche une notification Windows au nom de l'app. L'icône de la zone de notification
// peut apparaître un instant après le démarrage : on l'attend jusqu'à 5 s.
func Notify(title, msg string) error {
	var h windows.HWND
	for i := 0; i < 25; i++ {
		if h = trayWindow(); h != 0 {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	if h == 0 {
		return ErrNoTrayIcon
	}
	nid := notifyIconData{Wnd: h, ID: trayIconID, Flags: nifInfo, InfoFlags: niifUser | niifRespectQuietTime}
	nid.Size = uint32(unsafe.Sizeof(nid))
	copyUTF16(nid.InfoTitle[:], title, maxNotifyTitle)
	copyUTF16(nid.Info[:], msg, maxMsg)
	if r, _, err := pShellNotifyIcon.Call(nimModify, uintptr(unsafe.Pointer(&nid))); r == 0 {
		return err
	}
	return nil
}

// OpenURL ouvre une adresse web dans le navigateur par défaut (ShellExecute), sans passer par
// « rundll32 url.dll », autre motif classique des heuristiques antivirus. http(s) uniquement.
func OpenURL(u *url.URL) error {
	if u == nil || (u.Scheme != "https" && u.Scheme != "http") {
		return errors.New("refused URL")
	}
	verb, _ := windows.UTF16PtrFromString("open")
	target, err := windows.UTF16PtrFromString(u.String())
	if err != nil {
		return err
	}
	return windows.ShellExecute(0, verb, target, nil, nil, windows.SW_SHOWNORMAL)
}
