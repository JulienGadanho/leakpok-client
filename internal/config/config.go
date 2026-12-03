package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

// BaseURL de production. TLS en place depuis le 2026-08-17 (leakpok.com, HTTP 301 vers HTTPS) :
// le client EXIGE désormais https:// — le token d'upload ne doit jamais transiter en clair.
const DefaultBaseURL = "https://leakpok.com"

// normalizeBaseURL : migre les anciennes cibles et refuse le HTTP en clair. Retourne l'URL à
// utiliser et true si la config a été modifiée (à sauver par l'appelant).
//
// Les premières versions visaient une adresse IP nue, qui ne sert plus l'app : toute cible IP
// hors boucle locale est réécrite vers le domaine, sinon un client déjà installé resterait cassé.
func normalizeBaseURL(u string) (string, bool) {
	trimmed := strings.TrimRight(strings.TrimSpace(u), "/")
	if trimmed == "" {
		return DefaultBaseURL, u != DefaultBaseURL
	}
	if p, err := url.Parse(trimmed); err == nil {
		if ip := net.ParseIP(p.Hostname()); ip != nil && !ip.IsLoopback() {
			return DefaultBaseURL, true
		}
	}
	// Garde-fou : toute cible en clair est refusée au profit du domaine TLS. Seul localhost
	// reste tolérable en HTTP (développement contre un serveur local).
	if strings.HasPrefix(strings.ToLower(trimmed), "http://") &&
		!strings.HasPrefix(strings.ToLower(trimmed), "http://localhost") &&
		!strings.HasPrefix(strings.ToLower(trimmed), "http://127.0.0.1") {
		return DefaultBaseURL, true
	}
	return trimmed, trimmed != u
}

// Folder : un dossier de HH à scanner, rattaché à une room.
type Folder struct {
	Room   string `json:"room"`
	Path   string `json:"path"`
	Pseudo string `json:"pseudo,omitempty"` // déduit du chemin quand la room le permet
}

type Config struct {
	Token   string   `json:"token"`
	BaseURL string   `json:"base_url"`
	Folders []Folder `json:"folders"`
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
	// Account : à qui le token est relié (« MTT · email », réponse whoami), pour l'affichage.
	// Jamais le token lui-même.
	Account string `json:"account,omitempty"`
	// DisableAutoUpdate : l'utilisateur a décoché « Install updates automatically ». Par défaut
	// (false) les mises à jour vérifiées s'installent seules.
	DisableAutoUpdate bool `json:"disable_auto_update,omitempty"`
	// Language : langue choisie dans les réglages ("en", "fr", "es"). Vide : celle de Windows.
	Language string `json:"language,omitempty"`
}

// SetToken : un autre token peut viser un autre compte ou un autre format. Ce qui a été envoyé
// avec l'ancien ne vaut rien pour lui : l'envoi suivant vérifie tout.
func (c *Config) SetToken(t string) {
	if t != c.Token {
		c.LastSend, c.LastFullCheck, c.SentFolders = "", "", nil
	}
	c.Token = t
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
	// Migration silencieuse des anciennes cibles + refus du HTTP en clair.
	if u, changed := normalizeBaseURL(c.BaseURL); changed {
		c.BaseURL = u
		Save(&c)
	} else {
		c.BaseURL = u
	}
	return &c, nil
}

func Save(c *Config) error {
	p, err := Path()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	// 0600 : le fichier contient le token d'upload.
	return os.WriteFile(p, b, 0o600)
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
