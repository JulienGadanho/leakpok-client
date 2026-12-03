package upload

import (
	"os"
	"testing"
	"time"

	"github.com/JulienGadanho/leakpok-client/internal/config"
	"github.com/JulienGadanho/leakpok-client/internal/hh"
)

// TestRealFoldersTiming : mesure sur les vrais dossiers de ce poste (LEAKPOK_BENCH=1), en lecture
// seule : vérification complète contre envoi incrémental.
func TestRealFoldersTiming(t *testing.T) {
	if os.Getenv("LEAKPOK_BENCH") != "1" {
		t.Skip("LEAKPOK_BENCH not set")
	}
	folders := hh.Detect()
	now := time.Now()
	for _, c := range []struct {
		name string
		plan hh.ScanPlan
	}{
		{"full (cold cache)", hh.ScanPlan{Full: func(config.Folder) bool { return true }, Now: now}},
		{"incremental, last send 10 min ago", hh.ScanPlan{Full: func(config.Folder) bool { return false }, Since: now.Add(-10*time.Minute - hh.WatermarkMargin), Now: now}},
		{"incremental, last send 1 day ago", hh.ScanPlan{Full: func(config.Folder) bool { return false }, Since: now.Add(-24 * time.Hour), Now: now}},
	} {
		start := time.Now()
		files, err := hh.Scan(t.Context(), folders, c.plan, nil)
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
