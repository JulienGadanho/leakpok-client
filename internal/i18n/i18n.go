// Package i18n : traduction de l'interface (anglais, français, espagnol).
//
// La clé est le texte anglais lui-même : le code reste lisible, et une phrase sans traduction
// s'affiche en anglais plutôt que de casser. i18n_test.go vérifie que chaque T("…") du code a
// sa traduction dans les deux autres langues, avec les mêmes verbes de format.
package i18n

import (
	"fmt"
	"strings"
	"sync/atomic"
)

const (
	English = "en"
	French  = "fr"
	Spanish = "es"
)

// Languages : ordre d'affichage dans les réglages, avec le nom de chaque langue dans sa langue.
var Languages = []struct{ Code, Name string }{
	{English, "English"},
	{French, "Français"},
	{Spanish, "Español"},
}

var tables = map[string]map[string]string{French: fr, Spanish: es}

var current atomic.Value // string

// Set choisit la langue de l'interface ; un code inconnu donne l'anglais.
func Set(code string) {
	if _, ok := tables[code]; !ok {
		code = English
	}
	current.Store(code)
}

// Current : la langue en cours.
func Current() string {
	if c, ok := current.Load().(string); ok {
		return c
	}
	return English
}

// Resolve : la langue choisie dans les réglages, sinon celle de Windows, sinon l'anglais.
func Resolve(pref string) string {
	if supported(pref) {
		return pref
	}
	for _, tag := range systemLanguages() {
		if c := baseCode(tag); supported(c) {
			return c
		}
	}
	return English
}

func supported(code string) bool {
	for _, l := range Languages {
		if l.Code == code {
			return true
		}
	}
	return false
}

// baseCode : "fr-FR" ou "es_419" → "fr" / "es".
func baseCode(tag string) string {
	tag = strings.ToLower(tag)
	if i := strings.IndexAny(tag, "-_."); i >= 0 {
		tag = tag[:i]
	}
	return tag
}

// T traduit le texte anglais src ; avec des arguments, le résultat passe par fmt.Sprintf.
func T(src string, args ...any) string {
	s := src
	if tr, ok := tables[Current()][src]; ok {
		s = tr
	}
	if len(args) > 0 {
		return fmt.Sprintf(s, args...)
	}
	return s
}
