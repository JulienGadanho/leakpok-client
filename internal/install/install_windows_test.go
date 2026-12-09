//go:build windows

package install

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"github.com/JulienGadanho/leakpok-client/internal/platform"
	"github.com/JulienGadanho/leakpok-client/internal/swap"
)

// Installation complète dans un dossier temporaire et sous une clé de registre de test : rien
// ne touche à l'installation réelle de la machine.
func TestInstallAndUninstall(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "Downloads", exeName)
	os.MkdirAll(filepath.Dir(src), 0o755)
	if err := os.WriteFile(src, []byte("v1"), 0o755); err != nil {
		t.Fatal(err)
	}
	var autostartTo string
	removed := false
	l := layout{
		dir:             filepath.Join(root, "Programs", appName),
		startMenu:       filepath.Join(root, "StartMenu", linkName),
		desktop:         filepath.Join(root, "Desktop", linkName),
		uninstallKey:    fmt.Sprintf(`Software\LeakPokInstallTest-%d`, os.Getpid()),
		autostart:       func(exe string) error { autostartTo = exe; return nil },
		removeAutostart: func() error { removed = true; return nil },
	}
	os.MkdirAll(filepath.Dir(l.startMenu), 0o755)
	os.MkdirAll(filepath.Dir(l.desktop), 0o755)
	defer registry.DeleteKey(registry.CURRENT_USER, l.uninstallKey)

	target, err := l.install(src, Options{Desktop: true, Autostart: true})
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(target); string(b) != "v1" || target != l.target() {
		t.Fatalf("installed copy: %s %q", target, b)
	}
	for _, p := range []string{l.startMenu, l.desktop} {
		if st, err := os.Stat(p); err != nil || st.Size() == 0 {
			t.Fatalf("shortcut %s: %v", p, err)
		}
	}
	if autostartTo != target {
		t.Fatalf("autostart points to %q", autostartTo)
	}
	k, err := registry.OpenKey(registry.CURRENT_USER, l.uninstallKey, registry.QUERY_VALUE)
	if err != nil {
		t.Fatal(err)
	}
	us, _, _ := k.GetStringValue("UninstallString")
	k.Close()
	if us != `"`+target+`" --uninstall` {
		t.Fatalf("UninstallString = %q", us)
	}

	// Une version plus récente remplace la copie installée ; pas de raccourci bureau demandé.
	os.Remove(l.desktop)
	os.WriteFile(src, []byte("v2"), 0o755)
	if _, err := l.install(src, Options{}); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(target); string(b) != "v2" {
		t.Fatalf("not replaced: %q", b)
	}
	if _, err := os.Stat(l.desktop); err == nil {
		t.Fatal("desktop shortcut created without being asked")
	}
	if left, _ := filepath.Glob(filepath.Join(l.dir, "*.*")); len(left) != 1 {
		t.Fatalf("leftovers in the install folder: %v", left)
	}

	// Désinstallation lancée depuis la copie installée.
	cfgDir := filepath.Join(root, "AppData", "LeakPok")
	os.MkdirAll(cfgDir, 0o755)
	os.WriteFile(filepath.Join(cfgDir, "config.json"), []byte("{}"), 0o600)
	if err := l.uninstall(target, cfgDir); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{l.dir, l.startMenu, cfgDir} {
		if _, err := os.Stat(p); err == nil {
			t.Errorf("%s still exists", p)
		}
	}
	if !removed {
		t.Error("autostart not removed")
	}
	if _, err := registry.OpenKey(registry.CURRENT_USER, l.uninstallKey, registry.QUERY_VALUE); err == nil {
		t.Error("uninstall entry still registered")
	}
	os.Remove(filepath.Join(os.TempDir(), fmt.Sprintf("leakpok-uninstall-%d.exe", os.Getpid())))
}

