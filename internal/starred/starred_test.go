package starred

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/JulienGadanho/leakpok-client/internal/api"
	"github.com/JulienGadanho/leakpok-client/internal/live"
)

// site : un faux LeakPok qui suit le contrat d'API (whoami, starred, remove, GET).
type site struct {
	t        *testing.T
	account  string
	enabled  bool
	maxHands int
	status   int               // code HTTP forcé pour /api/run/starred*
	fail     map[string]string // uid → code d'erreur

	finals, limitFinals bool // tables finales : permises, plafond atteint

	hands map[string]map[string]any // uid → main reçue
	puts  int
	calls int
	feed  []map[string]any // réponse de GET
}

var uidRE = regexp.MustCompile(`HandId: #([\w-]+)`)

func (s *site) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	reply := func(v any) { json.NewEncoder(w).Encode(v) }
	if r.Header.Get("Authorization") != "Bearer lfu_test_token" {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if r.URL.Path == "/api/hh/whoami" {
		reply(map[string]any{"account_label": s.account, "game_type": "mtt",
			"sync": map[string]any{"mode": "starred_only", "reason": "run_only"},
			"starred": map[string]any{"enabled": s.enabled, "max_hands": s.maxHands,
				"final_tables": map[string]any{"enabled": s.finals, "rooms": []string{"winamax"}}},
			"run": map[string]any{"access": true}})
		return
	}
	s.calls++
	if s.status != 0 {
		w.Header().Set("Retry-After", "120")
		w.WriteHeader(s.status)
		return
	}
	var in struct{ Hands []map[string]any }
	body, _ := io.ReadAll(r.Body)
	if r.Method == "POST" {
		if err := json.Unmarshal(body, &in); err != nil {
			s.t.Error(err)
		}
	}
	results := []map[string]any{}
	switch r.Method + " " + r.URL.Path {
	case "POST /api/run/starred":
		s.puts++
		if len(in.Hands) > 0 && in.Hands[0]["source"] == "final_table" && s.limitFinals {
			w.Header().Set("Retry-After", "120")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		if len(in.Hands) > s.maxHands {
			w.WriteHeader(http.StatusRequestEntityTooLarge)
			return
		}
		for _, h := range in.Hands {
			for _, k := range []string{"client_ref", "room", "raw_text", "starred_at", "updated_at"} {
				if v, _ := h[k].(string); v == "" {
					s.t.Errorf("missing %s", k)
				}
			}
			if _, err := time.Parse("2006-01-02T15:04:05Z", h["updated_at"].(string)); err != nil {
				s.t.Error(err)
			}
			uid := "winamax:" + uidRE.FindStringSubmatch(h["raw_text"].(string))[1]
			if code := s.fail[uid]; code == "explode" {
				w.WriteHeader(http.StatusBadRequest)
				return
			} else if code != "" {
				results = append(results, map[string]any{"client_ref": h["client_ref"], "ok": false, "error": code,
					"retry": code == "temporary" || code == "limit_reached"})
				continue
			}
			s.hands[uid] = h
			results = append(results, map[string]any{"client_ref": h["client_ref"], "ok": true, "uid": uid, "status": "stored"})
		}
	case "POST /api/run/starred/remove":
		for _, h := range in.Hands {
			delete(s.hands, h["uid"].(string))
			results = append(results, map[string]any{"uid": h["uid"], "ok": true})
		}
	case "GET /api/run/starred":
		reply(map[string]any{"hands": s.feed, "next_since": "2026-12-21T21:03:00Z", "has_more": false})
		return
	default:
		s.t.Errorf("unexpected call %s %s", r.Method, r.URL.Path)
	}
	reply(map[string]any{"results": results})
}

type rig struct {
	*site
	store  *Store
	sync   *Syncer
	token  string
	access []error
}

func newRig(t *testing.T) *rig {
	t.Helper()
	r := &rig{site: &site{t: t, account: "j***@mail.com", enabled: true, maxHands: 20,
		hands: map[string]map[string]any{}, fail: map[string]string{}}, token: "lfu_test_token"}
	srv := httptest.NewServer(r.site)
	t.Cleanup(srv.Close)
	st, err := Open(filepath.Join(t.TempDir(), "starred.json"))
	if err != nil {
		t.Fatal(err)
	}
	r.store = st
	r.sync = NewSyncer(st, Hooks{
		Remote:  func() (Remote, string) { return api.NewClient(srv.URL, r.token), r.token },
		Access:  func(_ string, _ *api.WhoAmI, err error) { r.access = append(r.access, err) },
		Changed: func() {},
	})
	return r
}

func (r *rig) step(t *testing.T) {
	t.Helper()
	if err := r.sync.step(context.Background(), time.Now()); err != nil {
		t.Fatal(err)
	}
}

func hand(id string) live.Hand {
	return live.Hand{UID: "winamax:" + id, Room: "winamax",
		Raw: "Winamax Poker - Tournament \"T\" - HandId: #" + id + " - …\r\nSeat 1: Opponent (1000)\r\nSeat 2: Hero (900)"}
}

func ptr(n int) *int { return &n }

func TestStarIsSentAsIs(t *testing.T) {
	r := newRig(t)
	h := hand("1-1-1")
	r.store.Star(h)
	r.step(t)
	got := r.hands[h.UID]
	if got == nil || got["raw_text"] != h.Raw {
		t.Fatalf("sent %v", got)
	}
	if _, ok := got["players_left"]; ok {
		t.Fatal("players_left must be absent until the player fills it in")
	}
	if e := r.store.All()[h.UID]; e.Pending || e.Error != "" || e.Account != r.account {
		t.Fatalf("%+v", e)
	}
	ref := got["client_ref"]
	r.step(t)
	if r.puts != 1 {
		t.Fatalf("sent %d times", r.puts)
	}

	r.store.SetPlayers(h.UID, ptr(23), "")
	r.step(t)
	if got := r.hands[h.UID]; got["players_left"] != 23.0 || got["client_ref"] != ref {
		t.Fatalf("sent %v", got)
	}
	r.store.SetPlayers(h.UID, nil, "")
	r.step(t)
	if v, ok := r.hands[h.UID]["players_left"]; !ok || v != nil {
		t.Fatalf("clearing must send null, got %v (present %v)", v, ok)
	}
}

func TestUnstar(t *testing.T) {
	r := newRig(t)
	// Jamais envoyée : le serveur n'en entend pas parler.
	r.store.Star(hand("1-1-1"))
	r.store.Unstar("winamax:1-1-1")
	r.step(t)
	if r.puts != 0 || len(r.store.All()) != 0 {
		t.Fatal("an unsent star must vanish silently")
	}
	// Envoyée : retirée aussi du serveur.
	r.store.Star(hand("2-1-1"))
	r.step(t)
	r.store.Unstar("winamax:2-1-1")
	if len(r.store.All()) != 0 {
		t.Fatal("still shown")
	}
	r.step(t)
	if len(r.hands) != 0 || len(r.store.data.Entries) != 0 {
		t.Fatalf("server %v, local %v", r.hands, r.store.data.Entries)
	}
}

// Coupure réseau, redémarrage : l'étoile attend sur le disque et part ensuite, une seule fois.
func TestOfflineThenRestart(t *testing.T) {
	r := newRig(t)
	r.store.Star(hand("1-1-1"))
	r.status = 503
	if err := r.sync.step(context.Background(), time.Now()); err == nil {
		t.Fatal("error swallowed")
	}
	again, err := Open(r.store.path)
	if err != nil {
		t.Fatal(err)
	}
	if e, ok := again.All()["winamax:1-1-1"]; !ok || !e.Pending {
		t.Fatalf("lost on restart: %+v", e)
	}
	r.status, r.sync.store = 0, again
	r.step(t)
	if len(r.hands) != 1 || again.All()["winamax:1-1-1"].Pending {
		t.Fatal("not sent after coming back online")
	}
}

func TestServerErrors(t *testing.T) {
	r := newRig(t)
	r.fail = map[string]string{"winamax:1-1-1": "parse_error", "winamax:2-1-1": "temporary", "winamax:3-1-1": "removed",
		"winamax:5-1-1": "limit_reached"}
	for _, id := range []string{"1-1-1", "2-1-1", "3-1-1", "4-1-1", "5-1-1"} {
		r.store.Star(hand(id))
	}
	r.step(t)
	all := r.store.All()
	if e := all["winamax:1-1-1"]; e.Pending || e.Error != "parse_error" {
		t.Errorf("refused: %+v", e)
	}
	if e := all["winamax:2-1-1"]; !e.Pending || !e.RetryAt.After(time.Now()) {
		t.Errorf("temporary: %+v", e)
	}
	if e := all["winamax:5-1-1"]; !e.Pending || time.Until(e.RetryAt) < 50*time.Minute {
		t.Errorf("limit: %+v", e)
	}
	if _, ok := all["winamax:3-1-1"]; ok {
		t.Error("removed on the site but still starred here")
	}
	if all["winamax:4-1-1"].Pending {
		t.Error("one failure must not block the others")
	}
}

// Une main que le serveur ne digère pas (400) ne bloque pas les autres.
func TestBadHandIsIsolated(t *testing.T) {
	r := newRig(t)
	r.fail = map[string]string{"winamax:3-1-1": "explode"}
	for _, id := range []string{"1-1-1", "2-1-1", "3-1-1", "4-1-1", "5-1-1"} {
		r.store.Star(hand(id))
	}
	r.step(t)
	if len(r.hands) != 4 || r.store.All()["winamax:3-1-1"].Error != "rejected" {
		t.Fatalf("stored %d, %+v", len(r.hands), r.store.All()["winamax:3-1-1"])
	}
}

func TestBatches(t *testing.T) {
	r := newRig(t)
	r.maxHands = 2
	for _, id := range []string{"1-1-1", "2-1-1", "3-1-1", "4-1-1", "5-1-1"} {
		r.store.Star(hand(id))
	}
	r.step(t)
	if len(r.hands) != 5 || r.puts != 3 {
		t.Fatalf("stored %d in %d calls", len(r.hands), r.puts)
	}
}

func TestRateLimit(t *testing.T) {
	r := newRig(t)
	r.store.Star(hand("1-1-1"))
	r.status = 429
	wait, forced := r.sync.next(r.sync.step(context.Background(), time.Now()))
	if wait != 2*time.Minute || !forced {
		t.Fatalf("wait %v, forced %v", wait, forced)
	}
}

// Appareil délié : prévenu une fois, puis silence. L'étoile est gardée.
func TestUnauthorized(t *testing.T) {
	r := newRig(t)
	r.token = "lfu_revoked_token"
	r.store.Star(hand("1-1-1"))
	if err := r.sync.step(context.Background(), time.Now()); !errors.Is(err, api.ErrUnauthorized) {
		t.Fatal(err)
	}
	r.step(t)
	if len(r.access) != 1 || !errors.Is(r.access[0], api.ErrUnauthorized) || r.calls != 0 {
		t.Fatalf("access %v, calls %d", r.access, r.calls)
	}
	if len(r.store.All()) != 1 {
		t.Fatal("star lost")
	}
}

func TestNothingSentWithoutRight(t *testing.T) {
	r := newRig(t)
	r.enabled = false
	r.store.Star(hand("1-1-1"))
	r.step(t)
	if r.calls != 0 {
		t.Fatal("called the server without the right to")
	}
}

// Les étoiles d'un compte ne partent jamais sur un autre.
func TestAccountsDoNotMix(t *testing.T) {
	r := newRig(t)
	r.store.SetAccount("other@mail.com")
	r.store.Star(hand("1-1-1"))
	r.step(t)
	if len(r.hands) != 0 || len(r.store.All()) != 0 {
		t.Fatal("another account's star was sent or shown")
	}
	r.store.SetAccount("other@mail.com")
	if len(r.store.All()) != 1 {
		t.Fatal("lost for its own account")
	}
}

func TestChangesFromSite(t *testing.T) {
	r := newRig(t)
	r.store.Star(hand("1-1-1"))
	r.store.Star(hand("2-1-1"))
	r.feed = []map[string]any{
		{"uid": "winamax:1-1-1", "players_left": 9, "prizepool": "found", "run_status": nil, "updated_at": "2027-01-01T00:00:00Z"},
		{"uid": "winamax:2-1-1", "removed": true, "updated_at": "2027-01-01T00:00:00Z"},
		{"uid": "winamax:9-1-1", "players_left": nil, "updated_at": "2027-01-01T00:00:00Z"},
	}
	r.step(t)
	all := r.store.All()
	if e := all["winamax:1-1-1"]; e.PlayersLeft == nil || *e.PlayersLeft != 9 || e.PrizePool != "found" {
		t.Errorf("%+v", e)
	}
	if _, ok := all["winamax:2-1-1"]; ok {
		t.Error("removed on the site, still here")
	}
	if e, ok := all["winamax:9-1-1"]; !ok || e.Raw != "" {
		t.Error("star from another computer not shown")
	}
	if r.store.cursor() == "" {
		t.Error("cursor not kept")
	}
}

// Une saisie locale pas encore partie n'est pas écrasée par le relevé du site.
func TestLocalEditSurvivesPull(t *testing.T) {
	r := newRig(t)
	r.store.Star(hand("1-1-1"))
	r.step(t)
	r.store.SetPlayers("winamax:1-1-1", ptr(12), "")
	done, err := r.store.merge(&api.StarredPage{NextSince: "2030-01-01T00:00:00Z",
		Hands: []api.StarredState{{UID: "winamax:1-1-1", PlayersLeft: ptr(40)}}}, true)
	if e := r.store.All()["winamax:1-1-1"]; err != nil || done || *e.PlayersLeft != 12 || !e.Pending {
		t.Fatalf("done %v, %+v", done, e)
	}
}

func TestQuickClicksStayOrdered(t *testing.T) {
	r := newRig(t)
	h := hand("1-1-1")
	r.store.Star(h)
	r.step(t)
	last := r.store.All()[h.UID].UpdatedAt
	for range 3 {
		r.store.Unstar(h.UID)
		r.store.Star(h)
		now := r.store.All()[h.UID].UpdatedAt
		if !now.After(last) {
			t.Fatal("two actions share the same date")
		}
		last = now
	}
}

func TestUnreadableFileIsSetAside(t *testing.T) {
	p := filepath.Join(t.TempDir(), "starred.json")
	os.WriteFile(p, []byte("{broken"), 0o600)
	s, err := Open(p)
	if err == nil || s == nil || !strings.Contains(err.Error(), "starred.json") {
		t.Fatal(err)
	}
	if _, err := os.Stat(p + ".bad"); err != nil {
		t.Fatal("the unreadable file must be kept")
	}
	if err := s.Star(hand("1-1-1")); err != nil {
		t.Fatal(err)
	}
}
