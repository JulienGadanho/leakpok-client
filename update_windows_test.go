//go:build windows

package main

import (
	"os"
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
