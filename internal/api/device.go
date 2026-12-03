package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/JulienGadanho/leakpok-client/internal/version"
)

// « Relier mon compte » : OAuth 2.0 Device Authorization Grant (RFC 8628), sans secret client (le
// client est open source). POST /api/device/start, puis POST /api/device/poll jusqu'à ce que
// l'utilisateur, connecté sur le site, autorise ou refuse. Ni cookie ni en-tête Authorization.
//
// Le device_code est le secret de cette tentative : gardé en mémoire, jamais journalisé, jamais
// écrit sur le disque, jamais affiché. Aucune erreur produite ici ne le contient.

// UserCodePattern : le code court affiché, 8 lettres sans voyelles, « XXXX-XXXX ».
var UserCodePattern = regexp.MustCompile(`^[BCDFGHJKLMNPQRSTVWXZ]{4}-[BCDFGHJKLMNPQRSTVWXZ]{4}$`)

// DeviceStart : réponse de /api/device/start.
type DeviceStart struct {
	DeviceCode              string `json:"device_code"`
	UserCode                string `json:"user_code"`
	VerificationURI         string `json:"verification_uri"`
	VerificationURIComplete string `json:"verification_uri_complete"`
	ExpiresIn               int    `json:"expires_in"`
	Interval                int    `json:"interval"`
}

// StartErrorKind : pourquoi /start a échoué.
type StartErrorKind int

const (
	StartUnreachable StartErrorKind = iota // réseau, 5xx, réponse illisible
	StartRateLimited                       // 429 : trop de tentatives depuis ce réseau
	StartUnavailable                       // 503 temporarily_unavailable
	StartInvalid                           // 400 invalid_request ou autre refus
)

// StartError : échec de /api/device/start. RetryAfter vient de l'en-tête Retry-After ou du corps.
type StartError struct {
	Kind       StartErrorKind
	RetryAfter time.Duration
	Err        error
}

func (e *StartError) Error() string {
	switch e.Kind {
	case StartRateLimited:
		return "device link: rate limited"
	case StartUnavailable:
		return "device link: temporarily unavailable"
	case StartInvalid:
		return "device link: request refused"
	}
	return fmt.Sprintf("device link: server unreachable: %v", e.Err)
}

func (e *StartError) Unwrap() error { return e.Err }

// PollStatus : réponse de /api/device/poll, ramenée à ce que le client doit faire.
type PollStatus int

const (
	PollPending      PollStatus = iota // authorization_pending : continuer au rythme Interval
	PollSlowDown                       // slow_down : ralentir (Interval)
	PollDenied                         // access_denied : l'utilisateur a refusé sur le site
	PollExpired                        // expired_token : délai écoulé (ou compte changé)
	PollInvalidGrant                   // invalid_grant : code inconnu ou déjà utilisé
	PollSuccess                        // 200 : Token
	PollRateLimited                    // 429 : attendre RetryAfter
	PollTransient                      // réseau, 5xx : réessayer avec un délai croissant
	PollFailed                         // réponse inattendue (endpoint absent…) : arrêter
)

// DevicePoll : résultat d'un appel à /api/device/poll.
type DevicePoll struct {
	Status       PollStatus
	Interval     int           // secondes, si le serveur l'a donné (pending, slow_down)
	RetryAfter   time.Duration // 429, 503
	Token        string        // PollSuccess uniquement
	AccountLabel string        // e-mail masqué, pour l'affichage
	Format       string        // mtt | spin | cash | ""
	Err          error         // PollTransient, PollFailed
}

// deviceHTTP : délai court, ces appels sont interactifs.
var deviceHTTP = &http.Client{Timeout: 20 * time.Second}

type deviceErrorBody struct {
	Error      string `json:"error"`
	Interval   int    `json:"interval"`
	RetryAfter int    `json:"retry_after"`
}

