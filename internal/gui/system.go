package gui

import (
	"errors"
	"net/url"
	"runtime"

	"fyne.io/fyne/v2"
	"github.com/JulienGadanho/leakpok-client/internal/i18n"
	"github.com/JulienGadanho/leakpok-client/internal/platform"
	"github.com/JulienGadanho/leakpok-client/internal/swap"
)

// AppID : identifiant de l'application pour Fyne et pour Windows (notifications).
const AppID = "com.leakpok.agent"

// notify : notification système au nom de LeakPok, sans bloquer l'interface.
//
// Sous Windows, jamais par a.SendNotification : Fyne y passe par un script PowerShell écrit
// dans %TEMP% et lancé avec « -ExecutionPolicy Bypass », que les antivirus bloquent comme un
// comportement de téléchargeur malveillant. platform.Notify utilise l'icône de la zone de
// notification ; si elle n'est pas là, la notification est simplement omise.
func notify(a fyne.App, msg string) {
	go func() {
		if err := platform.Notify("LeakPok", msg); err != nil && runtime.GOOS != "windows" {
			a.SendNotification(fyne.NewNotification("LeakPok", msg))
		}
	}()
}

// openURL : navigateur par défaut. Sous Windows par ShellExecute, pas par « rundll32 url.dll »
// (ce que fait Fyne), autre motif repéré par les heuristiques antivirus.
func openURL(a fyne.App, u *url.URL) {
	if u == nil {
		return
	}
	if err := platform.OpenURL(u); err != nil && runtime.GOOS != "windows" {
		a.OpenURL(u)
	}
}

// installErrorText : un échec d'installation ou de mise à jour expliqué à l'utilisateur, plutôt
// que l'erreur système brute. Dans tous ces cas, rien n'a été modifié.
func installErrorText(err error) string {
	switch {
	case errors.Is(err, platform.ErrStillRunning):
		return i18n.T("LeakPok is still open from its installation folder and could not be closed. " +
			"Quit it (right-click its icon in the notification area, then Quit) and start the installation again.")
	case errors.Is(err, swap.ErrLocked):
		return i18n.T("Your antivirus is scanning or blocking LeakPok, so it could not be installed. Nothing was " +
			"changed. Close LeakPok and start the installation again in a minute. If it keeps failing, add an " +
			"exception for LeakPok in your antivirus: the app is signed by SecureMyData and its code is public.")
	}
	return i18n.T("Installation failed: %v", err)
}
