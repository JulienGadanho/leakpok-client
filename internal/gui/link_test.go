package gui

import (
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/theme"
	"github.com/JulienGadanho/leakpok-client/internal/config"
	"github.com/JulienGadanho/leakpok-client/internal/devicelink"
	"github.com/JulienGadanho/leakpok-client/internal/i18n"
)

const linkTestToken = "lfu_0123456789abcdef0123456789abcdef"

// fakeSite : /start, puis /poll en attente jusqu'à approve(), puis whoami.
type fakeSite struct {
	srv      *httptest.Server
	approved atomic.Bool
	whoami   atomic.Int32
}

func newFakeSite(t *testing.T) *fakeSite {
	f := &fakeSite{}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/device/start":
			// verification_uri_complete piégée : l'app ne doit pas l'ouvrir.
			io.WriteString(w, `{"device_code":"dc_secret","user_code":"BCDF-GHJK",`+
				`"verification_uri":"https://evil.example/link",`+
				`"verification_uri_complete":"https://evil.example/link?code=BCDF-GHJK","expires_in":600,"interval":1}`)
		case "/api/device/poll":
			if !f.approved.Load() {
				w.WriteHeader(400)
				io.WriteString(w, `{"error":"authorization_pending","interval":1}`)
				return
			}
			io.WriteString(w, `{"token":"`+linkTestToken+`","account_label":"j***@x.com","format":"mtt"}`)
		case "/api/hh/whoami":
			f.whoami.Add(1)
			io.WriteString(w, `{"account_label":"j***@x.com","game_type":"mtt","status":"active"}`)
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if cond() {
			return
		}
	}
	t.Fatalf("timeout waiting for %s", what)
}

// Parcours complet : code affiché, navigateur ouvert UNE fois sur l'adresse construite (pas celle du
// serveur), token enregistré après l'autorisation, whoami appelé, puis la suite (premier envoi).
func TestLinkFlowSuccess(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	os.MkdirAll(filepath.Join(os.Getenv("APPDATA"), "LeakPok"), 0o700)
	a := test.NewTempApp(t)
	site := newFakeSite(t)
	w := test.NewTempWindow(t, nil)
	w.Resize(fyne.NewSize(580, 560))

	cfg := &config.Config{BaseURL: site.srv.URL}
	var mu sync.Mutex
	var opened []string
	var linked, after atomic.Int32
	l := &linkFlow{a: a, w: w, cfg: cfg,
		linked: func() { linked.Add(1) },
		open: func(u *url.URL) {
			mu.Lock()
			opened = append(opened, u.String())
			mu.Unlock()
		},
	}
	l.Start(func() { after.Add(1) })
	l.Start(nil) // second clic : ramène la fenêtre, pas de seconde tentative

	waitFor(t, "browser opened", func() bool { mu.Lock(); defer mu.Unlock(); return len(opened) > 0 })
	site.approved.Store(true)
	waitFor(t, "linked", func() bool { return after.Load() == 1 })

	mu.Lock()
	defer mu.Unlock()
	want := site.srv.URL + "/link?code=BCDF-GHJK"
	if len(opened) != 1 || opened[0] != want {
		t.Fatalf("opened %v, want exactly [%s]", opened, want)
	}
	if cfg.Token != linkTestToken || cfg.Account != "j***@x.com · MTT" {
		t.Fatalf("cfg token/account = %q / %q", config.MaskToken(cfg.Token), cfg.Account)
	}
	if site.whoami.Load() != 1 || linked.Load() != 1 {
		t.Fatalf("whoami %d, linked %d", site.whoami.Load(), linked.Load())
	}
	if saved, err := config.Load(); err != nil || saved.Token != linkTestToken {
		t.Fatalf("token not persisted: %v", err)
	}
}

// Fermer la fenêtre annule : aucun token n'est enregistré même si le site autorise ensuite.
func TestLinkFlowCancel(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	a := test.NewTempApp(t)
	site := newFakeSite(t)
	w := test.NewTempWindow(t, nil)
	cfg := &config.Config{BaseURL: site.srv.URL}
	var opened atomic.Int32
	l := &linkFlow{a: a, w: w, cfg: cfg, linked: func() {}, open: func(*url.URL) { opened.Add(1) }}
	l.Start(nil)
	waitFor(t, "browser opened", func() bool { return opened.Load() == 1 })
	fyne.DoAndWait(func() { l.d.Hide() })
	site.approved.Store(true)
	time.Sleep(2500 * time.Millisecond)
	if cfg.Token != "" {
		t.Fatal("token saved after cancel")
	}
}

// Captures du dialogue de liaison, pour la relecture : LEAKPOK_SCREENSHOTS=<dossier>.
func TestLinkScreenshots(t *testing.T) {
	dir := os.Getenv("LEAKPOK_SCREENSHOTS")
	if dir == "" {
		t.Skip("LEAKPOK_SCREENSHOTS not set")
	}
	t.Setenv("APPDATA", t.TempDir())
	a := test.NewTempApp(t)
	a.Settings().SetTheme(brandTheme{base: theme.DefaultTheme()})
	defer i18n.Set(i18n.English)
	site := newFakeSite(t)
	for _, lang := range i18n.Languages {
		i18n.Set(lang.Code)
		w := test.NewTempWindow(t, nil)
		w.Resize(fyne.NewSize(580, 560))
		cfg := &config.Config{BaseURL: site.srv.URL}
		var opened atomic.Int32
		l := &linkFlow{a: a, w: w, cfg: cfg, linked: func() {}, open: func(*url.URL) { opened.Add(1) }}
		shot := func(name string) {
			f, err := os.Create(filepath.Join(dir, lang.Code+"-link-"+name+".png"))
			if err != nil {
				t.Fatal(err)
			}
			png.Encode(f, w.Canvas().Capture())
			f.Close()
		}
		l.Start(nil)
		waitFor(t, "waiting screen", func() bool { return opened.Load() == 1 })
		time.Sleep(100 * time.Millisecond)
		shot("1-waiting")
		fyne.DoAndWait(func() { l.done(devicelink.Result{Outcome: devicelink.Denied}) })
		shot("2-denied")
		fyne.DoAndWait(func() { l.done(devicelink.Result{Outcome: devicelink.Expired}) })
		shot("3-expired")
		fyne.DoAndWait(func() {
			l.success(devicelink.Result{Outcome: devicelink.Linked, Token: linkTestToken, AccountLabel: "j***@gmail.com", Format: "mtt"})
		})
		shot("4-success")
		fyne.DoAndWait(func() { l.d.Hide() })
		if strings.Contains(cfg.Token, "dc_secret") {
			t.Fatal("device code leaked into config")
		}
	}
}
