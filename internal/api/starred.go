package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"time"
)

// StarredHand : une main marquée d'une étoile, envoyée à POST /api/run/starred. RawText est le texte
// exact d'une seule main, pseudos compris.
type StarredHand struct {
	ClientRef string
	Room      string
	RawText   string
	StarredAt time.Time
	UpdatedAt time.Time
	// PlayersSet : le joueur a touché au nombre de joueurs restants. Sinon le champ n'est pas envoyé,
	// et le serveur garde ce qui a pu être saisi sur le site. PlayersLeft nil : valeur effacée.
	PlayersSet  bool
	PlayersLeft *int
	Final       bool // main de table finale envoyée d'elle-même, pas une étoile
}

func (h StarredHand) MarshalJSON() ([]byte, error) {
	m := map[string]any{
		"client_ref": h.ClientRef, "room": h.Room, "raw_text": h.RawText,
		"starred_at": utc(h.StarredAt), "updated_at": utc(h.UpdatedAt),
	}
	if h.PlayersSet {
		m["players_left"] = h.PlayersLeft
	}
	if h.Final {
		m["source"] = "final_table"
	}
	return json.Marshal(m)
}

func utc(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05Z") }

// StarredResult : réponse du serveur pour une main. Error et Retry ne valent que si OK est faux.
type StarredResult struct {
	ClientRef string `json:"client_ref"`
	OK        bool   `json:"ok"`
	UID       string `json:"uid"`
	Status    string `json:"status"`
	Error     string `json:"error"`
	Retry     bool   `json:"retry"`
}

// RemovedHand : étoile retirée.
type RemovedHand struct {
	UID       string
	RemovedAt time.Time
}

func (h RemovedHand) MarshalJSON() ([]byte, error) {
	return json.Marshal(map[string]string{"uid": h.UID, "removed_at": utc(h.RemovedAt)})
}

// StarredState : état d'une main étoilée côté serveur (GET /api/run/starred).
type StarredState struct {
	UID         string    `json:"uid"`
	ClientRef   string    `json:"client_ref"`
	Removed     bool      `json:"removed"`
	Starred     *bool     `json:"starred"` // faux : seulement une table finale ; nil : serveur plus ancien
	PlayersLeft *int      `json:"players_left"`
	PrizePool   string    `json:"prizepool"`
	RunStatus   string    `json:"run_status"` // null côté serveur : ""
	RunURL      string    `json:"run_url"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// StarredPage : une page de GET /api/run/starred.
type StarredPage struct {
	Hands     []StarredState `json:"hands"`
	NextSince string         `json:"next_since"`
	HasMore   bool           `json:"has_more"`
}

// Une seule tentative par appel : la file des favoris (internal/starred) garde ce qui n'est pas
// parti et choisit elle-même quand réessayer.

func (c *Client) PutStarred(ctx context.Context, hands []StarredHand) ([]StarredResult, error) {
	var out struct {
		Results []StarredResult `json:"results"`
	}
	err := c.postStarred(ctx, "/api/run/starred", map[string]any{"hands": hands}, &out)
	return out.Results, err
}

func (c *Client) RemoveStarred(ctx context.Context, hands []RemovedHand) ([]StarredResult, error) {
	var out struct {
		Results []StarredResult `json:"results"`
	}
	err := c.postStarred(ctx, "/api/run/starred/remove", map[string]any{"hands": hands}, &out)
	return out.Results, err
}

// ListStarred : ce qui a changé depuis since (« next_since » de la page précédente, "" au début).
func (c *Client) ListStarred(ctx context.Context, since string) (*StarredPage, error) {
	u := c.baseURL + "/api/run/starred"
	if since != "" {
		u += "?since=" + url.QueryEscape(since)
	}
	ctx, cancel := context.WithTimeout(ctx, starredTimeout)
	defer cancel()
	r, err := http.NewRequestWithContext(ctx, "GET", u, nil)
	if err != nil {
		return nil, err
	}
	var out StarredPage
	return &out, c.do(r, &out)
}

const starredTimeout = 30 * time.Second

func (c *Client) postStarred(ctx context.Context, path string, in, out any) error {
	body, err := json.Marshal(in)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, starredTimeout)
	defer cancel()
	r, err := http.NewRequestWithContext(ctx, "POST", c.baseURL+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	r.Header.Set("Content-Type", "application/json")
	return c.do(r, out)
}
