//go:build windows

package platform

import (
	"os"

	"golang.org/x/sys/windows/registry"
)

// Autostart Windows : valeur dans HKCU\...\Run (par-utilisateur, pas d'admin requis).
// L'app démarre avec --tray : présente dans la zone de notification, fenêtre cachée.
const autostartKey = `Software\Microsoft\Windows\CurrentVersion\Run`

const autostartName = "LeakPokImport"

// legacyAutostartName : nom d'avant le rebranding leakpok.com — migré au lancement.
const legacyAutostartName = "LeakFinderImport"

func AutostartSupported() bool { return true }

// MigrateAutostart : si l'ancienne valeur Run (LeakFinderImport) existe, la remplacer par la
// nouvelle — elle pointe vers un exe qui n'existe plus après le renommage.
func MigrateAutostart() {
	k, err := registry.OpenKey(registry.CURRENT_USER, autostartKey, registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		return
	}
	defer k.Close()
	if _, _, err := k.GetStringValue(legacyAutostartName); err != nil {
		return // rien à migrer
	}
	k.DeleteValue(legacyAutostartName)
	if exe, err := os.Executable(); err == nil {
		k.SetStringValue(autostartName, `"`+exe+`" --tray`)
	}
}

func AutostartEnabled() bool {
	k, err := registry.OpenKey(registry.CURRENT_USER, autostartKey, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	_, _, err = k.GetStringValue(autostartName)
	return err == nil
}

func SetAutostart(enable bool) error {
	k, err := registry.OpenKey(registry.CURRENT_USER, autostartKey, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	if !enable {
		err := k.DeleteValue(autostartName)
		if err == registry.ErrNotExist {
			return nil
		}
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	return k.SetStringValue(autostartName, `"`+exe+`" --tray`)
}

// SetAutostartFor : démarrage avec Windows sur un autre exe que celui qui tourne (installation :
// la copie installée remplace le fichier téléchargé).
func SetAutostartFor(exe string) error {
	k, err := registry.OpenKey(registry.CURRENT_USER, autostartKey, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	return k.SetStringValue(autostartName, `"`+exe+`" --tray`)
}
