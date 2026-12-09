package swap

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

var errBusy = errors.New("busy (simulated antivirus scan)")

// fakeFS : vrais fichiers dans un dossier temporaire, renommages et suppressions qui échouent à la
// demande, attentes notées sans dormir.
type fakeFS struct {
	lockedMoves   map[string]int // source → nombre d'échecs restants (-1 : toujours)
	lockedRemoves map[string]bool
	sleeps        []time.Duration
}

func (f *fakeFS) opts() Options {
	return Options{
		Sleep: func(d time.Duration) { f.sleeps = append(f.sleeps, d) },
		Move: func(from, to string) error {
			if n := f.lockedMoves[filepath.Base(from)]; n != 0 {
				if n > 0 {
					f.lockedMoves[filepath.Base(from)] = n - 1
				}
				return &os.LinkError{Op: "move", Old: from, New: to, Err: errBusy}
			}
			return os.Rename(from, to)
		},
		Remove: func(p string) error {
			if f.lockedRemoves[filepath.Base(p)] {
				if _, err := os.Stat(p); err == nil {
					return &os.PathError{Op: "remove", Path: p, Err: errBusy}
				}
			}
			return os.Remove(p)
		},
		Locked: func(err error) bool { return errors.Is(err, errBusy) },
	}
}

func setup(t *testing.T, withTarget bool) (dir, target, staged string) {
	t.Helper()
	dir = t.TempDir()
	target = filepath.Join(dir, "leakpok-agent.exe")
	staged = target + ".new"
	if withTarget {
		write(t, target, "v1")
	}
	write(t, staged, "v2")
	return
}

func write(t *testing.T, p, s string) {
	t.Helper()
	if err := os.WriteFile(p, []byte(s), 0o755); err != nil {
		t.Fatal(err)
	}
}

func read(p string) string {
	b, err := os.ReadFile(p)
	if err != nil {
		return "<" + err.Error() + ">"
	}
	return string(b)
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

func secs(ms ...int) string {
	var d []time.Duration
	for _, m := range ms {
		d = append(d, time.Duration(m)*time.Millisecond)
	}
	return fmt.Sprint(d)
}

func TestReplace(t *testing.T) {
	_, target, staged := setup(t, true)
	f := &fakeFS{}
	old, err := File(staged, target, f.opts())
	if err != nil {
		t.Fatal(err)
	}
	if read(target) != "v2" || exists(staged) || exists(old) {
		t.Fatalf("target %q, staged left %v, old left %v", read(target), exists(staged), exists(old))
	}
	if len(f.sleeps) != 0 {
		t.Fatalf("waited %v without any lock", f.sleeps)
	}
}

func TestFreshInstall(t *testing.T) {
	_, target, staged := setup(t, false)
	old, err := File(staged, target, (&fakeFS{}).opts())
	if err != nil || old != "" || read(target) != "v2" {
		t.Fatalf("old %q, err %v, target %q", old, err, read(target))
	}
}

// L'antivirus analyse le .new : trois refus, puis le renommage passe. Attentes 0,5 s, 1 s, 2 s.
func TestStagedLockedThenReleased(t *testing.T) {
	_, target, staged := setup(t, true)
	f := &fakeFS{lockedMoves: map[string]int{"leakpok-agent.exe.new": 3}}
	if _, err := File(staged, target, f.opts()); err != nil {
		t.Fatal(err)
	}
	if read(target) != "v2" {
		t.Fatalf("target %q", read(target))
	}
	if got := fmt.Sprint(f.sleeps); got != secs(500, 1000, 2000) {
		t.Fatalf("sleeps %s", got)
	}
}

// L'exe en place est verrouillé un moment (ancienne instance qui se ferme).
func TestTargetLockedThenReleased(t *testing.T) {
	_, target, staged := setup(t, true)
	f := &fakeFS{lockedMoves: map[string]int{"leakpok-agent.exe": 2}}
	if _, err := File(staged, target, f.opts()); err != nil {
		t.Fatal(err)
	}
	if read(target) != "v2" {
		t.Fatalf("target %q", read(target))
	}
}

// Un .old d'une mise à jour précédente est encore verrouillé : on en prend un autre nom.
func TestOldStillThere(t *testing.T) {
	dir, target, staged := setup(t, true)
	write(t, target+".old", "v0")
	f := &fakeFS{lockedRemoves: map[string]bool{"leakpok-agent.exe.old": true, "leakpok-agent.exe.old-1": true}}
	old, err := File(staged, target, f.opts())
	if err != nil {
		t.Fatal(err)
	}
	if read(target) != "v2" || read(target+".old") != "v0" {
		t.Fatalf("target %q, previous old %q", read(target), read(target+".old"))
	}
	if filepath.Base(old) != "leakpok-agent.exe.old-1" || read(old) != "v1" {
		t.Fatalf("old = %s (%q)", old, read(old))
	}
	// Démarrage suivant, verrous levés : tout est effacé.
	Cleanup(target)
	if left, _ := filepath.Glob(filepath.Join(dir, "*.old*")); len(left) != 0 {
		t.Fatalf("leftovers: %v", left)
	}
}

// Le .new reste verrouillé : 6 essais (0,5 → 8 s), puis retour arrière complet. L'exe installé
// est intact, le .new est effacé, l'erreur est ErrLocked.
func TestFinalFailureRollsBack(t *testing.T) {
	dir, target, staged := setup(t, true)
	f := &fakeFS{lockedMoves: map[string]int{"leakpok-agent.exe.new": -1}}
	_, err := File(staged, target, f.opts())
	if !errors.Is(err, ErrLocked) || !errors.Is(err, errBusy) {
		t.Fatalf("err = %v, want ErrLocked", err)
	}
	if read(target) != "v1" {
		t.Fatalf("installed exe damaged: %q", read(target))
	}
	if exists(staged) {
		t.Fatal(".new left behind")
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "*.old*")); len(left) != 0 {
		t.Fatalf(".old left behind: %v", left)
	}
	if got := fmt.Sprint(f.sleeps); got != secs(500, 1000, 2000, 4000, 8000) {
		t.Fatalf("sleeps %s", got)
	}
}

// Exe en place impossible à déplacer : rien n'est touché.
func TestTargetLockedForGood(t *testing.T) {
	_, target, staged := setup(t, true)
	f := &fakeFS{lockedMoves: map[string]int{"leakpok-agent.exe": -1}}
	if _, err := File(staged, target, f.opts()); !errors.Is(err, ErrLocked) {
		t.Fatalf("err = %v", err)
	}
	if read(target) != "v1" || exists(staged) {
		t.Fatalf("target %q, staged left %v", read(target), exists(staged))
	}
}

// Une erreur qui n'est pas un verrou n'est pas retentée.
func TestOtherErrorNotRetried(t *testing.T) {
	_, target, _ := setup(t, true)
	f := &fakeFS{}
	_, err := File(filepath.Join(filepath.Dir(target), "missing.new"), target, f.opts())
	if err == nil || errors.Is(err, ErrLocked) {
		t.Fatalf("err = %v", err)
	}
	if read(target) != "v1" || len(f.sleeps) != 0 {
		t.Fatalf("target %q, sleeps %v", read(target), f.sleeps)
	}
}
