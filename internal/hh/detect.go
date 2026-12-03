package hh

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/JulienGadanho/leakpok-client/internal/config"
)

// Table de patterns d'autodetect, EN DUR dans le binaire (choix v0 — la spec client la fige ici ;
// la servir par l'API demanderait un endpoint qui n'existe pas côté serveur).
//
// Chemins vérifiés contre la doc des trackers (PokerTracker, HM3, Poker Copilot) et les guides
// de récupération de HH.
//
// Deux familles :
//   - pseudo DANS le chemin (Winamax, PokerStars, Betclic legacy) → source "path", fiable.
//   - chemins non standardisés (autres skins iPoker, PartyGaming) → picker manuel, pseudo déduit
//     du contenu au scan → source "parsed".
type pattern struct {
	room string
	// roots : dossiers parents à tester, chacun contenant un sous-dossier PAR PSEUDO.
	roots func() []string
	// leaf : sous-chemin sous <pseudo> où vivent réellement les mains ("" = le dossier pseudo lui-même).
	leaf string
	// flat : chaque root EST le dossier à scanner (pas de niveau <pseudo>). Utilisé par les
	// agrégateurs type Pokstats qui rangent par room/année, sans arborescence par pseudo — la
	// room et le pseudo viennent alors du contenu (sniffer + "parsed").
	flat bool
}

func windowsPatterns() []pattern {
	return []pattern{
		{
			// Client historique : Documents\Winamax Poker\accounts\<pseudo>\history.
			// Winamax ne permet pas de changer cet emplacement.
			room: "winamax",
			roots: func() []string {
				home, err := os.UserHomeDir()
				if err != nil {
					return nil
				}
				return []string{filepath.Join(home, "Documents", "Winamax Poker", "accounts")}
			},
			leaf: "history",
		},
		{
			// Client Winamax Electron (2025+) : %APPDATA%\winamax\documents\accounts\<pseudo>\
			// history. Constaté sur poste réel (2026-08) — absent de la doc des trackers.
			room: "winamax",
			roots: func() []string {
				appdata := os.Getenv("APPDATA")
				if appdata == "" {
					return nil
				}
				return []string{filepath.Join(appdata, "winamax", "documents", "accounts")}
			},
			leaf: "history",
		},
		{
			// Client Winamax récent (app AIR) : %APPDATA%\wam.<hash>.1\Local Store\documents\
			// accounts\<pseudo>\history. Le hash change par installation → glob sur wam.*.
			room: "winamax",
			roots: func() []string {
				appdata := os.Getenv("APPDATA")
				if appdata == "" {
					return nil
				}
				wams, err := filepath.Glob(filepath.Join(appdata, "wam.*"))
				if err != nil {
					return nil
				}
				var out []string
				for _, wam := range wams {
					out = append(out, filepath.Join(wam, "Local Store", "documents", "accounts"))
				}
				return out
			},
			leaf: "history",
		},
		{
			// %LOCALAPPDATA%\<skin>\HandHistory\<pseudo>. Les skins nationaux installent des
			// dossiers distincts. Les récapitulatifs de tournoi sont rangés à part, sous
			// %LOCALAPPDATA%\<skin>\TournSummary\<pseudo>, avec la même structure.
			room: "pokerstars",
			roots: func() []string {
				local := os.Getenv("LOCALAPPDATA")
				if local == "" {
					return nil
				}
				var out []string
				for _, skin := range []string{"PokerStars", "PokerStars.FR", "PokerStars.EU"} {
					out = append(out,
						filepath.Join(local, skin, "HandHistory"),
						filepath.Join(local, skin, "TournSummary"))
				}
				return out
			},
		},
		{
			// Pokstats (agrégateur de HH) : %APPDATA%\Pokstats\HandHistory range par
			// <ROOM>\<année>\… sans niveau pseudo — tout le sous-arbre est scanné d'un bloc,
			// la room et le pseudo sont déduits du contenu de chaque fichier.
			room: "",
			roots: func() []string {
				appdata := os.Getenv("APPDATA")
				if appdata == "" {
					return nil
				}
				return []string{filepath.Join(appdata, "Pokstats", "HandHistory")}
			},
			flat: true,
		},
		{
			// Betclic AVANT la migration de déc. 2024 (client iPoker) : %LOCALAPPDATA%\
			// Betclic Poker.fr\data\<pseudo>\History (fichiers .txt, sous-dossier Data inclus —
			// le scan est récursif). Le client actuel n'écrit PLUS de fichiers locaux : les mains
			// récentes passent par l'export du client, ce dossier ne contient que le legacy.
			room: "betclic",
			roots: func() []string {
				local := os.Getenv("LOCALAPPDATA")
				if local == "" {
					return nil
				}
				return []string{filepath.Join(local, "Betclic Poker.fr", "data")}
			},
			leaf: "History",
		},
	}
}

// Detect parcourt la table et retourne les dossiers de HH trouvés sur ce poste.
// Ne remonte que ce qui existe réellement ; ne devine jamais un chemin absent.
func Detect() []config.Folder {
	var found []config.Folder
	seen := map[string]bool{}

	for _, p := range windowsPatterns() {
		for _, root := range p.roots() {
			if p.flat {
				st, err := os.Stat(root)
				if err != nil || !st.IsDir() {
					continue
				}
				if seen[root] {
					continue
				}
				seen[root] = true
				found = append(found, config.Folder{Room: p.room, Path: root})
				continue
			}
			entries, err := os.ReadDir(root)
			if err != nil {
				continue // room non installée : silence, ce n'est pas une erreur
			}
			for _, e := range entries {
				if !e.IsDir() {
					continue
				}
				pseudo := e.Name()
				dir := filepath.Join(root, pseudo)
				if p.leaf != "" {
					dir = filepath.Join(dir, p.leaf)
				}
				st, err := os.Stat(dir)
				if err != nil || !st.IsDir() {
					continue
				}
				if seen[dir] {
					continue
				}
				seen[dir] = true
				found = append(found, config.Folder{Room: p.room, Path: dir, Pseudo: pseudo})
			}
		}
	}
	return found
}

// MergeFolders : autodetect + manuels, dédupliqués par chemin (les manuels priment sur la room).
// Les chemins exclus par l'utilisateur (dossier auto « supprimé ») sont écartés — sans quoi ils
// reviendraient à chaque scan.
func MergeFolders(auto, manual []config.Folder, excluded ...[]string) []config.Folder {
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
	byPath := map[string]config.Folder{}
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
	out := make([]config.Folder, 0, len(byPath))
	for _, f := range byPath {
		out = append(out, f)
	}
	return out
}
