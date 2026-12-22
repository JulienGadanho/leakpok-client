package gui

import (
	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/widget"
)

// scaleWatch redonne sa taille à la fenêtre quand elle passe sur un écran d'une autre échelle. Fyne garde
// alors l'ancienne taille en pixels d'une fenêtre à taille fixe : le contenu n'en occupe plus qu'un coin.
// Fyne rafraîchit tout le contenu à ce moment-là, y compris ce widget invisible.
type scaleWatch struct {
	widget.BaseWidget
	win    fyne.Window
	size   fyne.Size
	scale  float32
	resize func(fyne.Size)
}

func newScaleWatch(w fyne.Window, size fyne.Size) *scaleWatch {
	s := &scaleWatch{win: w, size: size, resize: w.Resize}
	s.ExtendBaseWidget(s)
	return s
}

func (s *scaleWatch) CreateRenderer() fyne.WidgetRenderer {
	return widget.NewSimpleRenderer(canvas.NewRectangle(nil))
}

func (s *scaleWatch) Refresh() { s.check(s.win.Canvas().Scale()) }

func (s *scaleWatch) check(scale float32) {
	before := s.scale
	s.scale = scale
	if before == 0 || before == scale {
		return
	}
	s.resize(s.size)
	// Windows peut remettre l'ancienne taille tant que la souris tient la fenêtre : une seconde fois,
	// quand la boucle de l'interface reprend, donc au relâchement.
	go fyne.Do(func() { s.resize(s.size) })
}

// wrap : à poser autour de tout contenu de la fenêtre.
func (s *scaleWatch) wrap(o fyne.CanvasObject) fyne.CanvasObject { return container.NewStack(s, o) }
