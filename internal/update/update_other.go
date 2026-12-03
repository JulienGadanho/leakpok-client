//go:build !windows

package update

import (
	"errors"
)

// Hors Windows : pas de mise à jour automatique (les builds mac/linux n'existent pas encore).
var errUpdateUnsupported = errors.New("automatic updates are only available on Windows")

func Supported() bool { return false }

func selfIsReleaseBuild() bool { return false }

func verifyUpdateFile(string, semver) error { return errUpdateUnsupported }

func stagedUpdatePath() (string, error) { return "", errUpdateUnsupported }

func Apply(string, bool) error { return errUpdateUnsupported }

func cleanupUpdateLeftovers() {}

func SelfIsRelease() bool { return false }

func OlderThanSelf(string) bool { return false }
