//go:build !windows

package main

// Hors Windows : pas de garde mono-instance en v1 (un verrou fichier viendra avec les builds
// mac/linux de la phase 5).
func acquireSingleInstance() bool { return true }
