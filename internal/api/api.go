package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/JulienGadanho/leakpok-client/internal/hh"
	"github.com/JulienGadanho/leakpok-client/internal/version"
)

// ErrUnauthorized : token invalide ou révoqué. FATAL — on arrête tout et on redemande le token.
// Réessayer ne peut pas aider et userait le token révoqué contre le rate limit.
var ErrUnauthorized = errors.New("upload token rejected (401)")

// ErrSubscriptionInactive : le token est valide mais l'abonnement du format auquel il appartient
// n'est pas actif (HTTP 403 subscription_inactive sur whoami, manifeste et upload). Réessayer ne
// sert à rien tant que l'abonnement n'est pas réactivé ; le token, lui, reste bon.
var ErrSubscriptionInactive = errors.New("the subscription linked to this token is not active (403)")

// PermanentError : rejet définitif d'un chunk (413 trop gros, 422 zip refusé, 400 malformé).
// On ne réessaie pas — on journalise et on passe au chunk suivant.
type PermanentError struct {
	status int
	msg    string
}

func (e *PermanentError) Error() string {
	return fmt.Sprintf("permanent rejection (HTTP %d): %s", e.status, e.msg)
}

// Status : code HTTP du rejet (0 : envoi annulé avant la requête).
func (e *PermanentError) Status() int { return e.status }

// RateLimitError : HTTP 429. Réessayer, mais pas avant After.
type RateLimitError struct{ After time.Duration }

func (e *RateLimitError) Error() string {
	return fmt.Sprintf("too many requests, retry in %s", e.After)
}

type Client struct {
	baseURL string
	token   string
	http    *http.Client
}

func NewClient(baseURL, token string) *Client {
	return &Client{
		baseURL: baseURL,
		token:   token,
		// Pas de timeout global : un chunk de 40 Mo sur une connexion lente prend du temps.
		// Les timeouts fins sont portés par le transport.
		http: &http.Client{Timeout: 15 * time.Minute},
	}
}

type manifestFile struct {
	Room      string `json:"room"`
	RelPath   string `json:"rel_path"`
	SizeBytes int64  `json:"size_bytes"`
	Sha1      string `json:"sha1"`
}

type ManifestPseudo struct {
	Room   string `json:"room"`
	Pseudo string `json:"pseudo"`
	Source string `json:"source"` // "path" | "parsed"
}

type manifestRequest struct {
	Files   []manifestFile   `json:"files"`
	Pseudos []ManifestPseudo `json:"pseudos"`
}

// ManifestResponse : réponse de POST /api/hh/manifest. Le serveur renvoie au plus une tranche de
// sha1 manquants (les plus récents d'abord) ; MissingTruncated dit qu'il en reste d'autres, à
// redemander après l'envoi de celle-ci. Un serveur plus ancien n'envoie pas ces deux champs.
type ManifestResponse struct {
	Missing          []string `json:"missing"`
	MissingTotal     int      `json:"missing_total"`
	MissingTruncated bool     `json:"missing_truncated"`
	UnknownPseudos   []struct {
		Room   string `json:"room"`
		Pseudo string `json:"pseudo"`
	} `json:"unknown_pseudos"`
	// SyncMode : « starred_only » quand le serveur refuse l'historique (droits changés entre whoami
	// et le manifeste). Absent sinon.
	SyncMode SyncMode `json:"sync_mode"`
}

// UploadResponse : réponse de POST /api/hh/upload.
type UploadResponse struct {
	Received int `json:"received"`
	Ignored  []struct {
		Name   string `json:"name"`
		Reason string `json:"reason"`
	} `json:"ignored"`
}

