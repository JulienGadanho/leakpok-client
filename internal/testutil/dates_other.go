//go:build !windows

package testutil

import (
	"testing"
	"time"
)

// Hors Windows, la date de création n'est pas utilisée.
func SetCreation(*testing.T, string, time.Time) {}
