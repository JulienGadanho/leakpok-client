// Package install : l'exe s'installe lui-même, sans installateur séparé.
//
// Copie dans %LOCALAPPDATA%\Programs\LeakPok (emplacement standard d'une app par utilisateur,
// sans droits administrateur), raccourcis menu Démarrer et bureau, démarrage avec Windows, et
// une entrée dans « Applications installées » qui lance la désinstallation. L'auto-update
// remplace ensuite cet exe en place, comme avant.
package install

const (
	appName  = "LeakPok"
	exeName  = "leakpok-agent.exe"
	linkName = appName + ".lnk"
)
