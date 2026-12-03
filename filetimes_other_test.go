//go:build !windows

package main

import (
	"testing"
	"time"
)

// Hors Windows, la date de création n'est pas utilisée.
func setCreation(*testing.T, string, time.Time) {}
