package upload

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/JulienGadanho/leakpok-client/internal/i18n"

	"github.com/JulienGadanho/leakpok-client/internal/api"
	"github.com/JulienGadanho/leakpok-client/internal/config"
	"github.com/JulienGadanho/leakpok-client/internal/hh"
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

// SendResult : bilan d'un envoi.
type SendResult struct {
	Full           bool // vérification complète (sinon : seuls les fichiers récents ont été lus)
	Scanned        int
	Missing        int
	Received       int
	RejectedChunks int
	Skipped        int // modifiés pendant l'envoi : repartiront au suivant
	UnknownPseudos []struct{ Room, Pseudo string }
}

func (p Progress) stage(msg string) {
	if p.Stage != nil {
		p.Stage(msg)
	}
}

// fullCheckEvery : période de la vérification complète, filet de sécurité de l'incrémental
// (fichier déplacé sur le même disque, horloge modifiée, données perdues côté serveur). Elle est
// lancée par l'envoi périodique quand le joueur ne joue pas (watcher.go), pas en pleine session.
const fullCheckEvery = 7 * 24 * time.Hour

// needsFullCheck : tout vérifier quand on le demande (« Send now », CLI, envoi hebdomadaire), au
// premier envoi, ou après un changement de token (remise à zéro de LastSend et LastFullCheck).
func needsFullCheck(cfg *config.Config, force bool) bool {
	if force {
		return true
	}
	_, err1 := time.Parse(time.RFC3339, cfg.LastSend)
	_, err2 := time.Parse(time.RFC3339, cfg.LastFullCheck)
	return err1 != nil || err2 != nil
}

// Run exécute la séquence : détection, scan, manifeste, chunks, uploads.
// force : tout vérifier ; sinon, seuls les fichiers modifiés ou créés depuis le dernier envoi
// réussi sont lus (cf. scan.go), sauf quand needsFullCheck l'impose. Un dossier jamais couvert par un envoi réussi est toujours vérifié
// en entier. Mutations : cfg.LastSend, cfg.LastFullCheck, cfg.SentFolders (au caller de sauver).
func Run(ctx context.Context, cfg *config.Config, prog Progress, force bool) (*SendResult, error) {
	if !config.ValidToken(cfg.Token) {
		return nil, errors.New("no upload token configured")
	}

	folders := hh.MergeFolders(hh.Detect(), cfg.Folders, cfg.Excluded)
	if len(folders) == 0 {
		return nil, errors.New("no hand history folder (auto-detect found none and the config lists none)")
	}

	// Horodatage pris AVANT le scan : c'est lui qui devient LastSend. Pris à la fin (comme avant
	// 1.0.3), un fichier modifié pendant un long premier envoi (scan + zip + upload de plusieurs
	// minutes, souvent en jouant) avait un mtime antérieur à LastSend et n'était plus jamais
	// renvoyé par l'envoi périodique tant qu'il ne bougeait pas de nouveau.
	started := time.Now()
	full := needsFullCheck(cfg, force)
	last, _ := time.Parse(time.RFC3339, cfg.LastSend)
	plan := hh.ScanPlan{
		Full:  func(f config.Folder) bool { return full || !folderSent(f, cfg.SentFolders) },
		Since: last.Add(-hh.WatermarkMargin),
		Now:   started,
	}

	if full {
		prog.stage(i18n.T("Checking all files…"))
	} else {
		prog.stage(i18n.T("Looking for new hands…"))
	}
	files, err := hh.Scan(ctx, folders, plan, prog.Scan)
	if err != nil {
		return nil, err
	}
	res := &SendResult{Full: full, Scanned: len(files)}
	if len(files) == 0 {
		markSent(cfg, folders, started, full)
		return res, nil
	}

	client := api.NewClient(cfg.BaseURL, cfg.Token)
	prog.stage(i18n.T("Comparing with the server…"))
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
		prog.stage(i18n.T("Compressing %d files…", len(missing)))
		scratch := filepath.Join(os.TempDir(), "leakpok-import")
		chunks, skipped, err := hh.BuildChunks(ctx, missing, scratch, prog.Zip)
		if err != nil {
			return nil, err
		}
		res.Skipped = skipped
		defer hh.CleanupChunks(chunks)

		for i, ch := range chunks {
			if err := ctx.Err(); err != nil {
				return res, err // annulation entre deux chunks ; ceux déjà reçus sont acquis
			}
			if prog.Chunk != nil {
				prog.Chunk(i+1, len(chunks))
			}
			resp, err := client.Upload(ctx, ch)
			if err != nil {
				var perm *api.PermanentError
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
	markSent(cfg, folders, started, full)
	return res, nil
}

// markSent : envoi réussi. LastSend = début du scan (repère de l'incrémental suivant) ;
// SentFolders = dossiers couverts, pour que l'envoi périodique repère un dossier apparu depuis
// (cf. hasNewFolder) ; LastFullCheck si tout a été vérifié.
func markSent(cfg *config.Config, folders []config.Folder, started time.Time, full bool) {
	cfg.LastSend = started.Format(time.RFC3339)
	if full {
		cfg.LastFullCheck = cfg.LastSend
	}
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
func hasNewFolder(folders []config.Folder, sent []string) bool {
	for _, f := range folders {
		if !folderSent(f, sent) {
			return true
		}
	}
	return false
}

func folderSent(f config.Folder, sent []string) bool {
	for _, p := range sent {
		if strings.EqualFold(p, f.Path) {
			return true
		}
	}
	return false
}

// pseudosFromFolders : candidats dont le pseudo est porté par le chemin (source "path").
// Les pseudos "parsed" (iPoker/Party) viendront avec le support de ces rooms.
func pseudosFromFolders(folders []config.Folder) []api.ManifestPseudo {
	seen := map[string]bool{}
	var out []api.ManifestPseudo
	for _, f := range folders {
		if f.Pseudo == "" {
			continue
		}
		key := f.Room + "\x00" + f.Pseudo
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, api.ManifestPseudo{Room: f.Room, Pseudo: f.Pseudo, Source: "path"})
	}
	return out
}

// indexMissing : retrouve les fichiers scannés dont le sha1 est réclamé par le serveur.
func indexMissing(files []hh.ScannedFile, missing []string) []hh.ScannedFile {
	want := make(map[string]bool, len(missing))
	for _, s := range missing {
		want[strings.ToLower(s)] = true
	}
	var out []hh.ScannedFile
	for _, f := range files {
		if want[f.Sha1] {
			out = append(out, f)
		}
	}
	return out
}
