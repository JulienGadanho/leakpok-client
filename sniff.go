package main

import (
	"os"
	"strings"
)

// Détection de la room par le CONTENU du fichier, et non par son dossier : un même dossier peut
// mélanger les rooms (export manuel, sauvegarde, dossier fourre-tout), et c'est le fichier qui
// porte l'information.
//
// Les signatures et leurs fenêtres de recherche RÉPLIQUENT celles des parsers du serveur
// LeakPok (dépôt privé). Toute divergence
// ferait mentir le client sur une room que le serveur classerait autrement — les garder
// synchronisées est une contrainte, pas un détail.
//
// L'ORDRE compte : Betclic est un skin iPoker, ses fichiers contiennent aussi `sessioncode=`.
// Il doit donc être testé AVANT iPoker, exactement comme _PARSERS côté serveur.
var roomSignatures = []struct {
	room   string
	needle string
	window int // nb d'octets de tête où chercher (aligné sur les parsers serveur)
	// extra : condition supplémentaire, ex. iPoker qui exige aussi 'Holdem' dans les 1200 premiers.
	extra       string
	extraWindow int
}{
	{room: "winamax", needle: "Winamax Poker - ", window: 500},
	{room: "betclic", needle: "Site: Betclic", window: 600},
	{room: "pokerstars", needle: "PokerStars Hand ", window: 200},
	// Récapitulatif de tournoi PokerStars (dossier TournSummary) : « PokerStars Tournament #… ».
	{room: "pokerstars", needle: "PokerStars Tournament #", window: 200},
	{room: "partygaming", needle: "Hand History for Game", window: 400},
	{room: "ipoker", needle: "sessioncode=", window: 400, extra: "Holdem", extraWindow: 1200},
	{room: "unibet", needle: "Unibet Hand #", window: 200},
}

// sniffHead : taille lue en tête de fichier. Couvre la plus large fenêtre (1200) avec de la marge
// pour le BOM et les fins de ligne.
const sniffHead = 4096

// sniffRoom identifie la room d'un fichier de HH. Retourne "" si aucune signature ne matche —
// l'appelant décide alors quoi faire (repli sur la room du dossier).
func sniffRoom(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()

	buf := make([]byte, sniffHead)
	n, err := f.Read(buf)
	if n == 0 && err != nil {
		return ""
	}
	return sniffBytes(buf[:n])
}

// sniffBytes : même détection sur des octets déjà lus (instantané d'un fichier en cours d'écriture).
func sniffBytes(b []byte) string {
	if len(b) > sniffHead {
		b = b[:sniffHead]
	}
	// Le BOM UTF-8 de PokerStars décale tout le contenu : on l'écarte avant de mesurer les
	// fenêtres, sinon la signature tombe hors de la fenêtre des 200 premiers octets.
	head := strings.TrimPrefix(string(b), string([]byte{0xEF, 0xBB, 0xBF}))

	for _, sig := range roomSignatures {
		if !containsWithin(head, sig.needle, sig.window) {
			continue
		}
		if sig.extra != "" && !containsWithin(head, sig.extra, sig.extraWindow) {
			continue
		}
		return sig.room
	}
	return ""
}

func containsWithin(head, needle string, window int) bool {
	if window > len(head) {
		window = len(head)
	}
	return strings.Contains(head[:window], needle)
}
