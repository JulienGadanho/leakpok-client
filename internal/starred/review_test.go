package starred

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/JulienGadanho/leakpok-client/internal/api"
)

// Étoile retirée puis remise dans la même seconde : le site garde la plus récente des deux actions.
func TestStarAgainIsLaterThanItsRemoval(t *testing.T) {
	r := newRig(t)
	h := hand("1-1-1")
	r.store.Star(h)
	r.step(t)
	r.store.Unstar(h.UID)
	removed := r.store.data.Entries[0].UpdatedAt
	r.step(t)
	r.store.Star(h)
	if again := r.store.All()[h.UID].UpdatedAt; !again.After(removed) {
		t.Fatalf("removed at %v, starred again at %v", removed, again)
	}
}

// Une étoile posée une fois l'appareil délié va au prochain compte relié.
func TestStarWhileUnlinkedGoesToTheNextAccount(t *testing.T) {
	r := newRig(t)
	r.step(t)
	remote, token := r.sync.hooks.Remote()
	now := ""
	r.sync.hooks.Remote = func() (Remote, string) { return remote, now }
	r.step(t)
	r.store.Star(hand("1-1-1"))
	if a := r.store.data.Entries[0].Account; a != "" {
		t.Fatalf("kept for the previous account %q", a)
	}
	now = token
	r.step(t)
	if r.hands["winamax:1-1-1"] == nil {
		t.Fatal("never sent")
	}
}

// Plafond d'étoiles atteint : pas d'erreur, donc le relevé et les retraits continuent.
func TestStarLimitHoldsOnlyStars(t *testing.T) {
	r := newRig(t)
	r.step(t)
	real, token := r.sync.hooks.Remote()
	l := &limited{Remote: real}
	r.sync.hooks.Remote = func() (Remote, string) { return l, token }
	r.store.Star(hand("1-1-1"))
	r.sync.pullAt = time.Time{}
	for range 3 {
		if err := r.sync.step(context.Background(), time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	if l.puts != 1 || l.lists != 1 {
		t.Fatalf("%d sends, %d reads", l.puts, l.lists)
	}
}

type limited struct {
	Remote
	puts, lists int
}

func (l *limited) PutStarred(context.Context, []api.StarredHand) ([]api.StarredResult, error) {
	l.puts++
	return nil, &api.RateLimitError{After: time.Hour}
}

func (l *limited) ListStarred(ctx context.Context, since string) (*api.StarredPage, error) {
	l.lists++
	return l.Remote.ListStarred(ctx, since)
}

// Fichier présent mais illisible (ici, un dossier) : il n'est jamais écrasé.
func TestUnreadableFileIsNotOverwritten(t *testing.T) {
	path := filepath.Join(t.TempDir(), "starred.json")
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	s, err := Open(path)
	if err == nil || s.Star(hand("1-1-1")) == nil {
		t.Fatal("must refuse to save")
	}
}
