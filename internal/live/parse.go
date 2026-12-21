package live

import (
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata" // Windows n'a pas de base de fuseaux lisible par Go
)

// Hand : une main de tournoi, résumée pour l'affichage. Raw est le texte exact de la room, pseudos
// compris : c'est lui, et rien d'autre, qui part au serveur quand le joueur met une étoile.
type Hand struct {
	UID        string // "winamax:…" ou "pokerstars:…", comme le calcule le serveur
	Room       string
	Raw        string
	PlayedAt   time.Time
	Tournament string // nom, ou « #id » quand la room n'en donne pas
	BuyIn      string // « 50 € », « Freeroll », "" si inconnu
	Hole       [2]string
	Position   string
	Players    int // joueurs servis à la table
	StackBB    float64
	ResultBB   float64
	Folded     bool // le héros a passé préflop
}

// Les règles RÉPLIQUENT celles des parsers du serveur (winamax.py, pokerstars.py, pokerstars_fr.py,
// positions.py). Une main illisible ici est simplement absente de la liste.
var (
	headerRE = regexp.MustCompile(`(?m)^\x{FEFF}?(?:Winamax Poker - |PokerStars Hand #|Main PokerStars n°)`)
	blankRE  = regexp.MustCompile(`\n[ \t]*\r?\n`)

	dealtRE  = regexp.MustCompile(`(?m)^Dealt to (.+?) \[(\w\w) (\w\w)\]`)
	buttonRE = regexp.MustCompile(`Seat #(\d+) is the button`)
	moneyRE  = regexp.MustCompile(`\d+(?:[.,]\d+)?`)

	wmxBlindsRE = regexp.MustCompile(`\((\d+(?:/\d+){1,2})\)`)
	wmxSeatRE   = regexp.MustCompile(`(?m)^Seat (\d+): (.+?) \((\d+)(?:,[^)]*)?\)`)
	wmxTourRE   = regexp.MustCompile(`Tournament "(.+?)"`)
	wmxBuyInRE  = regexp.MustCompile(`buyIn: (.+?) level:`)
	wmxUIDRE    = regexp.MustCompile(`HandId: #([\w-]+)`)
	wmxDateRE   = regexp.MustCompile(`- (\d{4}/\d\d/\d\d \d\d:\d\d:\d\d) UTC`)

	psBlindsRE   = regexp.MustCompile(`Level [^(\n]*\((\d+)/(\d+)(?:/(\d+))?\)`)
	psSeatRE     = regexp.MustCompile(`(?m)^Seat (\d+): (.+?) \((\d+) in chips(.*)$`)
	psUIDRE      = regexp.MustCompile(`PokerStars Hand #(\d+)`)
	psTourRE     = regexp.MustCompile(`Tournament #(\d+), (.*?)\s*Hold'em No Limit`)
	psDateRE     = regexp.MustCompile(`- (\d{4}/\d\d/\d\d \d{1,2}:\d\d:\d\d) ([A-Za-z]{1,5})\b`)
	psUncalledRE = regexp.MustCompile(`(?m)^Uncalled bet \((\d+)\) returned to (.+?)\r?$`)

	anteRE    = regexp.MustCompile(`posts (?:the )?ante (\d+)`)
	blindRE   = regexp.MustCompile(`posts (?:small|big) blind (\d+)`)
	raiseRE   = regexp.MustCompile(`raises \d+ to (\d+)`)
	callBetRE = regexp.MustCompile(`(?:calls|bets) (\d+)`)
	collectRE = regexp.MustCompile(` collected (\d+)`)
)

// hasSummary : la main est allée jusqu'à son récapitulatif, donc elle est finie.
func hasSummary(block string) int {
	for _, m := range []string{"*** SUMMARY ***", "*** SYNTHÈSE ***"} {
		if i := strings.Index(block, m); i >= 0 {
			return i
		}
	}
	return -1
}

// Parse résume une main. false : pas une main de tournoi Hold'em No Limit lisible.
func Parse(block string) (Hand, bool) {
	raw := strings.TrimRight(strings.TrimPrefix(block, "\ufeff"), "\r\n \t")
	text := strings.ReplaceAll(raw, "\r\n", "\n")
	var h Hand
	var ok bool
	switch {
	case strings.HasPrefix(text, "Winamax Poker - "):
		h, ok = parseWinamax(text)
	case strings.HasPrefix(text, "PokerStars Hand #"):
		h, ok = parseStars(text)
	case strings.HasPrefix(text, "Main PokerStars n°"):
		h, ok = parseStars(englishStars(text))
	}
	h.Raw = raw
	return h, ok
}

