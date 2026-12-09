package update

import (
	"context"
	"path/filepath"
	"testing"
)

// fakeUpdate : une release plus récente, sans réseau ni signature. Retourne le nombre de
// téléchargements et d'installations.
func fakeUpdate(t *testing.T) (downloads, installs *int) {
	t.Helper()
	downloads, installs = new(int), new(int)
	prev := [5]any{latestRelease, canSelfUpdate, download, verifyStaged, stagingPath}
	t.Cleanup(func() {
		latestRelease = prev[0].(func(context.Context) (*Info, error))
		canSelfUpdate = prev[1].(func() bool)
		download = prev[2].(func(context.Context, *Info, string) error)
		verifyStaged = prev[3].(func(string, semver) error)
		stagingPath = prev[4].(func() (string, error))
	})
	latestRelease = func(context.Context) (*Info, error) {
		return &Info{Version: semver{99, 0, 0}, Tag: "v99.0.0"}, nil
	}
	canSelfUpdate = func() bool { return true }
	download = func(context.Context, *Info, string) error { *downloads++; return nil }
	verifyStaged = func(string, semver) error { return nil }
	dir := t.TempDir()
	stagingPath = func() (string, error) { return filepath.Join(dir, "leakpok-agent.exe.new"), nil }
	return
}

func hooks(confirm bool, installs *int, manual *int) Hooks {
	return Hooks{
		Enabled: func() bool { return true },
		Busy:    func() bool { return false },
		Status:  func(string) {},
		Manual:  func(*Info) { *manual++ },
		Confirm: func(context.Context, *Info) bool { return confirm },
		Install: func(string, *Info) error { *installs++; return nil },
	}
}

// Refus (ou pas de réponse) : rien n'est téléchargé ni installé, le lien manuel est proposé.
func TestUpdateNeedsConsent(t *testing.T) {
	downloads, installs := fakeUpdate(t)
	var manual int
	updateOnce(context.Background(), hooks(false, installs, &manual), map[string]bool{})
	if *downloads != 0 || *installs != 0 || manual != 1 {
		t.Fatalf("downloads %d, installs %d, manual %d", *downloads, *installs, manual)
	}
}

// Accord : téléchargement (SHA-256 vérifié dans download), contrôle, puis installation.
func TestUpdateWithConsent(t *testing.T) {
	downloads, installs := fakeUpdate(t)
	var manual int
	updateOnce(context.Background(), hooks(true, installs, &manual), map[string]bool{})
	if *downloads != 1 || *installs != 1 || manual != 0 {
		t.Fatalf("downloads %d, installs %d, manual %d", *downloads, *installs, manual)
	}
}

// Sans fonction de confirmation : jamais d'installation silencieuse.
func TestUpdateWithoutConfirmHook(t *testing.T) {
	downloads, installs := fakeUpdate(t)
	var manual int
	h := hooks(true, installs, &manual)
	h.Confirm = nil
	updateOnce(context.Background(), h, map[string]bool{})
	if *downloads != 0 || *installs != 0 {
		t.Fatalf("downloads %d, installs %d", *downloads, *installs)
	}
}
