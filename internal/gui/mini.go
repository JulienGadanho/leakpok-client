package gui

import (
	"image/color"
	"math"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/driver"
	"fyne.io/fyne/v2/driver/desktop"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
	"github.com/JulienGadanho/leakpok-client/internal/i18n"
	"github.com/JulienGadanho/leakpok-client/internal/live"
	"github.com/JulienGadanho/leakpok-client/internal/platform"
)

const (
	// idleAfter : sans nouvelle main depuis ce délai, la session est finie.
	idleAfter = 8 * time.Minute
	miniShown = 5  // lignes visibles
	miniHands = 40 // les autres en faisant défiler, pour étoiler une main un peu plus tard
	// miniCalm : souris posée sur la mini-fenêtre, ses lignes ne bougent plus. Borné : une souris oubliée
	// là ne doit pas la figer toute la session.
	miniCalm = 10 * time.Second
)

// noOverlay : rooms dont les règles interdisent les outils tiers ou les fenêtres de mains pendant le jeu
// (GGPoker, Security & Ecology Policy ; CoinPoker, règles de juin 2026). Leurs mains n'ouvrent pas la
// mini-fenêtre et n'y paraissent pas ; elles restent dans l'onglet Mains.
var noOverlay = map[string]bool{"gg": true, "coinpoker": true}

// session décide si la mini-fenêtre se montre : la case « Voir les mains en jeu » du logiciel, et rien d'autre.
type session struct {
	on    bool // la case
	last  time.Time
	asked time.Time // affichée par le joueur, case ou raccourci : le délai repart de là
}

func (s *session) playing(now time.Time) bool { return !s.last.IsZero() && now.Sub(s.last) < idleAfter }

func (s *session) played(at time.Time) {
	if at.After(s.last) {
		s.last = at
	}
}

func (s *session) visible(now time.Time) bool {
	return s.on && (s.playing(now) || !s.asked.IsZero() && now.Sub(s.asked) < idleAfter)
}

func (s *session) set(on bool, now time.Time) { s.on, s.asked = on, now }

// miniWindow : les dernières mains au-dessus des tables, avec leur étoile. Thread de l'interface.
type miniWindow struct {
	session
	tab       *handsTab
	hands     func() []live.Hand
	last      func(skip map[string]bool) time.Time
	newWindow func() fyne.Window // sans bordure
	openApp   func()             // le logiciel en grand, sur ses mains

	// Gardé d'un lancement à l'autre.
	x, y   int
	placed bool // x, y choisis par le joueur
	save   func()

	over func() bool // la souris est sur la fenêtre

	win      fyne.Window
	hwnd     uintptr
	shown    bool
	rows     []handRow
	views    []*miniRow
	scroll   *container.Scroll
	pad      *playersPad
	title    *canvas.Text
	empty    *widget.Label
	list     *fyne.Container
	open     bool // liste ouverte ; sinon, l'icône seule
	right    bool // liste ouverte vers la gauche, icône à droite
	lastMove time.Time
	waiting  bool
}

func (m *miniWindow) moved() { m.lastMove = time.Now() }

func (m *miniWindow) toggleStar(uid string) {
	m.moved()
	for i := range m.rows {
		if m.rows[i].hand.UID == uid {
			h := m.rows[i].hand
			m.tab.flip(h)
			m.paint() // sans changer les lignes, la souris est dessus
			if _, on := m.tab.store.All()[uid]; on {
				if !h.Final { // sinon déjà rempli
					m.ask(h)
				}
			} else if m.pad.hand.UID == uid {
				m.pad.skip()
			}
			return
		}
	}
}

// ask : combien de joueurs restent ? Pas dans un spin, ils sont tous à la table.
func (m *miniWindow) ask(h live.Hand) {
	if h.Spin() {
		return
	}
	m.pad.ask(h, m.tab.store.All()[h.UID].PlayersLeft)
	m.list.Refresh() // place le pavé en bas : un élément masqué n'est pas mis en page
}

// later exécute f sur le fil de l'interface dans d. Remplacé dans les tests, dont le pilote n'a pas ce fil.
var later = func(d time.Duration, f func()) { time.AfterFunc(d, func() { fyne.Do(f) }) }

// check : la case du logiciel.
func (m *miniWindow) check(on bool) {
	m.set(on, time.Now())
	m.update()
}

