package gui

import (
	"fmt"
	"image/color"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/driver/desktop"
	"fyne.io/fyne/v2/widget"
	"github.com/JulienGadanho/leakpok-client/internal/i18n"
	"github.com/JulienGadanho/leakpok-client/internal/live"
)

var (
	colWin  = color.NRGBA{R: 0x4c, G: 0xc3, B: 0x8a, A: 0xff}
	colLose = color.NRGBA{R: 0xe5, G: 0x6b, B: 0x6f, A: 0xff}
)

// Quatre couleurs, comme les tables de poker en ligne. Dessinées en SVG : la police de Fyne rend ♠ et ♣
// en emoji noirs, illisibles sur fond sombre.
type suit struct {
	path string
	icon fyne.Resource
	col  color.NRGBA
}

var suits = map[byte]suit{
	's': newSuit("spade", color.NRGBA{R: 0xe8, G: 0xea, B: 0xf0, A: 0xff},
		`M12 2C9 6.5 3.5 9.5 3.5 14a4.3 4.3 0 0 0 7.3 3.1L9.3 22h5.4l-1.5-4.9a4.3 4.3 0 0 0 7.3-3.1C20.5 9.5 15 6.5 12 2z`),
	'h': newSuit("heart", color.NRGBA{R: 0xf0, G: 0x5a, B: 0x5a, A: 0xff},
		`M12 21C5 15.5 2.5 12 2.5 8.3A4.9 4.9 0 0 1 12 6.3a4.9 4.9 0 0 1 9.5 2C21.5 12 19 15.5 12 21z`),
	'd': newSuit("diamond", color.NRGBA{R: 0x5a, G: 0xa9, B: 0xf5, A: 0xff}, `M12 1.5L20 12l-8 10.5L4 12z`),
	'c': newSuit("club", color.NRGBA{R: 0x5f, G: 0xc9, B: 0x6b, A: 0xff},
		`M12 2a4.5 4.5 0 0 0-3.9 6.75A4.5 4.5 0 1 0 10.8 16.3L9.3 22h5.4l-1.5-5.7a4.5 4.5 0 1 0 2.7-7.55A4.5 4.5 0 0 0 12 2z`),
}

func newSuit(name string, c color.NRGBA, path string) suit {
	return suit{path: path, col: c, icon: fyne.NewStaticResource(name+".svg", fmt.Appendf(nil,
		`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><path d="%s" fill="#%02x%02x%02x"/></svg>`,
		path, c.R, c.G, c.B))}
}

// in : la même enseigne dans une autre couleur.
func (s suit) in(name string, c color.NRGBA) suit { return newSuit(name, c, s.path) }

// rowView : une main dans la liste.
type rowView struct {
	widget.BaseWidget
	tab           *handsTab
	bg            *canvas.Rectangle
	star          *starIcon
	when, pos     *canvas.Text
	stack, result *canvas.Text
	ranks         [2]*canvas.Text
	suits         [2]*canvas.Image
	tour          *widget.Label
	content       *fyne.Container
}

var _ desktop.Hoverable = (*rowView)(nil)

func newRowView(t *handsTab) *rowView {
	text := func() *canvas.Text {
		c := canvas.NewText("", colForeground)
		c.TextSize = 13
		return c
	}
	r := &rowView{tab: t, bg: canvas.NewRectangle(color.Transparent), when: text(), pos: text(), stack: text(),
		result: text(), tour: widget.NewLabel("")}
	r.bg.CornerRadius = 6
	r.star = &starIcon{host: r.tab, size: 20}
	r.star.ExtendBaseWidget(r.star)
	r.when.Color = colMuted
	for i := range r.ranks {
		r.ranks[i] = text()
		r.ranks[i].TextStyle, r.ranks[i].TextSize = fyne.TextStyle{Bold: true}, 15
		r.ranks[i].Alignment = fyne.TextAlignTrailing
		r.suits[i] = canvas.NewImageFromResource(nil)
		r.suits[i].FillMode = canvas.ImageFillContain
		r.suits[i].SetMinSize(fyne.NewSize(12, 12))
	}
	r.result.Alignment = fyne.TextAlignTrailing
	r.tour.Truncation = fyne.TextTruncateEllipsis
	r.tour.Importance = widget.LowImportance
	r.content = container.NewStack(r.bg,
		container.New(rowLayout{}, r.star, r.when, r.ranks[0], r.suits[0], r.ranks[1], r.suits[1], r.pos, r.stack, r.tour, r.result))
	r.ExtendBaseWidget(r)
	return r
}

func (r *rowView) CreateRenderer() fyne.WidgetRenderer { return widget.NewSimpleRenderer(r.content) }

func (r *rowView) MouseIn(*desktop.MouseEvent)    { r.tab.lastMove = time.Now() }
func (r *rowView) MouseMoved(*desktop.MouseEvent) { r.tab.lastMove = time.Now() }
func (r *rowView) MouseOut()                      {}

