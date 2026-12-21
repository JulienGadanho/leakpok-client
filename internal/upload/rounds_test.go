package upload

import (
	"archive/zip"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"testing"

	"github.com/JulienGadanho/leakpok-client/internal/api"
	"github.com/JulienGadanho/leakpok-client/internal/hh"
)

// fakeServer : garde les sha1 reçus, renvoie les manquants par tranches de slice (0 : tout).
type fakeServer struct {
	stored    map[string]bool
	slice     int
	legacy    bool // serveur ancien : ni missing_total ni missing_truncated
	ignoreAll bool // accepte les chunks sans rien garder (aucun progrès)
	failOn    int  // numéro de manifeste qui échoue (0 : jamais)
	manifests int
	pseudos   bool

	mode     api.SyncMode // droits du compte (whoami)
	onlyStar bool         // le manifeste répond starred_only (droits changés entre-temps)
	finished int
}

func (f *fakeServer) CheckToken() (*api.WhoAmI, error) {
	if f.mode == "" {
		return &api.WhoAmI{}, nil
	}
	return &api.WhoAmI{Sync: &api.Sync{Mode: f.mode}}, nil
}

func (f *fakeServer) FinishImport() (*api.Sync, error) {
	f.finished++
	if len(f.stored) > 0 {
		f.mode = api.SyncStarredOnly
	}
	return &api.Sync{Mode: f.mode}, nil
}

func (f *fakeServer) Manifest(files []hh.ScannedFile, _ []api.ManifestPseudo) (*api.ManifestResponse, error) {
	f.manifests++
	if f.manifests == f.failOn {
		return nil, errors.New("network down")
	}
	if f.onlyStar {
		return &api.ManifestResponse{SyncMode: api.SyncStarredOnly}, nil
	}
	var missing []string
	for _, fl := range files {
		if !f.stored[fl.Sha1] {
			missing = append(missing, fl.Sha1)
		}
	}
	sort.Strings(missing)
	out := &api.ManifestResponse{}
	if f.pseudos {
		out.UnknownPseudos = append(out.UnknownPseudos, struct {
			Room   string `json:"room"`
			Pseudo string `json:"pseudo"`
		}{"winamax", "Player1"})
	}
	if f.slice > 0 && len(missing) > f.slice {
		out.Missing = missing[:f.slice]
		if !f.legacy {
			out.MissingTruncated = true
		}
	} else {
		out.Missing = missing
	}
	if !f.legacy {
		out.MissingTotal = len(missing)
	}
	return out, nil
}

func (f *fakeServer) Upload(_ context.Context, zipPath string) (*api.UploadResponse, error) {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return nil, err
	}
	defer zr.Close()
	n := 0
	for _, e := range zr.File {
		rc, err := e.Open()
		if err != nil {
			return nil, err
		}
		h := sha1.New()
		io.Copy(h, rc)
		rc.Close()
		if !f.ignoreAll {
			f.stored[hex.EncodeToString(h.Sum(nil))] = true
			n++
		}
	}
	return &api.UploadResponse{Received: n}, nil
}

func testFiles(n int) []hh.ScannedFile {
	files := make([]hh.ScannedFile, n)
	for i := range files {
		data := []byte(fmt.Sprintf("Winamax Poker - hand #%d", i))
		sum := sha1.Sum(data)
		files[i] = hh.ScannedFile{
			AbsPath: fmt.Sprintf("hand%d.txt", i), Room: "winamax", RelPath: fmt.Sprintf("winamax/hand%d.txt", i),
			Size: int64(len(data)), Sha1: hex.EncodeToString(sum[:]), Data: data,
		}
	}
	return files
}

func run(t *testing.T, f *fakeServer, files []hh.ScannedFile) (*SendResult, []string, error) {
	t.Helper()
	if f.stored == nil {
		f.stored = map[string]bool{}
	}
	var stages []string
	res := &SendResult{}
	err := sendRounds(context.Background(), f, files, nil, Progress{Stage: func(s string) { stages = append(stages, s) }}, res)
	return res, stages, err
}

