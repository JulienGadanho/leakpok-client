//go:build !windows

package platform

import (
	"time"
)

// Hors Windows : pas de garde mono-instance en v1 (un verrou fichier viendra avec les builds
// mac/linux de la phase 5).
func AcquireSingleInstance(time.Duration) bool { return true }
