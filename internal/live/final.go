package live

import (
	"context"
	"io/fs"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/JulienGadanho/leakpok-client/internal/config"
	"github.com/JulienGadanho/leakpok-client/internal/hh"
)

// Tables finales. Les règles RÉPLIQUENT celles du serveur (scripts/hh_ingest/tf.py) ; testdata/tf_cases.json
// est la liste de cas commune aux deux.

// Seating : la table d'une main. Rempli pour les rooms qui numérotent leurs tables.
type Seating struct {
	TourID string
	Table  string
	Max    int // taille de la table : 6-max, 8-max…
	Names  []string
	Avg    float64 // tapis moyen, en jetons
}

type rule string

const (
	ruleSeat   rule = "R1"    // un siège de plus que les autres tables
	ruleShort  rule = "R2"    // la table se vide et plus personne n'arrive
	rulePlace  rule = "PLACE" // place finale à cette table
	ruleUnsure rule = "R3"    // table numéro 0 : jamais envoyée
	ruleNone   rule = "aucun"
	rule3Max   rule = "exclu_3max"
	ruleDay1   rule = "exclu_day1"
	ruleSNG    rule = "exclu_sng"
)

var (
	wmxTableRE = regexp.MustCompile(`(?m)^Table: '.*?\((\d+)\)#(\d+)' (\d+)-max`)
	psTableRE  = regexp.MustCompile(`(?m)^Table '(\S+) (\d+)' (\d+)-max`)
	ggTableRE  = regexp.MustCompile(`(?m)^Table '()(\d+)' (\d+)-max`)
	sitRE      = regexp.MustCompile(`(?m)^Seat \d+: (.+?) \((\d+(?:\.\d+)?)(?: in chips|[,)])`)

	day1RE  = regexp.MustCompile(`(?i)\b(day|jour)\s*1|flight`)
	satRE   = regexp.MustCompile(`(?i)satel|qualif|ticket|\blast\s+chance\b|\bsat\b|\bsteps?\b|→|->|\bfreeroll\s+vers\b`)
	satPSRE = regexp.MustCompile(`(?i)\bto\s+the\b`)
)

func (h *Hand) sit(t string, table *regexp.Regexp, tourID, preflop string) {
	m := table.FindStringSubmatch(t)
	if m == nil {
		return
	}
	if tourID == "" {
		tourID = m[1]
	}
	h.Seat = Seating{TourID: tourID, Table: m[2], Max: atoi(m[3])}
	head, _, _ := strings.Cut(t, preflop)
	sum := 0.0
	for _, s := range sitRE.FindAllStringSubmatch(head, -1) {
		if v := amount(s[2]); v > 0 {
			h.Seat.Names = append(h.Seat.Names, s[1])
			sum += v
		}
	}
	if n := len(h.Seat.Names); n > 0 {
		h.Seat.Avg = sum / float64(n)
	}
}

// Summary : ce que dit le récapitulatif écrit par Winamax à la fin du tournoi.
type Summary struct {
	Place, Entries int // 0 : inconnu
	SNG, Satellite bool
}

var (
	sumHeadRE  = regexp.MustCompile(`^\x{FEFF}?Winamax Poker - Tournament summary : .*\((\d+)\)(.*)`)
	sumPlaceRE = regexp.MustCompile(`(?m)^You finished in (\d+)`)
	sumCountRE = regexp.MustCompile(`(?m)^Registered players : (\d+)`)
	sumModeRE  = regexp.MustCompile(`(?m)^Mode : (\S+)`)
	sumTypeRE  = regexp.MustCompile(`(?mi)^Type : (?:qualifier|satellite|wys)\b`)
	sumWonRE   = regexp.MustCompile(`(?m)^You won (.*)`)
)

func parseSummary(t string) (id string, s Summary, ok bool) {
	t = strings.ReplaceAll(t, "\r\n", "\n")
	// Fichier complété : le dernier bloc est le bon.
	if i := strings.LastIndex(t, "Winamax Poker - Tournament summary"); i > 0 {
		t = t[i:]
	}
	m := sumHeadRE.FindStringSubmatch(t)
	if m == nil {
		return "", s, false
	}
	if !strings.Contains(m[2], "Late Registration") { // sinon la place n'est pas encore définitive
		s.Place = atoi(first(sumPlaceRE, t))
	}
	s.Entries = atoi(first(sumCountRE, t))
	s.SNG = first(sumModeRE, t) == "sng"
	s.Satellite = sumTypeRE.MatchString(t) || ticketOnly(first(sumWonRE, t))
	return m[1], s, true
}

