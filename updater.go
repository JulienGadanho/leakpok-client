package main

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"time"
)

const (
	updateFirstCheck = 2 * time.Minute
	updateEvery      = 6 * time.Hour
)

// updaterHooks : ce que la boucle de mise à jour demande à l'interface.
type updaterHooks struct {
	Enabled func() bool // case « Install updates automatically »
	Busy    func() bool // un envoi est en cours : on n'interrompt pas un upload
	Status  func(msg string)
	// Manual : une version plus récente existe mais ne sera pas installée automatiquement
	// (option désactivée, build local, dossier de l'exe non inscriptible). L'interface propose
	// alors le lien de la release.
	Manual func(info *updateInfo)
	// Install : la mise à jour est téléchargée et vérifiée ; l'interface l'applique et quitte.
	// Retourne une erreur si le remplacement a échoué (l'ancienne version continue).
	Install func(staged string, info *updateInfo) error
}

// runUpdater : vérifie la dernière release au démarrage (après un délai) puis toutes les
// updateEvery, ou immédiatement sur demande (checkNow).
func runUpdater(ctx context.Context, h updaterHooks, checkNow <-chan struct{}) {
	cleanupUpdateLeftovers()
	failed := map[string]bool{} // tags dont la vérification a échoué : pas de nouvel essai
	t := time.NewTimer(updateFirstCheck)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-checkNow:
			if !t.Stop() {
				select {
				case <-t.C:
				default:
				}
			}
		}
		updateOnce(ctx, h, failed)
		t.Reset(updateEvery)
	}
}

func updateOnce(ctx context.Context, h updaterHooks, failed map[string]bool) {
	h.Status("Checking for updates…")
	info, err := checkLatest(ctx)
	if err != nil {
		h.Status("Update check failed: " + err.Error())
		return
	}
	cur, _ := parseVersion(version)
	if !info.Version.newerThan(cur) {
		h.Status("Up to date (v" + version + ").")
		return
	}
	if failed[info.Tag] {
		h.Status("Version " + info.Version.String() + " could not be verified and was not installed.")
		h.Manual(info)
		return
	}
	if !h.Enabled() || !updatesSupported() || !selfIsReleaseBuild() {
		h.Status("Version " + info.Version.String() + " is available.")
		h.Manual(info)
		return
	}

	staged, err := stagedUpdatePath()
	if err != nil {
		h.Status("Update not possible: " + err.Error())
		h.Manual(info)
		return
	}
	h.Status("Downloading version " + info.Version.String() + "…")
	if err := downloadUpdate(ctx, info, staged); err != nil {
		var pe *fs.PathError
		if errors.As(err, &pe) {
			// Dossier de l'exe non inscriptible (Program Files…) : mise à jour manuelle.
			h.Status("Version " + info.Version.String() + " is available (cannot update this folder automatically).")
			h.Manual(info)
			return
		}
		h.Status("Update download failed: " + err.Error())
		return
	}
	if err := verifyUpdateFile(staged, info.Version); err != nil {
		os.Remove(staged)
		failed[info.Tag] = true
		h.Status("Version " + info.Version.String() + " rejected: " + err.Error())
		h.Manual(info)
		return
	}

	// On attend la fin d'un éventuel envoi : relancer l'agent au milieu d'un upload le couperait.
	// Install revérifie sur le thread de l'interface (un envoi a pu démarrer entre-temps).
	for {
		for h.Busy() {
			select {
			case <-ctx.Done():
				os.Remove(staged)
				return
			case <-time.After(30 * time.Second):
			}
		}
		err := h.Install(staged, info)
		if errors.Is(err, errUpdateDeferred) {
			continue
		}
		if err != nil {
			os.Remove(staged)
			h.Status("Update failed: " + err.Error())
			h.Manual(info)
		}
		return
	}
}

// errUpdateDeferred : Install a trouvé un envoi en cours ; on réessaie à la fin de celui-ci.
var errUpdateDeferred = errors.New("upload in progress")