// testLayout : installation sous un dossier temporaire, sans attente réelle entre les reprises.
func testLayout(t *testing.T) (layout, string) {
	t.Helper()
	root := t.TempDir()
	src := filepath.Join(root, "Downloads", exeName)
	os.MkdirAll(filepath.Dir(src), 0o755)
	os.WriteFile(src, []byte("v2"), 0o755)
	l := layout{
		dir:          filepath.Join(root, "Programs", appName),
		startMenu:    filepath.Join(root, "StartMenu", linkName),
		desktop:      filepath.Join(root, "Desktop", linkName),
		uninstallKey: fmt.Sprintf(`Software\LeakPokInstallTest-%d-%s`, os.Getpid(), t.Name()),
		swap:         swap.Options{Sleep: func(time.Duration) {}},
	}
	os.MkdirAll(l.dir, 0o755)
	os.MkdirAll(filepath.Dir(l.startMenu), 0o755)
	os.WriteFile(l.target(), []byte("v1"), 0o755)
	t.Cleanup(func() { registry.DeleteKey(registry.CURRENT_USER, l.uninstallKey) })
	return l, src
}

// lockFile ouvre p sans autoriser ni écriture ni renommage, comme un antivirus qui l'analyse.
func lockFile(t *testing.T, p string) {
	t.Helper()
	name, _ := windows.UTF16PtrFromString(p)
	h, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil,
		windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { windows.CloseHandle(h) })
}

// Copie installée verrouillée jusqu'au bout : erreur « verrou », copie installée intacte, aucun
// .new ni .old laissé, aucun raccourci ni entrée créés.
func TestInstallLockedRollsBack(t *testing.T) {
	l, src := testLayout(t)
	lockFile(t, l.target())
	_, err := l.install(src, Options{Desktop: true})
	if !errors.Is(err, swap.ErrLocked) {
		t.Fatalf("err = %v, want swap.ErrLocked", err)
	}
	if b, _ := os.ReadFile(l.target()); string(b) != "v1" {
		t.Fatalf("installed copy damaged: %q", b)
	}
	if left, _ := filepath.Glob(filepath.Join(l.dir, "*.*")); len(left) != 1 {
		t.Fatalf("leftovers: %v", left)
	}
	if _, err := os.Stat(l.startMenu); err == nil {
		t.Fatal("shortcut created after a failed install")
	}
	if _, err := registry.OpenKey(registry.CURRENT_USER, l.uninstallKey, registry.QUERY_VALUE); err == nil {
		t.Fatal("uninstall entry created after a failed install")
	}
}

// Un .new d'une tentative précédente, encore ouvert par l'antivirus : même issue propre.
func TestInstallStaleStagedLocked(t *testing.T) {
	l, src := testLayout(t)
	staged := l.target() + ".new"
	os.WriteFile(staged, []byte("half"), 0o755)
	lockFile(t, staged)
	if _, err := l.install(src, Options{}); !errors.Is(err, swap.ErrLocked) {
		t.Fatalf("err = %v, want swap.ErrLocked", err)
	}
	if b, _ := os.ReadFile(l.target()); string(b) != "v1" {
		t.Fatalf("installed copy damaged: %q", b)
	}
}

// Une instance de la copie installée refuse de se fermer : on ne touche à rien.
func TestInstallInstanceStillRunning(t *testing.T) {
	l, src := testLayout(t)
	var asked string
	l.closeRunning = func(exe string) error { asked = exe; return platform.ErrStillRunning }
	if _, err := l.install(src, Options{}); !errors.Is(err, platform.ErrStillRunning) {
		t.Fatalf("err = %v", err)
	}
	if asked != l.target() {
		t.Fatalf("asked to close %q", asked)
	}
	if b, _ := os.ReadFile(l.target()); string(b) != "v1" {
		t.Fatalf("installed copy changed: %q", b)
	}
	if _, err := os.Stat(l.target() + ".new"); err == nil {
		t.Fatal(".new written although an instance is still running")
	}
}

// Lancé depuis le dossier d'installation (copie renommée) : jamais de recopie sur soi-même.
func TestInstallFromInstallFolder(t *testing.T) {
	l, _ := testLayout(t)
	inside := filepath.Join(l.dir, "leakpok-agent (1).exe")
	os.WriteFile(inside, []byte("v2"), 0o755)
	if _, err := l.install(inside, Options{}); !errors.Is(err, ErrInsideInstallFolder) {
		t.Fatalf("err = %v", err)
	}
	if b, _ := os.ReadFile(l.target()); string(b) != "v1" {
		t.Fatalf("installed copy changed: %q", b)
	}
	// La copie installée elle-même : rien à faire.
	if got, err := l.install(l.target(), Options{}); err != nil || got != l.target() {
		t.Fatalf("%q %v", got, err)
	}
}
