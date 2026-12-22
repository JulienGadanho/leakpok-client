package gui

import (
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/driver/desktop"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/theme"
	"github.com/JulienGadanho/leakpok-client/internal/i18n"
	"github.com/JulienGadanho/leakpok-client/internal/live"
)

func init() {
	later = func(time.Duration, func()) {}
	withoutFocus = func(show func()) { show() } // GLFW n'est pas démarré dans les tests
}

func TestSession(t *testing.T) {
	t0 := time.Now()
	at := func(min int) time.Time { return t0.Add(time.Duration(min) * time.Minute) }
	s := session{on: true}
	check := func(min int, want bool, why string) {
		t.Helper()
		if s.visible(at(min)) != want {
			t.Fatalf("minute %d: %s", min, why)
		}
	}
	check(0, false, "nothing played yet")
	s.played(at(1))
	check(1, true, "first hand")
	check(8, true, "seven minutes without a hand")
	check(9, false, "eight minutes without a hand")
	s.played(at(15))
	check(15, true, "back with the next hand")

	s.set(false, at(16))
	check(16, false, "box unticked")
	s.played(at(60))
	check(60, false, "stays hidden, even in another session")
	s.set(true, at(100))
	check(100, true, "ticked again, without playing")
	check(107, true, "seven minutes later")
	check(108, false, "eight minutes without a hand, even ticked by the player")
	s.played(at(110))
	check(110, true, "back with the next hand")
}

func newMiniRig(t *testing.T) (*miniWindow, *handsRig) {
	r := newHandsRig(t)
	m := &miniWindow{session: session{on: true}, tab: r.handsTab, hands: func() []live.Hand { return r.live },
		last: func(skip map[string]bool) time.Time {
			for _, h := range r.live {
				if !skip[h.Room] {
					return h.PlayedAt
				}
			}
			return time.Time{}
		},
		newWindow: func() fyne.Window { return test.NewTempWindow(t, nil) }, save: func() {}}
	r.flipped = m.update
	return m, r
}

