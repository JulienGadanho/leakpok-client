// Package devicelink : la boucle d'attente de « Relier mon compte » (RFC 8628), sans interface.
//
// Start (api) donne un device_code et un user_code ; Wait interroge le serveur jusqu'à une réponse
// finale ou l'expiration. Logique pure : l'horloge, l'attente et le journal sont injectables, ce
// qui permet de la tester contre un serveur httptest sans attendre en vrai.
package devicelink

import (
	"context"
	"errors"
	"net/url"
	"time"

	"github.com/JulienGadanho/leakpok-client/internal/api"
	"github.com/JulienGadanho/leakpok-client/internal/config"
)

// Poller : ce dont la boucle a besoin (api.Client le fournit).
type Poller interface {
	PollDeviceLink(ctx context.Context, deviceCode string) api.DevicePoll
}

// Outcome : issue d'une tentative.
type Outcome int

const (
	Linked    Outcome = iota // Token rempli
	Denied                   // refusé sur le site
	Expired                  // délai écoulé, ou code inconnu / déjà utilisé
	Cancelled                // contexte annulé (bouton Annuler, fermeture)
	Failed                   // réponse inattendue du serveur
)

// Result : ce que la tentative a donné. Le token n'est présent que pour Linked.
type Result struct {
	Outcome      Outcome
	Token        string
	AccountLabel string
	Format       string
	Err          error
}

// Progress : ce que l'interface peut afficher pendant l'attente.
type Progress int

const (
	Waiting        Progress = iota // en attente de l'utilisateur
	ConnectionLost                 // réseau ou serveur en panne, nouvel essai avec un délai croissant
	RateLimited                    // le serveur demande d'attendre
)

// Options : dépendances injectables. Les valeurs nulles donnent le comportement réel.
type Options struct {
	Now   func() time.Time
	Sleep func(ctx context.Context, d time.Duration) error
	// Logf : journal de diagnostic. Ne reçoit jamais le device_code ni le token.
	Logf       func(format string, args ...any)
	OnProgress func(p Progress, wait time.Duration)
}

// Délais de reprise sur erreur réseau ou 5xx : 3 s, 6 s, 12 s… plafonnés à 30 s.
const (
	backoffStart = 3 * time.Second
	backoffMax   = 30 * time.Second
	// rateLimitWait : 429 sans Retry-After.
	rateLimitWait = 10 * time.Second
)

func sleepCtx(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// Wait interroge le serveur pour la tentative s jusqu'à une issue. Échéance ferme : expires_in
// après l'appel ; elle passée, la tentative est expirée sans token. Annuler ctx arrête tout de
// suite.
func Wait(ctx context.Context, p Poller, s *api.DeviceStart, o Options) Result {
	now := o.Now
	if now == nil {
		now = time.Now
	}
	sleep := o.Sleep
	if sleep == nil {
		sleep = sleepCtx
	}
	logf := o.Logf
	if logf == nil {
		logf = func(string, ...any) {}
	}
	progress := o.OnProgress
	if progress == nil {
		progress = func(Progress, time.Duration) {}
	}

	deadline := now().Add(time.Duration(s.ExpiresIn) * time.Second)
	interval := time.Duration(s.Interval) * time.Second
	if interval <= 0 {
		interval = 3 * time.Second
	}
	var backoff time.Duration
	wait := interval
	for {
		// Jamais au-delà de l'échéance : on attend jusqu'à elle, puis c'est fini.
		if left := deadline.Sub(now()); wait >= left {
			if err := sleep(ctx, left); err != nil {
				return Result{Outcome: Cancelled, Err: err}
			}
			logf("device link: expired (local deadline)")
			return Result{Outcome: Expired}
		}
		if err := sleep(ctx, wait); err != nil {
			return Result{Outcome: Cancelled, Err: err}
		}
		r := p.PollDeviceLink(ctx, s.DeviceCode)
		if ctx.Err() != nil {
			return Result{Outcome: Cancelled, Err: ctx.Err()}
		}
		switch r.Status {
		case api.PollSuccess:
			logf("device link: linked")
			return Result{Outcome: Linked, Token: r.Token, AccountLabel: r.AccountLabel, Format: r.Format}
		case api.PollDenied:
			logf("device link: denied")
			return Result{Outcome: Denied}
		case api.PollExpired, api.PollInvalidGrant:
			logf("device link: expired or invalid")
			return Result{Outcome: Expired}
		case api.PollFailed:
			logf("device link: failed: %v", r.Err)
			if r.Err == nil {
				r.Err = errors.New("unexpected server response")
			}
			return Result{Outcome: Failed, Err: r.Err}
		case api.PollPending:
			if r.Interval > 0 {
				interval = time.Duration(r.Interval) * time.Second
			}
			backoff, wait = 0, interval
			progress(Waiting, 0)
		case api.PollSlowDown:
			// Le serveur renvoie l'intervalle déjà augmenté ; sans valeur, +5 s (RFC 8628 §3.5).
			if next := time.Duration(r.Interval) * time.Second; next > interval {
				interval = next
			} else {
				interval += 5 * time.Second
			}
			logf("device link: slow down, interval %s", interval)
			backoff, wait = 0, interval
		case api.PollRateLimited:
			wait = r.RetryAfter
			if wait <= 0 {
				wait = rateLimitWait
			}
			logf("device link: rate limited, waiting %s", wait)
			progress(RateLimited, wait)
		default: // api.PollTransient
			if backoff == 0 {
				backoff = backoffStart
			} else if backoff *= 2; backoff > backoffMax {
				backoff = backoffMax
			}
			wait = backoff
			if r.RetryAfter > wait {
				wait = r.RetryAfter
			}
			logf("device link: connection problem (%v), retrying in %s", r.Err, wait)
			progress(ConnectionLost, wait)
		}
	}
}

// BrowserURL : l'adresse ouverte dans le navigateur, CONSTRUITE à partir de l'URL du serveur
// configurée (vérifiée) et du code court (vérifié). La verification_uri_complete renvoyée par le
// serveur n'est jamais ouverte telle quelle.
func BrowserURL(baseURL, userCode string) (string, error) {
	base, ok := config.ValidBaseURL(baseURL)
	if !ok {
		return "", errors.New("invalid server URL")
	}
	if !api.UserCodePattern.MatchString(userCode) {
		return "", errors.New("invalid code")
	}
	return base + "/link?code=" + url.QueryEscape(userCode), nil
}
