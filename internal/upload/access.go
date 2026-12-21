package upload

import (
	"errors"

	"github.com/JulienGadanho/leakpok-client/internal/api"
	"github.com/JulienGadanho/leakpok-client/internal/config"
)

var (
	// ErrStarredOnly : ce compte n'envoie que les mains marquées d'une étoile.
	ErrStarredOnly = errors.New("this account only sends starred hands")
	// ErrModeUnknown : le serveur n'a pas dit ce que le compte peut envoyer. Rien n'est envoyé.
	ErrModeUnknown = errors.New("the server did not say what this account may send: nothing was sent")
	// ErrImportNotConfirmed : import unique du compte gratuit, pas encore lancé par l'utilisateur.
	ErrImportNotConfirmed = errors.New("the one-time import has not been confirmed yet")
)

// authorize demande au serveur ce que le compte peut envoyer. nil : l'historique peut partir.
func authorize(s server, cfg *config.Config) error {
	who, err := s.CheckToken()
	if err != nil {
		return err
	}
	mode := who.Mode()
	ApplyMode(cfg, mode)
	switch mode {
	case api.SyncFull:
		return nil
	case api.SyncFirstImport:
		if !cfg.ImportConfirmed {
			return ErrImportNotConfirmed
		}
		return nil
	case api.SyncStarredOnly:
		return ErrStarredOnly
	}
	return ErrModeUnknown
}

// ApplyMode retient le mode reçu. Un compte qui retrouve le droit d'envoyer son historique
// (abonnement pris) repart d'une vérification complète : ce qui a été joué entre-temps n'est jamais
// parti. Un mode inconnu ne change rien.
func ApplyMode(cfg *config.Config, mode api.SyncMode) {
	if mode == "" || cfg.SyncMode == string(mode) {
		return
	}
	if cfg.SyncMode == string(api.SyncStarredOnly) {
		cfg.ForgetSent()
	}
	cfg.SyncMode = string(mode)
}

// finishImport ferme l'import unique une fois l'historique entièrement reçu. S'il reste un fichier en
// cours d'écriture ou une partie rejetée, l'import reste ouvert et l'envoi suivant réessaie. Un envoi
// complet où le serveur ne prend plus rien ferme aussi l'import : ce qui reste, il le refuse.
// Un échec de la fermeture n'est pas un échec de l'envoi : elle sera redemandée.
func finishImport(s server, cfg *config.Config, res *SendResult) error {
	stuck := res.Received == 0 && res.Skipped == 0
	if cfg.SyncMode != string(api.SyncFirstImport) || !res.Full || !(res.Complete || stuck) {
		return nil
	}
	sync, err := s.FinishImport()
	if errors.Is(err, api.ErrUnauthorized) {
		return err
	}
	if err != nil || sync == nil {
		return nil
	}
	if mode := (&api.WhoAmI{Sync: sync}).Mode(); mode == api.SyncStarredOnly {
		ApplyMode(cfg, mode)
		res.ImportDone = true
	}
	return nil
}
