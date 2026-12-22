package live

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/JulienGadanho/leakpok-client/internal/config"
)

// Les cas communs avec le serveur.
func TestDetectSharedCases(t *testing.T) {
	b, err := os.ReadFile("testdata/tf_cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var d struct {
		Cases []struct {
			ID, Room string
			Name     string  `json:"tournament_name"`
			Place    int     `json:"final_place"`
			Entries  int     `json:"entries"`
			Stack    float64 `json:"start_stack"`
			Mode     string  `json:"summary_mode"`
			Hands    []struct {
				Max    int `json:"max_seats"`
				Table  string
				Seated []string
				Avg    float64 `json:"avg_stack"`
			}
			Expected struct {
				Rule  rule
				First *int `json:"first_tf_hand"`
			}
		}
		Satellites []struct {
			Name, Room string
			Satellite  bool
		} `json:"satellite_names"`
	}
	if err := json.Unmarshal(b, &d); err != nil || len(d.Cases) < 17 {
		t.Fatal(err, len(d.Cases))
	}
	for _, c := range d.Cases {
		var hands []Seating
		for _, h := range c.Hands {
			hands = append(hands, Seating{Table: h.Table, Max: h.Max, Names: h.Seated, Avg: h.Avg})
		}
		want := -1
		if c.Expected.First != nil {
			want = *c.Expected.First
		}
		r, start := detect(hands, c.Room, c.Name, Summary{Place: c.Place, Entries: c.Entries, SNG: c.Mode == "sng"}, c.Stack)
		if r != c.Expected.Rule || start != want {
			t.Errorf("%s: %s from %d, want %s from %d", c.ID, r, start, c.Expected.Rule, want)
		}
	}
	for _, s := range d.Satellites {
		if satellite(s.Room, s.Name) != s.Satellite {
			t.Errorf("satellite %q", s.Name)
		}
	}
}

func TestTicketOnly(t *testing.T) {
	for won, want := range map[string]bool{"Ticket 50€": true, "Ticket 50€ + Bounty 3€": true, "20€ + Ticket 5€": false, "457.41€ + Bounty 12€": false, "": false} {
		if ticketOnly(won) != want {
			t.Errorf("%q", won)
		}
	}
}

func TestSeating(t *testing.T) {
	for file, want := range map[string]string{
		"winamax.txt": "1212579901 0007 6 6", "pokerstars.txt": "1878551770 145 8", "pokerstars_fr.txt": "7731345356 2 6", "gg.txt": "590413004 10 8",
	} {
		s := parseAll(t, file)[0].Seat
		if got := fmt.Sprintf("%s %s %d %d", s.TourID, s.Table, s.Max, len(s.Names)); !strings.HasPrefix(got, want) || len(s.Names) < 2 || s.Avg <= 0 {
			t.Errorf("%s: %s, average %v", file, got, s.Avg)
		}
	}
}

// ftHand : la main n d'un tournoi, à une table de max places où seated joueurs sont assis.
func ftHand(tour, n, table, max, seated int, at time.Time) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Winamax Poker - Tournament \"MONSTER\" buyIn: 9€ + 1€ level: 9 - HandId: #%d-%d-1 - Holdem no limit (10/50/100) - %s UTC\n",
		tour, n, at.UTC().Format("2006/01/02 15:04:05"))
	fmt.Fprintf(&b, "Table: 'MONSTER(%d)#%04d' %d-max (real money) Seat #1 is the button\nSeat 1: Hero (5000)\n", tour, table, max)
	for i := 2; i <= seated; i++ {
		fmt.Fprintf(&b, "Seat %d: P%d_%d (5000)\n", i, table, i)
	}
	fmt.Fprintf(&b, "*** ANTE/BLINDS ***\nHero posts small blind 50\nP%d_2 posts big blind 100\nDealt to Hero [As Kd]\n*** PRE-FLOP ***\n", table)
	for i := 3; i <= seated; i++ {
		fmt.Fprintf(&b, "P%d_%d folds\n", table, i)
	}
	fmt.Fprintf(&b, "Hero folds\nP%d_2 collected 150 from pot\n*** SUMMARY ***\nTotal pot 150 | No rake\n\n\n", table)
	return b.String()
}

