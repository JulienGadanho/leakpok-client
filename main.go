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

	"github.com/JulienGadanho/leakpok-client/internal/api"
	"github.com/JulienGadanho/leakpok-client/internal/config"
	"github.com/JulienGadanho/leakpok-client/internal/gui"
	"github.com/JulienGadanho/leakpok-client/internal/hh"
	"github.com/JulienGadanho/leakpok-client/internal/i18n"
	"github.com/JulienGadanho/leakpok-client/internal/install"
	"github.com/JulienGadanho/leakpok-client/internal/platform"
	"github.com/JulienGadanho/leakpok-client/internal/upload"
	"github.com/JulienGadanho/leakpok-client/internal/version"
	"github.com/ncruces/zenity"
)

func main() {
	// Sans argument (double-clic) : la fenêtre. Les options de lancement (guiArgs) gardent la GUI ;
	// les sous-commandes gardent la CLI (non soumise au mutex).
	if opts, wait, ok := guiArgs(os.Args[1:]); ok {
		cfg, err := config.Load()
		if err != nil {
			cfg = &config.Config{}
		}
		i18n.Set(i18n.Resolve(cfg.Language))
		var d time.Duration
		if wait {
			d = 30 * time.Second
		}
		if !platform.AcquireSingleInstance(d) {
			return // une instance tourne déjà (message affiché côté Windows)
		}
		// L'exe s'installe à sa place et c'est la copie installée qui tourne (cf. install.Route).
		// En cas d'échec (antivirus, instance qui ne se ferme pas), rien n'est modifié : l'agent
		// tourne là où il est et l'explique.
		next, installed, err := install.Route(cfg)
		if err != nil {
			opts.InstallError = err
		}
		if err == nil && next != "" {
			args := []string{"--restart"}
			if opts.Hidden {
				args = append(args, "--tray")
			}
			if opts.Updated {
				args = append(args, "--updated")
			}
			if installed || opts.Installed {
				args = append(args, "--installed")
			}
			if platform.Launch(next, args...) == nil {
				return
			}
		}
		gui.Run(opts)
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
		fmt.Println("leakpok-import", version.Version)
	case "--uninstall":
		err = cmdUninstall()
	default:
		usage()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		if errors.Is(err, api.ErrUnauthorized) {
			fmt.Fprintln(os.Stderr, "Generate a new token on leakpok.com/profile (Desktop import), then run: leakpok-import token <lfu_…>")
		}
		os.Exit(1)
	}
}

// guiArgs : la GUI est lancée sans argument, ou seulement avec ces options :
//
//	--tray       démarrage avec Windows : cachée dans la zone de notification ;
//	--updated    lancée par une mise à jour automatique ;
//	--restart    relance (langue, installation) : attendre que l'instance précédente se ferme ;
//	--installed  copie installée qui vient d'être posée.
//
// wait : attendre le mutex, l'instance précédente est en train de quitter.
func guiArgs(args []string) (opts gui.Options, wait, ok bool) {
	for _, a := range args {
		switch a {
		case "--tray":
			opts.Hidden = true
		case "--updated":
			opts.Updated, wait = true, true
		case "--restart":
			wait = true
		case "--installed":
			opts.Installed = true
		default:
			return gui.Options{}, false, false
		}
	}
	return opts, wait, true
}

// cmdUninstall : lancé par « Applications installées » de Windows (UninstallString), ou par le
// bouton des réglages. Ferme l'instance en cours, puis retire l'installation.
func cmdUninstall() error {
	cfg, err := config.Load()
	if err != nil {
		cfg = &config.Config{}
	}
	i18n.Set(i18n.Resolve(cfg.Language))
	if zenity.Question(i18n.T("Uninstall LeakPok from this computer?\n\nThe hands already sent stay in your LeakPok account."),
		zenity.Title("LeakPok"), zenity.WarningIcon,
		zenity.OKLabel(i18n.T("Uninstall")), zenity.CancelLabel(i18n.T("Cancel"))) != nil {
		return nil // annulé
	}
	platform.RequestQuit(15 * time.Second)
	if err := install.Uninstall(); err != nil {
		zenity.Error(i18n.T("LeakPok could not be removed completely:\n%v", err), zenity.Title("LeakPok"))
		return err
	}
	zenity.Info(i18n.T("LeakPok was uninstalled."), zenity.Title("LeakPok"))
	return nil
}

func usage() {
	fmt.Println(`leakpok-import ` + version.Version + ` — send your hand histories to LeakPok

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
	if !config.ValidToken(t) {
		return errors.New("unexpected format: an upload token starts with lfu_")
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	// Validation par le serveur avant enregistrement (cf. CheckToken) : un token mal collé doit
	// échouer ici, pas au milieu du premier envoi.
	who, err := api.NewClient(cfg.BaseURL, t).CheckToken()
	switch {
	case errors.Is(err, api.ErrUnauthorized):
		return errors.New("token rejected by the server (mis-copied, or revoked)")
	case errors.Is(err, api.ErrSubscriptionInactive):
		return errors.New("token valid, but the subscription for its format is not active")
	case err != nil:
		fmt.Println("⚠ Token not verified (server unreachable) — saved anyway.")
	case who != nil:
		fmt.Println("Token verified — linked to", who.Describe())
	}
	cfg.SetToken(t)
	if err := config.Save(cfg); err != nil {
		return err
	}
	fmt.Println("Token saved:", config.MaskToken(t))
	return nil
}

func cmdDetect() error {
	folders := hh.Detect()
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
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	cfg.ImportConfirmed = true // demande explicite, y compris pour l'import unique d'un compte gratuit
	res, err := upload.Run(context.Background(), cfg, upload.Progress{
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
		fmt.Printf("Next step: confirm %d screen name(s) on leakpok.com/welcome; your hands are stored, the analysis starts after that:\n", n)
		for _, p := range res.UnknownPseudos {
			fmt.Printf("  - %s (%s)\n", p.Pseudo, p.Room)
		}
	}
	if err := config.Save(cfg); err != nil {
		fmt.Fprintln(os.Stderr, "(config not saved:", err, ")")
	}
	return nil
}

func mustConfigPath() string {
	p, err := config.Path()
	if err != nil {
		return "(not found)"
	}
	return p
}
