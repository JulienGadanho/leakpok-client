// leakpok-agent — agent desktop d'auto-import des hand histories vers LeakPok.
//
// Séquence d'un envoi :
//
//	autodetect → scan + sha1 → POST /api/hh/manifest → zips chunkés des seuls fichiers
//	manquants → POST /api/hh/upload séquentiels → bilan.
//
// Une coupure ne demande aucun état local : le prochain manifeste redemandera ce qui manque.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
)

const version = "1.0.8"

func main() {
	// Sans argument (double-clic) : la fenêtre. --tray (autostart Windows) : GUI cachée dans la
	// zone de notification. --updated : lancé par une mise à jour automatique, pendant que
	// l'ancienne version se termine (on attend qu'elle libère le mutex). Les sous-commandes gardent
	// la CLI (non soumise au mutex).
	if gui, tray, updated := guiArgs(os.Args[1:]); gui {
		var wait time.Duration
		if updated {
			wait = 30 * time.Second
		}
		if !acquireSingleInstance(wait) {
			return // une instance tourne déjà (message affiché côté Windows)
		}
		runGUI(tray, updated)
		return
	}
	var err error
	switch os.Args[1] {
	case "send":
		err = cmdSend()
	case "detect":
		err = cmdDetect()
	case "token":
		err = cmdToken(os.Args[2:])
	case "version":
		fmt.Println("leakpok-import", version)
	default:
		usage()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		if errors.Is(err, ErrUnauthorized) {
			fmt.Fprintln(os.Stderr, "Generate a new token on leakpok.com/profile (Desktop import), then run: leakpok-import token <lfu_…>")
		}
		os.Exit(1)
	}
}

// guiArgs : la GUI est lancée sans argument, ou avec seulement --tray et/ou --updated.
func guiArgs(args []string) (gui, tray, updated bool) {
	for _, a := range args {
		switch a {
		case "--tray":
			tray = true
		case "--updated":
			updated = true
		default:
			return false, false, false
		}
	}
	return true, tray, updated
}

func usage() {
	fmt.Println(`leakpok-import ` + version + ` — send your hand histories to LeakPok

Usage:
  leakpok-import send           scan and upload new hands
  leakpok-import detect         list detected hand history folders (uploads nothing)
  leakpok-import token <lfu_…>  save the upload token (from leakpok.com/profile)
  leakpok-import version`)
}

// cmdToken enregistre le token dans la config locale. Passé en argument plutôt que prompté :
// utilisable en script, et la v1 GUI aura son propre champ.
func cmdToken(args []string) error {
	if len(args) != 1 {
		return errors.New("usage: leakpok-import token <lfu_…>")
	}
	t := strings.TrimSpace(args[0])
	if !validToken(t) {
		return errors.New("unexpected format: an upload token starts with lfu_")
	}
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	// Validation par le serveur avant enregistrement (cf. CheckToken) : un token mal collé doit
	// échouer ici, pas au milieu du premier envoi.
	who, err := NewClient(cfg.BaseURL, t).CheckToken()
	switch {
	case errors.Is(err, ErrUnauthorized):
		return errors.New("token rejected by the server (mis-copied, or revoked)")
	case errors.Is(err, ErrSubscriptionInactive):
		return errors.New("token valid, but the subscription for its format is not active")
	case err != nil:
		fmt.Println("⚠ Token not verified (server unreachable) — saved anyway.")
	case who != nil:
		fmt.Println("Token verified — linked to", who.Describe())
	}
	cfg.setToken(t)
	if err := saveConfig(cfg); err != nil {
		return err
	}
	fmt.Println("Token saved:", maskToken(t))
	return nil
}

func cmdDetect() error {
	folders := detectFolders()
	if len(folders) == 0 {
		fmt.Println("No hand history folder detected (Winamax, PokerStars).")
		fmt.Println("Add one manually in the config file:", mustConfigPath())
		return nil
	}
	for _, f := range folders {
		fmt.Printf("  [%s] %s  (screen name: %s)\n", f.Room, f.Path, f.Pseudo)
	}
	return nil
}

func cmdSend() error {
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	res, err := runSend(context.Background(), cfg, Progress{
		Stage: func(msg string) { fmt.Println(msg) },
		Chunk: func(i, n int) { fmt.Printf("Uploading chunk %d/%d… ", i, n) },
		ChunkDone: func(i, n, received int, err error) {
			if err != nil {
				fmt.Printf("REJECTED (%v) — chunk skipped.\n", err)
				return
			}
			fmt.Printf("ok (%d files so far).\n", received)
		},
	}, true) // la commande send vérifie tout : c'est une demande explicite
	if err != nil {
		return err
	}

	fmt.Printf("\nDone: %d scanned, %d new, %d received by the server.\n", res.Scanned, res.Missing, res.Received)
	if res.RejectedChunks > 0 {
		fmt.Printf("⚠ %d chunk(s) permanently rejected.\n", res.RejectedChunks)
	}
	if n := len(res.UnknownPseudos); n > 0 {
		fmt.Printf("⚠ %d screen name(s) to confirm in your web profile (their hands are stored but not analysed yet):\n", n)
		for _, p := range res.UnknownPseudos {
			fmt.Printf("  - %s (%s)\n", p.Pseudo, p.Room)
		}
	}
	if err := saveConfig(cfg); err != nil {
		fmt.Fprintln(os.Stderr, "(config not saved:", err, ")")
	}
	return nil
}

// mergeFolders : autodetect + manuels, dédupliqués par chemin (les manuels priment sur la room).
// Les chemins exclus par l'utilisateur (dossier auto « supprimé ») sont écartés — sans quoi ils
// reviendraient à chaque scan.
func mergeFolders(auto, manual []Folder, excluded ...[]string) []Folder {
	isExcl := func(p string) bool {
		for _, list := range excluded {
			for _, e := range list {
				if strings.EqualFold(e, p) {
					return true
				}
			}
		}
		return false
	}
	byPath := map[string]Folder{}
	for _, f := range auto {
		if isExcl(f.Path) {
			continue
		}
		byPath[strings.ToLower(f.Path)] = f
	}
	for _, f := range manual {
		if st, err := os.Stat(f.Path); err == nil && st.IsDir() {
			byPath[strings.ToLower(f.Path)] = f
		}
	}
	out := make([]Folder, 0, len(byPath))
	for _, f := range byPath {
		out = append(out, f)
	}
	return out
}

// pseudosFromFolders : candidats dont le pseudo est porté par le chemin (source "path").
// Les pseudos "parsed" (iPoker/Party) viendront avec le support de ces rooms.
func pseudosFromFolders(folders []Folder) []manifestPseudo {
	seen := map[string]bool{}
	var out []manifestPseudo
	for _, f := range folders {
		if f.Pseudo == "" {
			continue
		}
		key := f.Room + "\x00" + f.Pseudo
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, manifestPseudo{Room: f.Room, Pseudo: f.Pseudo, Source: "path"})
	}
	return out
}

// indexMissing : retrouve les fichiers scannés dont le sha1 est réclamé par le serveur.
func indexMissing(files []ScannedFile, missing []string) []ScannedFile {
	want := make(map[string]bool, len(missing))
	for _, s := range missing {
		want[strings.ToLower(s)] = true
	}
	var out []ScannedFile
	for _, f := range files {
		if want[f.Sha1] {
			out = append(out, f)
		}
	}
	return out
}

func mustConfigPath() string {
	p, err := configPath()
	if err != nil {
		return "(not found)"
	}
	return p
}
