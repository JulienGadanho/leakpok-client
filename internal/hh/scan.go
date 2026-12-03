package hh

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/JulienGadanho/leakpok-client/internal/config"
)

// ScannedFile : un fichier de HH trouvé sur le disque, prêt à être annoncé au manifeste.
type ScannedFile struct {
	AbsPath string
	Room    string
	RelPath string // "room/basename" — cosmétique côté serveur, mais sert de clé anti-collision
	Size    int64
	Sha1    string
	// Data : instantané du contenu (envoi incrémental). L'empreinte annoncée et le contenu zippé
	// viennent alors des MÊMES octets, même si le client poker écrit dans le fichier entre-temps
	// (le serveur ignore tout contenu dont le sha1 n'a pas été annoncé).
	// nil : le contenu sera relu au moment du zip et revérifié (cf. chunk.go).
	Data []byte
}

// Envoi incrémental : au lieu de relire tout l'historique, on ne regarde que les fichiers dont la
// date de modification OU de création est postérieure au début du dernier envoi réussi (moins
// WatermarkMargin). Rien d'autre n'est mémorisé : pas d'index qui grossit avec les années.
//
//   - Date de création : Windows la remet à l'heure d'une copie, alors que la date de
//     modification est conservée. Une vieille archive copiée dans un dossier surveillé est donc vue.
//   - Dossier froid : aucun fichier créé dedans depuis coldDirAfter (la date d'un dossier change
//     quand on y crée, supprime ou renomme un fichier). Il n'est plus parcouru : c'est le cas des
//     archives rangées par date. Les mains d'une session s'ajoutent à un fichier récent, donc dans
//     un dossier récent. Le dossier racine est toujours parcouru.
//   - Fichier ouvert en écriture : la liste du dossier renvoie sa taille et sa date avec un temps
//     de retard (constaté sur NTFS). Pour tout fichier actif depuis moins de freshEntryWindow, on
//     relit ses infos directement (os.Stat).
//
// Les cas restants (fichier DÉPLACÉ sur le même disque, qui garde ses deux dates ; horloge
// modifiée) sont rattrapés par la vérification complète (fullCheckEvery, engine.go).
const (
	coldDirAfter     = 7 * 24 * time.Hour
	freshEntryWindow = 48 * time.Hour
	WatermarkMargin  = 5 * time.Minute
	maxSnapshotBytes = 64 << 20
)

// ScanPlan : ce qu'un envoi doit regarder.
type ScanPlan struct {
	Full  func(config.Folder) bool // dossier à vérifier en entier (sinon : incrémental)
	Since time.Time                // repère de l'incrémental
	Now   time.Time
}

func later(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

// Walk parcourt root et appelle fn pour chaque fichier de HH à traiter, avec des infos à jour.
// full : tous les fichiers. Sinon : seulement ceux modifiés ou créés depuis since.
func Walk(ctx context.Context, root string, full bool, since, now time.Time, fn func(path string, info fs.FileInfo) error) error {
	return filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err() // annulation demandée
		}
		if err != nil {
			return nil // dossier illisible : on continue, un HH inaccessible n'arrête pas l'envoi
		}
		if d.IsDir() {
			if full || path == root {
				return nil
			}
			if info, err := d.Info(); err == nil && now.Sub(info.ModTime()) > coldDirAfter {
				return fs.SkipDir
			}
			return nil
		}
		if !isHandHistory(d.Name()) {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		if !full {
			m, c := fileTimes(info)
			if seen := later(m, c); seen.Before(since) && now.Sub(seen) > freshEntryWindow {
				return nil
			}
			if fresh, err := os.Stat(path); err == nil {
				info = fresh
			}
			if m, c := fileTimes(info); later(m, c).Before(since) {
				return nil
			}
		}
		if info.Size() == 0 {
			return nil
		}
		return fn(path, info)
	})
}

