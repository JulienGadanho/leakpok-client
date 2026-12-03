//go:build !windows

package main

import (
	"io/fs"
	"time"
)

// fileTimes : hors Windows, pas de date de création fiable ; seule la modification compte.
func fileTimes(info fs.FileInfo) (mtime, ctime time.Time) {
	return info.ModTime(), time.Time{}
}
