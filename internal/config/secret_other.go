//go:build !windows

package config

import "errors"

// Hors Windows (développement Linux / Wine) : pas de coffre système, le token reste en clair dans
// config.json, fichier en mode 0600.
const secretAtRest = false

func protectToken(string) (string, error) { return "", errors.New("no secret store on this OS") }

func unprotectToken(string) (string, error) { return "", errors.New("no secret store on this OS") }
