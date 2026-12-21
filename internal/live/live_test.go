package live

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/JulienGadanho/leakpok-client/internal/config"
)

func sample(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func parseAll(t *testing.T, name string) []Hand {
	t.Helper()
	blocks, _, _ := split([]byte(sample(t, name)), true)
	var out []Hand
	for _, b := range blocks {
		if h, ok := Parse(b); ok {
			out = append(out, h)
		}
	}
	return out
}

func TestParse(t *testing.T) {
	for _, c := range []struct {
		file string
		n    int
		want string // première main
	}{
		{"winamax.txt", 1, "winamax:5212579901123456789-212-1796250000 ANDROMEDA|50 € Ah 5h BB 6 17.6 false 23:40"},
		{"pokerstars.txt", 3, "pokerstars:622485443101 #1878551770|15 € 4s Th LJ 8 24.9 true 20:02"},
		{"pokerstars_fr.txt", 3, "pokerstars:367426981118 #7731345356|50 € Qs 2s CO 6 12.5 true 20:46"},
		{"winamax_cash.txt", 0, ""}, // pas d'ICM en cash game
	} {
		hands := parseAll(t, c.file)
		if len(hands) != c.n {
			t.Errorf("%s: %d hands, want %d", c.file, len(hands), c.n)
			continue
		}
		if c.n == 0 {
			continue
		}
		h := hands[0]
		got := fmt.Sprintf("%s %s|%s %s %s %s %d %.1f %v %s", h.UID, h.Tournament, h.BuyIn, h.Hole[0], h.Hole[1],
			h.Position, h.Players, h.StackBB, h.Folded, h.PlayedAt.UTC().Format("15:04"))
		if got != c.want {
			t.Errorf("%s:\n got %s\nwant %s", c.file, got, c.want)
		}
	}
}

// Le texte gardé (et envoyé) est celui de la room, sans rien en retirer : pseudos compris.
func TestRawIsUntouched(t *testing.T) {
	for _, f := range []string{"winamax.txt", "pokerstars.txt", "pokerstars_fr.txt"} {
		src := sample(t, f)
		for _, h := range parseAll(t, f) {
			if !strings.Contains(src, h.Raw) {
				t.Errorf("%s: %s is not an exact extract", f, h.UID)
			}
			if !strings.Contains(h.Raw, "P01") || !strings.Contains(h.Raw, "P05") {
				t.Errorf("%s: opponents missing from %s", f, h.UID)
			}
			if headerRE.FindAllString(h.Raw, -1) == nil || len(headerRE.FindAllString(h.Raw, -1)) != 1 {
				t.Errorf("%s: %s must hold exactly one hand", f, h.UID)
			}
		}
	}
}

func hand(n int, at time.Time) string {
	return strings.ReplaceAll(fmt.Sprintf(`Winamax Poker - Tournament "TEST" buyIn: 18€ + 2€ level: 5 - HandId: #77-%d-1 - Holdem no limit (25/100/200) - %s UTC
Table: 'TEST(1)#1' 6-max (real money) Seat #1 is the button
Seat 1: Hero (3000)
Seat 2: Bob (4000)
Seat 3: Bob Marley (5000)
*** ANTE/BLINDS ***
Bob posts small blind 100
Bob Marley posts big blind 200
Dealt to Hero [As Jd]
*** PRE-FLOP ***
Hero raises 200 to 400
Bob folds
Bob Marley folds
Hero collected 700 from pot
*** SUMMARY ***
Total pot 700 | No rake
Seat 1: Hero (button) won 700
`, n, at.UTC().Format("2006/01/02 15:04:05")), "\n", "\r\n")
}

// Une session : la room ajoute au fichier, parfois en plusieurs écritures, en UTF-8 coupé n'importe où.
func TestFeedFollowsGrowingFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "20261221_TEST.txt")
	now := time.Now()
	changes := 0
	f := NewFeed(func() []config.Folder { return []config.Folder{{Path: dir}} }, func() { changes++ })
	write := func(s string) {
		t.Helper()
		w, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		defer w.Close()
		if _, err := w.WriteString(s); err != nil {
			t.Fatal(err)
		}
	}
	step := func(want int) {
		t.Helper()
		now = now.Add(pollEvery)
		f.poll(context.Background(), now)
		if got := len(f.Hands()); got != want {
			t.Fatalf("%d hands, want %d", got, want)
		}
	}

	h1, h2, h3 := hand(1, now.Add(-3*time.Minute)), hand(2, now.Add(-2*time.Minute)), hand(3, now.Add(-time.Minute))
	write("\ufeff" + h1 + "\r\n\r\n")
	step(1)
	write(h2[:len(h2)/2]) // main à moitié écrite : rien
	step(1)
	write(h2[len(h2)/2:]) // finie, sans ligne vide : attendre
	step(1)
	write("\r\n\r\n" + h3[:9]) // en-tête suivant coupé
	step(2)
	write(h3[9:])
	step(2)
	now = now.Add(settle) // plus rien n'est écrit : la dernière main est prise
	step(3)
	step(3)
	if h := f.Hands()[0]; h.UID != "winamax:77-3-1" || h.Raw != strings.TrimRight(h3, "\r\n") || h.Position != "BTN" || h.ResultBB != 1.5 {
		t.Fatalf("newest hand: %+v", h)
	}

	// Fichier réécrit depuis le début : pas de doublon.
	os.WriteFile(path, []byte(h1+"\r\n\r\n"), 0o600)
	step(3)

	// Au-delà de 12 h, les mains quittent la liste.
	now = now.Add(Window + time.Hour)
	step(0)
}

func TestFeedIgnoresOldHands(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte(hand(1, now.Add(-30*time.Hour))+"\r\n\r\n"+hand(2, now)+"\r\n\r\n"), 0o600)
	f := NewFeed(func() []config.Folder { return []config.Folder{{Path: dir}} }, nil)
	f.poll(context.Background(), now)
	if h := f.Hands(); len(h) != 1 || h[0].UID != "winamax:77-2-1" {
		t.Fatalf("%+v", h)
	}
}
