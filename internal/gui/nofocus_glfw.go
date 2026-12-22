//go:build windows && !ci

package gui

import "github.com/go-gl/glfw/v3.4/glfw"

// withoutFocus : une fenêtre créée dans f s'affiche sans prendre le clavier, cette fois et les suivantes.
// Fyne n'a pas de réglage pour cela ; GLFW, dessous, si.
var withoutFocus = func(f func()) {
	glfw.WindowHint(glfw.FocusOnShow, glfw.False)
	defer glfw.WindowHint(glfw.FocusOnShow, glfw.True)
	f()
}
