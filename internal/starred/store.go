package starred

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/JulienGadanho/leakpok-client/internal/api"
	"github.com/JulienGadanho/leakpok-client/internal/config"
	"github.com/JulienGadanho/leakpok-client/internal/live"
)

// Entry : une main étoilée, ou une étoile retirée dont le retrait n'est pas encore confirmé.
type Entry struct {
	UID       string    `json:"uid"`
	ClientRef string    `json:"client_ref"`
	Account   string    `json:"account,omitempty"` // compte masqué auquel l'étoile appartient
	Room      string    `json:"room,omitempty"`
	Raw       string    `json:"raw,omitempty"` // "" : étoile posée depuis un autre PC
	StarredAt time.Time `json:"starred_at"`
	UpdatedAt time.Time `json:"updated_at"`

	PlayersSet  bool `json:"players_set,omitempty"`
	PlayersLeft *int `json:"players_left,omitempty"`

	Removed bool `json:"removed,omitempty"`
	// Pending : quelque chose reste à envoyer. Tried : au moins une tentative a pu atteindre le serveur.
	// Stored : le serveur l'a acceptée au moins une fois.
	Pending bool      `json:"pending,omitempty"`
	Tried   bool      `json:"tried,omitempty"`
	Stored  bool      `json:"stored,omitempty"`
	RetryAt time.Time `json:"retry_at,omitzero"`
	Error   string    `json:"error,omitempty"` // refus du serveur (code du contrat)

	PrizePool string `json:"prizepool,omitempty"`
	RunStatus string `json:"run_status,omitempty"`
	RunURL    string `json:"run_url,omitempty"`

	Final bool `json:"final,omitempty"` // dans file.Finals
}

type file struct {
	// Account : dernier compte connu, pour retrouver ses étoiles hors ligne.
	Account string `json:"account,omitempty"`
	// Cursor : « next_since » du dernier relevé, par compte.
	Cursor  map[string]string `json:"cursor,omitempty"`
	Entries []*Entry          `json:"entries"`
	// Finals : mains de table finale, à part des étoiles. Une fois partie, une main n'y laisse que son
	// identifiant, pour ne pas être renvoyée.
	Finals     []*Entry              `json:"finals,omitempty"`
	FinalScans map[string]*finalScan `json:"final_scans,omitempty"` // par compte
}

// Store : les étoiles du compte relié. Utilisable depuis plusieurs goroutines.
type Store struct {
	path string

	mu   sync.Mutex
	data file
	gone map[string]time.Time // retraits de cette session : une étoile remise doit être plus récente
	lost error                // fichier présent mais illisible : ne pas l'écraser
}

// Path : à côté de config.json, donc effacé lui aussi à la désinstallation.
func Path() (string, error) {
	p, err := config.Path()
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(p), "starred.json"), nil
}

// Open lit path. Un fichier illisible est mis de côté (.bad) : l'app démarre avec une liste vide, et
// err le signale.
func Open(path string) (*Store, error) {
	s := &Store{path: path, gone: map[string]time.Time{}}
	s.data.Cursor = map[string]string{}
	b, err := os.ReadFile(path)
	for try := 0; try < 5 && err != nil && !errors.Is(err, os.ErrNotExist); try++ {
		time.Sleep(100 * time.Millisecond) // tenu par un antivirus
		b, err = os.ReadFile(path)
	}
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		s.lost = err
		return s, err
	}
	var d file
	if err := json.Unmarshal(b, &d); err != nil {
		os.Rename(path, path+".bad")
		return s, fmt.Errorf("unreadable %s: %w", filepath.Base(path), err)
	}
	if d.Cursor == nil {
		d.Cursor = map[string]string{}
	}
	d.Entries = slices.DeleteFunc(d.Entries, func(e *Entry) bool { return e == nil || e.UID == "" })
	d.Finals = slices.DeleteFunc(d.Finals, func(e *Entry) bool { return e == nil || e.UID == "" })
	s.data = d
	return s, nil
}

// SetAccount : le compte relié (libellé masqué donné par whoami). Les étoiles d'un autre compte
// restent sur le disque mais ne sont ni montrées ni envoyées ; celles posées avant de connaître le
// compte lui reviennent.
func (s *Store) SetAccount(account string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	changed := s.data.Account != account
	if account != "" {
		for _, e := range s.data.Entries {
			if e.Account == "" {
				e.Account, changed = account, true
			}
		}
	}
	s.data.Account = account
	if !changed {
		return nil
	}
	return s.save()
}