func (r *rowView) set(x handRow) {
	h := x.hand
	r.bg.FillColor = color.Transparent
	if h.UID == r.tab.selected {
		r.bg.FillColor = colHover
	}
	r.bg.Refresh()
	r.star.uid, r.star.on, r.star.off = h.UID, x.star, r.tab.starOff
	r.star.Refresh()

	r.when.Text = h.PlayedAt.Local().Format("15:04")
	if time.Since(h.PlayedAt) > live.Window {
		r.when.Text = h.PlayedAt.Local().Format("02/01")
	}
	for i, card := range h.Hole {
		r.ranks[i].Text = ""
		r.suits[i].Hidden = len(card) != 2
		if len(card) == 2 {
			s := suits[card[1]]
			r.ranks[i].Text, r.ranks[i].Color, r.suits[i].Resource = card[:1], s.col, s.icon
		}
		r.ranks[i].Refresh()
		r.suits[i].Refresh()
	}
	r.pos.Text, r.stack.Text, r.result.Text = "", "", ""
	name := i18n.T("Starred on another computer")
	if x.known {
		r.pos.Text = h.Position
		r.stack.Text = bbText(h.StackBB, false)
		r.result.Text = bbText(h.ResultBB, true)
		name = strings.Join(nonEmpty(h.BuyIn, h.Tournament), "  ")
	}
	if x.star && x.entry.PlayersLeft != nil {
		name = i18n.T("%d left", *x.entry.PlayersLeft) + "  ·  " + name
	}
	if h.Final {
		name = i18n.T("Final table") + "  ·  " + name
	}
	r.tour.SetText(name)
	r.result.Color = colMuted
	if h.ResultBB >= 0.05 {
		r.result.Color = colWin
	} else if h.ResultBB <= -0.05 && !h.Folded {
		r.result.Color = colLose
	}
	for _, c := range []*canvas.Text{r.when, r.pos, r.stack, r.result} {
		c.Refresh()
	}
}

// rowLayout : colonnes de largeur fixe, le tournoi prend ce qui reste.
type rowLayout struct{}

// étoile, heure, deux cartes (valeur, couleur), position, tapis, tournoi, résultat
var rowWidths = []float32{36, 44, 12, 14, 14, 14, 50, 58, 0, 66}

const (
	tourColumn = 8
	posColumn  = 6
	posGap     = 10
)

func (rowLayout) MinSize([]fyne.CanvasObject) fyne.Size { return fyne.NewSize(420, 34) }

func (rowLayout) Layout(o []fyne.CanvasObject, size fyne.Size) {
	free := size.Width - 8 - posGap
	for _, w := range rowWidths {
		free -= w
	}
	x := float32(0)
	for i, c := range o {
		w := rowWidths[i]
		if i == tourColumn {
			w = max(free, 0)
		}
		if i == posColumn {
			x += posGap
		}
		h := c.MinSize().Height
		c.Resize(fyne.NewSize(w, h))
		c.Move(fyne.NewPos(x, (size.Height-h)/2))
		x += w
	}
}

// starHost : ce qui porte une étoile (onglet Mains, ligne au-dessus des tables).
type starHost interface {
	toggleStar(uid string)
	moved() // la souris est dessus
	left()  // elle en sort
}

// starIcon : l'étoile cliquable, pleine ou vide.
type starIcon struct {
	widget.BaseWidget
	host    starHost
	uid     string
	on, off bool
	size    float32
	img     *canvas.Image
}

var _ desktop.Hoverable = (*starIcon)(nil)
var _ desktop.Cursorable = (*starIcon)(nil)

func starSVG(name, fill, stroke string) fyne.Resource {
	return fyne.NewStaticResource(name, []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24">`+
		`<path d="M12 2.6l2.9 5.9 6.5.95-4.7 4.58 1.1 6.47L12 17.45 6.2 20.5l1.1-6.47L2.6 9.45l6.5-.95z" fill="`+
		fill+`" stroke="`+stroke+`" stroke-width="1.6" stroke-linejoin="round"/></svg>`))
}

var (
	starFull     = starSVG("star-full.svg", "#f5c542", "#f5c542")
	starEmpty    = starSVG("star-empty.svg", "none", "#8b94a8")
	starDisabled = starSVG("star-disabled.svg", "none", "#39425a")
)

func (s *starIcon) image() fyne.Resource {
	switch {
	case s.on:
		return starFull
	case s.off:
		return starDisabled
	}
	return starEmpty
}

func (s *starIcon) CreateRenderer() fyne.WidgetRenderer {
	s.img = canvas.NewImageFromResource(s.image())
	s.img.FillMode = canvas.ImageFillContain
	return widget.NewSimpleRenderer(container.NewCenter(container.NewGridWrap(fyne.NewSize(s.size, s.size), s.img)))
}

func (s *starIcon) MinSize() fyne.Size { return fyne.NewSize(36, 34) }

func (s *starIcon) Refresh() {
	if s.img != nil {
		s.img.Resource = s.image()
		s.img.Refresh()
	}
}

func (s *starIcon) Tapped(*fyne.PointEvent)        { s.host.toggleStar(s.uid) }
func (s *starIcon) Cursor() desktop.Cursor         { return desktop.PointerCursor }
func (s *starIcon) MouseIn(*desktop.MouseEvent)    { s.host.moved() }
func (s *starIcon) MouseMoved(*desktop.MouseEvent) { s.host.moved() }
func (s *starIcon) MouseOut()                      { s.host.left() }
