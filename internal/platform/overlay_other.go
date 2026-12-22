//go:build !windows

package platform

import "errors"

var ErrHotkeyTaken = errors.New("this shortcut is already used by another application")

func MakeOverlay(uintptr)                 {}
func KeepOnTop(uintptr)                   {}
func WindowPos(uintptr) (x, y int)        { return 0, 0 }
func MoveWindow(uintptr, int, int)        {}
func PlaceWindow(uintptr, int, int, bool) {}
func WindowSize(uintptr) (w, h int)       { return 0, 0 }
func WorkArea(uintptr) (l, t, r, b int)   { return 0, 0, 0, 0 }
func RestoreWindow(uintptr)               {}
func KeepOnScreen(uintptr)                {}
func TakeKeyboard(uintptr) uintptr        { return 0 }
func GiveKeyboard(uintptr, uintptr)       {}
func CursorPos() (x, y int)               { return 0, 0 }
func CursorOver(uintptr) bool             { return false }
func ProgramRunning(string) bool          { return false }

func RegisterHotkey(uint32, uint32, func()) (func(), error) { return nil, errNoNative }
