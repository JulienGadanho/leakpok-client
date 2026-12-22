package starred

import (
	"context"
	"errors"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/JulienGadanho/leakpok-client/internal/api"
	"github.com/JulienGadanho/leakpok-client/internal/live"
)

const (
	accessEvery = 10 * time.Minute // relecture des droits
	pullEvery   = 2 * time.Minute  // changements faits sur le site
	idleEvery   = 30 * time.Second
	firstRetry  = 10 * time.Second
	maxRetry    = 5 * time.Minute
	maxPages    = 50
)

// Remote : le serveur (api.Client ; un faux dans les tests).
type Remote interface {
	CheckToken() (*api.WhoAmI, error)
	PutStarred(context.Context, []api.StarredHand) ([]api.StarredResult, error)
	RemoveStarred(context.Context, []api.RemovedHand) ([]api.StarredResult, error)
	ListStarred(ctx context.Context, since string) (*api.StarredPage, error)
}

// Hooks : appelés depuis la goroutine de Run.
type Hooks struct {
	// Remote : le serveur du compte relié et son token ; token "" si l'app n'est pas reliée.
	Remote func() (r Remote, token string)
	// Access : droits reçus, ou erreur (api.ErrUnauthorized : appareil délié).
	Access func(token string, who *api.WhoAmI, err error)
	// Finals : les nouvelles tables finales (live.Finder.Find). nil : jamais ; ok faux : pas cherché.
	Finals func(ctx context.Context, from, checked time.Time, rooms []string, now time.Time) (hands []live.Hand, ok bool)
	// Changed : la liste ou l'état d'une étoile a changé.
	Changed func()
}

// Syncer envoie les étoiles et relit les changements du site, en continu.
type Syncer struct {
	store *Store
	hooks Hooks
	kick  chan struct{}
	stale atomic.Bool // droits à relire au prochain passage

	token    string
	who      *api.WhoAmI
	accessAt time.Time
	pullAt   time.Time
	putAt    time.Time // pas d'étoile envoyée avant (plafond atteint)
	finalsAt time.Time // pas de table finale avant (plafond atteint)
	denied   bool      // token refusé : silence jusqu'au prochain
	delay    time.Duration
}

func NewSyncer(s *Store, h Hooks) *Syncer {
	return &Syncer{store: s, hooks: h, kick: make(chan struct{}, 1)}
}

// Kick : synchroniser maintenant (étoile cliquée, compte relié). Ne bloque jamais.
func (y *Syncer) Kick() {
	select {
	case y.kick <- struct{}{}:
	default:
	}
}

// Refresh : comme Kick, en relisant les droits du compte.
func (y *Syncer) Refresh() {
	y.stale.Store(true)
	y.Kick()
}

func (y *Syncer) Run(ctx context.Context) {
	for {
		wait, forced := y.next(y.step(ctx, time.Now()))
		t := time.NewTimer(wait)
		for waiting := true; waiting; {
			select {
			case <-ctx.Done():
				t.Stop()
				return
			case <-y.kick:
				// Le serveur demande d'attendre : un clic n'abrège pas, un autre compte si.
				_, token := y.hooks.Remote()
				waiting = forced && token == y.token
			case <-t.C:
				waiting = false
			}
		}
		t.Stop()
	}
}

// next : attente avant le passage suivant. forced : imposée par le serveur (429).
func (y *Syncer) next(err error) (wait time.Duration, forced bool) {
	var limit *api.RateLimitError
	switch {
	case err == nil || errors.Is(err, api.ErrUnauthorized):
		y.delay = 0
		return idleEvery, false
	case errors.As(err, &limit):
		return limit.After, true
	}
	y.delay = min(max(y.delay*2, firstRetry), maxRetry)
	return y.delay, false
}

// step : un passage complet : droits, envois, retraits, puis relevé.
func (y *Syncer) step(ctx context.Context, now time.Time) error {
	remote, token := y.hooks.Remote()
	if token != y.token {
		if y.token != "" {
			// Autre compte, ou délié : les étoiles posées d'ici là iront au prochain compte relié.
			if err := y.store.SetAccount(""); err != nil {
				return err
			}
		}
		y.token, y.who, y.denied = token, nil, false
		y.accessAt, y.pullAt, y.putAt, y.finalsAt = time.Time{}, time.Time{}, time.Time{}, time.Time{}
	}
	if token == "" || y.denied {
		return nil
	}
	if y.stale.Swap(false) || y.who == nil || now.Sub(y.accessAt) >= accessEvery {
		who, err := remote.CheckToken()
		if _, cur := y.hooks.Remote(); cur != token {
			return nil // délié ou relié à un autre compte pendant l'appel
		}
		y.hooks.Access(token, who, err)
		if err != nil {
			y.denied = errors.Is(err, api.ErrUnauthorized)
			return err
		}
		if who == nil {
			who = &api.WhoAmI{}
		}
		y.who, y.accessAt = who, now
		if err := y.store.SetAccount(who.Owner()); err != nil {
			return err
		}
		y.hooks.Changed()
	}
	if y.who.Starred == nil || !y.who.Starred.Enabled {
		return nil // les étoiles attendent ici que le compte y ait droit
	}
	err := y.push(ctx, remote, now)
	if err == nil && now.Sub(y.pullAt) >= pullEvery {
		if err = y.pull(ctx, remote); err == nil {
			y.pullAt = now
		}
	}
	if err == nil {
		err = y.finals(ctx, remote, now) // en dernier : les étoiles d'abord
	}
	var perm *api.PermanentError
	switch {
	case errors.Is(err, api.ErrUnauthorized):
		y.denied = true
		y.hooks.Access(token, nil, err)
	case errors.Is(err, api.ErrSubscriptionInactive),
		errors.As(err, &perm) && perm.Status() == http.StatusForbidden:
		y.accessAt = time.Time{} // droits changés : les relire au prochain passage
	}
	return err
}

