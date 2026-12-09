package update

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"time"

	"github.com/JulienGadanho/leakpok-client/internal/i18n"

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
	// (option désactivée, build local, dossier de l'exe non inscriptible, mise à jour refusée).
	// L'interface propose alors le lien de la release.
	Manual func(info *Info)
	// Confirm : demande à l'utilisateur s'il veut installer la version info, AVANT tout
	// téléchargement. Bloque jusqu'à la réponse (ou l'annulation de ctx). Rien n'est écrit ni
	// lancé sans un oui.
	Confirm func(ctx context.Context, info *Info) bool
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

// Étapes remplaçables dans les tests (pas de réseau, pas de signature à vérifier).
var (
	latestRelease = checkLatest
	canSelfUpdate = func() bool { return Supported() && selfIsReleaseBuild() }
	download      = downloadUpdate
	verifyStaged  = verifyUpdateFile
	stagingPath   = stagedUpdatePath
)

// updateOnce : une vérification complète. false = échec réseau, à retenter sous updateRetry.
func updateOnce(ctx context.Context, h Hooks, failed map[string]bool) bool {
	h.Status(i18n.T("Checking for updates…"))
	info, err := latestRelease(ctx)
	if err != nil {
		h.Status(i18n.T("Could not reach GitHub to check for updates. Retrying in 15 minutes."))
		return false
	}
	cur, _ := parseVersion(version.Version)
	if !info.Version.newerThan(cur) {
		h.Status(i18n.T("Up to date (v%s).", version.Version))
		return true
	}
	if failed[info.Tag] {
		h.Status(i18n.T("Version %s could not be verified and was not installed.", info.Version.String()))
		h.Manual(info)
		return true
	}
	if !h.Enabled() || !canSelfUpdate() {
		h.Status(i18n.T("Version %s is available.", info.Version.String()))
		h.Manual(info)
		return true
	}

	if h.Confirm == nil || !h.Confirm(ctx, info) {
		h.Status(i18n.T("Version %s is available.", info.Version.String()))
		h.Manual(info)
		return true
	}

	staged, err := stagingPath()
	if err != nil {
		h.Status(i18n.T("Update not possible: %v", err))
		h.Manual(info)
		return true
	}
	h.Status(i18n.T("Downloading version %s…", info.Version.String()))
	if err := download(ctx, info, staged); err != nil {
		var pe *fs.PathError
		if errors.As(err, &pe) {
			// Dossier de l'exe non inscriptible (Program Files…) : mise à jour manuelle.
			h.Status(i18n.T("Version %s is available (cannot update this folder automatically).", info.Version.String()))
			h.Manual(info)
			return true
		}
		h.Status(i18n.T("Update download failed. Retrying in 15 minutes."))
		return false
	}
	if err := verifyStaged(staged, info.Version); err != nil {
		os.Remove(staged)
		failed[info.Tag] = true
		h.Status(i18n.T("Version %s rejected: %v", info.Version.String(), err))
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
			h.Status(i18n.T("Update failed: %v", err))
			h.Manual(info)
		}
		return true
	}
}

// ErrDeferred : Install a trouvé un envoi en cours ; on réessaie à la fin de celui-ci.
var ErrDeferred = errors.New("upload in progress")
