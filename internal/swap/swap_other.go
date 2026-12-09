//go:build !windows

package swap

import (
	"errors"
	"io/fs"
	"os"
)

func moveFile(from, to string) error { return os.Rename(from, to) }

func IsLocked(err error) bool { return errors.Is(err, fs.ErrPermission) }