// Scan parcourt chaque dossier selon plan et calcule le sha1 du CONTENU BRUT.
//
// Le sha1 porte l'octet près : BOM PokerStars inclus. Un fichier de session en cours d'écriture
// grossit entre deux runs → nouveau sha1 → il repartira entier au run suivant. C'est voulu et sans
// risque (dédup par hand_uid au store) ; ne jamais tenter de diff incrémental intra-fichier.
// onProgress est appelé au fil du scan (fichiers traités, octets lus) : hacher un gros corpus
// prend des minutes, et sans ce retour l'interface paraît figée.
func Scan(ctx context.Context, folders []config.Folder, plan ScanPlan, onProgress func(files int, bytes int64)) ([]ScannedFile, error) {
	var out []ScannedFile
	var scannedBytes int64
	seen := map[string]bool{} // dédup par sha1 : le même fichier sous deux dossiers = une entrée

	for _, f := range folders {
		full := plan.Full(f)
		err := Walk(ctx, f.Path, full, plan.Since, plan.Now, func(path string, info fs.FileInfo) error {
			sf := ScannedFile{AbsPath: path, Size: info.Size()}
			if full {
				sum, err := cachedHash(path, info)
				if err != nil {
					return nil
				}
				sf.Sha1 = sum
				sf.Room = sniffRoom(path)
			} else {
				data, sum, err := snapshot(path)
				if err != nil {
					return nil
				}
				sf.Sha1, sf.Data = sum, data
				if data != nil {
					sf.Size = int64(len(data))
					sf.Room = sniffBytes(data)
				} else {
					sf.Room = sniffRoom(path)
				}
			}
			scannedBytes += sf.Size
			if onProgress != nil {
				onProgress(len(out)+1, scannedBytes)
			}
			if sf.Size == 0 || seen[sf.Sha1] {
				return nil
			}
			seen[sf.Sha1] = true
			// La room vient du CONTENU du fichier : un dossier peut en mélanger plusieurs.
			// La room du dossier ne sert que de repli quand aucune signature ne matche.
			if sf.Room == "" {
				sf.Room = f.Room
			}
			sf.RelPath = sf.Room + "/" + filepath.Base(path)
			out = append(out, sf)
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// snapshot : lit le fichier en mémoire et en calcule le sha1 sur ces octets. Au-delà de
// maxSnapshotBytes (cas extrême), pas d'instantané : sha1 en flux, contenu revérifié au zip.
func snapshot(path string) (data []byte, sum string, err error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, "", err
	}
	defer f.Close()
	var buf bytes.Buffer
	n, err := io.Copy(&buf, io.LimitReader(f, maxSnapshotBytes+1))
	if err != nil {
		return nil, "", err
	}
	if n > maxSnapshotBytes {
		sum, err := hashFile(path)
		return nil, sum, err
	}
	return buf.Bytes(), sha1Hex(buf.Bytes()), nil
}

func sha1Hex(b []byte) string {
	h := sha1.Sum(b)
	return hex.EncodeToString(h[:])
}

// isHandHistory : .txt et .xml uniquement, récapitulatifs de tournoi (« summary ») inclus. Le
// serveur les stocke dès maintenant ; leur analyse (résultats, bounties, places) viendra après.
func isHandHistory(name string) bool {
	ext := filepath.Ext(strings.ToLower(name))
	return ext == ".txt" || ext == ".xml"
}

// Cache mémoire des sha1 pour la vérification complète, clé = chemin, valide tant que taille et
// mtime n'ont pas bougé : un « Send now » répété ne relit pas tout l'historique.
type hashEntry struct {
	size  int64
	mtime time.Time
	sum   string
}

var (
	hashCacheMu sync.Mutex
	hashCache   = map[string]hashEntry{}
)

func cachedHash(path string, info fs.FileInfo) (string, error) {
	hashCacheMu.Lock()
	e, ok := hashCache[path]
	hashCacheMu.Unlock()
	if ok && e.size == info.Size() && e.mtime.Equal(info.ModTime()) {
		return e.sum, nil
	}
	sum, err := hashFile(path)
	if err != nil {
		return "", err
	}
	hashCacheMu.Lock()
	hashCache[path] = hashEntry{size: info.Size(), mtime: info.ModTime(), sum: sum}
	hashCacheMu.Unlock()
	return sum, nil
}

func hashFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()

	h := sha1.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
