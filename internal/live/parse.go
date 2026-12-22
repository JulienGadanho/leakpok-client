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
	UID        string // « winamax:… », « 888:… » : le même que celui calculé par le serveur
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
	Seat       Seating
	Final      bool // table finale, reconnue pendant le tournoi (Feed)
}

// Les règles RÉPLIQUENT celles des parsers du serveur (scripts/hh_ingest/parsers et positions.py). Une main illisible ici est simplement absente de la liste.
var (
	headerRE = regexp.MustCompile(`(?m)^\x{FEFF}?(?:Winamax Poker - |PokerStars Hand #|Main PokerStars n°|` +
		`\*\*\* HEADER \*\*\*|CoinPoker Hand #|Poker Hand #|Unibet Hand #|Game Hand #\d+ *- |` +
		`\*{5} (?:888poker )?Hand History for Game )`)
	blankRE = regexp.MustCompile(`\n[ \t]*\r?\n`)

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
	psUncalledRE = regexp.MustCompile(`(?m)^Uncalled bet \((\d+(?:\.\d+)?)\) returned to (.+?)\r?$`)

	anteRE    = regexp.MustCompile(`posts (?:the )?ante (\d+(?:\.\d+)?)`)
	blindRE   = regexp.MustCompile(`posts (?:the )?(?:small|big) blind (\d+(?:\.\d+)?)`)
	raiseRE   = regexp.MustCompile(`raises \d+(?:\.\d+)? to (\d+(?:\.\d+)?)`)
	callBetRE = regexp.MustCompile(`(?:calls|bets) (\d+(?:\.\d+)?)`)
	collectRE = regexp.MustCompile(` collected (\d+(?:\.\d+)?)`)
)

// endRE : à partir d'ici la main est jouée. PartyPoker n'écrit pas de récapitulatif, seulement les gains.
var endRE = regexp.MustCompile(`(?m)^\*\*\* (?:SUMMARY|SYNTHÈSE|Summary) \*\*\*|^\*\* Summary \*\*|^.+ wins [\d,. ]+ chips`)

// ended : où commence la fin de la main, -1 si elle est encore en cours.
func ended(block string) int {
	if m := endRE.FindStringIndex(block); m != nil {
		return m[0]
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
	case strings.HasPrefix(text, "*** HEADER ***"):
		h, ok = parseBetclic(text)
	case strings.HasPrefix(text, "CoinPoker Hand #"):
		h, ok = parseCoin(text)
	case strings.HasPrefix(text, "Poker Hand #"):
		h, ok = parseGG(text)
	case strings.HasPrefix(text, "Unibet Hand #"):
		h, ok = parseUnibet(text)
	case strings.HasPrefix(text, "Game Hand #"):
		h, ok = parseWPN(text)
	case strings.HasPrefix(text, "***** 888poker Hand History"):
		h, ok = parse888(text)
	case strings.HasPrefix(text, "***** Hand History"):
		h, ok = parseParty(text)
	case strings.HasPrefix(text, "<"):
		h, ok = parseIPoker(text)
	}
	h.Raw = raw
	return h, ok
}

type seat struct {
	num   int
	name  string
	stack float64
}

// table : ce que fill a besoin de savoir d'une main, une fois son en-tête lu.
type table struct {
	seats   []seat
	bb      float64
	preflop string          // la ligne qui ouvre le préflop
	sep     string          // ce qui suit le pseudo dans une ligne d'action
	out     map[string]bool // absents gardés pour les positions, mais pas servis
	allIn   bool            // tous les sièges de seats ont été servis
	onBB    bool            // positions comptées depuis la grosse blinde seule, comme le serveur pour cette room
}

// chips : les mouvements de jetons d'une main.
type chips struct {
	hero string
	in   map[string]float64 // investi par chaque joueur, mise non suivie comprise
	won  float64            // ramassé par le héros
	back float64            // mise non suivie que la room dit avoir rendue au héros
}

// uncalled : ce que le héros a misé de plus que le mieux-disant des autres.
func (c chips) uncalled() float64 {
	best := 0.0
	for n, v := range c.in {
		if n != c.hero {
			best = max(best, v)
		}
	}
	return max(0, c.in[c.hero]-best)
}

func (h *Hand) result(net, bb float64) { h.ResultBB = math.Round(net/bb*100) / 100 }

