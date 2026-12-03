package main

import (
	"testing"

	"github.com/JulienGadanho/leakpok-client/internal/gui"
)

func TestGuiArgs(t *testing.T) {
	for _, c := range []struct {
		args     []string
		opts     gui.Options
		wait, ok bool
	}{
		{nil, gui.Options{}, false, true},
		{[]string{"--tray"}, gui.Options{Hidden: true}, false, true},
		{[]string{"--updated"}, gui.Options{Updated: true}, true, true},
		{[]string{"--updated", "--tray"}, gui.Options{Hidden: true, Updated: true}, true, true},
		{[]string{"--restart"}, gui.Options{}, true, true},
		{[]string{"--restart", "--installed", "--tray"}, gui.Options{Hidden: true, Installed: true}, true, true},
		{[]string{"send"}, gui.Options{}, false, false},
		{[]string{"--uninstall"}, gui.Options{}, false, false},
		{[]string{"--tray", "send"}, gui.Options{}, false, false},
	} {
		opts, wait, ok := guiArgs(c.args)
		if opts != c.opts || wait != c.wait || ok != c.ok {
			t.Errorf("guiArgs(%v) = %+v %v %v", c.args, opts, wait, ok)
		}
	}
}