func (s *Store) mine(e *Entry) bool { return e.Account == s.data.Account || e.Account == "" }

func (s *Store) find(uid string) *Entry {
	for _, e := range s.data.Entries {
		if e.UID == uid && s.mine(e) {
			return e
		}
	}
	return nil
}

// save : appelé sous mu.
func (s *Store) save() error {
	if s.lost != nil {
		return s.lost
	}
	b, err := json.MarshalIndent(&s.data, "", " ")
	if err != nil {
		return err
	}
	return config.WriteFileAtomic(s.path, b)
}

// stamp : la date de l'action, à la seconde (format du contrat). Toujours après la précédente : le
// serveur départage par cette date, et deux clics peuvent tomber dans la même seconde.
func stamp(prev time.Time) time.Time {
	now := time.Now().UTC().Truncate(time.Second)
	if !now.After(prev) {
		return prev.Add(time.Second)
	}
	return now
}

// Star met une étoile à h.
func (s *Store) Star(h live.Hand) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.find(h.UID)
	if e != nil && !e.Removed {
		return nil
	}
	if e == nil {
		e = &Entry{UID: h.UID, ClientRef: newRef(), Account: s.data.Account, UpdatedAt: s.gone[h.UID]}
		s.data.Entries = append(s.data.Entries, e)
	}
	e.Room, e.Raw = h.Room, h.Raw
	e.UpdatedAt = stamp(e.UpdatedAt)
	e.StarredAt = e.UpdatedAt
	e.PlayersSet = e.PlayersLeft != nil // le retrait a pu l'effacer côté serveur
	e.Removed, e.Pending, e.Error, e.RetryAt = false, true, "", time.Time{}
	return s.save()
}

// Unstar retire l'étoile. Si la main n'est jamais partie, le serveur n'en saura rien.
func (s *Store) Unstar(uid string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.find(uid)
	if e == nil || e.Removed {
		return nil
	}
	if !e.Stored && (!e.Tried || e.Error != "") {
		s.drop(e)
		return s.save()
	}
	e.UpdatedAt = stamp(e.UpdatedAt)
	e.Removed, e.Pending, e.RetryAt = true, true, time.Time{}
	return s.save()
}

func (s *Store) drop(e *Entry) {
	s.data.Entries = slices.DeleteFunc(s.data.Entries, func(x *Entry) bool { return x == e })
}

// SetPlayers enregistre le nombre de joueurs restants (nil : effacé). raw complète une étoile posée
// depuis un autre PC, dont le texte n'est pas ici : l'envoi en a besoin.
func (s *Store) SetPlayers(uid string, n *int, raw string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.find(uid)
	if e == nil || e.Removed || samePlayers(e.PlayersLeft, n) {
		return nil
	}
	if e.Raw == "" {
		if raw == "" {
			return nil
		}
		e.Raw = raw
	}
	e.PlayersLeft, e.PlayersSet = n, true
	e.UpdatedAt = stamp(e.UpdatedAt)
	e.Pending, e.Error, e.RetryAt = true, "", time.Time{}
	return s.save()
}

func samePlayers(a, b *int) bool { return a == b || (a != nil && b != nil && *a == *b) }

// All : les étoiles en place, par uid (copie).
func (s *Store) All() map[string]Entry {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string]Entry{}
	for _, e := range s.data.Entries {
		if s.mine(e) && !e.Removed {
			out[e.UID] = *e
		}
	}
	return out
}

// next : les prochaines étoiles à envoyer (max au plus) et les retraits.
func (s *Store) next(maxHands int, now time.Time) (put, remove []Entry) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, e := range s.data.Entries {
		if !s.mine(e) || !e.Pending || e.RetryAt.After(now) {
			continue
		}
		if e.Removed {
			if len(remove) < maxHands {
				remove = append(remove, *e)
			}
		} else if e.Raw != "" && len(put) < maxHands {
			put = append(put, *e)
		}
	}
	return put, remove
}

// markTried : ces mains vont partir. Noté AVANT la requête : si la réponse se perd, un retrait doit
// quand même être annoncé au serveur.
func (s *Store) markTried(batch []Entry) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, b := range batch {
		if e := s.entry(b); e != nil {
			e.Tried = true
		}
	}
	return s.save()
}

const (
	retryTemporary = time.Minute
	retryLimit     = time.Hour
)

