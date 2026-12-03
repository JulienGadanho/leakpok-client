//go:build windows

package install

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows/registry"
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
