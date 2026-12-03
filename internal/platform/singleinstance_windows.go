//go:build windows

package platform

import (
	"time"

	"github.com/JulienGadanho/leakpok-client/internal/i18n"

	"golang.org/x/sys/windows"
)

// Une seule instance GUI à la fois : mutex nommé par-session Windows. Sans ça, l'autostart +
// un double-clic sur l'exe donneraient deux apps dans le tray, deux watchers, deux notifications.
// La CLI (sous-commandes) n'est volontairement PAS soumise au mutex — un `send` en terminal
// pendant que la GUI tourne est inoffensif (dédup par manifeste côté serveur).
const instanceMutexName = `Local\LeakPokImport`

// AcquireSingleInstance tente de prendre le mutex. ok=false → une instance tourne déjà :
// on prévient l'utilisateur (l'app existante est peut-être juste cachée dans le tray) et
// l'appelant doit quitter. Le mutex est libéré par l'OS à la mort du process — pas de release
// explicite à gérer. wait > 0 (relance après mise à jour) : on laisse à l'ancienne version le
// temps de se terminer avant de conclure.
func AcquireSingleInstance(wait time.Duration) (ok bool) {
	name, err := windows.UTF16PtrFromString(instanceMutexName)
	if err != nil {
		return true // improbable ; ne jamais bloquer le lancement pour ça
	}
	deadline := time.Now().Add(wait)
	for {
		h, err := windows.CreateMutex(nil, false, name)
		if err != windows.ERROR_ALREADY_EXISTS {
			return true
		}
		// Fermer notre poignée : sinon le mutex resterait ouvert par nous et ne disparaîtrait
		// jamais, même après la fin de l'autre instance.
		windows.CloseHandle(h)
		if time.Now().After(deadline) {
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	title, _ := windows.UTF16PtrFromString("LeakPok")
	msg, _ := windows.UTF16PtrFromString(i18n.T(
		"LeakPok is already running.\n\nLook in the notification area (next to the clock) — the spade icon opens the window."))
	windows.MessageBox(0, msg, title, windows.MB_OK|windows.MB_ICONINFORMATION)
	return false
}