func TestMiniWindow(t *testing.T) {
	test.NewTempApp(t)
	m, r := newMiniRig(t)
	for i := range 6 {
		r.live = append(r.live, liveHand(4+i, [2]string{"Qd", "9h"}, "SB", 18, 0, false))
	}
	m.update()
	if !m.shown || len(m.rows) != len(r.live) || m.scroll.MinSize().Height != miniShown*miniRowHeight {
		t.Fatalf("shown %v, %d rows", m.shown, len(m.rows))
	}

	// Une icône seule ; un clic ouvre la liste, un autre la referme.
	logo := func() *iconTap {
		for _, o := range test.LaidOutObjects(m.win.Canvas().Content()) {
			if b, ok := o.(*iconTap); ok && (b.size == logoSize || b.size == listLogo) {
				return b
			}
		}
		t.Fatal("no icon")
		return nil
	}
	if m.open || m.win.Canvas().Content().MinSize().Width > logoSize+2*iconFrame {
		t.Fatal("must start as a small icon")
	}
	test.Tap(logo())
	if !m.open || m.win.Canvas().Content().MinSize().Width < miniWidth {
		t.Fatal("the icon must open the list")
	}
	test.Tap(logo())
	if m.open {
		t.Fatal("the icon must close the list")
	}
	test.Tap(logo())

	if v, h := m.views[0], m.rows[0].hand; v.tour.Text != h.PlayedAt.Local().Format("15:04")+" · Winamax · "+h.Tournament ||
		v.spot.Text != h.Position+", "+bbText(h.StackBB, false) {
		t.Fatalf("%q, %q", v.spot.Text, v.tour.Text)
	}
	if s := fitText("21:43 · Winamax · SPACE KO DEEPSTACK SERIES CHAMPIONSHIP", 11.5, miniTextW); !strings.HasSuffix(s, "…") ||
		fyne.MeasureText(s, 11.5, fyne.TextStyle{}).Width > miniTextW {
		t.Fatalf("too long: %q", s)
	}

	// Étoile depuis la mini-fenêtre, visible dans l'onglet, et inversement.
	uid := m.rows[1].hand.UID
	test.Tap(m.views[1].star)
	if _, ok := r.store.All()[uid]; !ok || !m.views[1].star.on {
		t.Fatal("not starred")
	}
	// L'étoile fait apparaître la question ; les touches se cliquent.
	key := func(label string) {
		t.Helper()
		for _, o := range test.LaidOutObjects(m.pad) {
			if k, ok := o.(*padKey); ok && k.text.Text == label {
				test.Tap(k)
				return
			}
		}
		t.Fatalf("no key %q", label)
	}
	left := func() int {
		if n := r.store.All()[uid].PlayersLeft; n != nil {
			return *n
		}
		return 0
	}
	if !m.pad.Visible() {
		t.Fatal("must ask how many players are left")
	}
	if y := m.pad.Position().Y + m.pad.Size().Height; y != m.list.Size().Height {
		t.Fatalf("the keys must be at the bottom, got %v of %v", y, m.list.Size().Height)
	}
	canvasOf := m.win.Canvas()
	typed := func(s string) {
		canvasOf.Focus(m.pad.field)
		for _, c := range s {
			m.pad.field.TypedRune(c)
		}
	}
	kept := 0
	m.pad.field.take, m.pad.field.give = func() { kept++ }, func() { kept = 0 }
	typed("1")
	key("OK")
	if !m.pad.Visible() || left() != 0 {
		t.Fatal("one player left is not an answer")
	}
	canvasOf.Unfocus()
	typed("4x00")
	if kept == 0 {
		t.Fatal("a click in the field must take the keyboard")
	}
	again := kept
	if m.pad.field.MouseDown(&desktop.MouseEvent{}); kept <= again {
		t.Fatal("a second click, after one on the table, must take it again")
	}
	m.pad.field.TypedKey(&fyne.KeyEvent{Name: fyne.KeyReturn})
	if kept != 0 || canvasOf.Focused() != nil {
		t.Fatal("the keyboard must go back to the table")
	}
	if m.pad.Visible() || left() != 400 || !strings.Contains(m.views[1].tour.Text, "400 left") {
		t.Fatalf("%d left, %q", left(), m.views[1].tour.Text)
	}
	test.Tap(m.views[1]) // main déjà étoilée : pour corriger
	typed("9")
	test.Tap(m.views[0].star) // une autre étoile garde la réponse commencée
	if left() != 9 || m.pad.hand.UID != m.rows[0].hand.UID {
		t.Fatalf("%d left", left())
	}
	key("Skip")
	test.Tap(m.views[0].star)
	if m.pad.Visible() || len(r.store.All()) != 1 {
		t.Fatal("no question for a star removed")
	}
	m.pad.skip()
	spin := m.rows[0].hand
	spin.Tournament = "Expresso"
	if m.ask(spin); m.pad.Visible() {
		t.Fatal("no question in a spin")
	}
	// Table finale : rien à demander, ceux qui restent sont à la table.
	last := r.live[2]
	r.live[2].Final, r.live[2].Seat.Names = true, []string{"a", "b", "c", "d", "e"}
	m.load()
	m.paint()
	test.Tap(m.views[2].star)
	if n := r.store.All()[last.UID].PlayersLeft; m.pad.Visible() || n == nil || *n != 5 || !m.views[2].final.Visible() {
		t.Fatalf("final table: asked %v, %v left", m.pad.Visible(), n)
	}
	test.Tap(m.views[2].star)
	r.live[2] = last
	m.load()
	m.paint()
	opened := false
	m.openApp = func() { opened = true }
	m.fit(false)
	for _, o := range test.LaidOutObjects(m.win.Canvas().Content()) {
		if b, ok := o.(*iconTap); ok && b.res == openIcon {
			test.Tap(b)
		}
	}
	if !opened {
		t.Fatal("no way to open the whole app")
	}

	if r.selected != "" {
		t.Fatal("the tab must not jump to the hand")
	}
	r.toggle(uid)
	if m.views[1].star.on {
		t.Fatal("star removed in the tab, still shown above the tables")
	}

	// Une main arrive sous la souris : l'ordre ne bouge pas.
	first := m.rows[0].hand.UID
	m.views[0].MouseMoved(&desktop.MouseEvent{})
	r.live = append([]live.Hand{liveHand(0, [2]string{"2c", "2d"}, "SB", 9, 0, true)}, r.live...)
	m.update()
	if m.rows[0].hand.UID != first {
		t.Fatal("rows moved under the mouse")
	}
	m.lastMove = time.Time{}
	m.update()
	if m.rows[0].hand.UID == first {
		t.Fatal("the new hand never showed up")
	}

	// Le joueur a fait défiler : la main qu'il regarde ne bouge pas quand une autre arrive.
	over := true
	m.over = func() bool { return over }
	m.scroll.ScrollToOffset(fyne.NewPos(0, 2*miniRowHeight))
	m.lastMove = time.Time{}
	watched := m.rows[2].hand.UID
	next := liveHand(0, [2]string{"3c", "3d"}, "BB", 9, 0, true)
	next.UID = "winamax:next"
	r.live = append([]live.Hand{next}, r.live...)
	m.update()
	if row := int(m.scroll.Offset.Y / miniRowHeight); row != 3 || m.rows[row].hand.UID != watched {
		t.Fatalf("scrolled to row %d", row)
	}
	over = false
	m.update()
	if m.scroll.Offset.Y != 0 {
		t.Fatal("must go back to the last hands once the mouse is away")
	}

	m.shortcut()
	if !m.shown || m.open {
		t.Fatal("the shortcut must close the list, not remove the icon")
	}
	m.shortcut()
	if !m.open {
		t.Fatal("the shortcut must open the list")
	}
	m.check(false)
	m.shortcut()
	if m.shown {
		t.Fatal("unticked: hidden, whatever the shortcut")
	}
	m.check(true)
	if !m.shown || m.open {
		t.Fatal("must come back as an icon")
	}
}

