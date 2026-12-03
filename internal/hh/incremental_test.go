package hh

import (
	"os"
	"path/filepath"
	"sort"
	"testing"
	"time"

	"github.com/JulienGadanho/leakpok-client/internal/config"
	"github.com/JulienGadanho/leakpok-client/internal/testutil"
)

func names(files []ScannedFile) []string {
	var out []string
	for _, f := range files {
		out = append(out, filepath.Base(f.AbsPath))
	}
	sort.Strings(out)
	return out
}

func incrementalNames(t *testing.T, root string, since, now time.Time) []string {
	t.Helper()
	files, err := Scan(t.Context(), []config.Folder{{Path: root, Room: "winamax"}}, ScanPlan{
		Full: func(config.Folder) bool { return false }, Since: since, Now: now,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return names(files)
}

func fullNames(t *testing.T, root string, now time.Time) []string {
	t.Helper()
	files, err := Scan(t.Context(), []config.Folder{{Path: root, Room: "winamax"}}, ScanPlan{
		Full: func(config.Folder) bool { return true }, Now: now,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return names(files)
}

// L'incrémental ne lit que les fichiers modifiés depuis le repère ; les autres ne sont pas ouverts.
func TestIncrementalSelectsRecent(t *testing.T) {
	root := t.TempDir()
	now := time.Now()
	old := testutil.WriteHH(t, root, "old.txt", "Winamax Poker - old\n")
	testutil.WriteHH(t, root, "new.txt", "Winamax Poker - new\n")
	testutil.WriteHH(t, root, "notes.pdf", "not a hand history")
	testutil.SetOld(t, old, now.AddDate(0, 0, -30))

	if got := incrementalNames(t, root, now.Add(-time.Hour), now); len(got) != 1 || got[0] != "new.txt" {
		t.Fatalf("incremental got %v, want [new.txt]", got)
	}
	if got := fullNames(t, root, now); len(got) != 2 {
		t.Fatalf("full check got %v, want both hand histories", got)
	}
}

// Une main écrite PENDANT un envoi : le fichier a une date postérieure au début de l'envoi
// (nouveau repère), il repart à l'envoi suivant.
func TestFileWrittenDuringSendIsPickedNextTime(t *testing.T) {
	root := t.TempDir()
	start := time.Now()
	p := testutil.WriteHH(t, root, "session.txt", "Winamax Poker - hand 1\n")
	testutil.SetOld(t, p, start.Add(-time.Minute)) // écrit avant le début de l'envoi
	// L'envoi a commencé à start ; le repère suivant est start - WatermarkMargin.
	if got := incrementalNames(t, root, start.Add(-WatermarkMargin), start.Add(time.Minute)); len(got) != 1 {
		t.Fatalf("a file written just before the send must be re-sent (margin), got %v", got)
	}
	os.WriteFile(p, []byte("Winamax Poker - hand 1\nWinamax Poker - hand 2\n"), 0o600)
	if got := incrementalNames(t, root, start, time.Now()); len(got) != 1 {
		t.Fatalf("a file written during the send must be picked next time, got %v", got)
	}
}

// Contenu modifié entre le scan et le zip : il n'est pas zippé (le serveur l'ignorerait).
func TestChangedFileSkippedAtZip(t *testing.T) {
	dir := t.TempDir()
	p := testutil.WriteHH(t, dir, "a.txt", "Winamax Poker - v1\n")
	sf := ScannedFile{AbsPath: p, RelPath: "winamax/a.txt", Size: 19, Sha1: sha1Hex([]byte("Winamax Poker - v1\n"))}
	os.WriteFile(p, []byte("Winamax Poker - v1\nWinamax Poker - v2\n"), 0o600)
	if _, err := fileContent(sf); err != errChangedSinceScan {
		t.Fatalf("err = %v, want errChangedSinceScan", err)
	}
	chunks, skipped, err := BuildChunks(t.Context(), []ScannedFile{sf}, t.TempDir(), nil)
	if err != nil || skipped != 1 || len(chunks) != 0 {
		t.Fatalf("chunks=%v skipped=%d err=%v", chunks, skipped, err)
	}
	// Avec un instantané, ce sont les octets de l'instantané qui partent, quoi qu'il arrive au fichier.
	sf.Data = []byte("Winamax Poker - v1\n")
	if b, err := fileContent(sf); err != nil || string(b) != "Winamax Poker - v1\n" {
		t.Fatalf("snapshot not used: %q %v", b, err)
	}
}

func TestSniffSummaries(t *testing.T) {
	bom := string([]byte{0xEF, 0xBB, 0xBF})
	for content, want := range map[string]string{
		"Winamax Poker - Tournament summary : #241 - W SERIES(1170171850)\nPlayer : x\n":   "winamax",
		bom + "PokerStars Tournament #3912345678, No Limit Hold'em\nBuy-In: $1.00/$0.10\n": "pokerstars",
	} {
		if got := sniffBytes([]byte(content)); got != want {
			t.Errorf("sniffBytes(%q) = %q, want %q", content[:30], got, want)
		}
	}
}