// ticketOnly : « 20€ + Ticket 5€ + Bounty 12.50€ », chaque partie facultative. Un ticket sans argent est un
// gain de satellite.
func ticketOnly(won string) bool {
	ticket, cash := false, false
	for part := range strings.SplitSeq(strings.ToLower(won), "+") {
		part = strings.TrimSpace(part)
		switch {
		case strings.HasPrefix(part, "ticket"):
			ticket = true
		case strings.ContainsAny(part, "0123456789") && !strings.HasPrefix(part, "bounty"):
			cash = true
		}
	}
	return ticket && !cash
}

func satellite(room, name string) bool {
	return satRE.MatchString(name) || room == "pokerstars" && satPSRE.MatchString(name)
}

// detect : hands, celles du héros dans un tournoi, de la première à la dernière. start : la première jouée
// en table finale, -1 si aucune. startStack 0 : inconnu.
func detect(hands []Seating, room, name string, s Summary, startStack float64) (r rule, start int) {
	if len(hands) == 0 {
		return ruleNone, -1
	}
	base, last := hands[0].Max, len(hands)-1
	if base > 0 {
		if i := slices.IndexFunc(hands, func(h Seating) bool { return h.Max > base }); i >= 0 {
			return ruleSeat, i
		}
	}
	switch {
	case base <= 3:
		return rule3Max, -1
	case s.SNG:
		return ruleSNG, -1
	case day1RE.MatchString(name):
		return ruleDay1, -1
	}
	// Depuis la dernière arrivée d'un joueur à la dernière table.
	start = last
	for start > 0 && hands[start-1].Table == hands[last].Table {
		start--
	}
	for i := start + 1; i <= last; i++ {
		for _, n := range hands[i].Names {
			if !slices.Contains(hands[i-1].Names, n) {
				start = i
				break
			}
		}
	}
	run, short := 0, false
	for _, h := range hands[start:] {
		if len(h.Names) <= (base+1)/2 {
			run++
		} else {
			run = 0
		}
		short = short || run >= 3 || len(h.Names) <= 2
	}
	if short {
		return ruleShort, start
	}
	if s.Place > 0 && s.Place <= base {
		return rulePlace, start
	}
	if room == "winamax" && s.Place < base+2 && len(hands[start].Names) <= base {
		table, err := strconv.Atoi(hands[last].Table)
		if s.Entries > 0 && startStack > 0 && hands[start].Avg > 0 {
			left := float64(s.Entries) * startStack / hands[start].Avg
			if err == nil && table <= 1 && left <= float64(base+1)*1.5 {
				return ruleUnsure, start
			}
		} else if s.Entries == 0 && err == nil && table == 0 {
			return ruleUnsure, start
		}
	}
	return ruleNone, -1
}

func tourKey(h Hand) string {
	if h.Seat.TourID == "" || strings.Trim(h.Seat.TourID, "0123456789") != "" {
		return ""
	}
	return h.Room + ":" + h.Seat.TourID
}

// tours range les mains par tournoi, de la première à la dernière.
func tours(hands []Hand) map[string][]Hand {
	out := map[string][]Hand{}
	for _, h := range hands {
		if k := tourKey(h); k != "" && !satellite(h.Room, h.Tournament) {
			out[k] = append(out[k], h)
		}
	}
	for _, t := range out {
		slices.SortFunc(t, func(a, b Hand) int {
			if c := a.PlayedAt.Compare(b.PlayedAt); c != 0 {
				return c
			}
			return strings.Compare(a.UID, b.UID)
		})
	}
	return out
}

// finalNow : les mains jouées en table finale, reconnues pendant le tournoi. Le siège en plus seulement :
// les autres règles se trompent tant que le tournoi n'est pas fini (table cassée, joueur qui arrive).
func finalNow(hands []Hand) map[string]bool {
	out := map[string]bool{}
	for _, t := range tours(hands) {
		base := t[0].Seat.Max
		on := false
		for _, h := range t {
			if on = on || base > 0 && h.Seat.Max > base; on {
				out[h.UID] = true
			}
		}
	}
	return out
}

