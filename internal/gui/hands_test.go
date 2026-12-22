package gui

import (
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
	"github.com/JulienGadanho/leakpok-client/internal/api"
	"github.com/JulienGadanho/leakpok-client/internal/i18n"
	"github.com/JulienGadanho/leakpok-client/internal/live"
	"github.com/JulienGadanho/leakpok-client/internal/starred"
)

func liveHand(n int, hole [2]string, pos string, stack, result float64, folded bool) live.Hand {
	return live.Hand{UID: fmt.Sprintf("winamax:1-%d-1", n), Room: "winamax", Raw: fmt.Sprintf("hand %d", n),
		PlayedAt: time.Now().Add(-time.Duration(n) * time.Minute), Tournament: "ANDROMEDA", BuyIn: "20 €",
		Hole: hole, Position: pos, Players: 6, StackBB: stack, ResultBB: result, Folded: folded}
}

type handsRig struct {
	*handsTab
	live  []live.Hand
	kicks int
	view  fyne.CanvasObject
}

func newHandsRig(t *testing.T) *handsRig {
	t.Helper()
	st, err := starred.Open(filepath.Join(t.TempDir(), "starred.json"))
	if err != nil {
		t.Fatal(err)
	}
	r := &handsRig{live: []live.Hand{
		liveHand(1, [2]string{"As", "Jd"}, "BTN", 14, 2.5, false),
		liveHand(2, [2]string{"7c", "2d"}, "CO", 14.1, -0.13, true),
		liveHand(3, [2]string{"Kh", "Kc"}, "UTG+1", 22.4, -8.2, false),
	}}
	r.handsTab = &handsTab{inPlay: widget.NewCheck(i18n.T("Show my hands while I play (small icon above the tables)"), func(bool) {}), hands: func() []live.Hand { return r.live }, store: st, kick: func() { r.kicks++ },
		openRun: func() {}, fail: func(err error) { t.Error(err) }}
	r.view = r.handsTab.view()
	r.setAccess(&api.WhoAmI{Starred: &api.Starred{Enabled: true}, Run: &api.RunInfo{Access: true}}, api.SyncStarredOnly)
	return r
}

func TestHandsStarAndPlayers(t *testing.T) {
	test.NewTempApp(t)
	r := newHandsRig(t)
	test.NewTempWindow(t, r.view)
	uid := r.live[0].UID

	r.toggle(uid)
	if e, ok := r.store.All()[uid]; !ok || e.Raw != "hand 1" || r.kicks != 1 {
		t.Fatalf("not starred: %+v, kicks %d", e, r.kicks)
	}
	if !r.detail.Visible() || !r.editRow.Visible() {
		t.Fatal("the starred hand must open below the list")
	}

	r.players.SetText("23")
	r.savePlayers(uid)
	if e := r.store.All()[uid]; e.PlayersLeft == nil || *e.PlayersLeft != 23 {
		t.Fatalf("%+v", e)
	}
	r.players.SetText("1") // refusé : la valeur précédente reste
	r.savePlayers(uid)
	if e := r.store.All()[uid]; *e.PlayersLeft != 23 || r.hint.Text == "" {
		t.Fatalf("%+v, hint %q", e, r.hint.Text)
	}

	// Saisie en cours puis clic sur une autre main : la valeur va à la bonne.
	r.players.SetText("18")
	r.pick(r.live[2].UID)
	if e := r.store.All()[uid]; *e.PlayersLeft != 18 {
		t.Fatalf("typed value lost: %d", *e.PlayersLeft)
	}
	if r.players.Text != "" {
		t.Fatalf("value %q carried over to another hand", r.players.Text)
	}

	r.toggle(uid)
	if len(r.store.All()) != 0 {
		t.Fatal("still starred")
	}
}

func TestHandsFilters(t *testing.T) {
	test.NewTempApp(t)
	r := newHandsRig(t)
	r.toggle(r.live[2].UID)
	r.favOnly = true
	r.rebuild()
	if len(r.rows) != 1 || r.rows[0].hand.UID != r.live[2].UID {
		t.Fatalf("favorites: %+v", r.rows)
	}
	// Les favoris survivent à la sortie des 12 heures.
	r.live = nil
	r.rebuild()
	if len(r.rows) != 1 {
		t.Fatal("favorite lost once out of the live list")
	}
}

