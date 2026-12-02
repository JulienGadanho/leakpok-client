//go:build !windows

package main

import "errors"

// Autostart : non câblé hors Windows pour l'instant (LaunchAgents macOS / .desktop autostart
// Linux viendront avec les builds de la phase 5).
func autostartSupported() bool { return false }
func isAutostartEnabled() bool { return false }
func setAutostart(bool) error  { return errors.New("autostart not supported on this OS") }
func migrateAutostart()        {}
