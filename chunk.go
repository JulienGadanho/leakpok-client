package main

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// Bornes d'un chunk. Le serveur rejette à 50 Mo de zip ET à 5000 entrées : on garde de la marge
// sur les DEUX axes — un lot de micro-fichiers HH peut crever le plafond d'entrées bien avant
// celui de taille.
const (
	maxChunkBytes   = 40 * 1024 * 1024
	maxChunkEntries = 2000
)

// buildChunks groupe les fichiers en zips séquentiels sous le scratch donné.
// Un chunk peut mélanger les rooms (décision itw : UN zip multi-rooms) ; la séparation par room
// ne vit que dans les chemins internes "room/basename" — cosmétiques pour le serveur, qui réécrit
// les noms de toute façon.
//
// La borne de taille s'applique aux octets NON compressés ajoutés au chunk : les HH compressent
// à ~10:1, donc le zip final est très en dessous de 40 Mo. Estimer la taille compressée en amont
// ne vaut pas la complexité ; la marge serveur (50 Mo) absorbe le pire cas.
// onProgress est appelé après chaque fichier zippé : compresser un gros corpus prend des
// minutes et se fait AVANT le premier envoi — sans ce retour, l'interface semble figée.
//
// skipped : fichiers modifiés depuis leur empreinte (session en cours d'écriture). Le serveur
// ignorerait leur contenu, dont le sha1 n'a pas été annoncé ; ils repartent au prochain envoi,
// puisque leur date de modification est postérieure au début de celui-ci.
func buildChunks(ctx context.Context, files []ScannedFile, scratchDir string, onProgress func(done, total int)) (chunks []string, skipped int, err error) {
	if err := os.MkdirAll(scratchDir, 0o700); err != nil {
		return nil, 0, err
	}

	var zw *zip.Writer
	var zf *os.File
	var curBytes int64
	var curEntries int

	closeCurrent := func() error {
		if zw == nil {
			return nil
		}
		if err := zw.Close(); err != nil {
			zf.Close()
			return err
		}
		return zf.Close()
	}

	openNext := func() error {
		path := filepath.Join(scratchDir, fmt.Sprintf("chunk_%03d.zip", len(chunks)+1))
		f, err := os.Create(path)
		if err != nil {
			return err
		}
		zf, zw = f, zip.NewWriter(f)
		curBytes, curEntries = 0, 0
		chunks = append(chunks, path)
		return nil
	}

	for i, sf := range files {
		if ctx.Err() != nil {
			closeCurrent()
			cleanupChunks(chunks) // annulation : ne pas laisser de zips orphelins dans le temp
			return nil, 0, ctx.Err()
		}
		if onProgress != nil {
			onProgress(i+1, len(files))
		}
		data, err := fileContent(sf)
		size := int64(len(data))
		if errors.Is(err, errTooLargeForCheck) {
			size, err = sf.Size, nil // très gros fichier : copié en flux, sans revérification
		}
		if err != nil {
			skipped++ // illisible ou modifié depuis le scan : repartira au prochain envoi
			continue
		}
		if zw == nil || curBytes+size > maxChunkBytes || curEntries+1 > maxChunkEntries {
			if err := closeCurrent(); err != nil {
				return nil, 0, err
			}
			if err := openNext(); err != nil {
				return nil, 0, err
			}
		}
		w, err := zw.Create(sf.RelPath)
		if err == nil && data != nil {
			_, err = w.Write(data)
		} else if err == nil {
			err = copyFile(w, sf.AbsPath)
		}
		if err != nil {
			closeCurrent()
			cleanupChunks(chunks)
			return nil, 0, fmt.Errorf("adding %s to the chunk: %w", sf.AbsPath, err)
		}
		curBytes += size
		curEntries++
	}
	if err := closeCurrent(); err != nil {
		return nil, 0, err
	}
	return chunks, skipped, nil
}

var (
	// errChangedSinceScan : le fichier ne correspond plus à l'empreinte annoncée au manifeste.
	errChangedSinceScan = errors.New("file changed since it was scanned")
	// errTooLargeForCheck : au-delà de maxSnapshotBytes, le fichier n'est pas chargé en mémoire.
	errTooLargeForCheck = errors.New("file too large to check in memory")
)

// fileContent : les octets à zipper, garantis conformes au sha1 annoncé. L'instantané pris au
// scan quand il existe ; sinon le fichier relu et revérifié.
func fileContent(sf ScannedFile) ([]byte, error) {
	if sf.Data != nil {
		return sf.Data, nil
	}
	f, err := os.Open(sf.AbsPath)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxSnapshotBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxSnapshotBytes {
		return nil, errTooLargeForCheck
	}
	if sha1Hex(data) != sf.Sha1 {
		return nil, errChangedSinceScan
	}
	return data, nil
}

func copyFile(w io.Writer, path string) error {
	in, err := os.Open(path)
	if err != nil {
		return err
	}
	defer in.Close()
	_, err = io.Copy(w, in)
	return err
}

func cleanupChunks(paths []string) {
	for _, p := range paths {
		os.Remove(p)
	}
}
