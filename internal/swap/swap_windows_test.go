//go:build windows

package swap

import (
	"errors"
	"os"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// openLocked ouvre p comme le fait un antivirus pendant l'analyse : lecture, sans partage de
// suppression, ce qui interdit de renommer le fichier.
func openLocked(t *testing.T, p string) windows.Handle {
	t.Helper()
	name, _ := windows.UTF16PtrFromString(p)
	h, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil,
		windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

// Vrai verrou Windows sur le .new, levé au bout d'un moment : MoveFileEx échoue, puis passe.
func TestRealLockReleased(t *testing.T) {
	_, target, staged := setup(t, true)
	h := openLocked(t, staged)
	go func() {
		time.Sleep(700 * time.Millisecond)
		windows.CloseHandle(h)
	}()
	var waited int
	o := Options{First: 100 * time.Millisecond, Max: 400 * time.Millisecond, Attempts: 12,
		Sleep: func(d time.Duration) { waited++; time.Sleep(d) }}
	if _, err := File(staged, target, o); err != nil {
		t.Fatal(err)
	}
	if read(target) != "v2" || waited == 0 {
		t.Fatalf("target %q, retries %d", read(target), waited)
	}
}

// Verrou permanent : échec propre, exe d'origine en place, erreur reconnue comme un verrou.
func TestRealLockPermanent(t *testing.T) {
	_, target, staged := setup(t, true)
	h := openLocked(t, staged)
	defer windows.CloseHandle(h)
	o := Options{First: time.Millisecond, Attempts: 3}
	_, err := File(staged, target, o)
	if !errors.Is(err, ErrLocked) {
		t.Fatalf("err = %v", err)
	}
	if read(target) != "v1" {
		t.Fatalf("installed exe damaged: %q", read(target))
	}
	windows.CloseHandle(h)
	os.Remove(staged)
}