func TestFinder(t *testing.T) {
	dir, now := t.TempDir(), time.Now()
	start := now.Add(-3 * time.Hour)
	write := func(name, text string, at time.Time) {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		os.Chtimes(p, at, at)
	}
	tour := func(id, finalMax, finalSeated int, end time.Time) {
		text := ""
		for n := range 4 {
			text += ftHand(id, n, 12, 6, 6, start.Add(time.Duration(n)*time.Minute))
		}
		write(fmt.Sprintf("a(%d).txt", id), text, start.Add(5*time.Minute))
		text = ""
		for n := range 5 {
			text += ftHand(id, 10+n, 1, finalMax, finalSeated, end.Add(time.Duration(n-5)*time.Minute))
		}
		write(fmt.Sprintf("b(%d).txt", id), text, end)
	}
	tour(101, 7, 7, now.Add(-time.Hour))      // siège en plus
	tour(102, 6, 6, now.Add(-time.Hour))      // rien
	tour(103, 7, 7, now.Add(-time.Minute))    // pas encore fini
	tour(104, 6, 3, now.Add(-time.Hour))      // table qui se vide
	tour(105, 6, 6, now.Add(-time.Hour))      // place 5, par le récapitulatif
	tour(106, 7, 7, now.Add(-20*time.Minute)) // Sit & Go qualificatif
	write("b(105)_summary.txt", "Winamax Poker - Tournament summary : MONSTER(105)\nRegistered players : 90\nMode : tt\nType : normal\nYou finished in 5th place\n", now)
	write("b(106)_summary.txt", "Winamax Poker - Tournament summary : MONSTER(106)\nMode : tt\nType : qualifier\nYou finished in 1st place\n", now)

	write("b(104)_summary.txt", "Winamax Poker - Tournament summary : MONSTER(104)\nMode : tt\nType : normal\nYou finished in 3rd place\n", now)
	tour(107, 6, 3, now.Add(-time.Hour)) // table qui se vide, sans récapitulatif : peut-être un Sit & Go

	var recent []Hand
	f := &Finder{Folders: func() []config.Folder { return []config.Folder{{Room: "winamax", Path: dir}} },
		Live: func() []Hand { return recent }}
	find := func(from time.Time, now time.Time) map[string]int {
		t.Helper()
		hands, ok := f.Find(context.Background(), from, time.Time{}, []string{"winamax"}, now)
		if !ok {
			return nil
		}
		out := map[string]int{}
		for _, h := range hands {
			if h.Seat.Table != "0001" || !strings.HasPrefix(h.Raw, "Winamax Poker") {
				t.Errorf("not a final table hand: %s", h.UID)
			}
			out[h.Seat.TourID]++
		}
		return out
	}
	if got := find(now.Add(-Window), now); fmt.Sprint(got) != "map[101:5 104:5 105:5]" {
		t.Fatal(got)
	}
	if got := find(now.Add(-Window), now.Add(time.Minute)); got != nil {
		t.Fatal("the files must not be read again every minute", got)
	}
	// Le tournoi 103 finit : la recherche reprend d'elle-même.
	scan, _ := f.scan(context.Background(), now.Add(-Window), now)
	recent = tours(scan.hands)["winamax:103"]
	if got := find(now.Add(-Window), now.Add(20*time.Minute)); got["103"] != 5 {
		t.Fatal(got)
	}
	// Rien de ce qui a fini avant l'activation.
	f.last = time.Time{}
	if got := find(now.Add(-30*time.Minute), now.Add(20*time.Minute)); fmt.Sprint(got) != "map[103:5]" {
		t.Fatal(got)
	}
	// En direct : le siège en plus seulement.
	n := 0
	for _, on := range finalNow(scan.hands) {
		if on {
			n++
		}
	}
	if n != 15 { // 101, 103, 106
		t.Fatalf("%d hands flagged while playing", n)
	}
}
