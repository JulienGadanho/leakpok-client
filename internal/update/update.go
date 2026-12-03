package update

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/JulienGadanho/leakpok-client/internal/version"
)

// Mise à jour automatique.
//
// La seule source est la release GitHub de ce dépôt : le serveur LeakPok n'intervient pas, et sa
// compromission ne permet donc pas de pousser un binaire. Un exe téléchargé n'est installé que si
// TOUS les contrôles passent :
//
//  1. son SHA-256 est celui publié avec la release ;
//  2. sa signature Authenticode est valide (chaîne de confiance Windows, révocation) ;
//  3. le signataire est SecureMyData, certificat émis par l'autorité Microsoft d'Artifact Signing
//     (checkPublisher) ;
//  4. la version inscrite DANS l'exe signé est celle de la release et est strictement plus récente
//     que la version installée : republier un ancien exe signé sous un nouveau tag ne permet pas
//     de faire revenir les utilisateurs à une version antérieure.
//
// Publier une mise à jour demande donc à la fois le compte GitHub, l'approbation de
// l'environnement « release » et l'identité Azure qui signe.
const updateRepo = "JulienGadanho/leakpok-client"

var (
	releaseAPIURL  = "https://api.github.com/repos/" + updateRepo + "/releases/latest"
	assetURLPrefix = "https://github.com/" + updateRepo + "/releases/download/"
)

const (
	exeAssetName = "leakpok-agent.exe"
	shaAssetName = "leakpok-agent.exe.sha256"
	// Plafond de taille : l'exe fait ~25 Mo. Au-delà, c'est autre chose qu'une release normale.
	maxUpdateSize = 150 << 20
)

// semver : x.y.z strict, sans suffixe (les tags de release suivent ce format, cf. release.yml).
type semver [3]int

var semverRe = regexp.MustCompile(`^v?(\d{1,5})\.(\d{1,5})\.(\d{1,5})$`)

func parseVersion(s string) (semver, bool) {
	m := semverRe.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return semver{}, false
	}
	var v semver
	for i := range v {
		v[i], _ = strconv.Atoi(m[i+1])
	}
	return v, true
}

func (v semver) newerThan(o semver) bool {
	for i := range v {
		if v[i] != o[i] {
			return v[i] > o[i]
		}
	}
	return false
}

func (v semver) String() string { return fmt.Sprintf("%d.%d.%d", v[0], v[1], v[2]) }

// Info : la release la plus récente, avec les URL de ses deux fichiers.
type Info struct {
	Version semver
	Tag     string
	ExeURL  string
	ShaURL  string
	Size    int64
	PageURL string
}

type ghRelease struct {
	TagName    string `json:"tag_name"`
	HTMLURL    string `json:"html_url"`
	Draft      bool   `json:"draft"`
	Prerelease bool   `json:"prerelease"`
	Assets     []struct {
		Name string `json:"name"`
		URL  string `json:"browser_download_url"`
		Size int64  `json:"size"`
	} `json:"assets"`
}

// parseRelease : lit la réponse de l'API et n'accepte que des URL de téléchargement de CE dépôt,
// pour CE tag. Une réponse falsifiée ne peut pas faire télécharger un fichier ailleurs.
func parseRelease(body []byte) (*Info, error) {
	var r ghRelease
	if err := json.Unmarshal(body, &r); err != nil {
		return nil, fmt.Errorf("unreadable release: %w", err)
	}
	if r.Draft || r.Prerelease {
		return nil, errors.New("latest release is a draft or pre-release")
	}
	v, ok := parseVersion(r.TagName)
	if !ok || !strings.HasPrefix(r.TagName, "v") {
		return nil, fmt.Errorf("unexpected release tag %q", r.TagName)
	}
	info := &Info{Version: v, Tag: r.TagName, PageURL: "https://github.com/" + updateRepo + "/releases/tag/" + r.TagName}
	for _, a := range r.Assets {
		want := assetURLPrefix + r.TagName + "/" + a.Name
		switch a.Name {
		case exeAssetName:
			if a.URL != want {
				return nil, fmt.Errorf("unexpected download URL for %s", a.Name)
			}
			if a.Size <= 0 || a.Size > maxUpdateSize {
				return nil, fmt.Errorf("unexpected size for %s: %d", a.Name, a.Size)
			}
			info.ExeURL, info.Size = a.URL, a.Size
		case shaAssetName:
			if a.URL != want {
				return nil, fmt.Errorf("unexpected download URL for %s", a.Name)
			}
			info.ShaURL = a.URL
		}
	}
	if info.ExeURL == "" || info.ShaURL == "" {
		return nil, errors.New("release is missing the exe or its SHA-256")
	}
	return info, nil
}

