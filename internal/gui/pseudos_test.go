package gui

import (
	"testing"

	"fyne.io/fyne/v2/test"
	"github.com/JulienGadanho/leakpok-client/internal/i18n"
)

// La fenêtre « Une dernière étape » se construit dans chaque langue, avec ou sans URL de serveur.
func TestConfirmPseudosDialog(t *testing.T) {
	a := test.NewTempApp(t)
	defer i18n.Set(i18n.English)
	for _, l := range i18n.Languages {
		i18n.Set(l.Code)
		for _, base := range []string{"https://leakpok.com", "https://leakpok.com/", ""} {
			w := test.NewTempWindow(t, nil)
			showConfirmPseudos(a, w, base, 2)
			if len(w.Canvas().Overlays().List()) == 0 {
				t.Fatalf("[%s] %q: no dialog shown", l.Code, base)
			}
		}
	}
}
