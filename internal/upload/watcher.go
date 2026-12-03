package upload

import (
	"context"
	"errors"
	"io/fs"
	"time"

	"github.com/JulienGadanho/leakpok-client/internal/config"
	"github.com/JulienGadanho/leakpok-client/internal/hh"
)

// Envoi périodique : toutes les sendEvery, si des fichiers ont bougé depuis le dernier envoi
// réussi. Pendant une session, ça permet de suivre la session presque en direct ; à la fin, les
// dernières mains partent au tick suivant. Un envoi raté est retenté sendEvery plus tard, puisque
// LastSend n'avance qu'en cas de succès.
const (
	watchInterval = time.Minute
	sendEvery     = 10 * time.Minute
	// idleBefore : sans nouvelle main depuis ce délai, le joueur ne joue pas. C'est seulement
	// alors que la vérification complète hebdomadaire se lance, jamais en pleine session.
	idleBefore = 30 * time.Minute
)

var errFound = errors.New("found")

// hasActivity : un fichier de HH modifié ou créé depuis since, selon les mêmes règles que
// l'envoi incrémental (dossiers froids ignorés, fichiers récents relus directement). S'arrête au
// premier trouvé.
func hasActivity(folders []config.Folder, since, now time.Time) bool {
	for _, f := range folders {
		err := hh.Walk(context.Background(), f.Path, false, since, now, func(string, fs.FileInfo) error {
			return errFound
		})
		if err == errFound {
			return true
		}
	}
	return false
}

// WatchHooks : ce que la boucle d'envoi périodique lit et déclenche.
type WatchHooks struct {
	Folders       func() []config.Folder
	LastSend      func() time.Time
	LastFullCheck func() time.Time
	SentFolders   func() []string
	Send          func(full bool)
}

// watchDecision : que faire à ce tick ? send : lancer un envoi ; full : vérification complète.
// Un dossier jamais couvert, ou aucun envoi réussi : envoi (Run vérifie alors tout lui-même).
// De l'activité depuis le dernier envoi : envoi incrémental. Rien de neuf, vérification complète
// due et joueur inactif : vérification complète.
func watchDecision(h WatchHooks, now time.Time) (send, full bool) {
	folders := h.Folders()
	last := h.LastSend()
	if last.IsZero() || hasNewFolder(folders, h.SentFolders()) {
		return true, false
	}
	if hasActivity(folders, last, now) {
		return true, false
	}
	if now.Sub(h.LastFullCheck()) > fullCheckEvery && !hasActivity(folders, now.Add(-idleBefore), now) {
		return true, true
	}
	return false, false
}

// Watch tourne en fond tant que l'app est ouverte. stop : fermer le canal pour arrêter.
func Watch(h WatchHooks, stop <-chan struct{}) {
	ticker := time.NewTicker(watchInterval)
	defer ticker.Stop()

	var lastAttempt time.Time
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			if time.Since(lastAttempt) < sendEvery {
				continue // pas de parcours inutile entre deux envois possibles
			}
			now := time.Now()
			if send, full := watchDecision(h, now); send {
				lastAttempt = now
				h.Send(full)
			}
		}
	}
}
