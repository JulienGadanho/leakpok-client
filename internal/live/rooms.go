package live

import (
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Les autres rooms de LeakPok. Chaque main est ramenée à la grammaire lue par fill, pour l'affichage
// seulement : Hand.Raw reste le texte de la room. Les règles sont celles du parser du même nom côté
// serveur (betclic.py, coinpoker.py, gg.py, poker888.py, partygaming.py, unibet.py, wpn.py, ipoker.py).

var thousandsRE = regexp.MustCompile(`(\d),(\d{3})\b`)

// plain retire les virgules de milliers : « 1,234,567 » devient « 1234567 ».
func plain(s string) string {
	for thousandsRE.MatchString(s) {
		s = thousandsRE.ReplaceAllString(s, "$1$2")
	}
	return s
}

type rewrite struct {
	re *regexp.Regexp
	to string
}

func rewriteAll(t string, rules []rewrite) string {
	for _, r := range rules {
		t = r.re.ReplaceAllString(t, r.to)
	}
	return t
}

// at lit l'heure d'un en-tête. loc nil : la room ne donne pas de fuseau, c'est l'heure du PC.
func at(layout, value string, loc *time.Location) time.Time {
	if loc == nil {
		loc = time.Local
	}
	d, err := time.ParseInLocation(layout, value, loc)
	if err != nil {
		return time.Time{}
	}
	return d.UTC()
}

func seatsOf(re *regexp.Regexp, t string) []seat {
	var out []seat
	for _, m := range re.FindAllStringSubmatch(t, -1) {
		out = append(out, seat{atoi(m[1]), strings.TrimSpace(m[2]), amount(m[3])})
	}
	return out
}

func first(re *regexp.Regexp, t string) string {
	if m := re.FindStringSubmatch(t); m != nil {
		return strings.TrimSpace(m[1])
	}
	return ""
}

// ── Betclic ─────────────────────────────────────────────────────────────────────────────────────

var (
	bcModeRE   = regexp.MustCompile(`(?m)^Game Mode:\s*(\w+)`)
	bcBlindsRE = regexp.MustCompile(`(?m)^Blinds:\s*\d+/(\d+)`)
	bcUIDRE    = regexp.MustCompile(`(?m)^Hand ID:\s*(\S+)`)
	bcNameRE   = regexp.MustCompile(`(?m)^Game Name:[ \t]*(.+)`)
	bcBuyInRE  = regexp.MustCompile(`(?m)^Buy In:[ \t]*(.+)`)
	bcDateRE   = regexp.MustCompile(`(?m)^Date & Time:\s*(.+?)\s*\(UTC\)`)
	bcSeatRE   = regexp.MustCompile(`(?m)^Seat (\d+): (.+?) \((\d+)(?:, [^)]*)?\)`)
	bcHeroRE   = regexp.MustCompile(`(?m)^Seat \d+: (.+?) \(\d+(?:, [^)]*)?\) \[[^\]]*\bHero\][ \t]*$`)
	bcRules    = []rewrite{
		{regexp.MustCompile(`(?m)^\d\d:\d\d:\d\d - `), ""},
		{regexp.MustCompile(`(?m): Posts Ante (\d+)`), ": posts ante $1"},
		{regexp.MustCompile(`(?m): Posts SB (\d+)`), ": posts small blind $1"},
		{regexp.MustCompile(`(?m): Posts BB (\d+)`), ": posts big blind $1"},
		{regexp.MustCompile(`(?m): Folds`), ": folds"},
		{regexp.MustCompile(`(?m): Checks`), ": checks"},
		{regexp.MustCompile(`(?m): Calls (\d+)`), ": calls $1"},
		{regexp.MustCompile(`(?m): Bets (\d+)`), ": bets $1"},
		{regexp.MustCompile(`(?m): Raises to (\d+)`), ": raises 0 to $1"},
		{regexp.MustCompile(`(?m)^(.+?) wins (?:main pot|pot|\d+(?:st|nd|rd|th) side pot|side pot(?: #?\d+)?)(?: of)? (\d+)`), "$1 collected $2"},
	}
)

func parseBetclic(t string) (Hand, bool) {
	mode := strings.ToLower(first(bcModeRE, t))
	hero, uid, bb := first(bcHeroRE, t), first(bcUIDRE, t), amount(first(bcBlindsRE, t))
	if mode == "cash" || mode == "ringgame" || !strings.Contains(t, "Texas Hold") || hero == "" || uid == "" {
		return Hand{}, false
	}
	h := Hand{UID: "betclic:" + uid, Room: "betclic", Tournament: first(bcNameRE, t), BuyIn: buyIn(first(bcBuyInRE, t)),
		PlayedAt: at("2006-01-02 15:04:05", first(bcDateRE, t), time.UTC)}
	seats := seatsOf(bcSeatRE, t)
	t = rewriteAll(t, bcRules)
	// Les cartes des adversaires montrées à tapis suivent la même forme « Nom: [..] » : seul le héros est servi.
	t = strings.Replace(t, "\n"+hero+": [", "\nDealt to "+hero+" [", 1)
	// Les gains sont écrits après le récapitulatif.
	body, sum, _ := strings.Cut(t, "*** SUMMARY ***")
	c, ok := fill(&h, body, table{seats: seats, bb: bb, preflop: "*** PRE-FLOP ***", sep: ":", allIn: true, onBB: true})
	if !ok {
		return h, false
	}
	for _, l := range strings.Split(sum, "\n") {
		if strings.HasPrefix(l, hero+" collected ") {
			c.won += num(collectRE, l)
		}
	}
	// Le pot annoncé contient parfois la mise non suivie : le gain est plafonné à ce que le héros peut
	// prendre à chacun.
	mine := c.in[hero] - c.uncalled()
	most := 0.0
	for _, v := range c.in {
		most += min(v, mine)
	}
	h.result(min(c.won, most)-mine, bb)
	return h, true
}

// ── CoinPoker ───────────────────────────────────────────────────────────────────────────────────

var (
	cpHeadRE = regexp.MustCompile(`^CoinPoker Hand #(\d+): NLH \(([\d.]+)/([\d.]+)(?:/[\d.]+)?\) (\d{4}/\d\d/\d\d \d\d:\d\d:\d\d) ?([A-Za-z]{2,5})?`)
	cpTourRE = regexp.MustCompile(`(?m)^Tournament '(.*?)' '[^']*' \d+-max Seat`)
	cpSeatRE = regexp.MustCompile(`(?m)^Seat (\d+): (.+?) \(([\d.]+) in chips\)`)
	cpInRE   = regexp.MustCompile(`(?m)^Dealt to (.+?)(?: \[.*)?$`)
)

func parseCoin(t string) (Hand, bool) {
	name := first(cpTourRE, t)
	t = plain(t)
	m := cpHeadRE.FindStringSubmatch(t)
	if m == nil || !strings.Contains(t, "\nTournament '") {
		return Hand{}, false
	}
	var loc *time.Location
	if m[5] != "" {
		loc = zone(m[5])
	}
	h := Hand{UID: "coinpoker:" + m[1], Room: "coinpoker", Tournament: name, PlayedAt: at("2006/01/02 15:04:05", m[4], loc)}
	dealt := map[string]bool{}
	for _, d := range cpInRE.FindAllStringSubmatch(t, -1) {
		dealt[strings.TrimSpace(d[1])] = true
	}
	var seats []seat
	out := map[string]bool{}
	for _, s := range seatsOf(cpSeatRE, t) {
		posted := strings.Contains(t, "\n"+s.name+": posts small blind") || strings.Contains(t, "\n"+s.name+": posts big blind")
		if dealt[s.name] || posted {
			seats = append(seats, s)
			out[s.name] = !dealt[s.name]
		}
	}
	// « posts small blind N ALLIN » : N est le reste du tapis, en plus de la blinde de l'en-tête.
	t = regexp.MustCompile(`(?m)^(.+?): posts small blind ([\d.]+) ALLIN`).ReplaceAllString(t, "$1: posts ante $2\n$1: posts small blind "+m[2])
	t = regexp.MustCompile(`(?m)^(.+?): posts big blind ([\d.]+) ALLIN`).ReplaceAllString(t, "$1: posts ante $2\n$1: posts big blind "+m[3])
	t = regexp.MustCompile(`(?m)^(.+?): ALLIN ([\d.]+)`).ReplaceAllString(t, "$1: bets $2")
	t = regexp.MustCompile(`(?m)^(.+?): RETURN ([\d.]+)`).ReplaceAllString(t, "Uncalled bet ($2) returned to $1")
	_, ok := fill(&h, t, table{seats: seats, bb: math.Round(amount(m[3])), preflop: "*** HOLE CARDS ***", sep: ":",
		out: out, allIn: true, onBB: true})
	return h, ok
}

// ── GGPoker ─────────────────────────────────────────────────────────────────────────────────────

var ggHeadRE = regexp.MustCompile(`^Poker Hand #([A-Za-z0-9]+): Tournament #(\d+), (.*?)\s*Hold'em No Limit - Level\s*\d+\s*\(([\d.]+)/([\d.]+)[^\n]*?- (\d{4}/\d\d/\d\d \d\d:\d\d:\d\d)`)

func parseGG(t string) (Hand, bool) {
	orig := ggHeadRE.FindStringSubmatch(t)
	t = plain(t)
	m := ggHeadRE.FindStringSubmatch(t)
	if m == nil {
		return Hand{}, false
	}
	name := m[3]
	if orig != nil {
		name = orig[3] // « $1,050 » plutôt que « $1050 »
	}
	if name == "" {
		name = "#" + m[2]
	}
	h := Hand{UID: "gg:" + m[1], Room: "gg", Tournament: name, PlayedAt: at("2006/01/02 15:04:05", m[6], nil)}
	_, ok := fill(&h, t, table{seats: seatsOf(cpSeatRE, t), bb: amount(m[5]), preflop: "*** HOLE CARDS ***", sep: ":"})
	h.sit(t, ggTableRE, m[2], "*** HOLE CARDS ***")
	return h, ok
}

// ── Winning Poker Network (Americas Cardroom…) ──────────────────────────────────────────────────

var (
	wpnHeadRE = regexp.MustCompile(`^Game Hand #(\d+)\s*-\s*Tournament #(\d+)\s*-\s*Holdem\s*\(No Limit\)\s*-\s*Level \d+\s*\([\d.]+/([\d.]+)\)\s*-\s*(\d{4}/\d\d/\d\d \d{1,2}:\d\d:\d\d)\s*([A-Za-z]{1,5})?`)
	wpnSeatRE = regexp.MustCompile(`(?m)^Seat (\d+): (.+?) \(([\d.]+)\)`)
	wonRE     = regexp.MustCompile(` won (\d+(?:\.\d+)?)`)
)

func parseWPN(t string) (Hand, bool) {
	m := wpnHeadRE.FindStringSubmatch(t)
	if m == nil {
		return Hand{}, false
	}
	loc := time.UTC
	if m[5] != "" {
		loc = zone(m[5])
	}
	h := Hand{UID: "wpn:" + m[1], Room: "wpn", Tournament: "#" + m[2], PlayedAt: at("2006/01/02 15:04:05", m[4], loc)}
	bb := amount(m[3])
	head, _, _ := strings.Cut(t, "*** HOLE CARDS ***")
	c, ok := fill(&h, t, table{seats: seatsOf(wpnSeatRE, head), bb: bb, preflop: "*** HOLE CARDS ***", sep: " "})
	if !ok {
		return h, false
	}
	// Un gagnant qui ne montre pas n'a pas de ligne « collected » : le gain est au récapitulatif.
	_, sum, _ := strings.Cut(t, "*** SUMMARY ***")
	won := 0.0
	for _, l := range strings.Split(sum, "\n") {
		if _, after, found := strings.Cut(l, ": "); found && strings.HasPrefix(l, "Seat ") && strings.HasPrefix(after, c.hero+" ") {
			won += num(wonRE, after[len(c.hero):])
		}
	}
	if won > 0 {
		h.result(won+c.back-c.in[c.hero], bb)
	}
	return h, true
}

// ── Unibet ──────────────────────────────────────────────────────────────────────────────────────

var (
	ubHeadRE = regexp.MustCompile(`^Unibet Hand #(\d+), Tournament #(\d+), (.+?) - [\d.]+/([\d.]+) - (.+?) - UTC (\d\d:\d\d:\d\d) (\d{4}/\d\d/\d\d)`)
	ubSeatRE = regexp.MustCompile(`(?m)^Seat (\d+): (.+?) \(([\d.]+)\)`)
	ubHeroRE = regexp.MustCompile(`(?m)^Seat \d+: (.*?\[Unibet_[A-Za-z0-9]+\]) \(`)
	ubNetRE  = regexp.MustCompile(`: bet [\d.]+ and won [\d.]+, net result: (-?[\d.]+)`)
)

func parseUnibet(t string) (Hand, bool) {
	m := ubHeadRE.FindStringSubmatch(t)
	hero := first(ubHeroRE, t)
	if m == nil || hero == "" || !strings.Contains(m[5], "No Limit") || !strings.Contains(strings.ToLower(m[5]), "hold'em") {
		return Hand{}, false
	}
	h := Hand{UID: "unibet:" + m[1], Room: "unibet", Tournament: "#" + m[2], BuyIn: buyIn(m[3]),
		PlayedAt: at("2006/01/02 15:04:05", m[7]+" "+m[6], time.UTC)}
	bb := math.Round(amount(m[4]))
	head, _, _ := strings.Cut(t, "*** Preflop ***")
	dealt := map[string]bool{}
	var lines []string
	for _, l := range strings.Split(t, "\n") {
		if n, ok := strings.CutPrefix(l, "Dealt in "); ok {
			dealt[strings.TrimSpace(n)] = true
		} else if d := dealtRE.FindStringSubmatch(l); d != nil {
			dealt[d[1]] = true
			if d[1] != hero {
				continue // cartes vues à l'abattage, pas celles du héros
			}
		}
		if strings.HasPrefix(l, "*** Summary") {
			l = "*** SUMMARY ***"
		}
		lines = append(lines, l)
	}
	var seats []seat
	for _, s := range seatsOf(ubSeatRE, head) {
		if dealt[s.name] || strings.Contains(head, "\n"+s.name+" posts small blind") || strings.Contains(head, "\n"+s.name+" posts big blind") {
			seats = append(seats, s)
		}
	}
	// Sans grosse blinde payée, le repère est le bouton, donné par pseudo.
	for _, s := range seats {
		if strings.Contains(head, "\n"+s.name+" has the button") {
			lines = slices.Insert(lines, 1, "Seat #"+strconv.Itoa(s.num)+" is the button")
		}
	}
	if _, ok := fill(&h, strings.Join(lines, "\n"), table{seats: seats, bb: bb, preflop: "*** Preflop ***", sep: " ", allIn: true, onBB: true}); !ok {
		return h, false
	}
	for _, l := range strings.Split(t, "\n") {
		if strings.HasPrefix(l, "Seat ") && strings.Contains(l, ": "+hero+": bet ") {
			if n := ubNetRE.FindStringSubmatch(l); n != nil {
				h.result(amount(n[1]), bb)
			}
		}
	}
	return h, true
}

// ── 888poker et PartyPoker : montants entre crochets, tous des ajouts à la mise ─────────────────

var (
	bracketRE = regexp.MustCompile(`\[\s*[\d][\d,. ]*\]`)
	sepRE     = regexp.MustCompile(`[, \x{00A0}\x{202F}]`)

	bracketRules = []rewrite{
		{regexp.MustCompile(`(?m)^Seat (\d+) is the button`), "Seat #$1 is the button"},
		{regexp.MustCompile(`(?m)^Dealt to (.+?) \[\s*(\w\w)[ ,]+(\w\w)\s*\]`), "Dealt to $1 [$2 $3]"},
		{regexp.MustCompile(`(?m)^\*\* Dealing down cards \*\*`), "*** HOLE CARDS ***"},
		{regexp.MustCompile(`(?mi)^\*\* Dealing (?:flop|turn|river) \*\*`), "*** STREET ***"},
		{regexp.MustCompile(`(?m)^\*\* Summary \*\*`), "*** SUMMARY ***"},
		{regexp.MustCompile(`is all-In\s+\[([\d.]+)\]`), "bets $1"},
		{regexp.MustCompile(`(?:raises|bets) \[([\d.]+)\]`), "bets $1"},
		{regexp.MustCompile(`calls \[([\d.]+)\]`), "calls $1"},
		{regexp.MustCompile(`posts (ante|small blind|big blind) \[([\d.]+)\]`), "posts $1 $2"},
		{regexp.MustCompile(`collected \[([\d.]+)\]`), "collected $1"},
	}

	p8HeadRE  = regexp.MustCompile(`(?m)^\$?[\d,.]+/\$?([\d,.]+) Blinds (.+?) - \*\*\* (\d\d \d\d \d{4} \d\d:\d\d:\d\d)`)
	p8UIDRE   = regexp.MustCompile(`888poker Hand History for Game (\d+)`)
	p8TourRE  = regexp.MustCompile(`(?m)^Tournament #(\d+) (.+?) - Table #`)
	p8WonRE   = regexp.MustCompile(`(?m)^(?:\w+ runout )?(.+?) collected (\d+)`)
	ppSeatRE  = regexp.MustCompile(`(?m)^Seat (\d+): (.+?) \(\s*([\d,. ]+?)\s*\)`)
	ppUIDRE   = regexp.MustCompile(`Hand History for Game (\d+)`)
	ppTourRE  = regexp.MustCompile(`Trny:(\d+)`)
	ppBuyInRE = regexp.MustCompile(`(?m)Hold'em (.+?) Buy-in`)
	ppNameRE  = regexp.MustCompile(`(?m)^Table (.+?)\s*\(\d+\) Table #`)
	ppBlindRE = regexp.MustCompile(`Blinds-Antes\([^/]+/([^)-]+?)(?:\s*-[^)]*)?\)`)
	ppDateRE  = regexp.MustCompile(`- \w+, (\w+ \d+, \d{1,2}:\d\d:\d\d) (\w+) (\d{4})`)
	ppWinsRE  = regexp.MustCompile(`(?m)^(.+?) wins ([\d,. ]+?) chips`)
)

func bracketed(t string) string {
	t = bracketRE.ReplaceAllStringFunc(t, func(s string) string { return sepRE.ReplaceAllString(s, "") })
	return rewriteAll(t, bracketRules)
}

func bracketedSeats(t string) []seat {
	var out []seat
	for _, m := range ppSeatRE.FindAllStringSubmatch(t, -1) {
		out = append(out, seat{atoi(m[1]), strings.TrimSpace(m[2]), amount(sepRE.ReplaceAllString(m[3], ""))})
	}
	return out
}

func parse888(t string) (Hand, bool) {
	m, tour := p8HeadRE.FindStringSubmatch(t), p8TourRE.FindStringSubmatch(t)
	if m == nil || tour == nil || !strings.Contains(m[2], "No Limit Holdem") {
		return Hand{}, false
	}
	h := Hand{UID: "888:" + first(p8UIDRE, t), Room: "888poker", Tournament: "#" + tour[1], BuyIn: buyIn(tour[2]),
		PlayedAt: at("02 01 2006 15:04:05", m[3], nil)}
	bb := amount(plain(m[1]))
	seats := bracketedSeats(t)
	t = bracketed(t)
	c, ok := fill(&h, t, table{seats: seats, bb: bb, preflop: "*** HOLE CARDS ***", sep: " ", onBB: true})
	if !ok {
		return h, false
	}
	// Les gains, au récapitulatif, ne comptent pas la mise non suivie.
	_, sum, _ := strings.Cut(t, "*** SUMMARY ***")
	won := c.uncalled()
	for _, w := range p8WonRE.FindAllStringSubmatch(sum, -1) {
		if w[1] == c.hero {
			won += amount(w[2])
		}
	}
	h.result(won-c.in[c.hero], bb)
	return h, true
}

// short lit « 500 », « 1 000 », « 1K » ou « 1.5M ».
func short(s string) float64 {
	s = sepRE.ReplaceAllString(strings.TrimSpace(s), "")
	k := 1.0
	switch {
	case strings.HasSuffix(strings.ToUpper(s), "K"):
		k = 1e3
	case strings.HasSuffix(strings.ToUpper(s), "M"):
		k = 1e6
	}
	return math.Round(amount(strings.TrimRight(s, "KkMm")) * k)
}

func parseParty(t string) (Hand, bool) {
	uid, bl := first(ppUIDRE, t), first(ppBlindRE, t)
	if !strings.Contains(t, "NL Texas Hold") || uid == "" || bl == "" || !ppTourRE.MatchString(t) {
		return Hand{}, false
	}
	h := Hand{UID: "partygaming:" + uid, Room: "partygaming", Tournament: first(ppNameRE, t), BuyIn: buyIn(first(ppBuyInRE, t))}
	if h.Tournament == "" {
		h.Tournament = "#" + first(ppTourRE, t)
	}
	if m := ppDateRE.FindStringSubmatch(t); m != nil {
		h.PlayedAt = at("January 2, 15:04:05 2006", m[1]+" "+m[3], zone(m[2]))
	}
	bb := short(bl)
	seats := bracketedSeats(t)
	c, ok := fill(&h, bracketed(t), table{seats: seats, bb: bb, preflop: "*** HOLE CARDS ***", sep: " ", onBB: true})
	if !ok {
		return h, false
	}
	won := 0.0
	for _, m := range ppWinsRE.FindAllStringSubmatch(t, -1) {
		if m[1] == c.hero {
			won += amount(sepRE.ReplaceAllString(m[2], ""))
		}
	}
	if strings.Contains(t, " shows [") { // sans abattage, la ligne « wins » contient déjà le retour
		won += c.uncalled()
	}
	h.result(won-c.in[c.hero], bb)
	return h, true
}

// ── iPoker : un fichier XML par table, réécrit à chaque main ────────────────────────────────────

var (
	ipGameRE   = regexp.MustCompile(`(?s)<game\s[^>]*>.*?</game>`)
	ipPlayerRE = regexp.MustCompile(`<player\b([^>]*)>`)
	ipActionRE = regexp.MustCompile(`<action\b([^>]*)/>`)
	ipCardsRE  = regexp.MustCompile(`<cards\b([^>]*)>([^<]*)</cards>`)
	ipRoundRE  = regexp.MustCompile(`(?s)<round no="(\d+)">(.*?)</round>`)
	ipAttrRE   = regexp.MustCompile(`\b(\w+)="([^"]*)"`)
	ipTableRE  = regexp.MustCompile(`^(.*?),?\s*(\d{6,})?\s*$`)
)

// splitIPoker : un document complet et relisible par main, en-tête de session compris (pseudo du
// joueur, tournoi, buy-in), tel que la room l'a écrit.
func splitIPoker(t string) []string {
	games := ipGameRE.FindAllStringIndex(t, -1)
	if len(games) == 0 {
		return nil
	}
	head := t[:games[0][0]]
	if !strings.Contains(head, "Holdem") || !strings.Contains(head, "<nickname>") {
		return nil
	}
	end := "\n</root>"
	if strings.Contains(head, "<session") {
		end = "\n</session>"
	}
	out := make([]string, len(games))
	for i, g := range games {
		out[i] = head + t[g[0]:g[1]] + end
	}
	return out
}

func attrs(s string) map[string]string {
	out := map[string]string{}
	for _, m := range ipAttrRE.FindAllStringSubmatch(s, -1) {
		out[m[1]] = m[2]
	}
	return out
}

func tag(t, name string) string {
	_, after, ok := strings.Cut(t, "<"+name+">")
	if !ok {
		return ""
	}
	v, _, _ := strings.Cut(after, "</"+name+">")
	return strings.TrimSpace(v)
}

func ipCard(s string) string {
	if len(s) < 2 || !strings.Contains("SHDC", s[:1]) {
		return ""
	}
	r := s[1:]
	if r == "10" {
		r = "T"
	}
	if len(r) != 1 || !strings.Contains("23456789TJQKA", r) {
		return ""
	}
	return r + strings.ToLower(s[:1])
}

func parseIPoker(t string) (Hand, bool) {
	g := ipGameRE.FindString(t)
	head, _, _ := strings.Cut(t, g)
	hero := tag(head, "nickname")
	if g == "" || hero == "" || !strings.Contains(tag(head, "gametype"), "Holdem") {
		return Hand{}, false
	}
	chipsOf := func(s string) float64 { return amount(sepRE.ReplaceAllString(s, "")) }
	bb := chipsOf(tag(g, "bigblind"))
	name := tag(head, "tournamentname")
	table := ipTableRE.FindStringSubmatch(tag(head, "tablename"))
	if name == "" && table != nil && table[2] != "" {
		name = table[1]
	}
	if tag(head, "tournamentcode") == "" && (table == nil || table[2] == "") && tag(head, "buyin") == "" {
		return Hand{}, false // cash game
	}
	h := Hand{UID: "ipoker:" + attrs(g[:strings.Index(g, ">")])["gamecode"], Room: "ipoker", Tournament: name,
		BuyIn: buyIn(nonEmpty(tag(head, "totalbuyin"), tag(head, "buyin"))), PlayedAt: at("2006-01-02 15:04:05", tag(g, "startdate"), nil)}
	var seats []seat
	won, bet, others, stack := 0.0, 0.0, 0.0, -1.0
	for _, m := range ipPlayerRE.FindAllStringSubmatch(g, -1) {
		a := attrs(m[1])
		if a["seat"] == "" || a["name"] == "" {
			continue
		}
		seats = append(seats, seat{atoi(a["seat"]), a["name"], chipsOf(a["chips"])})
		if a["name"] == hero {
			won, bet, stack = chipsOf(a["win"]), chipsOf(a["bet"]), chipsOf(a["chips"])
		} else {
			others = max(others, chipsOf(a["bet"]))
		}
	}
	for _, m := range ipCardsRE.FindAllStringSubmatch(g, -1) {
		if a := attrs(m[1]); a["type"] == "Pocket" && a["player"] == hero {
			if f := strings.Fields(m[2]); len(f) >= 2 {
				h.Hole = [2]string{ipCard(f[0]), ipCard(f[1])}
			}
			break
		}
	}
	bbName := ""
	for _, r := range ipRoundRE.FindAllStringSubmatch(g, -1) {
		for _, m := range ipActionRE.FindAllStringSubmatch(r[2], -1) {
			a := attrs(m[1])
			if r[1] == "0" && a["type"] == "2" && bbName == "" {
				bbName = a["player"]
			}
			if r[1] == "1" && a["type"] == "0" && a["player"] == hero {
				h.Folded = true
			}
		}
	}
	if bb <= 0 || stack < 0 || h.Hole[0] == "" || h.Hole[1] == "" || bbName == "" {
		return h, false
	}
	slices.SortFunc(seats, func(a, b seat) int { return a.num - b.num })
	h.Players, h.StackBB = len(seats), stack/bb
	h.Position = position(seats, slices.IndexFunc(seats, func(s seat) bool { return s.name == hero }), 0, bbName, true)
	h.result(won-bet+max(0, bet-others), bb) // « bet » compte la mise non suivie, « win » non
	return h, true
}

func nonEmpty(v ...string) string {
	for _, s := range v {
		if s != "" {
			return s
		}
	}
	return ""
}