// WhoAmI : à qui appartient le token (GET /api/hh/whoami). Jamais le token ni d'id interne.
// email et account_label sont masqués par le serveur (« j***@gmail.com »).
type WhoAmI struct {
	Label        string `json:"label"`
	GameType     string `json:"game_type"`
	Email        string `json:"email"`
	AccountLabel string `json:"account_label"`
	Status       string `json:"status"`
	// Droits du compte (cf. access.go) ; nil : serveur qui ne les renvoie pas.
	Sync    *Sync    `json:"sync"`
	Starred *Starred `json:"starred"`
	Run     *RunInfo `json:"run"`
}

// Describe : « j***@gmail.com · MTT », pour dire à l'utilisateur à quel compte l'app est reliée.
func (w *WhoAmI) Describe() string {
	if w == nil {
		return ""
	}
	return AccountText(firstNonEmpty(w.AccountLabel, w.Email, w.Label), w.GameType)
}

// AccountText : « compte · FORMAT », l'un ou l'autre pouvant manquer.
func AccountText(account, format string) string {
	parts := []string{}
	if account != "" {
		parts = append(parts, account)
	}
	if format != "" {
		parts = append(parts, strings.ToUpper(format))
	}
	return strings.Join(parts, " · ")
}

func firstNonEmpty(v ...string) string {
	for _, s := range v {
		if s != "" {
			return s
		}
	}
	return ""
}