type seat struct {
	num   int
	name  string
	stack int
}

func parseWinamax(t string) (Hand, bool) {
	header, _, _ := strings.Cut(t, "\n")
	tour := wmxTourRE.FindStringSubmatch(header)
	bl := wmxBlindsRE.FindStringSubmatch(header)
	uid := wmxUIDRE.FindStringSubmatch(header)
	if tour == nil || bl == nil || uid == nil || !strings.Contains(header, "Holdem no limit") {
		return Hand{}, false // cash game, Omaha, récapitulatif de tournoi
	}
	parts := strings.Split(bl[1], "/")
	bb := atoi(parts[len(parts)-1])
	var seats []seat
	head, _, _ := strings.Cut(t, "*** ANTE/BLINDS ***")
	for _, m := range wmxSeatRE.FindAllStringSubmatch(head, -1) {
		seats = append(seats, seat{atoi(m[1]), m[2], atoi(m[3])})
	}
	h := Hand{UID: "winamax:" + uid[1], Room: "winamax", Tournament: tour[1]}
	if m := wmxBuyInRE.FindStringSubmatch(header); m != nil {
		h.BuyIn = buyIn(m[1])
	}
	if m := wmxDateRE.FindStringSubmatch(header); m != nil {
		h.PlayedAt, _ = time.ParseInLocation("2006/01/02 15:04:05", m[1], time.UTC)
	}
	return h, fill(&h, t, seats, bb, "*** PRE-FLOP ***", " ", nil)
}

func parseStars(t string) (Hand, bool) {
	header, _, _ := strings.Cut(t, "\n")
	tour := psTourRE.FindStringSubmatch(header)
	bl := psBlindsRE.FindStringSubmatch(header)
	uid := psUIDRE.FindStringSubmatch(header)
	if tour == nil || bl == nil || uid == nil {
		return Hand{}, false
	}
	var seats []seat
	out := map[string]bool{}
	head, _, _ := strings.Cut(t, "*** HOLE CARDS ***")
	for _, m := range psSeatRE.FindAllStringSubmatch(head, -1) {
		if strings.Contains(m[4], "out of hand") || strings.Contains(m[4], "sitting out") ||
			strings.Contains(m[4], "will be allowed to play") {
			// Absent : pas servi. S'il a payé sa grosse blinde, il sert quand même de repère.
			out[m[2]] = true
			if !strings.Contains(head, m[2]+": posts small blind") && !strings.Contains(head, m[2]+": posts big blind") {
				continue
			}
		}
		seats = append(seats, seat{atoi(m[1]), m[2], atoi(m[3])})
	}
	h := Hand{UID: "pokerstars:" + uid[1], Room: "pokerstars", Tournament: "#" + tour[1], BuyIn: buyIn(tour[2])}
	if m := psDateRE.FindStringSubmatch(header); m != nil {
		if at, err := time.ParseInLocation("2006/01/02 15:04:05", m[1], zone(m[2])); err == nil {
			h.PlayedAt = at.UTC()
		}
	}
	return h, fill(&h, t, seats, atoi(bl[2]), "*** HOLE CARDS ***", ":", out)
}