const (
	// overAfter : un tournoi sans nouvelle main depuis ce temps est fini pour le joueur.
	overAfter = 15 * time.Minute
	// scanEvery : relire les fichiers coûte ; pas plus souvent.
	scanEvery = 5 * time.Minute
	// maxBack : au retour d'une longue absence, on ne remonte pas plus loin.
	maxBack = 7 * 24 * time.Hour
	// longest : un tournoi peut avoir commencé avant la dernière vérification.
	longest = 24 * time.Hour
)

// Finder cherche les tables finales des tournois finis, dans les fichiers des dossiers surveillés.
type Finder struct {
	Folders func() []config.Folder
	Live    func() []Hand // Feed.Hands : dit quand un tournoi vient de finir

	last time.Time
	seen map[string]int // tournoi : nombre de mains déjà examinées
}

// Find : les mains de table finale des tournois dont la dernière main est après from. checked : dernière
// recherche réussie. done faux : rien n'a été cherché.
func (f *Finder) Find(ctx context.Context, from, checked time.Time, rooms []string, now time.Time) (finals []Hand, done bool) {
	due := f.last.IsZero()
	if !due && now.Sub(f.last) >= scanEvery {
		for k, t := range tours(f.Live()) {
			due = due || len(t) > f.seen[k] && now.Sub(t[len(t)-1].PlayedAt) >= overAfter
		}
	}
	if !due {
		return nil, false
	}
	since := from
	if checked.After(since) {
		since = checked
	}
	if old := now.Add(-maxBack); since.Before(old) {
		since = old
	}
	found, ok := f.scan(ctx, since.Add(-longest), now)
	if !ok {
		return nil, false
	}
	f.last, f.seen = now, map[string]int{}
	for k, t := range tours(f.Live()) {
		if now.Sub(t[len(t)-1].PlayedAt) >= overAfter {
			f.seen[k] = len(t)
		}
	}
	for k, t := range tours(found.hands) {
		end := t[len(t)-1]
		if now.Sub(found.written[k]) < overAfter {
			delete(f.seen, k) // encore en cours : à revoir
			continue
		}
		if !slices.Contains(rooms, end.Room) || end.PlayedAt.Before(from) {
			continue
		}
		s := found.summaries[k]
		seats := make([]Seating, len(t))
		for i, h := range t {
			seats[i] = h.Seat
		}
		r, start := detect(seats, end.Room, end.Tournament, s, 0)
		// Une table qui se vide ne suffit pas : sans récapitulatif, ce peut être un Sit & Go, ou un tournoi en cours.
		if s.Satellite || r != ruleSeat && r != rulePlace && !(r == ruleShort && end.Room == "winamax" && s.Place > 0) {
			continue
		}
		finals = append(finals, t[start:]...)
	}
	return finals, true
}

type scanned struct {
	hands     []Hand
	written   map[string]time.Time // par tournoi, dernière écriture d'un de ses fichiers
	summaries map[string]Summary
}

func (f *Finder) scan(ctx context.Context, since, now time.Time) (scanned, bool) {
	out := scanned{written: map[string]time.Time{}, summaries: map[string]Summary{}}
	seen := map[string]bool{}
	for _, dir := range f.Folders() {
		hh.Walk(ctx, dir.Path, false, since, now, func(path string, info fs.FileInfo) error {
			if !strings.EqualFold(filepath.Ext(path), ".txt") || info.ModTime().Before(since) {
				return nil
			}
			data, _ := readFrom(path, 0)
			if id, s, ok := parseSummary(string(data)); ok {
				out.summaries["winamax:"+id] = s
				return nil
			}
			blocks, _, _ := split(data, true)
			for _, b := range blocks {
				h, ok := Parse(b)
				if k := tourKey(h); ok && k != "" && !seen[h.UID] {
					seen[h.UID] = true
					out.hands = append(out.hands, h)
					if info.ModTime().After(out.written[k]) {
						out.written[k] = info.ModTime()
					}
				}
			}
			return nil
		})
	}
	return out, ctx.Err() == nil
}
