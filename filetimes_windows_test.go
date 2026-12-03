//go:build windows

package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// setFileDates : dates de création et de modification d'un fichier ou d'un dossier.
func setFileDates(t *testing.T, path string, ctime, mtime time.Time) {
	t.Helper()
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(p, windows.FILE_WRITE_ATTRIBUTES, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(h)
	c := windows.NsecToFiletime(ctime.UnixNano())
	m := windows.NsecToFiletime(mtime.UnixNano())
	if err := windows.SetFileTime(h, &c, nil, &m); err != nil {
		t.Fatal(err)
	}
}

// Une vieille archive COPIÉE garde sa date de modification mais reçoit une date de création
// neuve : l'envoi incrémental doit la voir.
func TestIncrementalSeesCopiedFile(t *testing.T) {
	root := t.TempDir()
	now := time.Now()
	copied := writeHH(t, root, "copied.txt", "Winamax Poker - old archive\n")
	setFileDates(t, copied, now, now.AddDate(-1, 0, 0))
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
	moved := writeHH(t, root, "moved.txt", "Winamax Poker - moved\n")
	setFileDates(t, moved, old, old)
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
		line := "Winamax Poker - hand " + itoa(i) + "\n"
		f.WriteString(line)
		content += line
	}
	now := time.Now()
	files, err := scanFolders(t.Context(), []Folder{{Path: root, Room: "winamax"}}, scanPlan{
		full: func(Folder) bool { return false }, since: now.Add(-time.Hour), now: now,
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
	inCold := writeHH(t, cold, "in-cold.txt", "Winamax Poker - x\n")
	inRoot := writeHH(t, root, "in-root.txt", "Winamax Poker - y\n")
	// Fichiers récents, dossiers vieux.
	setFileDates(t, inCold, now, now)
	setFileDates(t, inRoot, now, now)
	setFileDates(t, cold, old, old)
	setFileDates(t, filepath.Dir(cold), old, old)
	setFileDates(t, root, old, old)
	got := incrementalNames(t, root, now.Add(-time.Hour), now)
	if len(got) != 1 || got[0] != "in-root.txt" {
		t.Fatalf("got %v, want [in-root.txt]", got)
	}
	if got := fullNames(t, root, now); len(got) != 2 {
		t.Fatalf("full check got %v, want both files", got)
	}
}

func setCreation(t *testing.T, path string, at time.Time) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	setFileDates(t, path, at, info.ModTime())
}
