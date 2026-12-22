package gui

import (
	"context"
	"errors"
	"fmt"
	"image/color"
	"net/url"
	"os"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
	"github.com/JulienGadanho/leakpok-client/internal/api"
	"github.com/JulienGadanho/leakpok-client/internal/config"
	"github.com/JulienGadanho/leakpok-client/internal/devicelink"
	"github.com/JulienGadanho/leakpok-client/internal/i18n"
	"github.com/JulienGadanho/leakpok-client/internal/upload"
	"github.com/JulienGadanho/leakpok-client/internal/version"
)

// linkFlow : la fenêtre « Relier mon compte ». Une seule tentative à la fois : un second clic
// ramène la fenêtre existante. Fermer la fenêtre annule ; rien n'est enregistré avant le succès,
// et le device_code ne quitte jamais la mémoire.
//
// Toutes les méthodes tournent sur le thread de l'interface ; les appels réseau passent par des
// goroutines qui reviennent par fyne.Do.
type linkFlow struct {
	a   fyne.App
	w   fyne.Window
	cfg *config.Config
	// linked : après l'enregistrement du token et l'appel à whoami (rafraîchir l'affichage).
	linked func()
	// open : ouverture du navigateur, remplaçable dans les tests (défaut : openURL).
	open func(*url.URL)

	d      *dialog.CustomDialog
	body   *fyne.Container
	cancel context.CancelFunc
	after  func()
}

// Start ouvre la fenêtre et lance une tentative. after (facultatif) : appelé une fois relié,
// après linked.
func (l *linkFlow) Start(after func()) {
	if l.d != nil {
		l.d.Show()
		return
	}
	l.after = after
	l.body = container.NewStack()
	l.d = dialog.NewCustomWithoutButtons(i18n.T("Link my account"), l.body, l.w)
	l.d.SetOnClosed(func() {
		l.stop()
		l.d = nil
	})
	l.d.Resize(fyne.NewSize(480, 0))
	l.attempt()
	l.d.Show()
}

func (l *linkFlow) stop() {
	if l.cancel != nil {
		l.cancel()
		l.cancel = nil
	}
}

func (l *linkFlow) screen(content fyne.CanvasObject, buttons ...fyne.CanvasObject) {
	l.body.Objects = []fyne.CanvasObject{content}
	l.body.Refresh()
	l.d.SetButtons(buttons)
}

func (l *linkFlow) openBrowser(u *url.URL) {
	if l.open != nil {
		l.open(u)
		return
	}
	openURL(l.a, u)
}

func (l *linkFlow) closeBtn(label string) *widget.Button {
	return widget.NewButton(label, func() { l.d.Hide() })
}

// siteHost : « leakpok.com », pour les textes.
func siteHost(base string) string {
	if u, err := url.Parse(base); err == nil && u.Host != "" {
		return u.Host
	}
	return base
}

// attempt : nouvelle tentative (premier essai, « Réessayer », « Recommencer »).
func (l *linkFlow) attempt() {
	l.stop()
	ctx, cancel := context.WithCancel(context.Background())
	l.cancel = cancel

	busy := widget.NewProgressBarInfinite()
	l.screen(container.NewVBox(wrapped(i18n.T("Contacting %s…", siteHost(l.cfg.BaseURL)), false), busy),
		l.closeBtn(i18n.T("Cancel")))

	c := api.NewClient(l.cfg.BaseURL, "")
	go func() {
		name, _ := os.Hostname()
		s, err := c.StartDeviceLink(ctx, name, version.Version)
		fyne.Do(func() {
			if ctx.Err() != nil {
				return // annulé entre-temps : la fenêtre est fermée ou une autre tentative a pris la main
			}
			if err != nil {
				l.startFailed(err)
				return
			}
			l.waiting(ctx, c, s)
		})
	}()
}

func (l *linkFlow) failed(msg, retryLabel string) {
	l.stop()
	icon := widget.NewIcon(theme.WarningIcon())
	retry := widget.NewButtonWithIcon(retryLabel, theme.ViewRefreshIcon(), l.attempt)
	retry.Importance = widget.HighImportance
	l.screen(container.NewBorder(nil, nil, icon, nil, wrapped(msg, false)), l.closeBtn(i18n.T("Close")), retry)
}

func (l *linkFlow) startFailed(err error) {
	var se *api.StartError
	if !errors.As(err, &se) {
		l.failed(i18n.T("Could not reach %s.", siteHost(l.cfg.BaseURL)), i18n.T("Try again"))
		return
	}
	switch se.Kind {
	case api.StartRateLimited:
		l.failed(i18n.T("Too many attempts from this network. Try again in %d min.", minutes(se.RetryAfter)),
			i18n.T("Try again"))
	case api.StartUnavailable:
		l.failed(i18n.T("LeakPok is temporarily unavailable. Try again in %d min.", minutes(se.RetryAfter)),
			i18n.T("Try again"))
	case api.StartInvalid:
		l.failed(i18n.T("The server refused the request. Check that LeakPok Agent is up to date."), i18n.T("Try again"))
	default:
		l.failed(i18n.T("Could not reach %s.", siteHost(l.cfg.BaseURL)), i18n.T("Try again"))
	}
}

func minutes(d time.Duration) int {
	m := int((d + time.Minute - 1) / time.Minute)
	if m < 1 {
		m = 1
	}
	return m
}

