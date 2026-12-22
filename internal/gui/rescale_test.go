package gui

import (
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/widget"
)

func TestWindowKeepsItsSizeOnAnotherScreen(t *testing.T) {
	test.NewTempApp(t)
	w := test.NewTempWindow(t, nil)
	s := newScaleWatch(w, fyne.NewSize(580, 560))
	n := make(chan fyne.Size, 9)
	s.resize = func(z fyne.Size) { n <- z }
	content := s.wrap(widget.NewLabel("x"))
	w.SetContent(content)
	content.Refresh() // Fyne le fait au changement d'échelle
	if s.scale == 0 {
		t.Fatal("not told about the refresh")
	}
	s.check(s.scale)
	if len(n) != 0 {
		t.Fatal("resized without a change of scale")
	}
	s.check(s.scale * 1.3)
	for range 2 {
		if z := <-n; z != s.size {
			t.Fatalf("resized to %v", z)
		}
	}
}