// shortcut ouvre la liste des mains, ou la réduit à son icône. Il ne fait pas disparaître l'icône.
func (m *miniWindow) shortcut() {
	if !m.on {
		return
	}
	open := !m.shown || !m.open
	m.asked = time.Now()
	m.update()
	m.expand(open)
}

// update : une main est arrivée, une étoile a changé, ou du temps a passé.
func (m *miniWindow) update() {
	now := time.Now()
	if at := m.last(noOverlay); !at.IsZero() {
		m.played(at)
	}
	if !m.visible(now) {
		if m.shown {
			m.expand(false) // elle reviendra en icône
			m.shown = false
			m.win.Hide()
		}
		return
	}
	if m.win == nil {
		m.build()
	}
	top, loaded := "", false
	if !m.shown || !m.held() {
		if len(m.rows) > 0 {
			top = m.rows[0].hand.UID
		}
		m.load()
		loaded = true
	} else if !m.waiting {
		m.waiting = true
		later(time.Second, func() {
			m.waiting = false
			m.update()
		})
	}
	m.paint()
	if loaded {
		m.settle(top)
	}
	if !m.shown {
		m.show()
	} else {
		platform.KeepOnTop(m.hwnd)
	}
}

// held : la souris est sur les mains et a bougé il y a peu.
func (m *miniWindow) held() bool {
	since := time.Since(m.lastMove)
	return since < calm || since < miniCalm && m.over()
}

func (m *miniWindow) load() {
	m.rows = m.rows[:0]
	for _, h := range m.hands() {
		if len(m.rows) == miniHands {
			break
		}
		if !noOverlay[h.Room] {
			m.rows = append(m.rows, handRow{hand: h, known: true})
		}
	}
}

// settle : une fois les lignes à jour. Le joueur qui a fait défiler garde les mêmes mains sous les yeux
// quand d'autres arrivent ; dès que sa souris est ailleurs, la liste revient aux dernières.
func (m *miniWindow) settle(top string) {
	y := float32(0)
	if m.scroll.Offset.Y > 0 && m.over() {
		y = m.scroll.Offset.Y
		for i := range m.rows {
			if m.rows[i].hand.UID == top {
				y += miniRowHeight * float32(i)
				break
			}
		}
	}
	m.scroll.Content.Refresh()
	m.scroll.ScrollToOffset(fyne.NewPos(0, y))
}

func (m *miniWindow) paint() {
	if m.win == nil {
		return
	}
	stars := m.tab.store.All()
	for i, v := range m.views {
		if i >= len(m.rows) {
			v.Hide()
			continue
		}
		h := m.rows[i].hand
		e, star := stars[h.UID]
		v.set(h, star, m.tab.starOff, e.PlayersLeft)
		v.Show()
	}
	m.title.Text = "LeakPok"
	if m.playing(time.Now()) {
		m.title.Text = i18n.T("Playing")
	}
	m.title.Refresh()
	if len(m.rows) == 0 {
		m.empty.Show()
	} else {
		m.empty.Hide()
	}
}

func (m *miniWindow) show() {
	m.shown = true
	if m.hwnd != 0 {
		m.win.Show() // Fyne la remet où elle était
		m.place()
		platform.KeepOnTop(m.hwnd)
		return
	}
	withoutFocus(m.win.Show)
	if n, ok := m.win.(driver.NativeWindow); ok {
		n.RunNative(func(ctx any) {
			if c, ok := ctx.(driver.WindowsWindowContext); ok {
				m.hwnd = c.HWND
			}
		})
	}
	if m.hwnd != 0 {
		platform.MakeOverlay(m.hwnd)
		m.place()
	}
}

// place met l'icône à sa place, ou dans un écran qui existe encore si le sien a été débranché.
func (m *miniWindow) place() {
	if m.hwnd != 0 {
		platform.PlaceWindow(m.hwnd, m.x, m.y, m.placed)
		m.x, m.y = platform.WindowPos(m.hwnd)
	}
}