// fill : héros, cartes, position, tapis et résultat. sep suit le pseudo dans une ligne d'action.
func fill(h *Hand, t string, seats []seat, bb int, preflop, sep string, sitout map[string]bool) bool {
	d := dealtRE.FindStringSubmatch(t)
	head, rest, found := strings.Cut(t, preflop)
	if d == nil || !found || bb <= 0 {
		return false
	}
	hero := d[1]
	h.Hole = [2]string{d[2], d[3]}

	// actor : le pseudo le plus long qui ouvre la ligne (« Bob » et « Bob 2 » à la même table).
	actor := func(line string) string {
		best := ""
		for _, s := range seats {
			if len(s.name) > len(best) && strings.HasPrefix(line, s.name+sep) {
				best = s.name
			}
		}
		return best
	}

	in := map[string]bool{hero: true}
	bbName, sbPosted := "", false
	invested, street, collected, preflopStreet := 0, 0, 0, true
	line := func(l string, inHead bool) {
		a := actor(l)
		if a == "" {
			if hero != "" && strings.HasPrefix(l, hero+" collected ") {
				collected += num(collectRE, l)
			}
			return
		}
		act := " " + strings.TrimSpace(l[len(a)+len(sep):])
		if strings.Contains(act, " posts ") {
			in[a] = true
			if strings.Contains(act, "posts big blind") && bbName == "" {
				bbName = a
			}
			sbPosted = sbPosted || strings.Contains(act, "posts small blind")
		} else if !inHead && preflopStreet && (strings.Contains(act, " folds") || strings.Contains(act, " calls") ||
			strings.Contains(act, " raises") || strings.Contains(act, " checks")) {
			in[a] = true
		}
		if a != hero {
			return
		}
		switch {
		case anteRE.MatchString(act):
			invested += num(anteRE, act)
		case blindRE.MatchString(act):
			street = num(blindRE, act)
		case raiseRE.MatchString(act):
			street = num(raiseRE, act)
		case callBetRE.MatchString(act):
			street += num(callBetRE, act)
		case collectRE.MatchString(act):
			collected += num(collectRE, act)
		case preflopStreet && !inHead && strings.HasPrefix(act, " folds"):
			h.Folded = true
		}
	}
	for _, l := range strings.Split(head, "\n") {
		line(l, true)
	}
	for _, l := range strings.Split(rest, "\n") {
		if strings.HasPrefix(l, "*** ") {
			if strings.HasPrefix(l, "*** SUMMARY") {
				break
			}
			invested, street, preflopStreet = invested+street, 0, false
			continue
		}
		line(l, false)
	}
	invested += street
	for _, m := range psUncalledRE.FindAllStringSubmatch(t, -1) {
		if m[2] == hero {
			collected += atoi(m[1])
		}
	}

	// Positions sur les seuls joueurs servis, plus un absent qui a payé une blinde.
	var ring []seat
	for _, s := range seats {
		if in[s.name] {
			ring = append(ring, s)
			if !sitout[s.name] {
				h.Players++
			}
		}
	}
	slices.SortFunc(ring, func(a, b seat) int { return a.num - b.num })
	button := 0
	if m := buttonRE.FindStringSubmatch(head); m != nil {
		button = atoi(m[1])
	}
	i := slices.IndexFunc(ring, func(s seat) bool { return s.name == hero })
	if i < 0 {
		return false
	}
	h.StackBB = float64(ring[i].stack) / float64(bb)
	h.ResultBB = math.Round(float64(collected-invested)/float64(bb)*100) / 100
	h.Position = position(ring, i, button, bbName, sbPosted)
	return true
}

// position du joueur i. Repère : le bouton s'il est servi, sinon la grosse blinde. Sans petite
// blinde (joueur éliminé), le siège après le bouton est la grosse blinde.
func position(ring []seat, i, button int, bbName string, sbPosted bool) string {
	pos := positionsFor(len(ring))
	if bbName != "" && !sbPosted && len(ring) >= 3 {
		pos = slices.DeleteFunc(positionsFor(len(ring)+1), func(p string) bool { return p == "SB" })
	}
	anchor, label := slices.IndexFunc(ring, func(s seat) bool { return s.num == button }), "BTN"
	if anchor < 0 {
		anchor, label = slices.IndexFunc(ring, func(s seat) bool { return s.name == bbName }), "BB"
	}
	k := slices.Index(pos, label)
	if anchor < 0 || k < 0 {
		return ""
	}
	n := len(ring)
	return pos[((i-anchor+k)%n+n)%n]
}

// positionsFor : ordre horaire depuis le bouton, comme positions.py.
func positionsFor(size int) []string {
	if size == 2 {
		return []string{"BTN", "BB"}
	}
	base := []string{"BTN", "SB", "BB"}
	if size <= 3 {
		return base[:max(size, 0)]
	}
	late := []string{"CO", "HJ", "LJ", "UTG+1", "UTG"}
	for len(late) < size-3 {
		late = append(late, "EP"+strconv.Itoa(len(late)))
	}
	mid := late[:size-3]
	slices.Reverse(mid)
	return append(base, mid...)
}

// zone : fuseau d'un libellé d'en-tête PokerStars. « CET » y désigne l'heure de Paris toute l'année.
func zone(label string) *time.Location {
	name := map[string]string{
		"UTC": "UTC", "GMT": "UTC", "ET": "America/New_York", "EST": "America/New_York", "EDT": "America/New_York",
		"CT": "America/Chicago", "MT": "America/Denver", "PT": "America/Los_Angeles",
		"CET": "Europe/Paris", "CEST": "Europe/Paris", "WET": "Europe/Lisbon", "WEST": "Europe/Lisbon",
		"BST": "Europe/London", "EET": "Europe/Athens", "EEST": "Europe/Athens", "MSK": "Europe/Moscow",
		"BRT": "America/Sao_Paulo", "ART": "America/Argentina/Buenos_Aires",
		"AEST": "Australia/Sydney", "AEDT": "Australia/Sydney", "IST": "Asia/Kolkata", "JST": "Asia/Tokyo",
	}[strings.ToUpper(label)]
	if name != "" {
		if l, err := time.LoadLocation(name); err == nil {
			return l
		}
	}
	return time.Local
}

