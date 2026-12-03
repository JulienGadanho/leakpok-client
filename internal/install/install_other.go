//go:build !windows

package install

import (
	"errors"

	"github.com/JulienGadanho/leakpok-client/internal/config"
)

// Hors Windows : pas d'installation (les builds mac/linux n'existent pas encore).
var errUnsupported = errors.New("installation is only available on Windows")

type Options struct{ Desktop, Autostart bool }

func Supported() bool                            { return false }
func Eligible() bool                             { return false }
func IsInstalledCopy() bool                      { return false }
func Install(Options) (string, error)            { return "", errUnsupported }
func Register() error                            { return nil }
func HasDesktopShortcut() bool                   { return false }
func Route(*config.Config) (string, bool, error) { return "", false, nil }
func Uninstall() error                           { return errUnsupported }