// 10 fichiers, tranches de 3 : quatre tours enchaînés sans intervention, tout est envoyé.
func TestRoundsSendEverything(t *testing.T) {
	f := &fakeServer{slice: 3, pseudos: true}
	files := testFiles(10)
	res, stages, err := run(t, f, files)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.stored) != 10 || res.Received != 10 {
		t.Fatalf("stored %d, received %d", len(f.stored), res.Received)
	}
	if res.Missing != 10 {
		t.Fatalf("Missing = %d, want the server's total (10)", res.Missing)
	}
	if len(res.UnknownPseudos) != 1 {
		t.Fatalf("unknown pseudos counted %d times", len(res.UnknownPseudos))
	}
	if f.manifests != 4 {
		t.Fatalf("manifests = %d, want 4", f.manifests)
	}
	var cmp []string
	for _, s := range stages {
		if strings.HasPrefix(s, "Comparing with the server…") {
			cmp = append(cmp, s)
		}
	}
	want := []string{"Comparing with the server…", "Comparing with the server… (2)",
		"Comparing with the server… (3)", "Comparing with the server… (4)"}
	if fmt.Sprint(cmp) != fmt.Sprint(want) {
		t.Fatalf("stages %q", cmp)
	}
}

// Serveur ancien (ni missing_total ni missing_truncated) : un seul tour, comme avant.
func TestRoundsLegacyServer(t *testing.T) {
	f := &fakeServer{slice: 3, legacy: true}
	res, _, err := run(t, f, testFiles(10))
	if err != nil {
		t.Fatal(err)
	}
	if f.manifests != 1 || res.Received != 3 || res.Missing != 3 {
		t.Fatalf("manifests %d, received %d, missing %d", f.manifests, res.Received, res.Missing)
	}
}

// Le serveur dit toujours « tronqué » mais ne garde rien : arrêt après un tour sans progrès.
func TestRoundsStopWithoutProgress(t *testing.T) {
	f := &fakeServer{slice: 3, ignoreAll: true}
	res, _, err := run(t, f, testFiles(10))
	if err != nil {
		t.Fatal(err)
	}
	if f.manifests != 1 || res.Received != 0 {
		t.Fatalf("manifests %d, received %d", f.manifests, res.Received)
	}
}

// Erreur au 2e manifeste : elle remonte (Run ne marque alors pas l'envoi comme fait), et ce qui
// a déjà été reçu reste compté.
func TestRoundsErrorInSecondRound(t *testing.T) {
	f := &fakeServer{slice: 3, failOn: 2}
	res, _, err := run(t, f, testFiles(10))
	if err == nil {
		t.Fatal("error swallowed")
	}
	if res.Received != 3 {
		t.Fatalf("received %d, want 3 from round 1", res.Received)
	}
}

// Rien de manquant : un seul manifeste, aucun envoi.
func TestRoundsNothingMissing(t *testing.T) {
	files := testFiles(4)
	f := &fakeServer{slice: 3, stored: map[string]bool{}}
	for _, fl := range files {
		f.stored[fl.Sha1] = true
	}
	res, _, err := run(t, f, files)
	if err != nil || f.manifests != 1 || res.Received != 0 || res.Missing != 0 {
		t.Fatalf("err %v, manifests %d, received %d, missing %d", err, f.manifests, res.Received, res.Missing)
	}
}

// Annulation : arrêt avant le tour suivant.
func TestRoundsCancelled(t *testing.T) {
	f := &fakeServer{slice: 3, stored: map[string]bool{}}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := sendRounds(ctx, f, testFiles(10), nil, Progress{}, &SendResult{})
	if !errors.Is(err, context.Canceled) || f.manifests != 0 {
		t.Fatalf("err %v, manifests %d", err, f.manifests)
	}
}