// waiting : le code en grand, le navigateur ouvert une fois, l'attente de l'autorisation.
func (l *linkFlow) waiting(ctx context.Context, c *api.Client, s *api.DeviceStart) {
	// L'adresse est construite ici (URL configurée + code vérifié), jamais reprise du serveur.
	raw, err := devicelink.BrowserURL(l.cfg.BaseURL, s.UserCode)
	if err != nil {
		l.failed(i18n.T("Could not reach %s.", siteHost(l.cfg.BaseURL)), i18n.T("Try again"))
		return
	}
	link, _ := url.Parse(raw)
	host := siteHost(l.cfg.BaseURL)

	code := canvas.NewText(s.UserCode, theme.Color(theme.ColorNameForeground))
	code.TextSize = 34
	code.TextStyle = fyne.TextStyle{Monospace: true}
	code.Alignment = fyne.TextAlignCenter
	codeBox := container.NewStack(canvas.NewRectangle(color.NRGBA{R: 0xff, G: 0xff, B: 0xff, A: 0x10}),
		container.NewPadded(code))

	countdown := widget.NewLabel("")
	countdown.Importance = widget.LowImportance
	conn := wrapped("", false)
	conn.Importance = widget.WarningImportance
	conn.Hide()

	copyBtn := widget.NewButtonWithIcon(i18n.T("Copy code"), theme.ContentCopyIcon(), nil)
	copyBtn.OnTapped = func() {
		l.a.Clipboard().SetContent(s.UserCode)
		copyBtn.SetText(i18n.T("Copied"))
	}
	openBtn := widget.NewButtonWithIcon(i18n.T("Open browser"), theme.ComputerIcon(), func() { l.openBrowser(link) })
	openBtn.Importance = widget.HighImportance

	l.screen(container.NewVBox(
		wrapped(i18n.T("Your browser opened on %s. Check that the code is the same, then click Authorize.", host), false),
		codeBox,
		container.NewBorder(nil, nil, nil, copyBtn, countdown),
		conn,
		wrapped(i18n.T("Browser didn't open? Go to %s/link and type the code.", host), true),
	), l.closeBtn(i18n.T("Cancel")), openBtn)

	// Navigateur ouvert automatiquement, une seule fois.
	l.openBrowser(link)

	deadline := time.Now().Add(time.Duration(s.ExpiresIn) * time.Second)
	tick := func() {
		left := time.Until(deadline).Round(time.Second)
		if left < 0 {
			left = 0
		}
		countdown.SetText(i18n.T("Expires in %s", fmt.Sprintf("%d:%02d", int(left.Minutes()), int(left.Seconds())%60)))
	}
	tick()
	go func() {
		t := time.NewTicker(time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				fyne.Do(tick)
			}
		}
	}()

	go func() {
		r := devicelink.Wait(ctx, c, s, devicelink.Options{
			OnProgress: func(p devicelink.Progress, wait time.Duration) {
				fyne.Do(func() {
					if ctx.Err() != nil {
						return
					}
					switch p {
					case devicelink.ConnectionLost:
						conn.SetText(i18n.T("Connection lost, trying again…"))
						conn.Show()
					case devicelink.RateLimited:
						conn.SetText(i18n.T("Too many requests: next try in %d s.", int(wait.Seconds())))
						conn.Show()
					default:
						conn.Hide()
					}
				})
			},
		})
		fyne.Do(func() {
			if ctx.Err() != nil && r.Outcome != devicelink.Linked {
				return
			}
			l.done(r)
		})
	}()
}

func (l *linkFlow) done(r devicelink.Result) {
	switch r.Outcome {
	case devicelink.Linked:
		l.success(r)
	case devicelink.Denied:
		l.failed(i18n.T("Linking was refused on the site."), i18n.T("Try again"))
	case devicelink.Expired:
		l.failed(i18n.T("The code expired."), i18n.T("Start again"))
	case devicelink.Failed:
		l.failed(i18n.T("Linking failed (%v).", r.Err), i18n.T("Try again"))
	}
}

// success : token enregistré (chiffré sous Windows), whoami pour le libellé du compte, puis
// l'appelant lance le premier envoi complet.
func (l *linkFlow) success(r devicelink.Result) {
	l.stop()
	l.cfg.SetToken(r.Token)
	l.cfg.Account = api.AccountText(r.AccountLabel, r.Format)
	if err := config.Save(l.cfg); err != nil {
		l.failed(i18n.T("The link worked but could not be saved on this computer (%v).", err), i18n.T("Try again"))
		return
	}
	who := wrapped(i18n.T("Linked to %s", l.cfg.Account), false)
	who.TextStyle = fyne.TextStyle{Bold: true}
	what := wrapped(whatIsSent("", false), true) // précisé dès que le serveur a répondu
	ok := widget.NewButton(i18n.T("OK"), func() { l.d.Hide() })
	ok.Importance = widget.HighImportance
	l.screen(container.NewVBox(
		container.NewBorder(nil, nil, widget.NewIcon(theme.ConfirmIcon()), nil, who),
		what,
	), ok)

	token, base, after := r.Token, l.cfg.BaseURL, l.after
	go func() {
		info, err := api.NewClient(base, token).CheckToken()
		fyne.Do(func() {
			if l.cfg.Token != token {
				return // délié ou remplacé entre-temps
			}
			if err == nil {
				if info.Describe() != "" {
					l.cfg.Account = info.Describe()
				}
				upload.ApplyMode(l.cfg, info.Mode())
				config.Save(l.cfg)
				what.SetText(whatIsSent(info.Mode(), info.SendsFinals()))
			}
			l.linked()
			if after != nil {
				after()
			}
		})
	}()
}
