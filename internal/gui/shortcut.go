package gui

import (
	"errors"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/driver/desktop"
	"fyne.io/fyne/v2/widget"
	"github.com/JulienGadanho/leakpok-client/internal/config"
	"github.com/JulienGadanho/leakpok-client/internal/i18n"
	"github.com/JulienGadanho/leakpok-client/internal/platform"
)

// shortcut : une combinaison globale. Toujours Maj avec Ctrl ou Alt : Ctrl seul prendrait les raccourcis
// des autres applications, et Ctrl + Alt est la touche AltGr.
type shortcut struct {
	ctrl, alt bool
	key       string // A-Z, 0-9, F1-F12
}

const defaultShortcut = "Ctrl+Shift+F"

func parseShortcut(s string) (shortcut, bool) {
	var c shortcut
	shift := false
	for _, p := range strings.Split(s, "+") {
		switch p {
		case "Ctrl":
			c.ctrl = true
		case "Alt":
			c.alt = true
		case "Shift":
			shift = true
		default:
			c.key = p
		}
	}
	return c, shift && (c.ctrl || c.alt) && c.vk() != 0
}

func (c shortcut) String() string {
	s := ""
	if c.ctrl {
		s += "Ctrl+"
	}
	if c.alt {
		s += "Alt+"
	}
	return s + "Shift+" + c.key
}

// label : « Ctrl + Maj + F ».
func (c shortcut) label() string {
	return strings.ReplaceAll(strings.Replace(c.String(), "Shift", i18n.T("Shift"), 1), "+", " + ")
}

func (c shortcut) mods() uint32 {
	m := uint32(platform.ModShift)
	if c.ctrl {
		m |= platform.ModCtrl
	}
	if c.alt {
		m |= platform.ModAlt
	}
	return m
}

// vk : code de touche virtuelle Windows, 0 si la touche n'est pas permise.
func (c shortcut) vk() uint32 {
	k := c.key
	if len(k) == 1 && (k[0] >= 'A' && k[0] <= 'Z' || k[0] >= '0' && k[0] <= '9') {
		return uint32(k[0])
	}
	for i, f := range []string{"F1", "F2", "F3", "F4", "F5", "F6", "F7", "F8", "F9", "F10", "F11", "F12"} {
		if k == f {
			return 0x70 + uint32(i)
		}
	}
	return 0
}

// shortcutEntry : un champ qui retient la combinaison tapée au lieu du texte.
type shortcutEntry struct {
	widget.Entry
	chosen func(shortcut) // combinaison permise
	wrong  func()         // combinaison refusée
}

func newShortcutEntry() *shortcutEntry {
	e := &shortcutEntry{}
	e.ExtendBaseWidget(e)
	return e
}

func (e *shortcutEntry) TypedRune(rune)          {}
func (e *shortcutEntry) TypedKey(*fyne.KeyEvent) {}

func (e *shortcutEntry) TypedShortcut(s fyne.Shortcut) {
	c, ok := s.(*desktop.CustomShortcut)
	if !ok {
		e.wrong() // copier, coller… : Ctrl sans Maj
		return
	}
	k := shortcut{ctrl: c.Modifier&fyne.KeyModifierControl != 0, alt: c.Modifier&fyne.KeyModifierAlt != 0, key: string(c.KeyName)}
	if k, ok := parseShortcut(k.String()); ok && c.Modifier&fyne.KeyModifierShift != 0 {
		e.chosen(k)
		return
	}
	e.wrong()
}

const noShortcut = "off"

// hotkeySetting : le raccourci de la mini-fenêtre, enregistré auprès de Windows et modifiable.
type hotkeySetting struct {
	cfg     *config.Config
	pressed func()
	fail    func(error)

	stop  func()
	entry *shortcutEntry
	hint  *widget.Label
	clear *widget.Button
}

func (s *hotkeySetting) view() fyne.CanvasObject {
	s.entry = newShortcutEntry()
	s.entry.SetPlaceHolder(i18n.T("No shortcut"))
	s.entry.chosen = func(k shortcut) { s.change(k.String()) }
	help := i18n.T("Press Ctrl + Shift or Alt + Shift with a letter, a digit or F1 to F12.")
	s.entry.wrong = func() { s.hint.SetText(help) }
	s.hint = wrapped(i18n.T("Opens or closes the list of your last hands above the tables. To change it, click the box and press the new keys."), true)
	s.clear = widget.NewButton(i18n.T("Remove"), func() { s.change(noShortcut) })
	s.apply()
	return container.NewVBox(container.NewBorder(nil, nil, widget.NewLabel(i18n.T("Shortcut")), s.clear, s.entry), s.hint)
}

func (s *hotkeySetting) change(v string) {
	s.hint.SetText("")
	before := s.cfg.Mini.Shortcut
	s.cfg.Mini.Shortcut = v
	if !s.apply() {
		// Pris par une autre application : l'ancien reste.
		s.cfg.Mini.Shortcut = before
		msg := s.hint.Text
		s.apply()
		s.hint.SetText(msg)
		return
	}
	if err := config.Save(s.cfg); err != nil {
		s.fail(err)
	}
}

// apply enregistre le raccourci choisi. false : Windows l'a refusé.
func (s *hotkeySetting) apply() bool {
	s.off()
	want := s.cfg.Mini.Shortcut
	if want == "" {
		want = defaultShortcut
	}
	k, ok := parseShortcut(want)
	if !ok {
		s.entry.SetText("")
		s.clear.Disable()
		return true
	}
	s.entry.SetText(k.label())
	s.clear.Enable()
	if s.cfg.Mini.Manual {
		return true // case décochée : le raccourci reste aux autres applications
	}
	stop, err := platform.RegisterHotkey(k.mods(), k.vk(), s.pressed)
	if errors.Is(err, platform.ErrHotkeyTaken) {
		s.hint.SetText(i18n.T("%s is already used by another application: choose another shortcut.", k.label()))
		return false
	}
	s.stop = stop
	return true
}

func (s *hotkeySetting) off() {
	if s.stop != nil {
		s.stop()
		s.stop = nil
	}
}