func (c *Client) devicePost(ctx context.Context, path string, in any) (int, http.Header, []byte, error) {
	body, err := json.Marshal(in)
	if err != nil {
		return 0, nil, nil, err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", c.baseURL+path, bytes.NewReader(body))
	if err != nil {
		return 0, nil, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "leakpok-import/"+version.Version)
	resp, err := deviceHTTP.Do(req)
	if err != nil {
		return 0, nil, nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	return resp.StatusCode, resp.Header, b, err
}

// retryAfter : l'en-tête Retry-After (secondes), sinon retry_after du corps, sinon def.
func retryAfter(h http.Header, body deviceErrorBody, def time.Duration) time.Duration {
	if s, err := strconv.Atoi(strings.TrimSpace(h.Get("Retry-After"))); err == nil && s > 0 {
		return time.Duration(s) * time.Second
	}
	if body.RetryAfter > 0 {
		return time.Duration(body.RetryAfter) * time.Second
	}
	return def
}

// StartDeviceLink ouvre une tentative de liaison. name : nom de l'ordinateur, montré sur le site.
func (c *Client) StartDeviceLink(ctx context.Context, name, clientVersion string) (*DeviceStart, error) {
	status, h, b, err := c.devicePost(ctx, "/api/device/start", map[string]string{
		"device_name":    truncate(name, 64),
		"client_version": truncate(clientVersion, 32),
	})
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, &StartError{Kind: StartUnreachable, Err: err}
	}
	var eb deviceErrorBody
	_ = json.Unmarshal(b, &eb) // 429 du proxy : corps non JSON, sans importance
	switch {
	case status == http.StatusOK:
	case status == http.StatusTooManyRequests:
		return nil, &StartError{Kind: StartRateLimited, RetryAfter: retryAfter(h, eb, time.Hour)}
	case status == http.StatusServiceUnavailable:
		return nil, &StartError{Kind: StartUnavailable, RetryAfter: retryAfter(h, eb, time.Minute)}
	case status >= 500:
		return nil, &StartError{Kind: StartUnreachable, Err: fmt.Errorf("HTTP %d", status)}
	default:
		return nil, &StartError{Kind: StartInvalid, Err: fmt.Errorf("HTTP %d %s", status, eb.Error)}
	}
	var s DeviceStart
	if err := json.Unmarshal(b, &s); err != nil {
		return nil, &StartError{Kind: StartUnreachable, Err: errors.New("unreadable response")}
	}
	if s.DeviceCode == "" || !UserCodePattern.MatchString(s.UserCode) {
		return nil, &StartError{Kind: StartUnreachable, Err: errors.New("unexpected response")}
	}
	if s.ExpiresIn <= 0 {
		s.ExpiresIn = 600
	}
	if s.Interval <= 0 {
		s.Interval = 3
	}
	return &s, nil
}

// PollDeviceLink demande où en est la tentative. Un 400 est ici une réponse normale du protocole
// (RFC 8628 §3.5), pas une erreur à réessayer à l'aveugle.
func (c *Client) PollDeviceLink(ctx context.Context, deviceCode string) DevicePoll {
	status, h, b, err := c.devicePost(ctx, "/api/device/poll", map[string]string{"device_code": deviceCode})
	if err != nil {
		if ctx.Err() != nil {
			return DevicePoll{Status: PollFailed, Err: ctx.Err()}
		}
		return DevicePoll{Status: PollTransient, Err: err}
	}
	var eb deviceErrorBody
	_ = json.Unmarshal(b, &eb)
	switch {
	case status == http.StatusOK:
		var ok struct {
			Token        string `json:"token"`
			AccountLabel string `json:"account_label"`
			Format       string `json:"format"`
		}
		if json.Unmarshal(b, &ok) != nil || !strings.HasPrefix(ok.Token, "lfu_") || len(ok.Token) <= 8 {
			return DevicePoll{Status: PollFailed, Err: errors.New("unexpected token response")}
		}
		return DevicePoll{Status: PollSuccess, Token: ok.Token, AccountLabel: ok.AccountLabel, Format: ok.Format}
	case status == http.StatusBadRequest:
		switch eb.Error {
		case "authorization_pending":
			return DevicePoll{Status: PollPending, Interval: eb.Interval}
		case "slow_down":
			return DevicePoll{Status: PollSlowDown, Interval: eb.Interval}
		case "access_denied":
			return DevicePoll{Status: PollDenied}
		case "expired_token":
			return DevicePoll{Status: PollExpired}
		case "invalid_grant":
			return DevicePoll{Status: PollInvalidGrant}
		}
		return DevicePoll{Status: PollFailed, Err: fmt.Errorf("HTTP 400 %s", eb.Error)}
	case status == http.StatusTooManyRequests:
		return DevicePoll{Status: PollRateLimited, RetryAfter: retryAfter(h, eb, 10*time.Second)}
	case status == http.StatusServiceUnavailable:
		return DevicePoll{Status: PollTransient, RetryAfter: retryAfter(h, eb, 0), Err: errors.New("HTTP 503")}
	case status >= 500:
		return DevicePoll{Status: PollTransient, Err: fmt.Errorf("HTTP %d", status)}
	}
	return DevicePoll{Status: PollFailed, Err: fmt.Errorf("HTTP %d", status)}
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		r = r[:n]
	}
	return string(r)
}
