package gui

import (
	"image/color"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/theme"
)

// brandTheme : palette sombre LeakPok. Fond charbon bleuté (cohérent avec l'app web et le
// wordmark blanc), accent bleu tiré de l'œil du logo. Tout le reste délègue au thème par défaut
// en variante sombre forcée — le réglage clair/sombre de l'OS n'a pas d'effet.
type brandTheme struct{ base fyne.Theme }

var (
	colBackground = color.NRGBA{R: 0x13, G: 0x17, B: 0x22, A: 0xff} // charbon bleuté
	colOverlay    = color.NRGBA{R: 0x18, G: 0x1d, B: 0x2b, A: 0xff} // cartes, menus
	colInput      = color.NRGBA{R: 0x1c, G: 0x22, B: 0x33, A: 0xff}
	colButton     = color.NRGBA{R: 0x21, G: 0x28, B: 0x3b, A: 0xff}
	colHover      = color.NRGBA{R: 0x2a, G: 0x33, B: 0x4a, A: 0xff}
	colSeparator  = color.NRGBA{R: 0x24, G: 0x2b, B: 0x3e, A: 0xff}
	colPrimary    = color.NRGBA{R: 0x3a, G: 0xa7, B: 0xe0, A: 0xff} // bleu de l'œil du requin
	colForeground = color.NRGBA{R: 0xe8, G: 0xea, B: 0xf0, A: 0xff}
	colHeaderTop  = color.NRGBA{R: 0x1b, G: 0x24, B: 0x40, A: 0xff} // haut du bandeau (dégradé vers le fond)
	// colMuted : textes secondaires (LowImportance) et désactivés. Celui du thème sombre par défaut
	// était presque invisible sur ce fond.
	colMuted = color.NRGBA{R: 0x8b, G: 0x94, B: 0xa8, A: 0xff}
)

func (t brandTheme) Color(n fyne.ThemeColorName, _ fyne.ThemeVariant) color.Color {
	switch n {
	case theme.ColorNameBackground:
		return colBackground
	case theme.ColorNameOverlayBackground, theme.ColorNameMenuBackground:
		return colOverlay
	case theme.ColorNameInputBackground:
		return colInput
	case theme.ColorNameButton:
		return colButton
	case theme.ColorNameHover:
		return colHover
	case theme.ColorNameSeparator:
		return colSeparator
	case theme.ColorNamePrimary, theme.ColorNameFocus:
		return colPrimary
	case theme.ColorNameForeground:
		return colForeground
	case theme.ColorNameDisabled:
		return colMuted
	default:
		return t.base.Color(n, theme.VariantDark)
	}
}

func (t brandTheme) Font(s fyne.TextStyle) fyne.Resource { return t.base.Font(s) }

func (t brandTheme) Icon(n fyne.ThemeIconName) fyne.Resource { return t.base.Icon(n) }

func (t brandTheme) Size(n fyne.ThemeSizeName) float32 {
	switch n {
	case theme.SizeNameInputRadius, theme.SizeNameSelectionRadius:
		return 8 // coins arrondis, moins « widget toolkit 2010 »
	case theme.SizeNamePadding:
		return 5 // un peu plus d'air que les 4 par défaut
	default:
		return t.base.Size(n)
	}
}

// roomStyle : couleur + code court par room. Préférence produit : une room s'affiche par un
// badge, jamais par son nom entier. (Évolution : vrais logos embarqués — attention au droit
// des marques pour une app distribuée.)
var roomStyles = map[string]struct {
	code string
	col  color.NRGBA
	dark bool // texte sombre (fonds clairs, ex. jaune Betclic)
}{
	"winamax":     {"WX", color.NRGBA{R: 0xe2, G: 0x00, B: 0x1a, A: 0xff}, false},
	"pokerstars":  {"PS", color.NRGBA{R: 0xb5, G: 0x1c, B: 0x28, A: 0xff}, false},
	"betclic":     {"BC", color.NRGBA{R: 0xff, G: 0xd1, B: 0x00, A: 0xff}, true},
	"ipoker":      {"IP", color.NRGBA{R: 0x0f, G: 0x8f, B: 0x8f, A: 0xff}, false},
	"partygaming": {"PG", color.NRGBA{R: 0xf7, G: 0x8a, B: 0x00, A: 0xff}, false},
}

// roomBadge : pastille arrondie colorée avec le code de la room. Room inconnue → badge neutre
// avec les 2 premières lettres.
func roomBadge(room string) fyne.CanvasObject {
	st, ok := roomStyles[strings.ToLower(room)]
	if !ok {
		code := strings.ToUpper(room)
		if len(code) > 2 {
			code = code[:2]
		}
		st.code, st.col = code, colButton
	}
	bg := canvas.NewRectangle(st.col)
	bg.CornerRadius = 6
	txt := canvas.NewText(st.code, color.NRGBA{R: 0xff, G: 0xff, B: 0xff, A: 0xff})
	if st.dark {
		txt.Color = color.NRGBA{R: 0x1a, G: 0x1a, B: 0x1a, A: 0xff}
	}
	txt.TextStyle = fyne.TextStyle{Bold: true}
	txt.TextSize = 11
	txt.Alignment = fyne.TextAlignCenter
	return container.NewGridWrap(fyne.NewSize(34, 22),
		container.NewStack(bg, container.NewCenter(txt)))
}
