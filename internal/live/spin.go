package live

import (
	"regexp"
	"strings"
)

var (
	// Le nom que chaque room donne à ses sit & go à trois avec prix tiré au sort.
	spinNameRE = regexp.MustCompile(`(?i)\b(expresso|spins?\s*(&|and|n)\s*(go|gold)|spins|twister|blast|hexapro|jackpot sit\s*(&|and|n)\s*go)\b`)
	threeMaxRE = regexp.MustCompile(`(?i)\b3[- ]max\b|<tablesize>3</tablesize>`)
)

// Spin : un tournoi à trois joueurs, où le nombre de joueurs restants se lit à la table. « 3-max » seul ne
// suffit pas quand le tournoi a un nom : il existe de gros tournois à tables de trois.
func (h Hand) Spin() bool {
	if h.Tournament != "" && !strings.HasPrefix(h.Tournament, "#") {
		return spinNameRE.MatchString(h.Tournament)
	}
	return h.Players <= 3 && threeMaxRE.MatchString(h.Raw)
}
