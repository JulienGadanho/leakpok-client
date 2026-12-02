package main

import (
	"os"
	"path/filepath"
	"testing"
)

// Échantillons de tête, calqués sur les vrais formats. Les signatures doivent rester alignées
// sur les parsers du serveur LeakPok : ce test est le garde-fou.
func TestSniffRoom(t *testing.T) {
	bom := string([]byte{0xEF, 0xBB, 0xBF})

	cases := []struct {
		name, content, want string
	}{
		{"winamax", "Winamax Poker - Tournament \"Expresso\" buyIn: 0.45€ level: 1 - HandId: #123\n", "winamax"},
		{"pokerstars", "PokerStars Hand #256789012345: Tournament #98765, $1+$0.10 USD Hold'em No Limit\n", "pokerstars"},
		{"pokerstars avec BOM", bom + "PokerStars Hand #256789012345: Tournament #98765 Hold'em No Limit\n", "pokerstars"},
		{"partygaming", "***** Hand History for Game 12345678901 *****\n$0.50 USD NL Texas Hold'em\n", "partygaming"},
		{"ipoker", "<session sessioncode=\"123456789\"><general><mode>tourney</mode><gametype>Holdem NL</gametype>\n", "ipoker"},
		{"unibet", "Unibet Hand #1481470800, Tournament #79788853, €225.00 + €25.00 - 50.00/100.00 - No Limit Hold'Em - UTC 19:14:27 2026/04/09\n", "unibet"},
		{"inconnu", "Some other poker site hand #42\nnothing recognisable here\n", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "hh.txt")
			if err := os.WriteFile(p, []byte(c.content), 0o600); err != nil {
				t.Fatal(err)
			}
			if got := sniffRoom(p); got != c.want {
				t.Errorf("sniffRoom = %q, attendu %q", got, c.want)
			}
		})
	}
}

// Betclic est un skin iPoker : ses fichiers portent AUSSI `sessioncode=`. La précédence doit
// donner betclic, comme l'ordre de _PARSERS côté serveur — sinon les mains Betclic seraient
// annoncées en ipoker.
func TestSniffBetclicPrecedeIpoker(t *testing.T) {
	content := "<session sessioncode=\"987654321\"><general><mode>tourney</mode>" +
		"<gametype>Holdem NL</gametype><tablename>Site: Betclic</tablename>\n"
	p := filepath.Join(t.TempDir(), "hh.xml")
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := sniffRoom(p); got != "betclic" {
		t.Errorf("sniffRoom = %q, attendu betclic (précédence sur ipoker)", got)
	}
}

// Un fichier vide ou illisible ne doit pas paniquer : la room reste indéterminée.
func TestSniffVideEtAbsent(t *testing.T) {
	p := filepath.Join(t.TempDir(), "vide.txt")
	if err := os.WriteFile(p, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := sniffRoom(p); got != "" {
		t.Errorf("fichier vide : sniffRoom = %q, attendu \"\"", got)
	}
	if got := sniffRoom(filepath.Join(t.TempDir(), "nexistepas.txt")); got != "" {
		t.Errorf("fichier absent : sniffRoom = %q, attendu \"\"", got)
	}
}
