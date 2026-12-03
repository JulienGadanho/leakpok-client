package main

import (
	"os"
	"testing"
	"time"
)

// TestRealFoldersTiming : mesure sur les vrais dossiers de ce poste (LEAKPOK_BENCH=1), en lecture
// seule : vérification complète contre envoi incrémental.
func TestRealFoldersTiming(t *testing.T) {
	if os.Getenv("LEAKPOK_BENCH") != "1" {
		t.Skip("LEAKPOK_BENCH not set")
	}
	folders := detectFolders()
	now := time.Now()
	for _, c := range []struct {
		name string
		plan scanPlan
	}{
		{"full (cold cache)", scanPlan{full: func(Folder) bool { return true }, now: now}},
		{"incremental, last send 10 min ago", scanPlan{full: func(Folder) bool { return false }, since: now.Add(-10*time.Minute - watermarkMargin), now: now}},
		{"incremental, last send 1 day ago", scanPlan{full: func(Folder) bool { return false }, since: now.Add(-24 * time.Hour), now: now}},
	} {
		start := time.Now()
		files, err := scanFolders(t.Context(), folders, c.plan, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("%-36s %5d files read in %v", c.name, len(files), time.Since(start).Round(time.Millisecond))
	}
	t.Logf("watcher check (hasActivity, 10 min): %v", func() time.Duration {
		s := time.Now()
		hasActivity(folders, now.Add(-10*time.Minute), now)
		return time.Since(s).Round(time.Millisecond)
	}())
}
