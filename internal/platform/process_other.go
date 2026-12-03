//go:build !windows

package platform

import (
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
