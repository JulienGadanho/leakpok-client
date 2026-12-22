//go:build windows

package platform

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

const vkF24 = 0x87 // touche absente des claviers : ne gêne personne pendant le test

func TestHotkeyIsReleased(t *testing.T) {
	for range 2 {
		stop, err := RegisterHotkey(ModCtrl|ModShift, vkF24, func() {})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := RegisterHotkey(ModCtrl|ModShift, vkF24, func() {}); !errors.Is(err, ErrHotkeyTaken) {
			t.Fatalf("same shortcut twice: %v", err)
		}
		stop()
	}
}

func TestProgramRunning(t *testing.T) {
	exe, _ := os.Executable()
	if !ProgramRunning(filepath.Base(exe)) || ProgramRunning("leakpok-no-such-program.exe") {
		t.Fatal("wrong answer")
	}
}
