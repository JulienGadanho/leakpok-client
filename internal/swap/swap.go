// Package swap remplace un exe par un autre, de façon sûre face aux antivirus.
//
// Juste après l'écriture d'un .exe, l'antivirus (Defender, Avast…) l'ouvre pour l'analyser et
// bloque un moment tout renommage : « Access is denied ». Le remplacement se fait donc en deux
// temps, chacun retenté avec un délai croissant :
//
//  1. l'exe en place devient <exe>.old (Windows permet de renommer un exe en cours d'exécution) ;
//  2. le fichier préparé (<exe>.new) prend sa place (MoveFileEx, MOVEFILE_REPLACE_EXISTING).
//
// Si l'étape 2 échoue malgré les reprises, l'étape 1 est annulée : l'ancien exe revient, le .new
// est effacé, rien n'est laissé à moitié fait. Le .old, que Windows peut garder verrouillé tant
// que l'ancienne version tourne, est effacé au démarrage suivant (Cleanup).
package swap

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// ErrLocked : le remplacement n'a pas pu se faire, le fichier restant verrouillé (antivirus en
// cours d'analyse, autre programme). L'ancien exe est intact.
var ErrLocked = errors.New("file locked")

// LockedError : ErrLocked, avec l'erreur système d'origine (pour le diagnostic).
type LockedError struct {
	Op  string
	Err error
}

func (e *LockedError) Error() string { return fmt.Sprintf("%s: %v", e.Op, e.Err) }
func (e *LockedError) Unwrap() []error {
	return []error{ErrLocked, e.Err}
}

// Options : réglages et dépendances injectables (tests). Les valeurs nulles donnent le
// comportement réel : 6 essais espacés de 0,5 s, 1 s, 2 s, 4 s, 8 s.
type Options struct {
	Attempts int
	First    time.Duration
	Max      time.Duration
	Sleep    func(time.Duration)
	// Move : renommage. Défaut : MoveFileEx(MOVEFILE_REPLACE_EXISTING | MOVEFILE_WRITE_THROUGH)
	// sous Windows, os.Rename ailleurs.
	Move   func(from, to string) error
	Remove func(path string) error
	// Locked : l'erreur est un verrou passager qui mérite une reprise. Défaut : accès refusé,
	// violation de partage ou de verrou.
	Locked func(err error) bool
}

func (o Options) withDefaults() Options {
	if o.Attempts <= 0 {
		o.Attempts = 6
	}
	if o.First <= 0 {
		o.First = 500 * time.Millisecond
	}
	if o.Max <= 0 {
		o.Max = 8 * time.Second
	}
	if o.Sleep == nil {
		o.Sleep = time.Sleep
	}
	if o.Move == nil {
		o.Move = moveFile
	}
	if o.Remove == nil {
		o.Remove = os.Remove
	}
	if o.Locked == nil {
		o.Locked = IsLocked
	}
	return o
}

// Retry appelle fn jusqu'à ce qu'elle réussisse, échoue pour une raison autre qu'un verrou, ou
// que les essais soient épuisés.
func Retry(o Options, fn func() error) error {
	o = o.withDefaults()
	wait := o.First
	var err error
	for i := 0; i < o.Attempts; i++ {
		if i > 0 {
			o.Sleep(wait)
			if wait *= 2; wait > o.Max {
				wait = o.Max
			}
		}
		if err = fn(); err == nil || !o.Locked(err) {
			return err
		}
	}
	return err
}

// File remplace target par staged. Retourne le chemin où l'ancien exe a été mis de côté ("" s'il
// n'y en avait pas), pour un éventuel retour arrière par l'appelant (cf. update.Apply).
//
// En cas d'échec, target est intact et staged est effacé.
func File(staged, target string, o Options) (old string, err error) {
	o = o.withDefaults()
	fail := func(op string, err error) (string, error) {
		Retry(o, func() error { return removeIfExists(o, staged) })
		if o.Locked(err) {
			return "", &LockedError{Op: op, Err: err}
		}
		return "", fmt.Errorf("%s: %w", op, err)
	}

	if _, err := os.Lstat(target); err == nil {
		old = freeOldName(o, target)
		if err := Retry(o, func() error { return o.Move(target, old) }); err != nil {
			return fail("move the current exe aside", err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fail("read the current exe", err)
	}

	if err := Retry(o, func() error { return o.Move(staged, target) }); err != nil {
		if old != "" {
			// Retour arrière : l'ancien exe reprend sa place.
			if rerr := Retry(o, func() error { return o.Move(old, target) }); rerr != nil {
				return fail("put the current exe back", errors.Join(err, rerr))
			}
		}
		return fail("install the new exe", err)
	}
	if old != "" {
		o.Remove(old) // souvent encore verrouillé (exe en cours) : effacé au démarrage suivant
	}
	return old, nil
}

// freeOldName : <target>.old, ou <target>.old-1, -2… si un .old précédent est encore verrouillé.
func freeOldName(o Options, target string) string {
	base := target + ".old"
	for i := 0; i < 20; i++ {
		name := base
		if i > 0 {
			name = fmt.Sprintf("%s-%d", base, i)
		}
		if removeIfExists(o, name) == nil {
			return name
		}
	}
	return fmt.Sprintf("%s-%d", base, time.Now().UnixNano())
}

func removeIfExists(o Options, p string) error {
	if err := o.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// Cleanup efface les restes d'un remplacement précédent : <target>.old et <target>.old-N. Les
// fichiers encore verrouillés sont laissés pour la fois suivante.
func Cleanup(target string) {
	olds, _ := filepath.Glob(target + ".old*")
	for _, p := range olds {
		os.Remove(p)
	}
}
