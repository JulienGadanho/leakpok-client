package update

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"time"

	"github.com/JulienGadanho/leakpok-client/internal/version"
)

const (
	updateFirstCheck = 2 * time.Minute
	updateEvery      = 6 * time.Hour
	// updateRetry : après un échec réseau (PC qui sort de veille, Wi-Fi pas encore connecté au
	// démarrage), on réessaie bien avant les 6 h habituelles.
	updateRetry = 15 * time.Minute
)

// Hooks : ce que la boucle de mise à jour demande à l'interface.
type Hooks struct {
	Enabled func() bool // case « Install updates automatically »
	Busy    func() bool // un envoi est en cours : on n'interrompt pas un upload
	Status  func(msg string)
	// Manual : une version plus récente existe mais ne sera pas installée automatiquement
	// (option désactivée, build local, dossier de l'exe non inscriptible). L'interface propose
	// alors le lien de la release.
	Manual func(info *Info)
	// Install : la mise à jour est téléchargée et vérifiée ; l'interface l'applique et quitte.
	// Retourne une erreur si le remplacement a échoué (l'ancienne version continue).
	Install func(staged string, info *Info) error
}

// Run : vérifie la dernière release au démarrage (après un délai) puis toutes les
// updateEvery, ou immédiatement sur demande (checkNow).
func Run(ctx context.Context, h Hooks, checkNow <-chan struct{}) {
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
		if updateOnce(ctx, h, failed) {
			t.Reset(updateEvery)
		} else {
			t.Reset(updateRetry)
		}
	}
}

// updateOnce : une vérification complète. false = échec réseau, à retenter sous updateRetry.
func updateOnce(ctx context.Context, h Hooks, failed map[string]bool) bool {
	h.Status("Checking for updates…")
	info, err := checkLatest(ctx)
	if err != nil {
		h.Status("Could not reach GitHub to check for updates. Retrying in 15 minutes.")
		return false
	}
	cur, _ := parseVersion(version.Version)
	if !info.Version.newerThan(cur) {
		h.Status("Up to date (v" + version.Version + ").")
		return true
	}
	if failed[info.Tag] {
		h.Status("Version " + info.Version.String() + " could not be verified and was not installed.")
		h.Manual(info)
		return true
	}
	if !h.Enabled() || !Supported() || !selfIsReleaseBuild() {
		h.Status("Version " + info.Version.String() + " is available.")
		h.Manual(info)
		return true
	}

	staged, err := stagedUpdatePath()
	if err != nil {
		h.Status("Update not possible: " + err.Error())
		h.Manual(info)
		return true
	}
	h.Status("Downloading version " + info.Version.String() + "…")
	if err := downloadUpdate(ctx, info, staged); err != nil {
		var pe *fs.PathError
		if errors.As(err, &pe) {
			// Dossier de l'exe non inscriptible (Program Files…) : mise à jour manuelle.
			h.Status("Version " + info.Version.String() + " is available (cannot update this folder automatically).")
			h.Manual(info)
			return true
		}
		h.Status("Update download failed. Retrying in 15 minutes.")
		return false
	}
	if err := verifyUpdateFile(staged, info.Version); err != nil {
		os.Remove(staged)
		failed[info.Tag] = true
		h.Status("Version " + info.Version.String() + " rejected: " + err.Error())
		h.Manual(info)
		return true
	}

	// On attend la fin d'un éventuel envoi : relancer l'agent au milieu d'un upload le couperait.
	// Install revérifie sur le thread de l'interface (un envoi a pu démarrer entre-temps).
	for {
		for h.Busy() {
			select {
			case <-ctx.Done():
				os.Remove(staged)
				return true
			case <-time.After(30 * time.Second):
			}
		}
		err := h.Install(staged, info)
		if errors.Is(err, ErrDeferred) {
			continue
		}
		if err != nil {
			os.Remove(staged)
			h.Status("Update failed: " + err.Error())
			h.Manual(info)
		}
		return true
	}
}

// ErrDeferred : Install a trouvé un envoi en cours ; on réessaie à la fin de celui-ci.
var ErrDeferred = errors.New("upload in progress")
