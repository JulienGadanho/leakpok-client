package starred

import (
	"slices"
	"time"

	"github.com/JulienGadanho/leakpok-client/internal/live"
)

// finalScan : jusqu'où les tables finales d'un compte ont été cherchées.
type finalScan struct {
	From    time.Time `json:"from"`             // rien de fini avant n'est envoyé
	Checked time.Time `json:"checked,omitzero"` // dernière recherche
	Off     bool      `json:"off,omitempty"`    // coupé par le joueur
}

// keepFinals : plus long que la recherche la plus lointaine (live), pour ne rien renvoyer.
const keepFinals = 30 * 24 * time.Hour

func (s *Store) scan() *finalScan {
	if s.data.FinalScans == nil {
		s.data.FinalScans = map[string]*finalScan{}
	}
	f := s.data.FinalScans[s.data.Account]
	if f == nil {
		f = &finalScan{}
		s.data.FinalScans[s.data.Account] = f
	}
	return f
}

func (s *Store) finalState(now time.Time) (from, checked time.Time, on bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f := s.scan()
	if f.From.IsZero() && !f.Off {
		// Première fois : la session en cours, pas l'historique.
		f.From = now.Add(-live.Window)
		err = s.save()
	}
	return f.From, f.Checked, !f.Off, err
}

// SetFinals coupe ou rétablit l'envoi. Ce qui n'est pas encore parti est oublié, et ce qui est joué
// pendant la coupure ne partira pas ensuite.
func (s *Store) SetFinals(on bool, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	f := s.scan()
	if on == !f.Off {
		return nil
	}
	f.Off, f.From, f.Checked = !on, now, time.Time{}
	s.data.Finals = slices.DeleteFunc(s.data.Finals, func(e *Entry) bool { return s.mine(e) && e.Pending })
	return s.save()
}

// FinalsOn : l'envoi n'est pas coupé pour le compte relié.
func (s *Store) FinalsOn() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	f := s.data.FinalScans[s.data.Account]
	return f == nil || !f.Off
}

func (s *Store) addFinals(hands []live.Hand, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	f := s.scan()
	if f.Off { // coupé pendant la recherche
		return nil
	}
	known := map[string]bool{}
	for _, e := range s.data.Finals {
		if s.mine(e) {
			known[e.UID] = true
		}
	}
	at := now.UTC().Truncate(time.Second)
	for _, h := range hands {
		if !known[h.UID] {
			known[h.UID] = true
			s.data.Finals = append(s.data.Finals, &Entry{UID: h.UID, ClientRef: newRef(), Account: s.data.Account,
				Room: h.Room, Raw: h.Raw, StarredAt: at, UpdatedAt: at, Pending: true, Final: true})
		}
	}
	s.data.Finals = slices.DeleteFunc(s.data.Finals, func(e *Entry) bool {
		return !e.Pending && now.Sub(e.StarredAt) > keepFinals
	})
	f.Checked = now
	return s.save()
}

func (s *Store) nextFinals(n int, now time.Time) (batch []Entry) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, e := range s.data.Finals {
		if len(batch) < n && s.mine(e) && e.Pending && !e.RetryAt.After(now) {
			batch = append(batch, *e)
		}
	}
	return batch
}

// entry : la ligne d'où vient b, étoile ou table finale.
func (s *Store) entry(b Entry) *Entry {
	if !b.Final {
		return s.find(b.UID)
	}
	for _, e := range s.data.Finals {
		if e.UID == b.UID && s.mine(e) {
			return e
		}
	}
	return nil
}
