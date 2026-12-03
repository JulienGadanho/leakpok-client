package main

import (
	"os"
	"path/filepath"
	"sort"
	"testing"
	"time"
)

func writeHH(t *testing.T, dir, name, content string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func names(files []ScannedFile) []string {
	var out []string
	for _, f := range files {
		out = append(out, filepath.Base(f.AbsPath))
	}
	sort.Strings(out)
	return out
}

func incrementalNames(t *testing.T, root string, since, now time.Time) []string {
	t.Helper()
	files, err := scanFolders(t.Context(), []Folder{{Path: root, Room: "winamax"}}, scanPlan{
		full: func(Folder) bool { return false }, since: since, now: now,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return names(files)
}

func fullNames(t *testing.T, root string, now time.Time) []string {
	t.Helper()
	files, err := scanFolders(t.Context(), []Folder{{Path: root, Room: "winamax"}}, scanPlan{
		full: func(Folder) bool { return true }, now: now,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return names(files)
}

// L'incrémental ne lit que les fichiers modifiés depuis le repère ; les autres ne sont pas ouverts.
func TestIncrementalSelectsRecent(t *testing.T) {
	root := t.TempDir()
	now := time.Now()
	old := writeHH(t, root, "old.txt", "Winamax Poker - old\n")
	writeHH(t, root, "new.txt", "Winamax Poker - new\n")
	writeHH(t, root, "notes.pdf", "not a hand history")
	setOld(t, old, now.AddDate(0, 0, -30))

	if got := incrementalNames(t, root, now.Add(-time.Hour), now); len(got) != 1 || got[0] != "new.txt" {
		t.Fatalf("incremental got %v, want [new.txt]", got)
	}
	if got := fullNames(t, root, now); len(got) != 2 {
		t.Fatalf("full check got %v, want both hand histories", got)
	}
}

// Une main écrite PENDANT un envoi : le fichier a une date postérieure au début de l'envoi
// (nouveau repère), il repart à l'envoi suivant.
func TestFileWrittenDuringSendIsPickedNextTime(t *testing.T) {
	root := t.TempDir()
	start := time.Now()
	p := writeHH(t, root, "session.txt", "Winamax Poker - hand 1\n")
	setOld(t, p, start.Add(-time.Minute)) // écrit avant le début de l'envoi
	// L'envoi a commencé à start ; le repère suivant est start - watermarkMargin.
	if got := incrementalNames(t, root, start.Add(-watermarkMargin), start.Add(time.Minute)); len(got) != 1 {
		t.Fatalf("a file written just before the send must be re-sent (margin), got %v", got)
	}
	os.WriteFile(p, []byte("Winamax Poker - hand 1\nWinamax Poker - hand 2\n"), 0o600)
	if got := incrementalNames(t, root, start, time.Now()); len(got) != 1 {
		t.Fatalf("a file written during the send must be picked next time, got %v", got)
	}
}

// Contenu modifié entre le scan et le zip : il n'est pas zippé (le serveur l'ignorerait).
func TestChangedFileSkippedAtZip(t *testing.T) {
	dir := t.TempDir()
	p := writeHH(t, dir, "a.txt", "Winamax Poker - v1\n")
	sf := ScannedFile{AbsPath: p, RelPath: "winamax/a.txt", Size: 19, Sha1: sha1Hex([]byte("Winamax Poker - v1\n"))}
	os.WriteFile(p, []byte("Winamax Poker - v1\nWinamax Poker - v2\n"), 0o600)
	if _, err := fileContent(sf); err != errChangedSinceScan {
		t.Fatalf("err = %v, want errChangedSinceScan", err)
	}
	chunks, skipped, err := buildChunks(t.Context(), []ScannedFile{sf}, t.TempDir(), nil)
	if err != nil || skipped != 1 || len(chunks) != 0 {
		t.Fatalf("chunks=%v skipped=%d err=%v", chunks, skipped, err)
	}
	// Avec un instantané, ce sont les octets de l'instantané qui partent, quoi qu'il arrive au fichier.
	sf.Data = []byte("Winamax Poker - v1\n")
	if b, err := fileContent(sf); err != nil || string(b) != "Winamax Poker - v1\n" {
		t.Fatalf("snapshot not used: %q %v", b, err)
	}
}

func TestNeedsFullCheck(t *testing.T) {
	ts := time.Now().Format(time.RFC3339)
	for _, c := range []struct {
		name  string
		cfg   Config
		force bool
		want  bool
	}{
		{"never sent", Config{}, false, true},
		{"no full check yet (upgrade from 1.0.7)", Config{LastSend: ts}, false, true},
		{"incremental", Config{LastSend: ts, LastFullCheck: ts}, false, false},
		{"forced", Config{LastSend: ts, LastFullCheck: ts}, true, true},
	} {
		if got := needsFullCheck(&c.cfg, c.force); got != c.want {
			t.Errorf("%s: needsFullCheck = %v", c.name, got)
		}
	}
}

func TestMarkSentFull(t *testing.T) {
	cfg := &Config{}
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

// Un autre token peut viser un autre compte ou format : tout est revérifié.
func TestSetTokenResets(t *testing.T) {
	ts := time.Now().Format(time.RFC3339)
	cfg := &Config{Token: "lfu_a", LastSend: ts, LastFullCheck: ts, SentFolders: []string{"x"}}
	cfg.setToken("lfu_a")
	if cfg.LastSend == "" {
		t.Fatal("same token must keep the state")
	}
	cfg.setToken("lfu_b")
	if cfg.Token != "lfu_b" || cfg.LastSend != "" || cfg.LastFullCheck != "" || cfg.SentFolders != nil {
		t.Fatalf("state not reset: %+v", cfg)
	}
}

func TestWatchDecision(t *testing.T) {
	root := t.TempDir()
	now := time.Now()
	p := writeHH(t, root, "h.txt", "Winamax Poker - h\n")
	folders := []Folder{{Path: root}}
	hooks := func(last, full time.Time, sent []string) watchHooks {
		return watchHooks{
			Folders:       func() []Folder { return folders },
			LastSend:      func() time.Time { return last },
			LastFullCheck: func() time.Time { return full },
			SentFolders:   func() []string { return sent },
		}
	}
	sent := []string{root}
	check := func(name string, h watchHooks, wantSend, wantFull bool) {
		t.Helper()
		if s, f := watchDecision(h, now); s != wantSend || f != wantFull {
			t.Errorf("%s: send=%v full=%v, want %v %v", name, s, f, wantSend, wantFull)
		}
	}
	check("never sent", hooks(time.Time{}, time.Time{}, nil), true, false)
	check("new folder", hooks(now, now, nil), true, false)
	check("activity since last send", hooks(now.Add(-time.Hour), now, sent), true, false)

	setOld(t, p, now.Add(-10*time.Minute))
	check("playing (hand 10 min ago), full check due", hooks(now.Add(-time.Minute), now.AddDate(0, 0, -8), sent), false, false)
	check("nothing new, full check not due", hooks(now.Add(-time.Minute), now.AddDate(0, 0, -1), sent), false, false)

	setOld(t, p, now.Add(-2*time.Hour))
	check("idle, full check due", hooks(now.Add(-time.Minute), now.AddDate(0, 0, -8), sent), true, true)
}

func TestSniffSummaries(t *testing.T) {
	bom := string([]byte{0xEF, 0xBB, 0xBF})
	for content, want := range map[string]string{
		"Winamax Poker - Tournament summary : #241 - W SERIES(1170171850)\nPlayer : x\n":   "winamax",
		bom + "PokerStars Tournament #3912345678, No Limit Hold'em\nBuy-In: $1.00/$0.10\n": "pokerstars",
	} {
		if got := sniffBytes([]byte(content)); got != want {
			t.Errorf("sniffBytes(%q) = %q, want %q", content[:30], got, want)
		}
	}
}
