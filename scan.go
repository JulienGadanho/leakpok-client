package main

import (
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
)

// ScannedFile : un fichier de HH trouvé sur le disque, prêt à être annoncé au manifeste.
type ScannedFile struct {
	AbsPath string
	Room    string
	RelPath string // "room/basename" — cosmétique côté serveur, mais sert de clé anti-collision
	Size    int64
	Sha1    string
}

// scanFolders parcourt récursivement chaque dossier et calcule le sha1 du CONTENU BRUT.
//
// Le sha1 porte l'octet près : BOM PokerStars inclus. Un fichier de session en cours d'écriture
// grossit entre deux runs → nouveau sha1 → il repartira entier au run suivant. C'est voulu et sans
// risque (dédup par hand_uid au store) ; ne jamais tenter de diff incrémental intra-fichier.
// onProgress est appelé au fil du scan (fichiers traités, octets lus) : hacher un gros corpus
// prend des minutes, et sans ce retour l'interface paraît figée.
func scanFolders(ctx context.Context, folders []Folder, onProgress func(files int, bytes int64)) ([]ScannedFile, error) {
	var out []ScannedFile
	var scannedBytes int64
	seen := map[string]bool{} // dédup par sha1 : le même fichier sous deux dossiers = une entrée

	for _, f := range folders {
		err := filepath.WalkDir(f.Path, func(path string, d fs.DirEntry, err error) error {
			if ctx.Err() != nil {
				return ctx.Err() // annulation demandée
			}
			if err != nil {
				return nil // dossier illisible : on continue, un HH inaccessible n'arrête pas l'envoi
			}
			if d.IsDir() {
				return nil
			}
			if !isHandHistory(d.Name()) {
				return nil
			}
			info, err := d.Info()
			if err != nil || info.Size() == 0 {
				return nil
			}
			sum, err := cachedHash(path, info)
			if err != nil {
				return nil
			}
			scannedBytes += info.Size()
			if onProgress != nil {
				onProgress(len(out)+1, scannedBytes)
			}
			if seen[sum] {
				return nil
			}
			seen[sum] = true
			// La room vient du CONTENU du fichier : un dossier peut en mélanger plusieurs.
			// La room du dossier ne sert que de repli quand aucune signature ne matche.
			room := sniffRoom(path)
			if room == "" {
				room = f.Room
			}
			out = append(out, ScannedFile{
				AbsPath: path,
				Room:    room,
				RelPath: room + "/" + d.Name(),
				Size:    info.Size(),
				Sha1:    sum,
			})
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// isHandHistory : .txt et .xml uniquement. Les récapitulatifs de tournoi (« summary ») sont
// désormais inclus — le pipeline serveur s'en servira (résultats de MTT, bounties, positions
// finales) ; tant que ce support n'est pas déployé, ils sont stockés sans être analysés.
func isHandHistory(name string) bool {
	ext := filepath.Ext(strings.ToLower(name))
	return ext == ".txt" || ext == ".xml"
}

// Cache mémoire des sha1, clé = chemin, valide tant que taille et mtime n'ont pas bougé. Avec
// l'envoi toutes les 10 min, re-hacher tout l'historique à chaque tick coûterait des minutes
// de disque en pleine session ; seuls les fichiers modifiés sont relus.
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
