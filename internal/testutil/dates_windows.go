//go:build windows

package testutil

import (
	"os"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// SetFileDates : dates de création et de modification d'un fichier ou d'un dossier.
func SetFileDates(t *testing.T, path string, ctime, mtime time.Time) {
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

func SetCreation(t *testing.T, path string, at time.Time) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	SetFileDates(t, path, at, info.ModTime())
}
