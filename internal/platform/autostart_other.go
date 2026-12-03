//go:build !windows

package platform

import (
	"errors"
)

// Autostart : non câblé hors Windows pour l'instant (LaunchAgents macOS / .desktop autostart
// Linux viendront avec les builds de la phase 5).
func AutostartSupported() bool { return false }

func AutostartEnabled() bool { return false }

func SetAutostart(bool) error { return errors.New("autostart not supported on this OS") }

func MigrateAutostart() {}

func SetAutostartFor(string) error { return errors.New("autostart not supported on this OS") }