func parseWinamax(t string) (Hand, bool) {
	header, _, _ := strings.Cut(t, "\n")
	tour := wmxTourRE.FindStringSubmatch(header)
	bl := wmxBlindsRE.FindStringSubmatch(header)
	uid := wmxUIDRE.FindStringSubmatch(header)
	if tour == nil || bl == nil || uid == nil || !strings.Contains(header, "Holdem no limit") {
		return Hand{}, false // cash game, Omaha, récapitulatif de tournoi
	}
	parts := strings.Split(bl[1], "/")
	bb := amount(parts[len(parts)-1])
	var seats []seat
	head, _, _ := strings.Cut(t, "*** ANTE/BLINDS ***")
	for _, m := range wmxSeatRE.FindAllStringSubmatch(head, -1) {
		seats = append(seats, seat{atoi(m[1]), m[2], amount(m[3])})
	}
	h := Hand{UID: "winamax:" + uid[1], Room: "winamax", Tournament: tour[1]}
	if m := wmxBuyInRE.FindStringSubmatch(header); m != nil {
		h.BuyIn = buyIn(m[1])
	}
	if m := wmxDateRE.FindStringSubmatch(header); m != nil {
		h.PlayedAt, _ = time.ParseInLocation("2006/01/02 15:04:05", m[1], time.UTC)
	}
	_, ok := fill(&h, t, table{seats: seats, bb: bb, preflop: "*** PRE-FLOP ***", sep: " "})
	h.sit(t, wmxTableRE, "", "*** ANTE/BLINDS ***")
	return h, ok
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
		seats = append(seats, seat{atoi(m[1]), m[2], amount(m[3])})
	}
	h := Hand{UID: "pokerstars:" + uid[1], Room: "pokerstars", Tournament: "#" + tour[1], BuyIn: buyIn(tour[2])}
	if m := psDateRE.FindStringSubmatch(header); m != nil {
		if at, err := time.ParseInLocation("2006/01/02 15:04:05", m[1], zone(m[2])); err == nil {
			h.PlayedAt = at.UTC()
		}
	}
	_, ok := fill(&h, t, table{seats: seats, bb: amount(bl[2]), preflop: "*** HOLE CARDS ***", sep: ":", out: out})
	h.sit(t, psTableRE, tour[1], "*** HOLE CARDS ***")
	return h, ok
}

// fill : héros, cartes, position, tapis et résultat.
func fill(h *Hand, t string, tb table) (chips, bool) {
	d := dealtRE.FindStringSubmatch(t)
	head, rest, found := strings.Cut(t, tb.preflop)
	if d == nil || !found || tb.bb <= 0 {
		return chips{}, false
	}
	hero := d[1]
	h.Hole = [2]string{d[2], d[3]}
	c := chips{hero: hero, in: map[string]float64{}}

	// actor : le pseudo le plus long qui ouvre la ligne (« Bob » et « Bob 2 » à la même table).
	actor := func(line string) string {
		best := ""
		for _, s := range tb.seats {
			if len(s.name) > len(best) && strings.HasPrefix(line, s.name+tb.sep) {
				best = s.name
			}
		}
		return best
	}

	in := map[string]bool{hero: true}
	bbName, sbPosted, preflop := "", false, true
	street := map[string]float64{}
	closeStreet := func() {
		for n, v := range street {
			c.in[n] += v
		}
		clear(street)
	}
	line := func(l string, inHead bool) {
		a := actor(l)
		if a == "" {
			if strings.HasPrefix(l, hero+" collected ") {
				c.won += num(collectRE, l)
			}
			return
		}
		act := " " + strings.TrimSpace(l[len(a)+len(tb.sep):])
		if strings.Contains(act, " posts ") {
			in[a] = true
			if strings.Contains(act, "big blind") && bbName == "" {
				bbName = a
			}
			sbPosted = sbPosted || strings.Contains(act, "small blind")
		} else if !inHead && preflop && (strings.Contains(act, " folds") || strings.Contains(act, " calls") ||
			strings.Contains(act, " raises") || strings.Contains(act, " checks") || strings.Contains(act, " bets")) {
			in[a] = true
		}
		switch {
		case anteRE.MatchString(act):
			c.in[a] += num(anteRE, act)
		case blindRE.MatchString(act):
			street[a] = num(blindRE, act)
		case raiseRE.MatchString(act):
			street[a] = num(raiseRE, act)
		case callBetRE.MatchString(act):
			street[a] += num(callBetRE, act)
		case a == hero && collectRE.MatchString(act):
			c.won += num(collectRE, act)
		case a == hero && preflop && !inHead && strings.HasPrefix(act, " folds"):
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
			closeStreet()
			preflop = false
			continue
		}
		line(l, false)
	}
	closeStreet()
	for _, m := range psUncalledRE.FindAllStringSubmatch(t, -1) {
		if m[2] == hero {
			c.back += amount(m[1])
		}
	}

	// Positions sur les seuls joueurs servis, plus un absent qui a payé une blinde.
	var ring []seat
	for _, s := range tb.seats {
		if in[s.name] || tb.allIn {
			ring = append(ring, s)
			if !tb.out[s.name] {
				h.Players++
			}
		}
	}
	slices.SortFunc(ring, func(a, b seat) int { return a.num - b.num })
	button := 0
	if m := buttonRE.FindStringSubmatch(head); m != nil && !(tb.onBB && bbName != "") {
		button = atoi(m[1])
	}
	i := slices.IndexFunc(ring, func(s seat) bool { return s.name == hero })
	if i < 0 {
		return chips{}, false
	}
	h.StackBB = ring[i].stack / tb.bb
	h.result(c.won+c.back-c.in[hero], tb.bb)
	h.Position = position(ring, i, button, bbName, sbPosted || tb.onBB)
	return c, true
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
		"CT": "America/Chicago", "CST": "America/Chicago", "CDT": "America/Chicago",
		"MT": "America/Denver", "MST": "America/Denver", "MDT": "America/Denver",
		"PT": "America/Los_Angeles", "PST": "America/Los_Angeles", "PDT": "America/Los_Angeles",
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
	s = strings.NewReplacer("\u00a0", "", "\u202f", "").Replace(s)
	s = plain(s) // « $1,050 » ne vaut pas 1,05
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

func amount(s string) float64 {
	v, _ := strconv.ParseFloat(s, 64)
	return v
}

func num(re *regexp.Regexp, s string) float64 {
	if m := re.FindStringSubmatch(s); m != nil {
		return amount(m[1])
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