// CheckToken valide le token AUPRÈS DU SERVEUR et dit à quel compte il appartient
// (GET /api/hh/whoami). Retourne ErrUnauthorized si le token est refusé,
// ErrSubscriptionInactive si l'abonnement du format est inactif, une autre erreur si le serveur
// est injoignable. Repli sur un manifeste vide si le serveur ne connaît pas whoami (404 : serveur
// plus ancien) — le manifeste vide n'annonce aucun fichier et ne crée aucun pseudo ; l'identité
// est alors nil.
//
// Une seule tentative et un timeout court : c'est un contrôle interactif juste après le collage,
// pas un transfert — mieux vaut rendre la main vite que d'enchaîner cinq backoffs.
func (c *Client) CheckToken() (*WhoAmI, error) {
	prev := c.http.Timeout
	c.http.Timeout = 20 * time.Second
	defer func() { c.http.Timeout = prev }()

	req, err := http.NewRequest("GET", c.baseURL+"/api/hh/whoami", nil)
	if err != nil {
		return nil, err
	}
	var who WhoAmI
	err = c.do(req, &who)
	var perm *PermanentError
	if err == nil {
		return &who, nil
	}
	if !errors.As(err, &perm) || perm.status != http.StatusNotFound {
		return nil, err
	}

	body, err := json.Marshal(manifestRequest{Files: []manifestFile{}, Pseudos: []ManifestPseudo{}})
	if err != nil {
		return nil, err
	}
	req, err = http.NewRequest("POST", c.baseURL+"/api/hh/manifest", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	var out ManifestResponse
	return nil, c.do(req, &out)
}

// Manifest annonce ce que le client détient ; le serveur répond ce qui lui manque.
// TOUJOURS appeler avant d'uploader : un fichier non annoncé est ignoré à l'extraction.
func (c *Client) Manifest(files []hh.ScannedFile, pseudos []ManifestPseudo) (*ManifestResponse, error) {
	req := manifestRequest{Files: make([]manifestFile, 0, len(files)), Pseudos: pseudos}
	for _, f := range files {
		req.Files = append(req.Files, manifestFile{
			Room: f.Room, RelPath: f.RelPath, SizeBytes: f.Size, Sha1: f.Sha1,
		})
	}
	if req.Pseudos == nil {
		req.Pseudos = []ManifestPseudo{}
	}
	body, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}

	var out ManifestResponse
	err = c.retry("manifest", func() error {
		r, err := http.NewRequest("POST", c.baseURL+"/api/hh/manifest", bytes.NewReader(body))
		if err != nil {
			return err
		}
		r.Header.Set("Content-Type", "application/json")
		return c.do(r, &out)
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// Upload envoie UN chunk zip (multipart, champ `zip`).
func (c *Client) Upload(ctx context.Context, zipPath string) (*UploadResponse, error) {
	var out UploadResponse
	err := c.retry("upload", func() error {
		if err := ctx.Err(); err != nil {
			return &PermanentError{status: 0, msg: "cancelled"} // ne pas rejouer un envoi annulé
		}
		f, err := os.Open(zipPath)
		if err != nil {
			return err
		}
		defer f.Close()

		// Le corps est construit en mémoire : un chunk est borné à ~40 Mo, c'est tenable et ça
		// évite un pipe dont on ne saurait pas rejouer le contenu au retry.
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		part, err := mw.CreateFormFile("zip", "chunk.zip")
		if err != nil {
			return err
		}
		if _, err := io.Copy(part, f); err != nil {
			return err
		}
		if err := mw.Close(); err != nil {
			return err
		}

		r, err := http.NewRequestWithContext(ctx, "POST", c.baseURL+"/api/hh/upload", bytes.NewReader(buf.Bytes()))
		if err != nil {
			return err
		}
		r.Header.Set("Content-Type", mw.FormDataContentType())
		return c.do(r, &out)
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

const maxResponse = 16 << 20

func (c *Client) do(r *http.Request, out any) error {
	r.Header.Set("Authorization", "Bearer "+c.token)
	r.Header.Set("User-Agent", "leakpok-import/"+version.Version)

	resp, err := c.http.Do(r)
	if err != nil {
		return err // erreur réseau → retryable
	}
	defer resp.Body.Close()
	// 16 Mio : une tranche de 15 000 sha1 manquants fait environ 650 Ko ; à 1 Mio la réponse du
	// manifeste pouvait être coupée.
	body, _ := io.ReadAll(io.LimitReader(resp.Body, maxResponse))

	switch {
	case resp.StatusCode == http.StatusUnauthorized:
		return ErrUnauthorized
	case resp.StatusCode == http.StatusForbidden && serverMessage(body) == "subscription_inactive":
		return ErrSubscriptionInactive
	case resp.StatusCode == http.StatusRequestEntityTooLarge,
		resp.StatusCode == http.StatusUnprocessableEntity,
		resp.StatusCode == http.StatusBadRequest:
		return &PermanentError{status: resp.StatusCode, msg: serverMessage(body)}
	case resp.StatusCode == http.StatusTooManyRequests:
		return &RateLimitError{After: rateLimitDelay(resp.Header.Get("Retry-After"))}
	case resp.StatusCode >= 500:
		return fmt.Errorf("server error (HTTP %d)", resp.StatusCode) // retryable
	case resp.StatusCode != http.StatusOK:
		return &PermanentError{status: resp.StatusCode, msg: serverMessage(body)}
	}
	return json.Unmarshal(body, out)
}

func serverMessage(body []byte) string {
	var e struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(body, &e) == nil && e.Error != "" {
		return e.Error
	}
	if len(body) > 200 {
		body = body[:200]
	}
	return string(body)
}

// retry : backoff exponentiel sur les erreurs réseau et 5xx uniquement.
// 401 et les rejets définitifs remontent immédiatement, sans réessai.
func (c *Client) retry(label string, fn func() error) error {
	delay := time.Second
	const attempts = 5

	var err error
	for i := 1; i <= attempts; i++ {
		err = fn()
		if err == nil {
			return nil
		}
		if errors.Is(err, ErrUnauthorized) || errors.Is(err, ErrSubscriptionInactive) {
			return err
		}
		var perm *PermanentError
		var limited *RateLimitError
		if errors.As(err, &perm) || errors.As(err, &limited) {
			return err
		}
		if i < attempts {
			fmt.Printf("  %s: failed (%v) — retrying in %s [%d/%d]\n", label, err, delay, i, attempts)
			time.Sleep(delay)
			delay *= 2
		}
	}
	return fmt.Errorf("%s: gave up after %d attempts: %w", label, attempts, err)
}
