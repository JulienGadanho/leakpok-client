package main

import (
	"io/fs"
	"path/filepath"
	"time"
)

// Envoi périodique : toutes les sendEvery, si des fichiers ont bougé depuis le dernier envoi
// réussi. Pendant une session, ça permet de suivre la session presque en direct ; à la fin, les
// dernières mains partent au tick suivant. Un envoi raté est retenté sendEvery plus tard, puisque
// LastSend n'avance qu'en cas de succès.
const (
	watchInterval = time.Minute
	sendEvery     = 10 * time.Minute
)

// latestActivity : mtime le plus récent parmi les fichiers de HH des dossiers donnés.
// Zéro s'il n'y a aucun fichier. Parcours léger (pas de hash) — appelable chaque minute.
func latestActivity(folders []Folder) time.Time {
	var latest time.Time
	for _, f := range folders {
		filepath.WalkDir(f.Path, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !isHandHistory(d.Name()) {
				return nil
			}
			if info, err := d.Info(); err == nil && info.ModTime().After(latest) {
				latest = info.ModTime()
			}
			return nil
		})
	}
	return latest
}

// watchSessions tourne en fond tant que l'app est ouverte et appelle send(latest) au plus une
// fois par sendEvery, seulement s'il y a de l'activité postérieure au dernier envoi réussi.
// stop : fermer le canal pour arrêter proprement.
func watchSessions(getFolders func() []Folder, getLastSend func() time.Time, send func(time.Time), stop <-chan struct{}) {
	ticker := time.NewTicker(watchInterval)
	defer ticker.Stop()

	var lastAttempt time.Time
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			latest := latestActivity(getFolders())
			if latest.IsZero() || !latest.After(getLastSend()) {
				continue // rien de nouveau depuis le dernier envoi réussi
			}
			if time.Since(lastAttempt) < sendEvery {
				continue
			}
			lastAttempt = time.Now()
			send(latest)
		}
	}
}
