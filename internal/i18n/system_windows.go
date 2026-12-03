//go:build windows

package i18n

import "golang.org/x/sys/windows"

// systemLanguages : langues d'affichage de Windows, par ordre de préférence ("fr-FR", …).
func systemLanguages() []string {
	l, err := windows.GetUserPreferredUILanguages(windows.MUI_LANGUAGE_NAME)
	if err != nil {
		return nil
	}
	return l
}
