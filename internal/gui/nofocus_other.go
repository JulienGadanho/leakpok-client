//go:build !windows || ci

package gui

var withoutFocus = func(f func()) { f() }