func (m *miniWindow) build() {
	m.win = m.newWindow()
	if m.over == nil {
		m.over = func() bool { return platform.CursorOver(m.hwnd) }
	}
	m.win.SetTitle("LeakPok")
	m.win.SetPadded(false)
	m.win.SetCloseIntercept(func() {}) // Alt + F4 : seule la case la ferme

	m.title = canvas.NewText("", colMuted)
	m.title.TextSize = 12
	m.empty = wrapped(i18n.T("Your next tournament hand will appear here."), true)
	m.empty.SizeName = theme.SizeNameCaptionText
	list := container.New(layout.NewCustomPaddedVBoxLayout(0))
	for range miniHands {
		v := newMiniRow(m)
		m.views = append(m.views, v)
		list.Add(v)
	}
	m.scroll = container.NewVScroll(list)
	m.scroll.SetMinSize(fyne.NewSize(miniWidth, miniRowHeight*miniShown))
	m.scroll.OnScrolled = func(fyne.Position) { m.moved() }
	m.pad = newPlayersPad(func(h live.Hand, n int) {
		m.tab.setPlayers(h, n)
		m.paint()
	})
	var before uintptr // la table, à qui rendre le clavier
	m.pad.field.take = func() {
		if w := platform.TakeKeyboard(m.hwnd); w != 0 {
			before = w
		}
	}
	m.pad.field.give = func() {
		platform.GiveKeyboard(m.hwnd, before)
		before = 0
	}
	m.list = container.NewStack(m.scroll, m.empty, container.NewBorder(nil, m.pad, nil, nil))
	m.fit(false)
}

// logo : l'icône posée au-dessus des tables. Un clic ouvre la liste, un autre la referme.
func (m *miniWindow) logo(size float32) fyne.CanvasObject {
	return newIconTap(size, size-6, fyne.NewStaticResource("mini-logo.png", iconPNG), func() { m.expand(!m.open) })
}

// fit dessine la fenêtre : l'icône seule, ou la liste avec l'icône dans un coin (right : à droite).
func (m *miniWindow) fit(right bool) {
	view := framed(newDragArea(m, m.logo(logoSize)), iconFrame)
	if m.open {
		openBtn := newIconTap(listLogo, 14, openIcon, m.openApp)
		var left, rightSide fyne.CanvasObject = m.logo(listLogo), openBtn
		if right { // en miroir : l'icône reste sous la souris
			left, rightSide = rightSide, left
		}
		header := newDragArea(m, container.NewBorder(nil, nil, left, rightSide, container.New(inset{left: 5}, m.title)))
		view = framed(container.NewBorder(header, nil, nil, nil, m.list), listFrame)
	}
	m.win.SetContent(view)
	m.win.Resize(view.MinSize())
}

// expand ouvre ou referme la liste sans que l'icône bouge sous la souris : près du bord droit de l'écran,
// la liste s'ouvre vers la gauche.
func (m *miniWindow) expand(on bool) {
	if on == m.open {
		return
	}
	m.open = on
	if !on {
		m.pad.leave()
		m.fit(false)
		m.place()
		return
	}
	m.place()
	m.load()
	m.paint()
	m.settle("")
	m.scroll.ScrollToTop()
	m.fit(false)
	left, top, right, bottom := platform.WorkArea(m.hwnd)
	w, h := platform.WindowSize(m.hwnd)
	x, y := m.x, m.y
	m.right = right > left && x+w > right
	if m.right {
		m.fit(true)
		x += m.iconWidth() - w
	}
	if right > left && bottom > top {
		x, y = max(x, left), max(min(y, bottom-h), top)
	}
	platform.MoveWindow(m.hwnd, x, y)
}

// iconWidth : largeur de la fenêtre réduite à son icône, en pixels de l'écran où elle est.
func (m *miniWindow) iconWidth() int {
	return int(math.Round(float64((logoSize + 2*iconFrame) * m.win.Canvas().Scale())))
}

// dropped : la fenêtre vient d'être déplacée. x, y sont toujours la place de l'icône.
func (m *miniWindow) dropped() {
	m.x, m.y = platform.WindowPos(m.hwnd)
	if m.open && m.right {
		w, _ := platform.WindowSize(m.hwnd)
		m.x += w - m.iconWidth()
	}
	m.placed = true
	m.save()
}

// ── Éléments de la mini-fenêtre ─────────────────────────────────────────────────────────────────

