package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

// BaseURL de production. TLS en place depuis le 2026-08-17 (leakpok.com, HTTP 301 vers HTTPS) :
// le client EXIGE désormais https:// — le token d'upload ne doit jamais transiter en clair.
const DefaultBaseURL = "https://leakpok.com"

// allowOtherHosts : une build de développement (tag leakpokdev) accepte d'autres hôtes HTTPS que
// leakpok.com, pour viser un serveur de test. Jamais dans une release.
var allowOtherHosts = false

// ValidBaseURL vérifie une URL de serveur et la rend sous forme canonique (« https://leakpok.com »).
// Sert à la config ET à l'URL ouverte dans le navigateur pour relier l'appareil.
//
// Refusés : URL illisible, identifiants (user@), chemin autre que « / », requête, fragment, autre
// schéma que http/https. HTTP n'est accepté que vers la machine elle-même (localhost, 127.0.0.1,
// ::1 : développement) ; HTTPS seulement vers leakpok.com, en comparant le nom d'hôte exact. Un
// simple test de préfixe laissait passer « http://localhost.evil.com ».
func ValidBaseURL(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", false
	}
	u, err := url.Parse(s)
	if err != nil || u.User != nil || u.Opaque != "" || u.RawQuery != "" || u.ForceQuery ||
		u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return "", false
	}
	host := strings.ToLower(u.Hostname())
	local := host == "localhost" || host == "127.0.0.1" || host == "::1"
	scheme := strings.ToLower(u.Scheme)
	switch {
	case host == "":
		return "", false
	case scheme == "http" && local, scheme == "https" && local:
	case scheme == "https" && host == "leakpok.com" && u.Port() == "":
	case scheme == "https" && allowOtherHosts:
	default:
		return "", false
	}
	return scheme + "://" + strings.ToLower(u.Host), true
}

// normalizeBaseURL : l'URL de serveur à utiliser, et true si elle diffère de celle de la config (à
// sauver par l'appelant). Toute URL refusée par ValidBaseURL est remplacée par leakpok.com : les
// premières versions visaient une adresse IP nue, et une config modifiée ne doit pas pouvoir
// envoyer le token ailleurs.
func normalizeBaseURL(raw string) (string, bool) {
	v, ok := ValidBaseURL(raw)
	if !ok {
		return DefaultBaseURL, raw != DefaultBaseURL
	}
	return v, v != raw
}

// Folder : un dossier de HH à scanner, rattaché à une room.
type Folder struct {
	Room   string `json:"room"`
	Path   string `json:"path"`
	Pseudo string `json:"pseudo,omitempty"` // déduit du chemin quand la room le permet
}

type Config struct {
	// Token : le token d'upload, en mémoire. Sous Windows il est écrit chiffré dans TokenDPAPI et
	// ce champ reste vide sur le disque (cf. secret_windows.go) ; ailleurs il est écrit en clair.
	Token string `json:"token"`
	// TokenDPAPI : le token chiffré par DPAPI (Windows), en base64.
	TokenDPAPI string `json:"token_dpapi,omitempty"`
	// TokenUnreadable : un token chiffré était présent mais ne se déchiffre pas ici (config copiée
	// depuis un autre utilisateur ou un autre PC). L'app se comporte comme non reliée.
	TokenUnreadable bool     `json:"-"`
	BaseURL         string   `json:"base_url"`
	Folders         []Folder `json:"folders"`
	// LastSend : début du dernier envoi réussi. Repère de l'envoi incrémental (scan.go).
	LastSend string `json:"last_send,omitempty"`
	// LastFullCheck : début de la dernière vérification complète réussie (engine.go).
	LastFullCheck string `json:"last_full_check,omitempty"`
	// AutostartConfigured : l'autostart Windows a déjà été activé une fois (défaut produit).
	// Ne sert qu'à ne PAS le réactiver si l'utilisateur l'a décoché ensuite.
	AutostartConfigured bool `json:"autostart_configured,omitempty"`
	// Excluded : chemins auto-détectés que l'utilisateur a retirés. Sans cette liste, un dossier
	// auto supprimé reviendrait au scan suivant (l'autodetect le retrouve à chaque lancement).
	Excluded []string `json:"excluded,omitempty"`
	// SentFolders : dossiers couverts par le dernier envoi réussi. Un dossier absent de cette
	// liste déclenche un envoi complet (ses fichiers anciens échappent au critère de date).
	SentFolders []string `json:"sent_folders,omitempty"`
	// SyncMode : dernier mode d'envoi donné par le serveur (api.SyncMode). Sert à l'affichage avant
	// la première réponse et à repérer un changement de droits ; jamais à autoriser un envoi.
	SyncMode string `json:"sync_mode,omitempty"`
	// ImportConfirmed : l'utilisateur a lancé lui-même l'import unique du compte gratuit, après
	// avoir vérifié ses dossiers.
	ImportConfirmed bool `json:"import_confirmed,omitempty"`
	// Account : à qui le token est relié (« MTT · email », réponse whoami), pour l'affichage.
	// Jamais le token lui-même.
	Account string `json:"account,omitempty"`
	// Language : langue choisie dans les réglages ("en", "fr", "es"). Vide : celle de Windows.
	Language string `json:"language,omitempty"`
	// Mini : la petite fenêtre des dernières mains, au-dessus des tables.
	Mini Mini `json:"mini,omitzero"`
}