// putDone applique la réponse à un envoi. Une main modifiée pendant la requête (UpdatedAt différent)
// reste à envoyer.
func (s *Store) putDone(batch []Entry, results []api.StarredResult, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	byRef := map[string]api.StarredResult{}
	for _, r := range results {
		byRef[r.ClientRef] = r
	}
	for _, b := range batch {
		e := s.entry(b)
		if e == nil {
			continue
		}
		r, ok := byRef[b.ClientRef]
		same := e.UpdatedAt.Equal(b.UpdatedAt)
		switch {
		case !ok:
			e.RetryAt = now.Add(retryTemporary)
		case r.OK:
			if r.UID != "" && r.UID != e.UID && !e.Final {
				e.UID = r.UID // l'uid du serveur fait foi
			}
			e.Stored = true
			if same {
				e.Pending, e.Error = false, ""
			}
			if e.Final {
				e.Raw = ""
			}
		case !same:
			// Réponse à une version dépassée : la nouvelle partira.
		case e.Final && r.Error == "final_tables_not_allowed":
			e.RetryAt = now.Add(retryLimit) // droits en train de changer
		case e.Final && !r.Retry:
			e.Pending, e.Error, e.Raw = false, r.Error, "" // retirée par le joueur, ou refusée
		case r.Error == "removed":
			s.drop(e) // retirée entre-temps sur le site
		case r.Retry:
			e.RetryAt = now.Add(retryTemporary)
			if r.Error == "limit_reached" {
				e.RetryAt = now.Add(retryLimit)
			}
		default:
			e.Pending, e.Error = false, r.Error
		}
	}
	return s.save()
}

// refuse : le serveur rejette cette main sans dire pourquoi (400 ou 413 sur un envoi d'une main).
func (s *Store) refuse(b Entry, code string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e := s.entry(b); e != nil && e.UpdatedAt.Equal(b.UpdatedAt) {
		e.Pending, e.Error = false, code
		if e.Final {
			e.Raw = ""
		}
	}
	return s.save()
}

func (s *Store) removeDone(batch []Entry, results []api.StarredResult, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	done := map[string]bool{}
	for _, r := range results {
		done[r.UID] = r.OK
	}
	for _, b := range batch {
		e := s.find(b.UID)
		switch {
		case e == nil || !e.UpdatedAt.Equal(b.UpdatedAt): // étoile remise entre-temps
		case done[b.UID]:
			s.gone[e.UID] = e.UpdatedAt
			s.drop(e)
		default:
			e.RetryAt = now.Add(retryTemporary)
		}
	}
	return s.save()
}

func (s *Store) cursor() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.data.Cursor[s.data.Account]
}

// merge applique une page de changements venus du site. Une action locale pas encore envoyée n'est
// jamais écrasée : le serveur tranchera par la date en la recevant. Le repère n'avance alors pas, pour
// relire son verdict. advance : les pages précédentes de ce relevé étaient complètes.
func (s *Store) merge(p *api.StarredPage, advance bool) (complete bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	complete = advance
	if len(p.Hands) == 0 && (p.NextSince == "" || p.NextSince == s.data.Cursor[s.data.Account]) {
		return complete, nil // rien de neuf : pas d'écriture
	}
	for _, r := range p.Hands {
		if r.UID == "" {
			continue
		}
		if r.Starred != nil && !*r.Starred {
			r.Removed = true // table finale sans étoile : pas un favori
		}
		e := s.find(r.UID)
		if e == nil {
			if r.Removed {
				continue
			}
			e = &Entry{UID: r.UID, ClientRef: r.ClientRef, Account: s.data.Account, StarredAt: r.UpdatedAt}
			if e.ClientRef == "" {
				e.ClientRef = newRef()
			}
			s.data.Entries = append(s.data.Entries, e)
		}
		if e.Pending {
			complete = false
		} else if r.Removed {
			s.gone[e.UID] = r.UpdatedAt
			s.drop(e)
			continue
		} else {
			e.PlayersLeft, e.UpdatedAt, e.Error, e.Stored = r.PlayersLeft, r.UpdatedAt, "", true
			e.PlayersSet = false // valeur du serveur : inutile de la lui renvoyer
		}
		e.PrizePool, e.RunStatus, e.RunURL = r.PrizePool, r.RunStatus, r.RunURL
	}
	if complete && p.NextSince != "" {
		s.data.Cursor[s.data.Account] = p.NextSince
	}
	return complete, s.save()
}

// newRef : UUID v4.
func newRef() string {
	var b [16]byte
	rand.Read(b[:]) // ne rend jamais d'erreur (Go 1.24+)
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}