// allowedDownloadHost : github.com redirige les téléchargements vers son stockage
// (*.githubusercontent.com). Aucune autre destination n'est suivie, et jamais en HTTP clair.
func allowedDownloadHost(u *url.URL) bool {
	if u.Scheme != "https" {
		return false
	}
	h := strings.ToLower(u.Hostname())
	return h == "github.com" || h == "api.github.com" || strings.HasSuffix(h, ".githubusercontent.com")
}

func updateHTTPClient() *http.Client {
	return &http.Client{
		Timeout: 10 * time.Minute,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("too many redirects")
			}
			if !allowedDownloadHost(req.URL) {
				return fmt.Errorf("redirect to unexpected host %s", req.URL.Host)
			}
			return nil
		},
	}
}

func updateGet(ctx context.Context, c *http.Client, rawURL string, limit int64) (io.ReadCloser, error) {
	u, err := url.Parse(rawURL)
	if err != nil || !allowedDownloadHost(u) {
		return nil, fmt.Errorf("refused URL %s", rawURL)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "leakpok-agent/"+version.Version)
	if u.Hostname() == "api.github.com" {
		req.Header.Set("Accept", "application/vnd.github+json")
	}
	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("HTTP %d for %s", resp.StatusCode, u.Path)
	}
	return struct {
		io.Reader
		io.Closer
	}{io.LimitReader(resp.Body, limit), resp.Body}, nil
}

// checkLatest : interroge l'API GitHub (sans authentification : 60 requêtes/h par IP, l'agent en
// fait une toutes les quelques heures).
func checkLatest(ctx context.Context) (*Info, error) {
	body, err := updateGet(ctx, updateHTTPClient(), releaseAPIURL, 1<<20)
	if err != nil {
		return nil, err
	}
	defer body.Close()
	b, err := io.ReadAll(body)
	if err != nil {
		return nil, err
	}
	return parseRelease(b)
}

// downloadUpdate : télécharge l'exe vers dest et vérifie son SHA-256. N'installe rien.
func downloadUpdate(ctx context.Context, info *Info, dest string) error {
	c := updateHTTPClient()

	shaBody, err := updateGet(ctx, c, info.ShaURL, 256)
	if err != nil {
		return err
	}
	shaRaw, err := io.ReadAll(shaBody)
	shaBody.Close()
	if err != nil {
		return err
	}
	want, err := parseSHA256(string(shaRaw))
	if err != nil {
		return err
	}

	body, err := updateGet(ctx, c, info.ExeURL, info.Size+1)
	if err != nil {
		return err
	}
	defer body.Close()
	f, err := os.OpenFile(dest, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
	if err != nil {
		return err
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), body)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil && n != info.Size {
		err = fmt.Errorf("downloaded %d bytes, expected %d", n, info.Size)
	}
	if err == nil && !strings.EqualFold(hex.EncodeToString(h.Sum(nil)), want) {
		err = errors.New("SHA-256 mismatch")
	}
	if err != nil {
		os.Remove(dest)
		return err
	}
	return nil
}

var sha256Re = regexp.MustCompile(`^[0-9a-fA-F]{64}$`)

// parseSHA256 : le fichier publié contient l'empreinte seule ; on tolère aussi le format
// « empreinte  nom » de sha256sum.
func parseSHA256(s string) (string, error) {
	fields := strings.Fields(s)
	if len(fields) == 0 || !sha256Re.MatchString(fields[0]) {
		return "", errors.New("malformed SHA-256 file")
	}
	return strings.ToLower(fields[0]), nil
}
