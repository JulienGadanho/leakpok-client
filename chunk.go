package main

import (
	"archive/zip"
	"context"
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
func buildChunks(ctx context.Context, files []ScannedFile, scratchDir string, onProgress func(done, total int)) ([]string, error) {
	if err := os.MkdirAll(scratchDir, 0o700); err != nil {
		return nil, err
	}

	var chunks []string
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
			return nil, ctx.Err()
		}
		if zw == nil || curBytes+sf.Size > maxChunkBytes || curEntries+1 > maxChunkEntries {
			if err := closeCurrent(); err != nil {
				return nil, err
			}
			if err := openNext(); err != nil {
				return nil, err
			}
		}
		if err := addFile(zw, sf); err != nil {
			closeCurrent()
			return nil, fmt.Errorf("adding %s to the chunk: %w", sf.AbsPath, err)
		}
		curBytes += sf.Size
		curEntries++
		if onProgress != nil {
			onProgress(i+1, len(files))
		}
	}
	if err := closeCurrent(); err != nil {
		return nil, err
	}
	return chunks, nil
}

func addFile(zw *zip.Writer, sf ScannedFile) error {
	in, err := os.Open(sf.AbsPath)
	if err != nil {
		return err
	}
	defer in.Close()

	w, err := zw.Create(sf.RelPath)
	if err != nil {
		return err
	}
	_, err = io.Copy(w, in)
	return err
}

func cleanupChunks(paths []string) {
	for _, p := range paths {
		os.Remove(p)
	}
}
