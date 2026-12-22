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
	if strings.HasSuffix(name, ".xml") {
		blocks = splitIPoker(sample(t, name))
	}
	var out []Hand
	for _, b := range blocks {
		if h, ok := Parse(b); ok {
			out = append(out, h)
		}
	}
	return out
}

func TestParse(t *testing.T) {
	// GG, 888 et iPoker n'écrivent pas de fuseau : l'heure est celle du PC.
	defer func(l *time.Location) { time.Local = l }(time.Local)
	time.Local = zone("CET")
	for _, c := range []struct {
		file string
		n    int
		want string // première main
	}{
		{"winamax.txt", 1, "winamax:5212579901123456789-212-1796250000 ANDROMEDA|50 € Ah 5h BB 6 17.6 false 23:40"},
		{"pokerstars.txt", 3, "pokerstars:622485443101 #1878551770|15 € 4s Th LJ 8 24.9 true 20:02"},
		{"pokerstars_fr.txt", 3, "pokerstars:367426981118 #7731345356|50 € Qs 2s CO 6 12.5 true 20:46"},
		{"betclic.txt", 2, "betclic:4ZWEDST7QWHHNFVRRF6E2AZRCP FINISH THEM|50 € 7s 8d BTN 4 32.4 true 21:14"},
		{"coinpoker.txt", 2, "coinpoker:241092820401 PGT-H: ₮215 Cold Open 6-Max| 6h 2s SB 6 32.5 true 17:32"},
		{"gg.txt", 2, "gg:TM8291808491 $1,050 Thursday Throwdown HR Bounty, $250K GTD| 8h As CO 8 138.8 false 18:09"},
		{"partygaming.txt", 2, "partygaming:46545362741 The Predator. 6 000€ Gtd|50 € 9h 5d BB 2 100.0 false 20:02"},
		{"888poker.txt", 2, "888:718885115 #545023172|109 $ Ad 7c CO 7 50.0 false 16:31"},
		{"unibet.txt", 2, "unibet:7153777596 #91352639|250 € 2s 4c CO 5 21.9 true 22:44"},
		{"wpn.txt", 2, "wpn:4076557235 #50226111| 2h 3h CO 8 141.7 true 19:52"},
		{"ipoker.xml", 2, "ipoker:7231091204 KO#4 6000€ - PKO|100 € Kd Qh BTN 6 58.3 false 15:45"},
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
	for _, f := range []string{"winamax.txt", "pokerstars.txt", "pokerstars_fr.txt", "betclic.txt", "coinpoker.txt", "gg.txt",
		"partygaming.txt", "888poker.txt", "unibet.txt", "wpn.txt"} {
		src := sample(t, f)
		for _, h := range parseAll(t, f) {
			if !strings.Contains(src, h.Raw) {
				t.Errorf("%s: %s is not an exact extract", f, h.UID)
			}
			if !strings.Contains(h.Raw, "P0") {
				t.Errorf("%s: opponents missing from %s", f, h.UID)
			}
			if headerRE.FindAllString(h.Raw, -1) == nil || len(headerRE.FindAllString(h.Raw, -1)) != 1 {
				t.Errorf("%s: %s must hold exactly one hand", f, h.UID)
			}
		}
	}
}

// Résultats en bb, recopiés du parser du serveur : chaque room compte à sa façon la mise non suivie.
func TestResults(t *testing.T) {
	for file, want := range map[string][]float64{
		"betclic.txt":     {-0.1, 2.5},
		"coinpoker.txt":   {-0.67, -0.15},
		"gg.txt":          {4.05, -0.15},
		"partygaming.txt": {0.62, 1.24},
		"888poker.txt":    {-6.83, -2.15},
		"unibet.txt":      {-0.1, -0.6},
		"wpn.txt":         {-0.12, 7.28},
		"ipoker.xml":      {-2.6, -0.1},
	} {
		for i, h := range parseAll(t, file) {
			if h.ResultBB != want[i] {
				t.Errorf("%s, hand %d: %v bb, want %v", file, i+1, h.ResultBB, want[i])
			}
		}
	}
}

// iPoker réécrit son fichier à chaque main, en-tête compris.
func TestFeedFollowsRewrittenXML(t *testing.T) {
	src := sample(t, "ipoker.xml")
	now := time.Now()
	src = strings.ReplaceAll(src, "2026-08-30 17:45", now.Add(-5*time.Minute).Format("2006-01-02 15:04"))
	games := ipGameRE.FindAllStringIndex(src, -1)
	path := filepath.Join(t.TempDir(), "table.xml")
	f := NewFeed(func() []config.Folder { return []config.Folder{{Path: filepath.Dir(path)}} }, nil)
	for i, content := range []string{src[:games[0][1]] + "\n</root>", strings.Replace(src, "<gamecount>40<", "<gamecount>1<", 1)} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		now = now.Add(pollEvery)
		f.poll(context.Background(), now)
		if got := len(f.Hands()); got != i+1 {
			t.Fatalf("%d hands, want %d", got, i+1)
		}
	}
	h := f.Hands()[0]
	if again, ok := Parse(h.Raw); !ok || again.UID != h.UID || len(splitIPoker(h.Raw)) != 1 {
		t.Fatal("the saved text must be a complete one-hand document")
	}
	if f.LastPlayed(nil).IsZero() || !f.LastPlayed(map[string]bool{"ipoker": true}).IsZero() {
		t.Fatal("last played, by room")
	}
}

// Un vieux fichier recopié dans le dossier ne veut pas dire que le joueur joue.
func TestCopiedFileIsNotASession(t *testing.T) {
	dir, now := t.TempDir(), time.Now()
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte(hand(1, now.Add(-3*time.Hour))+"\r\n\r\n"), 0o600)
	f := NewFeed(func() []config.Folder { return []config.Folder{{Path: dir}} }, nil)
	f.poll(context.Background(), now)
	if ago := now.Sub(f.LastPlayed(nil)); len(f.Hands()) != 1 || ago < 2*time.Hour {
		t.Fatalf("played %v ago", ago)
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

// Archive recopiée ce soir : ses fichiers sont récents, mais pas leurs mains. On ne les relit pas toutes.
func TestCopiedArchiveIsNotFollowed(t *testing.T) {
	dir, now := t.TempDir(), time.Now()
	old := now.Add(-300 * 24 * time.Hour)
	path := filepath.Join(dir, "old.txt")
	if err := os.WriteFile(path, []byte(hand(1, old)), 0o600); err != nil {
		t.Fatal(err)
	}
	os.Chtimes(path, old, old) // la date de création reste celle d'aujourd'hui
	f := NewFeed(func() []config.Folder { return []config.Folder{{Room: "winamax", Path: dir}} }, func() {})
	f.poll(context.Background(), now)
	if len(f.files) != 0 || len(f.Hands()) != 0 {
		t.Fatalf("%d files followed", len(f.files))
	}
}
