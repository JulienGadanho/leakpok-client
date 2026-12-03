//go:build windows

package main

import (
	"io/fs"
	"syscall"
	"time"
)

// fileTimes : date de modification et date de création. Windows remet la date de création à
// l'heure d'une COPIE (la date de modification, elle, est conservée) : c'est ce qui permet de
// repérer une vieille archive copiée dans un dossier surveillé.
func fileTimes(info fs.FileInfo) (mtime, ctime time.Time) {
	mtime = info.ModTime()
	if d, ok := info.Sys().(*syscall.Win32FileAttributeData); ok {
		ctime = time.Unix(0, d.CreationTime.Nanoseconds())
	}
	return mtime, ctime
}
