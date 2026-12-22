package starred

import (
	"context"
	"testing"
	"time"

	"github.com/JulienGadanho/leakpok-client/internal/api"
	"github.com/JulienGadanho/leakpok-client/internal/live"
)

type finalsRig struct {
	*rig
	found []live.Hand
	from  time.Time
}

func newFinalsRig(t *testing.T) *finalsRig {
	f := &finalsRig{rig: newRig(t)}
	f.finals = true
	f.rig.sync.hooks.Finals = func(_ context.Context, from, _ time.Time, rooms []string, _ time.Time) ([]live.Hand, bool) {
		f.from = from
		return f.found, len(rooms) > 0
	}
	return f
}

func TestFinalsAreSentOnce(t *testing.T) {
	f := newFinalsRig(t)
	f.found = []live.Hand{hand("1-1-1"), hand("2-1-1")}
	f.store.Star(hand("1-1-1")) // une main peut être les deux
	f.step(t)
	f.step(t)
	if f.puts != 2 { // l'étoile, puis les deux mains
		t.Fatalf("%d sends", f.puts)
	}
	got := f.hands["winamax:2-1-1"]
	if got["source"] != "final_table" || got["raw_text"] != hand("2-1-1").Raw {
		t.Fatalf("sent %v", got)
	}
	if _, ok := got["players_left"]; ok {
		t.Fatal("the server counts the players itself")
	}
	if len(f.store.All()) != 1 {
		t.Fatal("a final table is not a star")
	}
	for _, e := range f.store.data.Finals {
		if e.Raw != "" || e.Pending {
			t.Fatalf("text kept after sending: %+v", e)
		}
	}
	if d := time.Since(f.from); d < live.Window-time.Minute || d > live.Window+time.Minute {
		t.Fatalf("first search goes back %v", d)
	}
}

func TestFinalsNeedTheRight(t *testing.T) {
	f := newFinalsRig(t)
	f.finals = false
	f.found = []live.Hand{hand("1-1-1")}
	f.step(t)
	if f.puts != 0 || !f.from.IsZero() {
		t.Fatal("searched or sent without the right to")
	}
}

func TestFinalsRefused(t *testing.T) {
	f := newFinalsRig(t)
	f.found = []live.Hand{hand("1-1-1"), hand("2-1-1")}
	f.fail = map[string]string{"winamax:1-1-1": "removed", "winamax:2-1-1": "final_tables_not_allowed"}
	f.step(t)
	f.step(t)
	if f.puts != 1 {
		t.Fatalf("%d sends", f.puts)
	}
	if b := f.store.nextFinals(20, time.Now().Add(2*time.Hour)); len(b) != 1 || b[0].UID != "winamax:2-1-1" {
		t.Fatalf("a removed hand must not come back: %+v", b)
	}
}

// Plafond de tables finales atteint : les étoiles partent toujours.
func TestFinalsLimitDoesNotHoldStars(t *testing.T) {
	f := newFinalsRig(t)
	f.found = []live.Hand{hand("1-1-1")}
	f.status = 429
	wait, forced := f.rig.sync.next(nil)
	if err := f.rig.sync.step(context.Background(), time.Now()); err == nil {
		t.Log("pull not limited")
	}
	f.status, f.limitFinals = 0, true
	f.rig.sync.pullAt = time.Now()
	if err := f.rig.sync.step(context.Background(), time.Now()); err != nil {
		t.Fatal(err)
	}
	if forced || wait != idleEvery {
		t.Fatal(wait, forced)
	}
	f.store.Star(hand("2-1-1"))
	f.step(t)
	if f.hands["winamax:2-1-1"] == nil || f.hands["winamax:1-1-1"] != nil {
		t.Fatalf("%v", f.hands)
	}
}

func TestFinalsTurnedOff(t *testing.T) {
	f := newFinalsRig(t)
	f.step(t)
	f.store.addFinals([]live.Hand{hand("1-1-1")}, time.Now())
	if err := f.store.SetFinals(false, time.Now()); err != nil {
		t.Fatal(err)
	}
	f.found = []live.Hand{hand("2-1-1")}
	f.step(t)
	if f.puts != 0 || f.store.FinalsOn() {
		t.Fatal("sent after being turned off")
	}
	back := time.Now()
	f.store.SetFinals(true, back)
	f.found = nil
	f.step(t)
	if !f.from.Equal(back) || f.puts != 0 {
		t.Fatalf("what was played while off must stay here: from %v", f.from)
	}
}

func TestFinalFromSiteIsNotAStar(t *testing.T) {
	f := newFinalsRig(t)
	f.store.Star(hand("1-1-1"))
	f.step(t)
	no := false
	_, err := f.store.merge(&api.StarredPage{NextSince: "2030-01-01T00:00:00Z", Hands: []api.StarredState{
		{UID: "winamax:1-1-1", Starred: &no}, {UID: "winamax:9-1-1", Starred: &no}}}, true)
	if err != nil || len(f.store.All()) != 0 {
		t.Fatalf("%v, %v", err, f.store.All())
	}
}
