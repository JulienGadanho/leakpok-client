package gui

import (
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

const (
	miniWidth     = 300
	miniRowHeight = 44
	cardWidth     = 24
	cardHeight    = 34
	// miniText : début et largeur des deux lignes de texte, entre les cartes et l'étoile.
	miniTextX = 8 + 2*cardWidth + 2 + 10
	miniTextW = miniWidth - miniTextX - 44
)

var (
	colCard  = color.NRGBA{R: 0xf6, G: 0xf5, B: 0xf0, A: 0xff}
	roomName = map[string]string{
		"winamax": "Winamax", "pokerstars": "PokerStars", "betclic": "Betclic", "gg": "GGPoker", "888poker": "888poker",
		"partygaming": "PartyPoker", "unibet": "Unibet", "ipoker": "iPoker", "coinpoker": "CoinPoker", "wpn": "WPN",
	}
	// cardSuits : les couleurs de suits, foncées pour des cartes claires.
	cardSuits = map[byte]suit{
		's': suits['s'].in("card-spade", color.NRGBA{R: 0x1d, G: 0x24, B: 0x33, A: 0xff}),
		'h': suits['h'].in("card-heart", color.NRGBA{R: 0xd8, G: 0x36, B: 0x4a, A: 0xff}),
		'd': suits['d'].in("card-diamond", color.NRGBA{R: 0x23, G: 0x78, B: 0xc9, A: 0xff}),
		'c': suits['c'].in("card-club", color.NRGBA{R: 0x2b, G: 0x8a, B: 0x4b, A: 0xff}),
	}
)

// miniRow : une main au-dessus des tables. Ses cartes, sa position et son tapis, puis l'heure et le tournoi.
type miniRow struct {
	widget.BaseWidget
	mini       *miniWindow
	hand       live.Hand
	starred    bool
	bg         *canvas.Rectangle
	cards      [2]*fyne.Container
	ranks      [2]*canvas.Text
	suits      [2]*canvas.Image
	spot, tour *canvas.Text
	final      *fyne.Container // badge « table finale »
	star       *starIcon
	content    *fyne.Container
}

var _ desktop.Hoverable = (*miniRow)(nil)
var _ starHost = (*miniRow)(nil)

func newMiniRow(m *miniWindow) *miniRow {
	r := &miniRow{mini: m, bg: canvas.NewRectangle(color.Transparent),
		spot: canvas.NewText("", colForeground), tour: canvas.NewText("", colMuted)}
	r.spot.TextSize, r.spot.TextStyle = 14, fyne.TextStyle{Bold: true}
	r.tour.TextSize = 11.5
	r.star = &starIcon{host: r, size: 18}
	r.star.ExtendBaseWidget(r.star)

	badge := canvas.NewRectangle(colBrand)
	badge.CornerRadius = 4
	short := canvas.NewText(i18n.T("FT"), colBackground)
	short.TextSize, short.TextStyle, short.Alignment = 10, fyne.TextStyle{Bold: true}, fyne.TextAlignCenter
	r.final = container.NewStack(badge, short)
	r.final.Hide()
	r.content = container.NewWithoutLayout(r.bg, r.spot, r.tour, r.star, r.final)
	put := func(o fyne.CanvasObject, x, y, w, h float32) {
		o.Move(fyne.NewPos(x, y))
		o.Resize(fyne.NewSize(w, h))
	}
	put(r.bg, 0, 0, miniWidth, miniRowHeight)
	put(r.spot, miniTextX, 4, miniTextW, 20)
	put(r.tour, miniTextX, 23, miniTextW, 16)
	put(r.star, miniWidth-42, 0, 32, miniRowHeight)
	for i := range r.cards {
		face := canvas.NewRectangle(colCard)
		face.CornerRadius = 4
		r.ranks[i] = canvas.NewText("", colCard)
		r.ranks[i].TextSize, r.ranks[i].TextStyle = 15, fyne.TextStyle{Bold: true}
		r.ranks[i].Alignment = fyne.TextAlignCenter
		r.suits[i] = canvas.NewImageFromResource(nil)
		r.suits[i].FillMode = canvas.ImageFillContain
		put(face, 0, 0, cardWidth, cardHeight)
		put(r.ranks[i], 0, 0, cardWidth, 20)
		put(r.suits[i], (cardWidth-11)/2.0, 20, 11, 11)
		r.cards[i] = container.NewWithoutLayout(face, r.ranks[i], r.suits[i])
		put(r.cards[i], 8+float32(i)*(cardWidth+2), (miniRowHeight-cardHeight)/2, cardWidth, cardHeight)
		r.content.Add(r.cards[i])
	}
	r.ExtendBaseWidget(r)
	return r
}

func (r *miniRow) CreateRenderer() fyne.WidgetRenderer { return widget.NewSimpleRenderer(r.content) }
func (r *miniRow) MinSize() fyne.Size                  { return fyne.NewSize(miniWidth, miniRowHeight) }

func (r *miniRow) MouseIn(*desktop.MouseEvent)    { r.moved() }
func (r *miniRow) MouseMoved(*desktop.MouseEvent) { r.moved() }
func (r *miniRow) MouseOut()                      { r.left() }

// Tapped : revenir sur le nombre de joueurs d'une main étoilée.
func (r *miniRow) Tapped(*fyne.PointEvent) {
	if r.starred {
		r.mini.ask(r.hand)
	}
}

func (r *miniRow) toggleStar(uid string) { r.mini.toggleStar(uid) }

func (r *miniRow) moved() {
	r.mini.moved()
	r.shade(colOverlay)
}

func (r *miniRow) left() { r.shade(color.Transparent) }

func (r *miniRow) shade(c color.Color) {
	if r.bg.FillColor != c {
		r.bg.FillColor = c
		r.bg.Refresh()
	}
}

func (r *miniRow) set(h live.Hand, star, off bool, players *int) {
	r.hand, r.starred = h, star
	r.star.uid, r.star.on, r.star.off = h.UID, star, off
	r.star.Refresh()
	for i, card := range h.Hole {
		r.cards[i].Hidden = len(card) != 2
		if len(card) == 2 {
			s := cardSuits[card[1]]
			r.ranks[i].Text, r.ranks[i].Color, r.suits[i].Resource = card[:1], s.col, s.icon
		}
		r.cards[i].Refresh()
	}
	r.spot.Text = strings.Join(nonEmpty(h.Position, bbText(h.StackBB, false)), ", ")
	when := h.PlayedAt.Local().Format("15:04")
	if time.Since(h.PlayedAt) > live.Window {
		when = h.PlayedAt.Local().Format("02/01")
	}
	left := ""
	if star && players != nil {
		left = i18n.T("%d left", *players)
	}
	r.tour.Text = fitText(strings.Join(nonEmpty(when, left, roomName[h.Room], h.Tournament), " · "), r.tour.TextSize, miniTextW)
	r.spot.Refresh()
	r.tour.Refresh()
	r.final.Resize(fyne.NewSize(24, 15))
	r.final.Move(fyne.NewPos(miniTextX+r.spot.MinSize().Width+8, 7))
	r.final.Hidden = !h.Final
	r.final.Refresh()
}

// fitText coupe un texte trop long. canvas.Text ne sait pas le faire, et widget.Label ajoute des marges.
func fitText(s string, size, width float32) string {
	fits := func(s string) bool { return fyne.MeasureText(s, size, fyne.TextStyle{}).Width <= width }
	if fits(s) {
		return s
	}
	r := []rune(s)
	for len(r) > 0 && !fits(string(r)+"…") {
		r = r[:len(r)-1]
	}
	return strings.TrimRight(string(r), " ·") + "…"
}
