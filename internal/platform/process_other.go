//go:build !windows

package platform

import (
	"errors"
	"net/url"
	"os/exec"
	"time"
)

func Launch(exe string, args ...string) error {
	cmd := exec.Command(exe, args...)
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

func ListenQuit(func())         {}
func RequestQuit(time.Duration) {}

var (
	ErrStillRunning = errors.New("LeakPok is still running from this location")
	errNoNative     = errors.New("not available on this OS")
)

func CloseInstancesOf(string, time.Duration) error { return nil }

// Hors Windows, l'appelant se rabat sur les fonctions de Fyne.
func Notify(string, string) error { return errNoNative }
func OpenURL(*url.URL) error      { return errNoNative }
