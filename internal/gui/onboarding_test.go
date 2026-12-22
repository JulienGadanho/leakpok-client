package gui

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
	"github.com/JulienGadanho/leakpok-client/internal/api"
	"github.com/JulienGadanho/leakpok-client/internal/config"
	"github.com/JulienGadanho/leakpok-client/internal/i18n"
)

func testOnboarding(folders []config.Folder, canInstall bool) *onboarding {
	return &onboarding{
		canInstall:  canInstall,
		install:     func(bool, func()) {},
		setLanguage: func(string) {},
		checkToken: func(t string, done func(tokenCheck)) {
			done(tokenCheck{saved: true, verified: true, msg: "ok"})
		},
		tokenOK: func() bool { return false },
		account: func() string { return "" },
		mode:    func() api.SyncMode { return api.SyncStarredOnly },
		finals:  func() bool { return false },
		folders: func() []config.Folder { return folders },
		folderRow: func(f config.Folder) fyne.CanvasObject {
			return container.NewVBox(container.NewHBox(roomBadge(f.Room),
				widget.NewLabelWithStyle(f.Pseudo, fyne.TextAlignLeading, fyne.TextStyle{Bold: true})),
				wrapped(f.Path, true))
		},
		addFolder: func(func()) {},
		link:      func(func()) {},
		openURL:   func() {},
		finish:    func() {},
	}
}

// Chaque écran de l'accueil se construit dans chaque langue, et les boutons mènent à l'écran
// attendu.
func TestOnboardingPages(t *testing.T) {
	test.NewTempApp(t)
	defer i18n.Set(i18n.English)
	for _, l := range i18n.Languages {
		i18n.Set(l.Code)
		for _, canInstall := range []bool{true, false} {
			o := testOnboarding(nil, canInstall)
			test.NewTempWindow(t, o.view())
			for step := 0; step <= 2; step++ {
				o.show(step)
				if len(o.body.Objects) != 1 {
					t.Fatalf("[%s] step %d: %d objects", l.Code, step, len(o.body.Objects))
				}
			}
		}
	}
}

// Sans dossier, le premier envoi n'est pas proposé.
func TestOnboardingNeedsAFolder(t *testing.T) {
	test.NewTempApp(t)
	o := testOnboarding(nil, false)
	test.NewTempWindow(t, o.view())
	o.show(2)
	if b := findButton(o.body, i18n.T("Start")); b == nil || !b.Disabled() {
		t.Fatal("first upload must be disabled without a folder")
	}
	o = testOnboarding([]config.Folder{{Room: "winamax", Path: `C:\x`}}, false)
	test.NewTempWindow(t, o.view())
	o.show(2)
	if b := findButton(o.body, i18n.T("Start")); b == nil || b.Disabled() {
		t.Fatal("first upload must be enabled with a folder")
	}
}

func findButton(o fyne.CanvasObject, text string) *widget.Button {
	switch v := o.(type) {
	case *widget.Button:
		if v.Text == text {
			return v
		}
	case *fyne.Container:
		for _, c := range v.Objects {
			if b := findButton(c, text); b != nil {
				return b
			}
		}
	case *container.Scroll:
		return findButton(v.Content, text)
	}
	return nil
}

// Captures d'écran de l'accueil, pour la relecture : LEAKPOK_SCREENSHOTS=<dossier>.
func TestOnboardingScreenshots(t *testing.T) {
	dir := os.Getenv("LEAKPOK_SCREENSHOTS")
	if dir == "" {
		t.Skip("LEAKPOK_SCREENSHOTS not set")
	}
	a := test.NewTempApp(t)
	a.Settings().SetTheme(brandTheme{base: theme.DefaultTheme()})
	defer i18n.Set(i18n.English)
	folders := []config.Folder{
		{Room: "winamax", Pseudo: "Player1", Path: `C:\Users\Player\Documents\Winamax Poker\accounts\Player1\history`},
		{Room: "pokerstars", Pseudo: "Player1", Path: `C:\Users\Player\AppData\Local\PokerStars.FR\HandHistory\Player1`},
	}
	for _, l := range i18n.Languages {
		i18n.Set(l.Code)
		o := testOnboarding(folders, true)
		logo := canvas.NewImageFromResource(fyne.NewStaticResource("wordmark.png", wordmarkPNG))
		logo.FillMode = canvas.ImageFillContain
		logo.SetMinSize(fyne.NewSize(190, 48))
		header := container.NewStack(canvas.NewLinearGradient(colHeaderTop, colBackground, 0),
			container.NewPadded(container.NewCenter(logo)))
		w := test.NewTempWindow(t, container.NewBorder(header, nil, nil, nil, o.view()))
		w.Resize(fyne.NewSize(580, 560))
		for step, name := range []string{"welcome", "token", "folders"} {
			o.show(step)
			f, err := os.Create(filepath.Join(dir, l.Code+"-"+itoa(step+1)+"-"+name+".png"))
			if err != nil {
				t.Fatal(err)
			}
			png.Encode(f, w.Canvas().Capture())
			f.Close()
		}
	}
}

func itoa(n int) string { return string(rune('0' + n)) }
