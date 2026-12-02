package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Progress : remontée d'avancement vers l'interface (CLI ou GUI). Tous les champs optionnels —
// le moteur ne suppose rien de qui l'écoute.
type Progress struct {
	// Stage : message d'étape ("Scan…", "Manifeste…").
	Stage func(msg string)
	// Scan : au fil du hachage (fichiers traités, octets lus). Phase longue sur un gros corpus.
	Scan func(files int, bytes int64)
	// Zip : au fil de la compression, AVANT le premier envoi. Phase longue elle aussi.
	Zip func(done, total int)
	// Chunk : avant l'envoi du chunk i sur n (1-based).
	Chunk func(i, n int)
	// ChunkDone : après un chunk — received cumulés, ou raison du rejet définitif (err != nil).
	ChunkDone func(i, n, received int, err error)
}

// SendResult : bilan d'un envoi complet.
type SendResult struct {
	Scanned        int
	Missing        int
	Received       int
	RejectedChunks int
	UnknownPseudos []struct{ Room, Pseudo string }
}

func (p Progress) stage(msg string) {
	if p.Stage != nil {
		p.Stage(msg)
	}
}

// runSend exécute la séquence complète : détection, scan, manifeste, chunks, uploads.
// Mutations : met à jour cfg.Folders et cfg.LastSend (au caller de sauver la config).
func runSend(ctx context.Context, cfg *Config, prog Progress) (*SendResult, error) {
	if !validToken(cfg.Token) {
		return nil, errors.New("no upload token configured")
	}

	folders := mergeFolders(detectFolders(), cfg.Folders, cfg.Excluded)
	if len(folders) == 0 {
		return nil, errors.New("no hand history folder (auto-detect found none and the config lists none)")
	}

	// Horodatage pris AVANT le scan : c'est lui qui devient LastSend. Pris à la fin (comme avant
	// 1.0.3), un fichier modifié pendant un long premier envoi (scan + zip + upload de plusieurs
	// minutes, souvent en jouant) avait un mtime antérieur à LastSend et n'était plus jamais
	// renvoyé par l'envoi périodique tant qu'il ne bougeait pas de nouveau.
	started := time.Now()

	prog.stage("Scanning folders…")
	files, err := scanFolders(ctx, folders, prog.Scan)
	if err != nil {
		return nil, err
	}
	res := &SendResult{Scanned: len(files)}
	if len(files) == 0 {
		markSent(cfg, folders, started)
		return res, nil
	}

	client := NewClient(cfg.BaseURL, cfg.Token)
	prog.stage("Manifest…")
	man, err := client.Manifest(files, pseudosFromFolders(folders))
	if err != nil {
		return nil, err
	}
	for _, p := range man.UnknownPseudos {
		res.UnknownPseudos = append(res.UnknownPseudos, struct{ Room, Pseudo string }{p.Room, p.Pseudo})
	}
	missing := indexMissing(files, man.Missing)
	res.Missing = len(missing)

	if len(missing) > 0 {
		prog.stage(fmt.Sprintf("Compressing %d files…", len(missing)))
		scratch := filepath.Join(os.TempDir(), "leakpok-import")
		chunks, err := buildChunks(ctx, missing, scratch, prog.Zip)
		if err != nil {
			return nil, err
		}
		defer cleanupChunks(chunks)

		for i, ch := range chunks {
			if err := ctx.Err(); err != nil {
				return res, err // annulation entre deux chunks ; ceux déjà reçus sont acquis
			}
			if prog.Chunk != nil {
				prog.Chunk(i+1, len(chunks))
			}
			resp, err := client.Upload(ctx, ch)
			if err != nil {
				var perm *permanentError
				if errors.As(err, &perm) {
					// Rejet définitif : journalisé, chunk passé — ses fichiers reviendront au
					// prochain manifeste.
					res.RejectedChunks++
					if prog.ChunkDone != nil {
						prog.ChunkDone(i+1, len(chunks), res.Received, err)
					}
					continue
				}
				return res, err // 401 ou réseau épuisé : on s'arrête net
			}
			res.Received += resp.Received
			if prog.ChunkDone != nil {
				prog.ChunkDone(i+1, len(chunks), res.Received, nil)
			}
		}
	}

	// cfg.Folders n'est PAS réécrit : il ne contient que les dossiers ajoutés manuellement.
	// Les dossiers auto-détectés se recalculent à chaque run — les figer dans la config
	// transformerait de l'autodetect en manuel et polluerait la liste éditable de la GUI.
	markSent(cfg, folders, started)
	return res, nil
}

// markSent : envoi complet réussi. LastSend = début du scan ; SentFolders = dossiers couverts,
// pour que l'envoi périodique repère un dossier apparu depuis (cf. hasNewFolder).
func markSent(cfg *Config, folders []Folder, started time.Time) {
	cfg.LastSend = started.Format(time.RFC3339)
	// Nouvelle tranche (pas de réemploi du tableau) : le watcher la lit depuis sa goroutine.
	sent := make([]string, 0, len(folders))
	for _, f := range folders {
		sent = append(sent, f.Path)
	}
	cfg.SentFolders = sent
}

// hasNewFolder : un dossier à scanner n'a jamais fait partie d'un envoi réussi. Ses fichiers
// sont souvent ANCIENS (archive ajoutée à la main, room installée après coup, dossier
// auto-détecté tardivement) : leur mtime est antérieur à LastSend, donc l'envoi périodique,
// qui ne regarde que l'activité récente, ne les aurait jamais envoyés.
func hasNewFolder(folders []Folder, sent []string) bool {
	for _, f := range folders {
		known := false
		for _, p := range sent {
			if strings.EqualFold(p, f.Path) {
				known = true
				break
			}
		}
		if !known {
			return true
		}
	}
	return false
}
