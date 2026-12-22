package gui

import (
	"image/color"
	"strconv"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/driver/desktop"
	"fyne.io/fyne/v2/widget"
	"github.com/JulienGadanho/leakpok-client/internal/i18n"
	"github.com/JulienGadanho/leakpok-client/internal/live"
)

const (
	padHeight = 46
	padLeaves = 30 * time.Second // sans réponse, la question s'efface : le joueur est dans sa main
)

// playersPad demande combien de joueurs restent, juste après une étoile. Le clavier reste à la table tant
// que le joueur ne clique pas dans le champ, et lui revient dès qu'il a répondu.
type playersPad struct {
	widget.BaseWidget
	save    func(h live.Hand, n int)
	hand    live.Hand
	before  string // réponse déjà enregistrée
	asked   int
	label   *canvas.Text
	field   *playersField
	content *fyne.Container
}

// Tappable et Hoverable : un clic à côté du champ n'atteint pas l'étoile cachée dessous.
var _ fyne.Tappable = (*playersPad)(nil)
var _ desktop.Hoverable = (*playersPad)(nil)

func newPlayersPad(save func(live.Hand, int)) *playersPad {
	p := &playersPad{save: save, label: canvas.NewText("", colMuted), field: newPlayersField()}
	p.label.TextSize = 12
	p.field.OnChanged = func(string) { p.wait() }
	p.field.OnSubmitted = func(string) { p.done() }
	p.field.cancel = p.skip
	bg, line := canvas.NewRectangle(colButton), canvas.NewRectangle(colHover)
	skip := newPadKey(i18n.T("Skip"), color.Transparent, p.skip)
	ok := newPadKey(i18n.T("OK"), colPrimary, p.done)
	p.content = container.NewWithoutLayout(bg, line, p.label, p.field, skip, ok)
	put := func(o fyne.CanvasObject, x, y, w, h float32) {
		o.Move(fyne.NewPos(x, y))
		o.Resize(fyne.NewSize(w, h))
	}
	put(bg, 0, 0, miniWidth, padHeight)
	put(line, 0, 0, miniWidth, 1)
	put(p.label, 10, 13, 110, 20)
	put(p.field, 116, 5, 74, 36)
	put(skip, 193, 10, 52, 26)
	put(ok, 247, 10, 44, 26)
	p.ExtendBaseWidget(p)
	p.Hide()
	return p
}

func (p *playersPad) CreateRenderer() fyne.WidgetRenderer { return widget.NewSimpleRenderer(p.content) }
func (p *playersPad) MinSize() fyne.Size                  { return fyne.NewSize(miniWidth, padHeight) }
func (p *playersPad) Tapped(*fyne.PointEvent)             {}
func (p *playersPad) MouseIn(*desktop.MouseEvent)         {}
func (p *playersPad) MouseMoved(*desktop.MouseEvent)      {}
func (p *playersPad) MouseOut()                           {}

// ask pose la question pour h. Une réponse commencée pour une autre main est d'abord enregistrée.
func (p *playersPad) ask(h live.Hand, before *int) {
	p.leave()
	p.hand, p.before = h, ""
	if before != nil {
		p.before = strconv.Itoa(*before)
	}
	p.say(i18n.T("Players left?"))
	p.Show()
	p.field.SetText(p.before)
	p.wait()
}

func (p *playersPad) say(s string) {
	p.label.Text = s
	p.label.Refresh()
}

// wait relance le délai au bout duquel la question s'efface.
func (p *playersPad) wait() {
	p.asked++
	asked := p.asked
	later(padLeaves, func() {
		if asked == p.asked {
			p.leave()
		}
	})
}

// done : OK ou Entrée. Sans nombre, c'est « passer ».
func (p *playersPad) done() {
	if n, err := strconv.Atoi(p.field.Text); err == nil && n < 2 {
		p.say(i18n.T("At least 2"))
		p.wait()
		return
	}
	p.leave()
}

func (p *playersPad) skip() {
	p.Hide()
	p.field.release()
}

// leave referme en gardant ce qui a été saisi.
func (p *playersPad) leave() {
	if !p.Visible() {
		return
	}
	p.skip()
	if n, err := strconv.Atoi(p.field.Text); err == nil && n >= 2 && p.field.Text != p.before {
		p.save(p.hand, n)
	}
}

// playersField : un champ qui n'accepte que des chiffres.
type playersField struct {
	widget.Entry
	cancel func()
	take   func() // demander le clavier à Windows
	give   func() // le rendre à la fenêtre qui l'avait
}

func newPlayersField() *playersField {
	f := &playersField{take: func() {}, give: func() {}}
	f.PlaceHolder = "400"
	f.ExtendBaseWidget(f)
	return f
}

// FocusGained : le joueur a cliqué dans le champ. Le nombre déjà là est sélectionné, taper le remplace.
func (f *playersField) FocusGained() {
	f.take()
	f.Entry.FocusGained()
	f.Entry.TypedShortcut(&fyne.ShortcutSelectAll{})
}

// MouseDown : reprendre le clavier à chaque clic. Pour Fyne, le champ garde le focus quand le joueur va cliquer
// sur sa table ; FocusGained ne revient pas, et les chiffres partiraient à la table.
func (f *playersField) MouseDown(e *desktop.MouseEvent) {
	f.take()
	f.Entry.MouseDown(e)
}

func (f *playersField) release() {
	if c := fyne.CurrentApp().Driver().CanvasForObject(f); c != nil && c.Focused() == f {
		c.Unfocus()
	}
	f.give()
}

func (f *playersField) TypedRune(r rune) {
	if r >= '0' && r <= '9' && (len(f.Text) < 6 || f.SelectedText() != "") {
		f.Entry.TypedRune(r)
	}
}

func (f *playersField) TypedKey(k *fyne.KeyEvent) {
	if k.Name == fyne.KeyEscape {
		f.cancel()
		return
	}
	f.Entry.TypedKey(k)
}

// TypedShortcut : pas de collage, qui pourrait apporter autre chose que des chiffres.
func (f *playersField) TypedShortcut(s fyne.Shortcut) {
	if _, paste := s.(*fyne.ShortcutPaste); !paste {
		f.Entry.TypedShortcut(s)
	}
}

// padKey : un bouton compact.
type padKey struct {
	widget.BaseWidget
	bg   *canvas.Rectangle
	text *canvas.Text
	tap  func()
}

func newPadKey(label string, fill color.Color, tap func()) *padKey {
	k := &padKey{bg: canvas.NewRectangle(fill), text: canvas.NewText(label, colForeground), tap: tap}
	k.bg.CornerRadius = 4
	k.text.TextSize, k.text.Alignment = 13, fyne.TextAlignCenter
	k.ExtendBaseWidget(k)
	return k
}

func (k *padKey) CreateRenderer() fyne.WidgetRenderer {
	return widget.NewSimpleRenderer(container.NewStack(k.bg, k.text))
}
func (k *padKey) MinSize() fyne.Size      { return fyne.NewSize(24, 24) }
func (k *padKey) Tapped(*fyne.PointEvent) { k.tap() }
