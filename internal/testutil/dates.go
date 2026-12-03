package testutil

import (
	"os"
	"testing"
	"time"
)

// SetOld : date de modification ET (sous Windows) de création, comme un fichier ancien qui n'a
// pas été copié.
func SetOld(t *testing.T, path string, at time.Time) {
	t.Helper()
	if err := os.Chtimes(path, at, at); err != nil {
		t.Fatal(err)
	}
	SetCreation(t, path, at)
}
