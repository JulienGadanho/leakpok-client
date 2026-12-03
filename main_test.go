package main

import (
	"testing"
)

func TestGuiArgs(t *testing.T) {
	for _, c := range []struct {
		args               []string
		gui, tray, updated bool
	}{
		{nil, true, false, false},
		{[]string{"--tray"}, true, true, false},
		{[]string{"--updated"}, true, false, true},
		{[]string{"--updated", "--tray"}, true, true, true},
		{[]string{"send"}, false, false, false},
		{[]string{"--tray", "send"}, false, false, false},
	} {
		g, tr, u := guiArgs(c.args)
		if g != c.gui || tr != c.tray || u != c.updated {
			t.Errorf("guiArgs(%v) = %v %v %v", c.args, g, tr, u)
		}
	}
}
