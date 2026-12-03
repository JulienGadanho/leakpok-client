//go:build windows

package hh

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/JulienGadanho/leakpok-client/internal/config"
	"github.com/JulienGadanho/leakpok-client/internal/testutil"
)

// Une vieille archive COPIÉE garde sa date de modification mais reçoit une date de création
// neuve : l'envoi incrémental doit la voir.
func TestIncrementalSeesCopiedFile(t *testing.T) {
	root := t.TempDir()
	now := time.Now()
	copied := testutil.WriteHH(t, root, "copied.txt", "Winamax Poker - old archive\n")
	testutil.SetFileDates(t, copied, now, now.AddDate(-1, 0, 0))
	got := incrementalNames(t, root, now.Add(-time.Hour), now)
	if len(got) != 1 || got[0] != "copied.txt" {
		t.Fatalf("got %v, want [copied.txt]", got)
	}
}

// Un fichier DÉPLACÉ sur le même disque garde ses deux dates : l'incrémental ne le voit pas
// (limite connue), la vérification complète si.
func TestMovedFileOnlyInFullCheck(t *testing.T) {
	root := t.TempDir()
	now := time.Now()
	old := now.AddDate(-1, 0, 0)
	moved := testutil.WriteHH(t, root, "moved.txt", "Winamax Poker - moved\n")
	testutil.SetFileDates(t, moved, old, old)
	if got := incrementalNames(t, root, now.Add(-time.Hour), now); len(got) != 0 {
		t.Fatalf("incremental got %v, want nothing", got)
	}
	if got := fullNames(t, root, now); len(got) != 1 {
		t.Fatalf("full check got %v, want the moved file", got)
	}
}

// Un fichier tenu ouvert par le client poker : la liste du dossier a un temps de retard sur sa
// taille. L'instantané doit contenir tout ce qui a été écrit.
func TestIncrementalOpenFileIsCurrent(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "session.txt")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	content := "Winamax Poker - hand 1\n"
	f.WriteString(content)
	for i := 2; i <= 4; i++ {
		time.Sleep(50 * time.Millisecond)
		line := "Winamax Poker - hand " + strconv.Itoa(i) + "\n"
		f.WriteString(line)
		content += line
	}
	now := time.Now()
	files, err := Scan(t.Context(), []config.Folder{{Path: root, Room: "winamax"}}, ScanPlan{
		Full: func(config.Folder) bool { return false }, Since: now.Add(-time.Hour), Now: now,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 || string(files[0].Data) != content || files[0].Size != int64(len(content)) {
		t.Fatalf("snapshot out of date: %+v", files)
	}
	if files[0].Sha1 != sha1Hex([]byte(content)) {
		t.Fatal("announced SHA-1 does not match the snapshot")
	}
}

// Dossier froid : plus aucun fichier créé dedans depuis coldDirAfter, il n'est plus parcouru.
// Le dossier racine, lui, l'est toujours.
func TestColdDirSkipped(t *testing.T) {
	root := t.TempDir()
	now := time.Now()
	old := now.AddDate(0, 0, -30)
	cold := filepath.Join(root, "2026", "04")
	if err := os.MkdirAll(cold, 0o700); err != nil {
		t.Fatal(err)
	}
	inCold := testutil.WriteHH(t, cold, "in-cold.txt", "Winamax Poker - x\n")
	inRoot := testutil.WriteHH(t, root, "in-root.txt", "Winamax Poker - y\n")
	// Fichiers récents, dossiers vieux.
	testutil.SetFileDates(t, inCold, now, now)
	testutil.SetFileDates(t, inRoot, now, now)
	testutil.SetFileDates(t, cold, old, old)
	testutil.SetFileDates(t, filepath.Dir(cold), old, old)
	testutil.SetFileDates(t, root, old, old)
	got := incrementalNames(t, root, now.Add(-time.Hour), now)
	if len(got) != 1 || got[0] != "in-root.txt" {
		t.Fatalf("got %v, want [in-root.txt]", got)
	}
	if got := fullNames(t, root, now); len(got) != 2 {
		t.Fatalf("full check got %v, want both files", got)
	}
}