// Rooms qui interdisent ce genre de fenêtre : ni ouverture, ni mains.
func TestMiniWindowSkipsRooms(t *testing.T) {
	test.NewTempApp(t)
	m, r := newMiniRig(t)
	for i := range r.live {
		r.live[i].Room = []string{"gg", "coinpoker"}[i%2]
	}
	m.update()
	if m.shown {
		t.Fatal("opened by a room that forbids it")
	}
	m.check(true)
	if len(m.rows) != 0 || !m.empty.Visible() {
		t.Fatal("hands of these rooms shown")
	}
	if len(r.rows) == 0 {
		t.Fatal("they stay in the Hands tab")
	}
}

func TestShortcut(t *testing.T) {
	for s, ok := range map[string]bool{"Ctrl+Shift+F": true, "Alt+Shift+F9": true, "Ctrl+Alt+Shift+3": true,
		"Ctrl+F": false, "Ctrl+Alt+E": false, "Shift+F": false, "Ctrl+Shift+Space": false, "Ctrl+Shift+": false, noShortcut: false} {
		k, got := parseShortcut(s)
		if got != ok || ok && k.String() != s {
			t.Errorf("%q: %v, %q", s, got, k.String())
		}
	}
	if k, _ := parseShortcut("Alt+Shift+F9"); k.vk() != 0x78 || k.mods() != 5 {
		t.Errorf("vk %#x, mods %d", k.vk(), k.mods())
	}

	test.NewTempApp(t)
	e := newShortcutEntry()
	var got shortcut
	wrong := 0
	e.chosen, e.wrong = func(k shortcut) { got = k }, func() { wrong++ }
	e.TypedShortcut(&desktop.CustomShortcut{KeyName: fyne.KeyG, Modifier: fyne.KeyModifierControl | fyne.KeyModifierShift})
	e.TypedShortcut(&desktop.CustomShortcut{KeyName: fyne.KeyG, Modifier: fyne.KeyModifierControl})
	e.TypedRune('x')
	if got.String() != "Ctrl+Shift+G" || wrong != 1 || e.Text != "" {
		t.Errorf("%v, %d refused, text %q", got, wrong, e.Text)
	}
}

func TestMiniScreenshots(t *testing.T) {
	dir := os.Getenv("LEAKPOK_SCREENSHOTS")
	if dir == "" {
		t.Skip("LEAKPOK_SCREENSHOTS not set")
	}
	a := test.NewTempApp(t)
	a.Settings().SetTheme(brandTheme{base: theme.DefaultTheme()})
	defer i18n.Set(i18n.English)
	i18n.Set("fr")
	m, r := newMiniRig(t)
	r.live = append(r.live, liveHand(4, [2]string{"Ts", "9s"}, "BB", 31.5, 0, false), liveHand(5, [2]string{"Ad", "Qc"}, "HJ", 112, 0, false))
	r.live[3].Tournament = "SPACE KO DEEPSTACK SERIES"
	r.live[0].Final = true
	r.toggle(r.live[2].UID)
	m.update()
	m.expand(true)
	m.ask(m.rows[2].hand)
	m.pad.field.SetText("400")
	if f, err := os.Create(filepath.Join(dir, "mini-players.png")); err == nil {
		png.Encode(f, m.win.Canvas().Capture())
		f.Close()
	}
	m.pad.leave()
	for _, icon := range []bool{false, true} {
		name := "mini.png"
		m.expand(!icon)
		if icon {
			name = "mini-icon.png"
		}
		f, err := os.Create(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		png.Encode(f, m.win.Canvas().Capture())
		f.Close()
	}
}
