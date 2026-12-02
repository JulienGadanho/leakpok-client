package main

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
	"time"
)

// ErrUnauthorized : token invalide ou révoqué. FATAL — on arrête tout et on redemande le token.
// Réessayer ne peut pas aider et userait le token révoqué contre le rate limit.
var ErrUnauthorized = errors.New("upload token rejected (401)")

// permanentError : rejet définitif d'un chunk (413 trop gros, 422 zip refusé, 400 malformé).
// On ne réessaie pas — on journalise et on passe au chunk suivant.
type permanentError struct {
	status int
	msg    string
}

func (e *permanentError) Error() string {
	return fmt.Sprintf("permanent rejection (HTTP %d): %s", e.status, e.msg)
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

type manifestPseudo struct {
	Room   string `json:"room"`
	Pseudo string `json:"pseudo"`
	Source string `json:"source"` // "path" | "parsed"
}

type manifestRequest struct {
	Files   []manifestFile   `json:"files"`
	Pseudos []manifestPseudo `json:"pseudos"`
}

type manifestResponse struct {
	Missing        []string `json:"missing"`
	UnknownPseudos []struct {
		Room   string `json:"room"`
		Pseudo string `json:"pseudo"`
	} `json:"unknown_pseudos"`
}

type uploadResponse struct {
	Received int `json:"received"`
	Ignored  []struct {
		Name   string `json:"name"`
		Reason string `json:"reason"`
	} `json:"ignored"`
}

// CheckToken valide le token AUPRÈS DU SERVEUR : manifeste vide, qui n'annonce aucun fichier et
// ne crée aucun pseudo — l'appel ne sert qu'à faire authentifier le Bearer. Retourne
// ErrUnauthorized si le token est refusé, une erreur réseau si le serveur est injoignable.
//
// Une seule tentative et un timeout court : c'est un contrôle interactif derrière un bouton,
// pas un transfert — mieux vaut rendre la main vite que d'enchaîner cinq backoffs.
func (c *Client) CheckToken() error {
	body, err := json.Marshal(manifestRequest{Files: []manifestFile{}, Pseudos: []manifestPseudo{}})
	if err != nil {
		return err
	}
	req, err := http.NewRequest("POST", c.baseURL+"/api/hh/manifest", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")

	prev := c.http.Timeout
	c.http.Timeout = 20 * time.Second
	defer func() { c.http.Timeout = prev }()

	var out manifestResponse
	return c.do(req, &out)
}

// Manifest annonce ce que le client détient ; le serveur répond ce qui lui manque.
// TOUJOURS appeler avant d'uploader : un fichier non annoncé est ignoré à l'extraction.
func (c *Client) Manifest(files []ScannedFile, pseudos []manifestPseudo) (*manifestResponse, error) {
	req := manifestRequest{Files: make([]manifestFile, 0, len(files)), Pseudos: pseudos}
	for _, f := range files {
		req.Files = append(req.Files, manifestFile{
			Room: f.Room, RelPath: f.RelPath, SizeBytes: f.Size, Sha1: f.Sha1,
		})
	}
	if req.Pseudos == nil {
		req.Pseudos = []manifestPseudo{}
	}
	body, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}

	var out manifestResponse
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
func (c *Client) Upload(ctx context.Context, zipPath string) (*uploadResponse, error) {
	var out uploadResponse
	err := c.retry("upload", func() error {
		if err := ctx.Err(); err != nil {
			return &permanentError{status: 0, msg: "cancelled"} // ne pas rejouer un envoi annulé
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

func (c *Client) do(r *http.Request, out any) error {
	r.Header.Set("Authorization", "Bearer "+c.token)
	r.Header.Set("User-Agent", "leakpok-import/"+version)

	resp, err := c.http.Do(r)
	if err != nil {
		return err // erreur réseau → retryable
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))

	switch {
	case resp.StatusCode == http.StatusUnauthorized:
		return ErrUnauthorized
	case resp.StatusCode == http.StatusRequestEntityTooLarge,
		resp.StatusCode == http.StatusUnprocessableEntity,
		resp.StatusCode == http.StatusBadRequest:
		return &permanentError{status: resp.StatusCode, msg: serverMessage(body)}
	case resp.StatusCode >= 500:
		return fmt.Errorf("server error (HTTP %d)", resp.StatusCode) // retryable
	case resp.StatusCode != http.StatusOK:
		return &permanentError{status: resp.StatusCode, msg: serverMessage(body)}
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
		if errors.Is(err, ErrUnauthorized) {
			return err
		}
		var perm *permanentError
		if errors.As(err, &perm) {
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