type Mini struct {
	Manual bool `json:"manual,omitempty"` // case « Voir les mains en jeu » décochée
	// Shortcut : « Ctrl+Shift+F ». Vide : celui par défaut ; « off » : aucun.
	Shortcut string `json:"shortcut,omitempty"`
	// X, Y : position à l'écran, en pixels, si Placed.
	Placed bool `json:"placed,omitempty"`
	X      int  `json:"x,omitempty"`
	Y      int  `json:"y,omitempty"`
}

// SetToken : un autre token peut viser un autre compte ou un autre format. Ce qui a été envoyé
// avec l'ancien ne vaut rien pour lui : l'envoi suivant vérifie tout.
func (c *Config) SetToken(t string) {
	if t != c.Token {
		c.ForgetSent()
		c.SyncMode, c.ImportConfirmed = "", false
	}
	c.Token = t
	c.TokenUnreadable = false
}

// ForgetSent : l'envoi suivant vérifie tout l'historique.
func (c *Config) ForgetSent() {
	c.LastSend, c.LastFullCheck, c.SentFolders = "", "", nil
}

func (c *Config) IsExcluded(path string) bool {
	for _, e := range c.Excluded {
		if strings.EqualFold(e, path) {
			return true
		}
	}
	return false
}

// Path : %APPDATA%\LeakPok\config.json sur Windows, ~/.config/LeakPok ailleurs.
func Path() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "LeakPok", "config.json"), nil
}

// migrateLegacyConfig : les installations d'avant le rebranding (marque figée leakpok.com,
// 2026-08-17) rangeaient la config sous %APPDATA%\LeakFinder. Reprise silencieuse, une fois.
func migrateLegacyConfig(newPath string) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return
	}
	legacy := filepath.Join(dir, "LeakFinder", "config.json")
	b, err := os.ReadFile(legacy)
	if err != nil {
		return // pas d'ancienne config
	}
	if err := os.MkdirAll(filepath.Dir(newPath), 0o700); err != nil {
		return
	}
	if err := os.WriteFile(newPath, b, 0o600); err != nil {
		return
	}
	os.Remove(legacy)
	os.Remove(filepath.Dir(legacy)) // ne part que si vide
}

func Load() (*Config, error) {
	p, err := Path()
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(p)
	if errors.Is(err, os.ErrNotExist) {
		migrateLegacyConfig(p)
		if b2, err2 := os.ReadFile(p); err2 == nil {
			b, err = b2, nil
		} else {
			return &Config{BaseURL: DefaultBaseURL}, nil
		}
	}
	if err != nil {
		return nil, err
	}
	// Tolérer le BOM UTF-8 : Notepad et PowerShell 5.1 en préfixent les fichiers qu'ils écrivent,
	// et la config a vocation à être éditée à la main.
	b = bytes.TrimPrefix(b, []byte{0xEF, 0xBB, 0xBF})
	var c Config
	if err := json.Unmarshal(b, &c); err != nil {
		return nil, fmt.Errorf("unreadable config (%s): %w", p, err)
	}
	save := false
	// Migration silencieuse des anciennes cibles + refus du HTTP en clair.
	if u, changed := normalizeBaseURL(c.BaseURL); changed {
		c.BaseURL = u
		save = true
	}
	if secretAtRest {
		switch {
		case c.TokenDPAPI != "":
			tok, err := unprotectToken(c.TokenDPAPI)
			if err != nil || !ValidToken(tok) {
				// Illisible ici : non relié. Le blob disparaîtra à la prochaine écriture.
				tok, c.Account, c.TokenUnreadable = "", "", true
			}
			save = save || c.Token != "" // un token en clair traînait encore : on l'efface
			c.Token = tok
		case c.Token != "":
			save = true // migration : le token en clair d'une version précédente est chiffré
		}
	}
	if save {
		Save(&c)
	}
	return &c, nil
}

// Save écrit la config de façon atomique (fichier temporaire puis renommage, mode 0600) : une
// coupure pendant l'écriture ne laisse jamais un config.json tronqué. Sous Windows le token est
// chiffré ; si le chiffrement échoue, rien n'est écrit plutôt que d'écrire le token en clair.
func Save(c *Config) error {
	p, err := Path()
	if err != nil {
		return err
	}
	disk := *c
	if secretAtRest {
		enc, err := protectToken(c.Token)
		if err != nil {
			return fmt.Errorf("protect token: %w", err)
		}
		disk.Token, disk.TokenDPAPI = "", enc
	} else {
		disk.TokenDPAPI = ""
	}
	b, err := json.MarshalIndent(&disk, "", "  ")
	if err != nil {
		return err
	}
	return WriteFileAtomic(p, b)
}

// WriteFileAtomic : fichier temporaire puis renommage, mode 0600.
func WriteFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".config-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	ok := false
	defer func() {
		if !ok {
			tmp.Close()
			os.Remove(name)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(name, 0o600); err != nil {
		return err
	}
	if err := os.Rename(name, path); err != nil {
		return err
	}
	ok = true
	return nil
}

// MaskToken : pour l'affichage uniquement. Le token ne doit JAMAIS apparaître en clair dans un log.
func MaskToken(t string) string {
	if t == "" {
		return "(none)"
	}
	if len(t) <= 12 {
		return "lfu_…"
	}
	return t[:8] + "…" + t[len(t)-4:]
}

func ValidToken(t string) bool {
	return strings.HasPrefix(t, "lfu_") && len(t) > 8
}