func TestHandsRoomFilter(t *testing.T) {
	test.NewTempApp(t)
	r := newHandsRig(t)
	other := liveHand(4, [2]string{"9s", "9d"}, "SB", 30, 1, false)
	other.UID, other.Room = "888:77", "888poker"
	r.live = append(r.live, other)
	r.rebuild()
	if !slices.Equal(r.rooms.Options, []string{"All rooms", "888poker", "Winamax"}) || r.rooms.Selected != "All rooms" {
		t.Fatalf("%q, %q", r.rooms.Options, r.rooms.Selected)
	}
	r.rooms.SetSelected("888poker")
	if len(r.rows) != 1 || r.rows[0].hand.UID != other.UID || len(r.rooms.Options) != 3 {
		t.Fatalf("%d rows, %q", len(r.rows), r.rooms.Options)
	}
	// Le choix tient quand la liste change, même sans main de cette room.
	r.favOnly = true
	r.rebuild()
	if len(r.rows) != 0 || r.rooms.Selected != "888poker" || !r.empty.Visible() {
		t.Fatalf("%d rows, %q", len(r.rows), r.rooms.Selected)
	}
	r.favOnly = false
	r.rooms.SetSelected("All rooms")
	if len(r.rows) != 4 {
		t.Fatalf("%d rows", len(r.rows))
	}
	if roomOf("888:77") != "888poker" || roomOf("winamax:1-2-3") != "winamax" {
		t.Fatal("room of a star from another computer")
	}
}

// Sans droit aux étoiles, un clic n'en ajoute pas ; en retirer une reste possible.
func TestHandsStarsOff(t *testing.T) {
	test.NewTempApp(t)
	r := newHandsRig(t)
	r.toggle(r.live[1].UID)
	// Site pas encore à jour : l'étoile est gardée sur ce PC.
	r.setAccess(&api.WhoAmI{}, api.SyncFull)
	if r.starOff || !r.starWait {
		t.Fatal("a site that does not know stars must not disable them")
	}
	r.setAccess(&api.WhoAmI{Starred: &api.Starred{}}, api.SyncFull)
	r.toggle(r.live[0].UID)
	if len(r.store.All()) != 1 || r.runBtn.Visible() {
		t.Fatal("star added, or Run offered, without access")
	}
	r.toggle(r.live[1].UID)
	if len(r.store.All()) != 0 {
		t.Fatal("could not remove a star")
	}
}

// Une main qui arrive pendant que la souris est sur la liste n'en change pas l'ordre.
func TestHandsHoldStillUnderTheMouse(t *testing.T) {
	test.NewTempApp(t)
	r := newHandsRig(t)
	first := r.rows[0].hand.UID
	r.lastMove = time.Now()
	r.live = append([]live.Hand{liveHand(0, [2]string{"2c", "2d"}, "SB", 9, 0, true)}, r.live...)
	r.refresh()
	if r.rows[0].hand.UID != first {
		t.Fatal("the list moved under the mouse")
	}
	r.lastMove = time.Time{}
	r.refresh()
	if len(r.rows) != 4 {
		t.Fatal("the new hand never showed up")
	}
}

// Captures de l'onglet : LEAKPOK_SCREENSHOTS=<dossier>.
func TestHandsScreenshots(t *testing.T) {
	dir := os.Getenv("LEAKPOK_SCREENSHOTS")
	if dir == "" {
		t.Skip("LEAKPOK_SCREENSHOTS not set")
	}
	a := test.NewTempApp(t)
	a.Settings().SetTheme(brandTheme{base: theme.DefaultTheme()})
	defer i18n.Set(i18n.English)
	for _, l := range i18n.Languages {
		i18n.Set(l.Code)
		r := newHandsRig(t)
		for i := range 9 {
			r.live = append(r.live, liveHand(4+i, [2]string{"Qd", "9h"}, []string{"SB", "BB", "LJ"}[i%3], 18.5+float64(i), -0.5, i%2 == 0))
		}
		n := 23
		r.toggle(r.live[2].UID)
		r.toggle(r.live[0].UID)
		r.store.SetPlayers(r.live[0].UID, &n, "")
		r.rebuild()
		logo := canvas.NewImageFromResource(fyne.NewStaticResource("wordmark.png", wordmarkPNG))
		logo.FillMode = canvas.ImageFillContain
		logo.SetMinSize(fyne.NewSize(190, 48))
		header := container.NewStack(canvas.NewLinearGradient(colHeaderTop, colBackground, 0),
			container.NewPadded(container.NewCenter(logo)))
		tabs := container.NewAppTabs(
			container.NewTabItemWithIcon(i18n.T("Upload"), theme.UploadIcon(), widget.NewLabel("")),
			container.NewTabItemWithIcon(i18n.T("Hands"), theme.ListIcon(), r.view),
			container.NewTabItemWithIcon(i18n.T("Folders"), theme.FolderIcon(), widget.NewLabel("")),
			container.NewTabItemWithIcon(i18n.T("Settings"), theme.SettingsIcon(), widget.NewLabel("")))
		tabs.SelectIndex(1)
		w := test.NewTempWindow(t, container.NewBorder(header, nil, nil, nil, tabs))
		w.Resize(fyne.NewSize(580, 560))
		f, err := os.Create(filepath.Join(dir, l.Code+"-hands.png"))
		if err != nil {
			t.Fatal(err)
		}
		png.Encode(f, w.Canvas().Capture())
		f.Close()
	}
}
