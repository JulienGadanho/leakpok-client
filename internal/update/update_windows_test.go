//go:build windows

package update

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// TestSignedReleaseWindows : contrôles Windows complets (WinVerifyTrust, éditeur, version inscrite
// dans l'exe) sur un vrai exe de release. LEAKPOK_SIGNED_VERSION : la version attendue (x.y.z).
func TestSignedReleaseWindows(t *testing.T) {
	path := os.Getenv("LEAKPOK_SIGNED_EXE")
	if path == "" {
		t.Skip("LEAKPOK_SIGNED_EXE not set")
	}
	if err := verifySignedBy(path); err != nil {
		t.Fatal(err)
	}
	want, ok := parseVersion(os.Getenv("LEAKPOK_SIGNED_VERSION"))
	if !ok {
		t.Fatal("LEAKPOK_SIGNED_VERSION must be x.y.z")
	}
	got, err := fileVersion(path)
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("file version %s, want %s", got, want)
	}
}

func TestUnsignedFileRefused(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Skip(err)
	}
	// L'exe de test n'est pas signé : il doit être refusé, quelle que soit la version.
	if err := verifyUpdateFile(exe, semver{99, 0, 0}); err == nil {
		t.Fatal("unsigned exe accepted as an update")
	}
}

// TestLiveUpdateChain : chaîne complète contre GitHub (LEAKPOK_LIVE_UPDATE=1) : API des releases,
// redirections de téléchargement, SHA-256, signature, éditeur et version de la dernière release.
// Seul le contrôle « plus récente que la version installée » n'est pas rejoué.
func TestLiveUpdateChain(t *testing.T) {
	if os.Getenv("LEAKPOK_LIVE_UPDATE") != "1" {
		t.Skip("LEAKPOK_LIVE_UPDATE not set")
	}
	ctx := context.Background()
	info, err := checkLatest(ctx)
	if err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(t.TempDir(), "leakpok-agent.exe")
	if err := downloadUpdate(ctx, info, dest); err != nil {
		t.Fatal(err)
	}
	if err := verifySignedBy(dest); err != nil {
		t.Fatal(err)
	}
	got, err := fileVersion(dest)
	if err != nil {
		t.Fatal(err)
	}
	if got != info.Version {
		t.Fatalf("exe version %s, release %s", got, info.Version)
	}
	t.Logf("release %s verified (%d bytes)", info.Tag, info.Size)
}
