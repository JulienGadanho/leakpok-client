package upload

import (
	"testing"
	"time"

	"github.com/JulienGadanho/leakpok-client/internal/config"
	"github.com/JulienGadanho/leakpok-client/internal/testutil"
)

func TestNeedsFullCheck(t *testing.T) {
	ts := time.Now().Format(time.RFC3339)
	for _, c := range []struct {
		name  string
		cfg   config.Config
		force bool
		want  bool
	}{
		{"never sent", config.Config{}, false, true},
		{"no full check yet (upgrade from 1.0.7)", config.Config{LastSend: ts}, false, true},
		{"incremental", config.Config{LastSend: ts, LastFullCheck: ts}, false, false},
		{"forced", config.Config{LastSend: ts, LastFullCheck: ts}, true, true},
	} {
		if got := needsFullCheck(&c.cfg, c.force); got != c.want {
			t.Errorf("%s: needsFullCheck = %v", c.name, got)
		}
	}
}

func TestMarkSentFull(t *testing.T) {
	cfg := &config.Config{}
	start := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	markSent(cfg, nil, start, false)
	if cfg.LastFullCheck != "" {
		t.Fatal("an incremental send must not count as a full check")
	}
	markSent(cfg, nil, start, true)
	if cfg.LastFullCheck != start.Format(time.RFC3339) {
		t.Fatalf("LastFullCheck = %q", cfg.LastFullCheck)
	}
}

func TestWatchDecision(t *testing.T) {
	root := t.TempDir()
	now := time.Now()
	p := testutil.WriteHH(t, root, "h.txt", "Winamax Poker - h\n")
	folders := []config.Folder{{Path: root}}
	hooks := func(last, full time.Time, sent []string) WatchHooks {
		return WatchHooks{
			Folders:       func() []config.Folder { return folders },
			LastSend:      func() time.Time { return last },
			LastFullCheck: func() time.Time { return full },
			SentFolders:   func() []string { return sent },
		}
	}
	sent := []string{root}
	check := func(name string, h WatchHooks, wantSend, wantFull bool) {
		t.Helper()
		if s, f := watchDecision(h, now); s != wantSend || f != wantFull {
			t.Errorf("%s: send=%v full=%v, want %v %v", name, s, f, wantSend, wantFull)
		}
	}
	check("never sent", hooks(time.Time{}, time.Time{}, nil), true, false)
	check("new folder", hooks(now, now, nil), true, false)
	check("activity since last send", hooks(now.Add(-time.Hour), now, sent), true, false)

	testutil.SetOld(t, p, now.Add(-10*time.Minute))
	check("playing (hand 10 min ago), full check due", hooks(now.Add(-time.Minute), now.AddDate(0, 0, -8), sent), false, false)
	check("nothing new, full check not due", hooks(now.Add(-time.Minute), now.AddDate(0, 0, -1), sent), false, false)

	testutil.SetOld(t, p, now.Add(-2*time.Hour))
	check("idle, full check due", hooks(now.Add(-time.Minute), now.AddDate(0, 0, -8), sent), true, true)
}
