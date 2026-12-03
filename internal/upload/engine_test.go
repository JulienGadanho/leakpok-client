package upload

import (
	"testing"
	"time"

	"github.com/JulienGadanho/leakpok-client/internal/config"
)

func TestHasNewFolder(t *testing.T) {
	folders := []config.Folder{{Path: `C:\HH\Winamax`}, {Path: `C:\HH\Stars`}}
	if !hasNewFolder(folders, nil) {
		t.Fatal("aucun envoi réussi : tous les dossiers sont nouveaux")
	}
	if hasNewFolder(folders, []string{`c:\hh\winamax`, `C:\HH\Stars`}) {
		t.Fatal("dossiers déjà couverts (casse ignorée) : rien de nouveau")
	}
	if !hasNewFolder(folders, []string{`C:\HH\Winamax`}) {
		t.Fatal("Stars n'a jamais été envoyé : il doit déclencher un envoi")
	}
	if hasNewFolder(nil, []string{`C:\HH\Winamax`}) {
		t.Fatal("aucun dossier : rien à envoyer")
	}
}

func TestMarkSentUsesScanStart(t *testing.T) {
	cfg := &config.Config{}
	start := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	markSent(cfg, []config.Folder{{Path: "a"}, {Path: "b"}}, start, false)
	if cfg.LastSend != start.Format(time.RFC3339) {
		t.Fatalf("LastSend = %q, attendu le début du scan", cfg.LastSend)
	}
	if len(cfg.SentFolders) != 2 || cfg.SentFolders[0] != "a" || cfg.SentFolders[1] != "b" {
		t.Fatalf("SentFolders = %v", cfg.SentFolders)
	}
}