// finals cherche les tables finales finies et les envoie. Un plafond atteint ne retarde pas les étoiles.
func (y *Syncer) finals(ctx context.Context, remote Remote, now time.Time) error {
	if y.hooks.Finals == nil || !y.who.SendsFinals() {
		return nil
	}
	from, checked, on, err := y.store.finalState(now)
	if err != nil || !on {
		return err
	}
	if hands, ok := y.hooks.Finals(ctx, from, checked, y.who.Starred.FinalTables.Rooms, now); ok {
		if err := y.store.addFinals(hands, now); err != nil {
			return err
		}
	}
	for ctx.Err() == nil && !y.finalsAt.After(now) {
		batch := y.store.nextFinals(y.batch(), now)
		if len(batch) == 0 {
			return nil
		}
		err := y.put(ctx, remote, batch, now)
		var limit *api.RateLimitError
		if errors.As(err, &limit) {
			y.finalsAt = now.Add(max(limit.After, retryTemporary))
			return nil
		}
		if err != nil {
			return err
		}
	}
	return ctx.Err()
}

// batch : mains par requête.
func (y *Syncer) batch() int {
	if n := y.who.Starred.MaxHands; n > 0 && n <= 100 {
		return n
	}
	return 20
}

func (y *Syncer) push(ctx context.Context, remote Remote, now time.Time) error {
	size := y.batch()
	for ctx.Err() == nil {
		put, remove := y.store.next(size, now)
		if y.putAt.After(now) {
			put = nil
		}
		if len(put) == 0 && len(remove) == 0 {
			return nil
		}
		if len(remove) > 0 {
			if err := y.remove(ctx, remote, remove, now); err != nil {
				return err
			}
		}
		if len(put) > 0 {
			err := y.put(ctx, remote, put, now)
			var limit *api.RateLimitError
			if errors.As(err, &limit) { // les retraits et le relevé continuent
				y.putAt = now.Add(max(limit.After, firstRetry))
				continue
			}
			if err != nil {
				return err
			}
		}
		y.hooks.Changed()
	}
	return ctx.Err()
}

func (y *Syncer) put(ctx context.Context, remote Remote, batch []Entry, now time.Time) error {
	if err := y.store.markTried(batch); err != nil {
		return err
	}
	hands := make([]api.StarredHand, len(batch))
	for i, e := range batch {
		hands[i] = api.StarredHand{ClientRef: e.ClientRef, Room: e.Room, RawText: e.Raw,
			StarredAt: e.StarredAt, UpdatedAt: e.UpdatedAt, PlayersSet: e.PlayersSet, PlayersLeft: e.PlayersLeft, Final: e.Final}
	}
	res, err := remote.PutStarred(ctx, hands)
	var perm *api.PermanentError
	if errors.As(err, &perm) && (perm.Status() == http.StatusBadRequest || perm.Status() == http.StatusRequestEntityTooLarge) {
		// Une main bloque tout l'envoi : on coupe en deux jusqu'à l'isoler.
		if len(batch) == 1 {
			return y.store.refuse(batch[0], "rejected")
		}
		if err := y.put(ctx, remote, batch[:len(batch)/2], now); err != nil {
			return err
		}
		return y.put(ctx, remote, batch[len(batch)/2:], now)
	}
	if err != nil {
		return err
	}
	return y.store.putDone(batch, res, now)
}

func (y *Syncer) remove(ctx context.Context, remote Remote, batch []Entry, now time.Time) error {
	hands := make([]api.RemovedHand, len(batch))
	for i, e := range batch {
		hands[i] = api.RemovedHand{UID: e.UID, RemovedAt: e.UpdatedAt}
	}
	res, err := remote.RemoveStarred(ctx, hands)
	if err != nil {
		return err
	}
	return y.store.removeDone(batch, res, now)
}

func (y *Syncer) pull(ctx context.Context, remote Remote) error {
	since, advance := y.store.cursor(), true
	for range maxPages {
		p, err := remote.ListStarred(ctx, since)
		if err != nil {
			return err
		}
		if advance, err = y.store.merge(p, advance); err != nil {
			return err
		}
		if len(p.Hands) > 0 {
			y.hooks.Changed()
		}
		if !p.HasMore || p.NextSince == "" || p.NextSince == since {
			return nil
		}
		since = p.NextSince
	}
	return nil
}
