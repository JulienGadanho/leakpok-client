package upload

import (
	"context"
	"errors"
	"testing"

	"github.com/JulienGadanho/leakpok-client/internal/api"
	"github.com/JulienGadanho/leakpok-client/internal/config"
	"github.com/JulienGadanho/leakpok-client/internal/testutil"
)

func modeSetup(t *testing.T, mode api.SyncMode) (*fakeServer, *config.Config, []config.Folder) {
	t.Helper()
	dir := t.TempDir()
	testutil.WriteHH(t, dir, "a.txt", "Winamax Poker - hand A")
	testutil.WriteHH(t, dir, "b.txt", "Winamax Poker - hand B")
	return &fakeServer{stored: map[string]bool{}, mode: mode}, &config.Config{Token: "lfu_test_token"},
		[]config.Folder{{Room: "winamax", Path: dir}}
}

// Sans droit explicite, rien ne part : ni les mains, ni même la liste des fichiers.
func TestNoHistoryWithoutRight(t *testing.T) {
	for mode, want := range map[api.SyncMode]error{
		api.SyncStarredOnly: ErrStarredOnly,
		"":                  ErrModeUnknown,
		"something_new":     ErrModeUnknown,
		api.SyncFirstImport: ErrImportNotConfirmed,
	} {
		f, cfg, folders := modeSetup(t, mode)
		_, err := runWith(context.Background(), f, cfg, folders, Progress{}, true)
		if !errors.Is(err, want) {
			t.Errorf("mode %q: err = %v, want %v", mode, err, want)
		}
		if f.manifests != 0 || len(f.stored) != 0 || cfg.LastSend != "" {
			t.Errorf("mode %q: something was sent or recorded", mode)
		}
	}
}

func TestFullModeSendsAndNeverCloses(t *testing.T) {
	f, cfg, folders := modeSetup(t, api.SyncFull)
	if _, err := runWith(context.Background(), f, cfg, folders, Progress{}, false); err != nil {
		t.Fatal(err)
	}
	if len(f.stored) != 2 || f.finished != 0 {
		t.Fatalf("stored %d, finished %d", len(f.stored), f.finished)
	}
}

// Import gratuit : tout part, l'import se ferme, puis plus rien.
func TestFirstImportThenStarredOnly(t *testing.T) {
	f, cfg, folders := modeSetup(t, api.SyncFirstImport)
	cfg.ImportConfirmed = true
	res, err := runWith(context.Background(), f, cfg, folders, Progress{}, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.stored) != 2 || f.finished != 1 || !res.ImportDone || cfg.SyncMode != string(api.SyncStarredOnly) {
		t.Fatalf("stored %d, finished %d, res %+v, mode %q", len(f.stored), f.finished, res, cfg.SyncMode)
	}
	testutil.WriteHH(t, folders[0].Path, "c.txt", "Winamax Poker - hand C")
	if _, err := runWith(context.Background(), f, cfg, folders, Progress{}, true); !errors.Is(err, ErrStarredOnly) {
		t.Fatalf("err = %v", err)
	}
	if len(f.stored) != 2 {
		t.Fatal("history sent after the one-time import")
	}
}

// Rien reçu : le serveur garde l'import ouvert, le logiciel aussi.
func TestFirstImportWithoutFilesStaysOpen(t *testing.T) {
	f, cfg, _ := modeSetup(t, api.SyncFirstImport)
	cfg.ImportConfirmed = true
	res, err := runWith(context.Background(), f, cfg, []config.Folder{{Path: t.TempDir()}}, Progress{}, true)
	if err != nil || res.ImportDone || cfg.SyncMode != string(api.SyncFirstImport) {
		t.Fatalf("err %v, res %+v, mode %q", err, res, cfg.SyncMode)
	}
}

// Droits retirés entre whoami et le manifeste : rien n'est marqué comme envoyé.
func TestManifestStarredOnly(t *testing.T) {
	f, cfg, folders := modeSetup(t, api.SyncFull)
	f.onlyStar = true
	_, err := runWith(context.Background(), f, cfg, folders, Progress{}, true)
	if !errors.Is(err, ErrStarredOnly) || cfg.LastSend != "" || len(f.stored) != 0 {
		t.Fatalf("err %v, LastSend %q", err, cfg.LastSend)
	}
}

// Abonnement pris après une période « étoiles seules » : l'envoi suivant vérifie tout.
func TestUpgradeForcesFullCheck(t *testing.T) {
	cfg := &config.Config{SyncMode: string(api.SyncStarredOnly), LastSend: "2026-12-01T10:00:00Z",
		LastFullCheck: "2026-12-01T10:00:00Z", SentFolders: []string{"x"}}
	ApplyMode(cfg, "") // inconnu : rien ne change
	if cfg.LastSend == "" {
		t.Fatal("an unknown mode must not change anything")
	}
	ApplyMode(cfg, api.SyncFull)
	if cfg.LastSend != "" || cfg.LastFullCheck != "" || cfg.SentFolders != nil {
		t.Fatalf("%+v", cfg)
	}
}
