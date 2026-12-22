package api

import (
	"bytes"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// SyncMode : ce que le compte a le droit d'envoyer, décidé par le serveur (whoami).
type SyncMode string

const (
	// SyncFull : LeakFinder payant, tout l'historique puis les nouvelles mains.
	SyncFull SyncMode = "full"
	// SyncFirstImport : LeakFinder gratuit, un seul import de l'historique.
	SyncFirstImport SyncMode = "first_import"
	// SyncStarredOnly : LeakPok Run seul, ou import gratuit déjà fait. Seules les mains marquées
	// d'une étoile partent.
	SyncStarredOnly SyncMode = "starred_only"
)

// Sync : mode d'envoi du compte. Reason est informatif.
type Sync struct {
	Mode   SyncMode `json:"mode"`
	Reason string   `json:"reason"`
}

// Starred : envoi des mains marquées d'une étoile.
type Starred struct {
	Enabled      bool     `json:"enabled"`
	Rooms        []string `json:"rooms"`
	MaxHands     int      `json:"max_hands"`
	MaxHandChars int      `json:"max_hand_chars"`
	// FinalTables : tables finales envoyées d'elles-mêmes ; nil si le serveur ne connaît pas.
	FinalTables *FinalTables `json:"final_tables"`
}

type FinalTables struct {
	Enabled bool     `json:"enabled"`
	Rooms   []string `json:"rooms"`
}

// SendsFinals : ce compte reçoit ses tables finales du logiciel. En envoi complet, le site les trouve
// lui-même.
func (w *WhoAmI) SendsFinals() bool {
	return w.Mode() == SyncStarredOnly && w.Starred != nil && w.Starred.Enabled &&
		w.Starred.FinalTables != nil && w.Starred.FinalTables.Enabled
}

// RunInfo : accès à LeakPok Run.
type RunInfo struct {
	Access       bool   `json:"access"`
	FavoritesURL string `json:"favorites_url"`
}

// Mode : le mode d'envoi, ou "" si le serveur ne le dit pas ou en donne un que cette version ne
// connaît pas. "" ne vaut JAMAIS autorisation : dans le doute, l'historique reste sur le PC.
func (w *WhoAmI) Mode() SyncMode {
	if w == nil || w.Sync == nil {
		return ""
	}
	switch w.Sync.Mode {
	case SyncFull, SyncFirstImport, SyncStarredOnly:
		return w.Sync.Mode
	}
	return ""
}

// Owner : le compte, masqué par le serveur, sans le format. "" si inconnu.
func (w *WhoAmI) Owner() string {
	if w == nil {
		return ""
	}
	return firstNonEmpty(w.AccountLabel, w.Email)
}

// SameSite : raw si c'est une page du serveur base (même schéma, même hôte), sinon "". Une URL reçue
// par l'API n'est ouverte dans le navigateur qu'après ce contrôle.
func SameSite(base, raw string) string {
	b, err1 := url.Parse(base)
	u, err2 := url.Parse(raw)
	if err1 != nil || err2 != nil || u.User != nil || u.Host == "" ||
		!strings.EqualFold(u.Scheme, b.Scheme) || !strings.EqualFold(u.Host, b.Host) {
		return ""
	}
	return u.String()
}

// FinishImport ferme l'import unique du compte gratuit (POST /api/hh/import/finish) et rend le mode
// qui s'applique ensuite. Sans effet sur les autres comptes.
func (c *Client) FinishImport() (*Sync, error) {
	var out struct {
		Sync *Sync `json:"sync"`
	}
	err := c.retry("import finish", func() error {
		r, err := http.NewRequest("POST", c.baseURL+"/api/hh/import/finish", bytes.NewReader([]byte("{}")))
		if err != nil {
			return err
		}
		r.Header.Set("Content-Type", "application/json")
		return c.do(r, &out)
	})
	if err != nil {
		return nil, err
	}
	return out.Sync, nil
}

// rateLimitDelay : en-tête Retry-After en secondes, borné entre 5 s et 1 h ; 1 min s'il manque.
func rateLimitDelay(h string) time.Duration {
	n, err := strconv.Atoi(strings.TrimSpace(h))
	if err != nil || n < 0 {
		return time.Minute
	}
	return min(max(time.Duration(n)*time.Second, 5*time.Second), time.Hour)
}