// buyIn additionne « 45€ + 5€ » ou « €6.75+€6.75+€1.50 EUR ».
func buyIn(s string) string {
	if strings.Contains(strings.ToLower(s), "freeroll") {
		return "Freeroll"
	}
	total := 0.0
	nums := moneyRE.FindAllString(s, -1)
	for _, n := range nums {
		f, _ := strconv.ParseFloat(strings.ReplaceAll(n, ",", "."), 64)
		total += f
	}
	if len(nums) == 0 || total == 0 {
		return ""
	}
	cur := ""
	for _, c := range []string{"€", "$", "£"} {
		if strings.Contains(s, c) {
			cur = " " + c
			break
		}
	}
	return strconv.FormatFloat(math.Round(total*100)/100, 'f', -1, 64) + cur
}

func atoi(s string) int {
	n, _ := strconv.Atoi(s)
	return n
}

func num(re *regexp.Regexp, s string) int {
	if m := re.FindStringSubmatch(s); m != nil {
		return atoi(m[1])
	}
	return 0
}

// Client PokerStars en français : traduit vers la grammaire anglaise, pour l'affichage seulement.
var frenchStars = []struct {
	re *regexp.Regexp
	to string
}{
	{regexp.MustCompile(`^Main PokerStars n°(\d+) : Tournoi #(\d+),`), `PokerStars Hand #$1: Tournament #$2,`},
	{regexp.MustCompile(`- (\d\d)/(\d\d)/(\d{4}) (\d{1,2}:\d\d:\d\d) `), `- $3/$2/$1 $4 `},
	{regexp.MustCompile(` - Niveau `), ` - Level `},
	{regexp.MustCompile(`Siège #(\d+) est au bouton`), `Seat #$1 is the button`},
	{regexp.MustCompile(`(?m)^Place (\d+): (.+?) \((\d+) en jetons(.*)$`), `Seat $1: $2 ($3 in chips$4`},
	{regexp.MustCompile(`(?m)^(Seat .*)(?:en dehors de la main|absent|ne joue pas).*$`), `${1}out of hand`},
	{regexp.MustCompile(`(?m)^(.+?) : met l'ante\. (\d+)`), `$1: posts the ante $2`},
	{regexp.MustCompile(`(?m)^(.+?) : met la petite blind\. (\d+)`), `$1: posts small blind $2`},
	{regexp.MustCompile(`(?m)^(.+?) : met la grosse blind\. (\d+)`), `$1: posts big blind $2`},
	{regexp.MustCompile(`(?m)^(.+?) : passe\.`), `$1: folds`},
	{regexp.MustCompile(`(?m)^(.+?) : parole`), `$1: checks`},
	{regexp.MustCompile(`(?m)^(.+?) : suit\. (\d+)`), `$1: calls $2`},
	{regexp.MustCompile(`(?m)^(.+?) : mise\. (\d+)`), `$1: bets $2`},
	{regexp.MustCompile(`(?m)^(.+?) : relance\. (\d+) à (\d+)`), `$1: raises $2 to $3`},
	{regexp.MustCompile(`(?m)^Personne n'a suivi\. \((\d+)\) sont retournés à (.+?)\.?$`), `Uncalled bet ($1) returned to $2`},
	{regexp.MustCompile(`(?m)^(.+?) a remporté (\d+) `), `$1 collected $2 `},
	{regexp.MustCompile(`(?m)^Distribuées (.+?) \[`), `Dealt to $1 [`},
	{regexp.MustCompile(`(?m)^\*\*\* CARTES FERMÉES \*\*\*`), `*** HOLE CARDS ***`},
	{regexp.MustCompile(`(?m)^\*\*\* SYNTHÈSE \*\*\*`), `*** SUMMARY ***`},
}

func englishStars(t string) string {
	t = strings.NewReplacer("\u00a0", " ", "\u202f", " ").Replace(t)
	for _, r := range frenchStars {
		t = r.re.ReplaceAllString(t, r.to)
	}
	return t
}