// framed : un cadre plein, doré comme le logo, que les tables sombres ou vertes ne cachent pas. Fixe : rien
// ne doit attirer l'œil pendant le jeu.
func framed(o fyne.CanvasObject, width float32) fyne.CanvasObject {
	frame := canvas.NewRectangle(colBrand)
	frame.CornerRadius = 8 // arrondi des fenêtres de Windows 11
	bg := canvas.NewRectangle(colBackground)
	bg.CornerRadius = 8 - width/2
	return container.NewStack(frame, container.New(inset{all: width}, container.NewStack(bg, o)))
}

type inset struct{ left, all float32 }

func (i inset) MinSize(o []fyne.CanvasObject) fyne.Size {
	return o[0].MinSize().AddWidthHeight(max(i.left, i.all)+i.all, 2*i.all)
}

func (i inset) Layout(o []fyne.CanvasObject, s fyne.Size) {
	l := max(i.left, i.all)
	o[0].Move(fyne.NewPos(l, i.all))
	o[0].Resize(fyne.NewSize(s.Width-l-i.all, s.Height-2*i.all))
}

const (
	logoSize  = 40 // seule au-dessus des tables : compacte, c'est le cadre doré qui la fait voir
	listLogo  = 32 // dans le coin de la liste ouverte
	iconFrame = 3
	listFrame = 2
)

// dragArea déplace la fenêtre. La position vient de Windows : celle de Fyne est relative à la fenêtre, qui
// bouge en même temps.
type dragArea struct {
	widget.BaseWidget
	mini           *miniWindow
	content        fyne.CanvasObject
	moving         bool
	fromX, fromY   int
	mouseX, mouseY int
}

var _ fyne.Draggable = (*dragArea)(nil)

func newDragArea(m *miniWindow, content fyne.CanvasObject) *dragArea {
	d := &dragArea{mini: m, content: content}
	d.ExtendBaseWidget(d)
	return d
}

func (d *dragArea) CreateRenderer() fyne.WidgetRenderer { return widget.NewSimpleRenderer(d.content) }

func (d *dragArea) Dragged(*fyne.DragEvent) {
	x, y := platform.CursorPos()
	if !d.moving {
		d.moving = true
		d.fromX, d.fromY = platform.WindowPos(d.mini.hwnd)
		d.mouseX, d.mouseY = x, y
	}
	platform.MoveWindow(d.mini.hwnd, d.fromX+x-d.mouseX, d.fromY+y-d.mouseY)
}

func (d *dragArea) DragEnd() {
	if !d.moving {
		return
	}
	d.moving = false
	d.mini.dropped()
}

// iconTap : petit bouton carré.
type iconTap struct {
	widget.BaseWidget
	size, img float32
	bg        *canvas.Rectangle
	res       fyne.Resource
	tap       func()
}

var _ desktop.Hoverable = (*iconTap)(nil)

// colBrand : le doré du logo, pour que l'icône se détache des tables.
var colBrand = color.NRGBA{0xe4, 0xcf, 0x94, 0xff}

var openIcon = fyne.NewStaticResource("mini-open.svg", []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24">`+
	`<path d="M14 4h6v6M20 4l-8 8M10 5H4v15h15v-6" fill="none" stroke="#c5cbd8" stroke-width="2" stroke-linecap="round"/></svg>`))

func newIconTap(size, img float32, res fyne.Resource, tap func()) *iconTap {
	b := &iconTap{size: size, img: img, res: res, tap: tap, bg: canvas.NewRectangle(color.Transparent)}
	b.bg.CornerRadius = 5
	b.ExtendBaseWidget(b)
	return b
}

func (b *iconTap) CreateRenderer() fyne.WidgetRenderer {
	img := canvas.NewImageFromResource(b.res)
	img.FillMode = canvas.ImageFillContain
	return widget.NewSimpleRenderer(container.NewStack(b.bg,
		container.NewCenter(container.NewGridWrap(fyne.NewSize(b.img, b.img), img))))
}
func (b *iconTap) MinSize() fyne.Size             { return fyne.NewSize(b.size, b.size) }
func (b *iconTap) Tapped(*fyne.PointEvent)        { b.tap() }
func (b *iconTap) MouseIn(*desktop.MouseEvent)    { b.bg.FillColor = colHover; b.bg.Refresh() }
func (b *iconTap) MouseMoved(*desktop.MouseEvent) {}
func (b *iconTap) MouseOut()                      { b.bg.FillColor = color.Transparent; b.bg.Refresh() }
