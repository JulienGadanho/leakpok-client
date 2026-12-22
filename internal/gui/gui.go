package gui

import (
	"context"
	_ "embed"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/app"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/driver"
	"fyne.io/fyne/v2/driver/desktop"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
	"github.com/JulienGadanho/leakpok-client/internal/api"
	"github.com/JulienGadanho/leakpok-client/internal/config"
	"github.com/JulienGadanho/leakpok-client/internal/hh"
	"github.com/JulienGadanho/leakpok-client/internal/i18n"
	"github.com/JulienGadanho/leakpok-client/internal/install"
	"github.com/JulienGadanho/leakpok-client/internal/live"
	"github.com/JulienGadanho/leakpok-client/internal/platform"
	"github.com/JulienGadanho/leakpok-client/internal/starred"
	"github.com/JulienGadanho/leakpok-client/internal/update"
	"github.com/JulienGadanho/leakpok-client/internal/upload"
	"github.com/JulienGadanho/leakpok-client/internal/version"
	"github.com/ncruces/zenity"
)

// Wordmark officiel (blanc sur transparent — servi par le site). Embarqué dans le binaire :
// un client ne dépend jamais du réseau pour son propre habillage.
//
//go:embed wordmark.png
var wordmarkPNG []byte

// Icône de fenêtre, de barre des tâches et du tray : le logo blanc posé sur un carré arrondi
// bleu nuit. Le logo seul (logo.png, blanc sur transparent) disparaissait sur le thème clair de
// Windows.
//
//go:embed tray.png
var iconPNG []byte

// Rooms proposées à l'ajout manuel d'un dossier. SelectEntry : la liste est éditable, une room
// inconnue du serveur ne casse rien (le champ room du manifeste est quasi cosmétique).
var knownRooms = []string{"winamax", "pokerstars", "betclic", "ipoker", "partygaming"}

// Options de lancement (cf. guiArgs dans main.go).
type Options struct {
	Hidden    bool // --tray : démarrage avec Windows, dans la zone de notification
	Updated   bool // --updated : lancé par une mise à jour automatique
	Installed bool // --installed : la copie installée vient d'être posée
	// InstallError : l'installation ou le remplacement de la copie installée a échoué au
	// démarrage (install.Route) ; l'agent tourne là où il est et l'explique.
	InstallError error
}

// Run : fenêtre compacte — bandeau wordmark, trois onglets (Envoi / Dossiers / Réglages).
//
// Sans token, l'accueil (onboarding.go) remplace les onglets : installation, token, dossiers,
// premier envoi. Hidden : l'app démarre dans la zone de notification sans ouvrir la fenêtre.
// Fermer la fenêtre = la cacher ; on ne quitte que par le menu du tray. Tout le travail passe par
// upload.Run (engine.go) dans une goroutine ; les mises à jour d'UI repassent par fyne.Do.
func Run(opts Options) {
	// Identifiant fixe : sans lui, Fyne en invente un (« missing-id-… ») qui apparaissait dans les
	// alertes antivirus.
	a := app.NewWithID(AppID)
	a.Settings().SetTheme(brandTheme{base: theme.DefaultTheme()})
	a.SetIcon(fyne.NewStaticResource("tray.png", iconPNG))
	w := a.NewWindow(i18n.T("LeakPok — Hand Import"))
	// visible : la mise à jour relance la nouvelle version dans le même état (fenêtre ou tray).
	var visible atomic.Bool
	// Taille fixe : le contenu tient dans cette fenêtre, chaque onglet défile au besoin. Sous
	// Windows, une fenêtre réduite ou cachée revenait à sa taille minimale (minuscule) : la taille
	// est réappliquée à chaque réapparition.
	compactSize, largeSize := fyne.NewSize(580, 560), fyne.NewSize(900, 700)
	windowSize := compactSize
	w.SetFixedSize(true)
	watch := newScaleWatch(w, windowSize)
	w.Resize(windowSize)
	hwnd := func() (h uintptr) {
		if n, ok := w.(driver.NativeWindow); ok {
			n.RunNative(func(ctx any) {
				if c, ok := ctx.(driver.WindowsWindowContext); ok {
					h = c.HWND
				}
			})
		}
		return h
	}
	firstShow := func() {} // une fois, quand la fenêtre s'ouvre
	showAt := func(size fyne.Size) {
		platform.RestoreWindow(hwnd()) // réduite, Fyne la laisserait hors de l'écran
		windowSize, watch.size = size, size
		w.Show()
		w.Resize(windowSize)
		watch.Refresh() // retient l'échelle de cet écran
		visible.Store(true)
		f := firstShow
		firstShow = func() {}
		f()
	}
	showWindow := func() { showAt(compactSize) }
	// showLarge : depuis la mini-fenêtre. Plus de mains à la fois, noms de tournois entiers.
	showLarge := func() {
		if hwnd() == 0 {
			w.Show() // jamais ouverte : l'échelle de l'écran n'est pas encore connue
		}
		size, h := largeSize, hwnd()
		if l, t, r, b := platform.WorkArea(h); r > l {
			s := w.Canvas().Scale()
			size = size.Min(fyne.NewSize(float32(r-l)/s-20, float32(b-t)/s-50)).Max(compactSize) // petits écrans
		}
		showAt(size)
		platform.KeepOnScreen(hwnd())
		w.RequestFocus()
	}
	a.Lifecycle().SetOnEnteredForeground(func() {
		if s := w.Canvas().Size(); s.Width < windowSize.Width || s.Height < windowSize.Height {
			w.Resize(windowSize)
		}
	})

	cfg, err := config.Load()
	if err != nil {
		// Config corrompue : on repart d'une config vide plutôt que de refuser de s'ouvrir.
		cfg = &config.Config{BaseURL: config.DefaultBaseURL}
	}

	// Rebranding leakpok.com : reprendre l'éventuelle entrée Run de l'ancien nom.
	platform.MigrateAutostart()
	// Défaut produit : l'autostart est activé d'office au premier lancement. Le flag garantit
	// qu'on ne l'impose qu'UNE fois — décocher la case reste respecté ensuite.
	if platform.AutostartSupported() && !cfg.AutostartConfigured {
		if err := platform.SetAutostart(true); err == nil {
			cfg.AutostartConfigured = true
			config.Save(cfg)
		}
	}

	// Désinstallation lancée pendant que l'app tourne : elle demande l'arrêt.
	platform.ListenQuit(func() { fyne.Do(a.Quit) })

	// relaunch : redémarre l'app (changement de langue, copie installée) puis quitte celle-ci.
	relaunch := func(exe string, args ...string) {
		if err := platform.Launch(exe, append([]string{"--restart"}, args...)...); err != nil {
			showError(err, w)
			return
		}
		a.Quit()
	}
	selfExe, _ := os.Executable()

	// ── Bandeau : wordmark sur un dégradé discret, du bleu nuit vers le fond ────────────────
	logo := canvas.NewImageFromResource(fyne.NewStaticResource("wordmark.png", wordmarkPNG))
	logo.FillMode = canvas.ImageFillContain
	logo.SetMinSize(fyne.NewSize(190, 48))
	headerBg := canvas.NewLinearGradient(colHeaderTop, colBackground, 0)
	header := container.NewStack(headerBg, container.NewPadded(container.NewCenter(logo)))

	var tabs *container.AppTabs // référencé par les raccourcis inter-onglets, affecté plus bas

	// ── Onglet Envoi ────────────────────────────────────────────────────────────────────────
	lastSend := widget.NewLabel(lastSendText(cfg))
	lastSend.Alignment = fyne.TextAlignCenter
	lastSend.Importance = widget.LowImportance

	foldersSummary := widget.NewLabel("")
	foldersSummary.Alignment = fyne.TextAlignCenter
	foldersSummary.Importance = widget.LowImportance

	status := widget.NewLabelWithStyle(i18n.T("Ready."), fyne.TextAlignCenter, fyne.TextStyle{Bold: true})
	status.Wrapping = fyne.TextWrapWord

	// Deux barres : indéterminée pendant scan/manifeste (durée inconnue), réelle par chunks.
	busy := widget.NewProgressBarInfinite()
	busy.Hide()
	progress := widget.NewProgressBar()
	progress.Hide()

	detail := widget.NewLabel("")
	detail.Wrapping = fyne.TextWrapWord

	var tokenDialog func()
	var refreshTokenState func()
	var sendNow func()
	var unlinked func() // appareil délié sur le site

	// Droits du compte : le dernier whoami reçu depuis le lancement (nil : pas encore).
	var access *api.WhoAmI
	var syncer *starred.Syncer // étoiles et tables finales, avec l'onglet Mains
	syncMode := func() api.SyncMode { return api.SyncMode(cfg.SyncMode) }

	// « Relier mon compte » (link.go). linked est complété plus bas, une fois l'affichage construit.
	link := &linkFlow{a: a, w: w, cfg: cfg}

	// Sans token : « Relier mon compte » sous le bouton d'envoi, et la saisie manuelle en repli.
	tokenSetupBtn := widget.NewButtonWithIcon(i18n.T("Link my account"), theme.LoginIcon(),
		func() { link.Start(sendNow) })
	tokenSetupBtn.Importance = widget.HighImportance
	manualTokenBtn := widget.NewButton(i18n.T("I already have a token"), func() { tokenDialog() })
	manualTokenBtn.Importance = widget.LowImportance

	// Annulation : sans elle, un envoi long ne peut être arrêté que par la mort du process —
	// et fermer la fenêtre la masque dans le tray, ce qui donne l'illusion d'une app disparue.
	var sendCancel context.CancelFunc
	cancelBtn := widget.NewButtonWithIcon(i18n.T("Cancel"), theme.CancelIcon(), func() {
		if sendCancel != nil {
			sendCancel()
		}
	})
	cancelBtn.Hide()

	var sendBtn *widget.Button
	folderCount := 0
	// finalsOn : ce compte envoie ses tables finales à Run (fixé avec l'onglet Mains).
	finalsOn := func() bool { return false }
	updateSendState := func() {
		if folderCount == 0 {
			// Aucun dossier de HH : rien à envoyer — le bouton disparaît au lieu d'être grisé.
			sendBtn.Hide()
			tokenSetupBtn.Hide()
			manualTokenBtn.Hide()
			status.SetText(i18n.T("Add a hand history folder (Folders tab) to get started."))
			return
		}
		sendBtn.Show()
		sendBtn.SetText(i18n.T("Send new hands"))
		if config.ValidToken(cfg.Token) && syncMode() == api.SyncStarredOnly {
			// Rien d'autre que les étoiles ne part : pas de bouton d'envoi.
			sendBtn.Hide()
			tokenSetupBtn.Hide()
			manualTokenBtn.Hide()
			status.SetText(starredOnlyText(access, finalsOn()))
			return
		}
		if config.ValidToken(cfg.Token) {
			if syncMode() == api.SyncFirstImport && !cfg.ImportConfirmed {
				sendBtn.SetText(i18n.T("Import my history (once)"))
				status.SetText(i18n.T("Your free account includes one import of your whole history."))
			}
			sendBtn.Enable()
			tokenSetupBtn.Hide()
			manualTokenBtn.Hide()
		} else {
			sendBtn.Disable()
			tokenSetupBtn.Show()
			manualTokenBtn.Show()
			status.SetText(i18n.T("Link this app to your LeakPok account to get started."))
		}
	}

	// sending : garde-fou contre deux envois simultanés (clic + déclenchement auto, ou deux
	// déclenchements auto rapprochés). Lecture/écriture atomique, plus simple qu'un mutex.
	var sending atomic.Bool
	// rerun : un envoi complet a été demandé (token validé, dossier ajouté) pendant qu'un autre
	// tournait. Sans ça la demande était perdue, et l'utilisateur devait relancer à la main —
	// c'est le « j'ai dû relancer plusieurs fois » des retours bêta.
	var rerun atomic.Bool
	// rerunFull : la relance doit tout vérifier (au moins une des demandes le voulait).
	var rerunFull atomic.Bool

	// doSend : full = tout vérifier (bouton, menu du tray, token validé, dossier ajouté) ; sinon
	// envoi incrémental (envoi périodique), qui ne lit que les fichiers récents.
	var doSend func(full bool)
	pseudosShown := false // fenêtre « Une dernière étape » déjà montrée depuis le lancement
	doSend = func(full bool) {
		if !config.ValidToken(cfg.Token) {
			link.Start(sendNow)
			return
		}
		if !sending.CompareAndSwap(false, true) {
			rerun.Store(true) // un envoi tourne déjà : on repassera juste après
			if full {
				rerunFull.Store(true)
			}
			return
		}
		sendBtn.Disable()
		busy.Show()
		cancelBtn.Show()
		detail.SetText("")

		ctx, cancel := context.WithCancel(context.Background())
		sendCancel = cancel

		go func() {
			defer cancel()
			// Les phases longues (hachage, compression) émettent beaucoup d'événements :
			// on n'en pousse un vers l'UI qu'au plus toutes les 100 ms, sinon la file de
			// fyne.Do sature et l'interface devient effectivement inutilisable.
			var lastTick time.Time
			throttled := func(f func()) {
				if time.Since(lastTick) < 100*time.Millisecond {
					return
				}
				lastTick = time.Now()
				fyne.Do(f)
			}

			res, err := upload.Run(ctx, cfg, upload.Progress{
				Stage: func(msg string) {
					fyne.Do(func() { status.SetText(msg) })
				},
				Scan: func(files int, bytes int64) {
					throttled(func() {
						status.SetText(i18n.T("Scanning: %d files (%d MB)…", files, bytes/(1024*1024)))
					})
				},
				Zip: func(done, total int) {
					throttled(func() {
						busy.Hide()
						progress.Show()
						progress.SetValue(float64(done) / float64(total))
						status.SetText(i18n.T("Compressing: %d/%d files…", done, total))
					})
				},
				Chunk: func(i, n int) {
					fyne.Do(func() {
						busy.Hide()
						progress.Show()
						status.SetText(i18n.T("Uploading part %d/%d…", i, n))
						progress.SetValue(float64(i-1) / float64(n))
					})
				},
				ChunkDone: func(i, n, received int, chunkErr error) {
					fyne.Do(func() {
						progress.SetValue(float64(i) / float64(n))
						if chunkErr != nil {
							detail.SetText(detail.Text + i18n.T("Part %d rejected: %v", i, chunkErr) + "\n")
						}
					})
				},
			}, full)

			fyne.Do(func() {
				// Libéré ICI (thread UI) et non dans un defer de la goroutine : fyne.Do est
				// asynchrone, la relance ci-dessous trouverait sinon l'envoi encore « en cours ».
				sending.Store(false)
				defer func() {
					if rerun.Swap(false) && config.ValidToken(cfg.Token) && !errors.Is(err, context.Canceled) {
						doSend(rerunFull.Swap(false))
					}
				}()
				busy.Hide()
				progress.Hide()
				cancelBtn.Hide()
				if errors.Is(err, context.Canceled) {
					status.SetText(i18n.T("Upload cancelled. Files already received are kept."))
					updateSendState()
					return
				}
				if err != nil {
					status.SetText(i18n.T("Upload interrupted."))
					if errors.Is(err, api.ErrUnauthorized) {
						unlinked()
						return
					}
					if errors.Is(err, upload.ErrStarredOnly) {
						config.Save(cfg)
						updateSendState()
						return
					}
					if errors.Is(err, upload.ErrModeUnknown) {
						updateSendState()
						status.SetText(i18n.T("LeakPok did not say what this account may send: nothing was sent. " +
							"The app will try again."))
						return
					}
					if errors.Is(err, upload.ErrImportNotConfirmed) {
						config.Save(cfg)
						updateSendState()
						if full && visible.Load() { // demandé par l'utilisateur, pas par l'envoi périodique
							dialog.ShowCustomConfirm(i18n.T("One import included"), i18n.T("Import now"), i18n.T("Later"),
								wrapped(i18n.T("Your free account includes one import of your whole history, with no limit "+
									"on the number of hands. After it, only the hands you star and your final tables are sent.\n\nCheck in the "+
									"Folders tab that all your folders are listed before you start."), false),
								func(ok bool) {
									if ok {
										cfg.ImportConfirmed = true
										config.Save(cfg)
										doSend(true)
									}
								}, w)
						}
						return
					}
					if errors.Is(err, api.ErrSubscriptionInactive) {
						updateSendState()
						showError(errors.New(i18n.T(
							"Your LeakPok subscription for this format is not active, so the server refuses new hands.\n"+
								"Uploads resume on their own once it is reactivated.")), w)
						return
					}
					updateSendState()
					showError(err, w)
					return
				}
				config.Save(cfg)
				updateSendState()
				lastSend.SetText(lastSendText(cfg))
				if res.ImportDone {
					syncer.Refresh() // les droits viennent de changer
					status.SetText(i18n.T("Your history is imported. From now on, only the hands you star and your final tables are sent."))
				} else {
					status.SetText(doneText(res))
				}
				detail.SetText(summaryText(res) + detail.Text)
				// Pseudos à confirmer : l'analyse ne démarre qu'après, sur le site. La fenêtre
				// s'affiche une fois par lancement et seulement si l'app est à l'écran : l'envoi
				// automatique repasse toutes les 10 minutes, en pleine partie.
				if n := len(res.UnknownPseudos); n > 0 && visible.Load() && !pseudosShown {
					pseudosShown = true
					showConfirmPseudos(a, w, cfg.BaseURL, n)
				}
			})
		}()
	}
	sendBtn = widget.NewButtonWithIcon(i18n.T("Send new hands"), theme.UploadIcon(), func() { doSend(true) })
	sendBtn.Importance = widget.HighImportance

	// VScroll : le bilan de fin (pseudos inconnus, chunks rejetés) peut être long — sans
	// défilement il repoussait le bouton hors de la fenêtre, qui paraissait alors cassée.
	sendTab := container.NewPadded(container.NewVScroll(container.NewVBox(
		lastSend,
		foldersSummary,
		widget.NewSeparator(),
		status,
		sendBtn,
		cancelBtn,
		tokenSetupBtn,
		manualTokenBtn,
		busy,
		progress,
		detail,
	)))

	// unlinked : on oublie le token et on propose de relier à nouveau.
	unlinked = func() {
		if cfg.Token == "" {
			return // déjà traité : l'envoi et la synchronisation l'apprennent chacun de leur côté
		}
		cfg.SetToken("")
		cfg.Account = ""
		config.Save(cfg)
		refreshTokenState()
		updateSendState()
		dialog.ShowCustomConfirm(i18n.T("Device unlinked"), i18n.T("Link my account"), i18n.T("Close"),
			wrapped(i18n.T("This computer is no longer linked to your LeakPok account: it was unlinked "+
				"on the site, or its access was revoked. Link it again to resume uploads."), false),
			func(ok bool) {
				if ok {
					link.Start(sendNow)
				}
			}, w)
	}

	// ── Onglet Mains : lecture en direct et étoiles ─────────────────────────────────────────
	starFile, err := starred.Path()
	if err != nil {
		starFile = filepath.Join(os.TempDir(), "leakpok-starred.json")
	}
	stars, starErr := starred.Open(starFile)
	// linkedTo : serveur et token du compte relié, lus par la goroutine de synchronisation.
	type linkedTo struct{ base, token string }
	var target atomic.Value
	target.Store(linkedTo{cfg.BaseURL, cfg.Token})

	var feed *live.Feed
	var mini *miniWindow
	openHands := func() {} // l'onglet Mains, une fois les onglets construits
	hands := &handsTab{
		hands: func() []live.Hand { return feed.Hands() },
		store: stars,
		kick:  func() { syncer.Kick() },
		fail:  func(err error) { showError(err, w) },
		openRun: func() {
			// PokerStars interdit tout calcul ICM tant que son logiciel est ouvert, même entre deux mains.
			if platform.ProgramRunning("PokerStars.exe") {
				showInfo(i18n.T("Close PokerStars first"), i18n.T("PokerStars forbids ICM calculations while its "+
					"software is open, even between two hands. Close it, then open Run."), w)
				return
			}
			page := cfg.BaseURL + "/run/app/favoris"
			if access != nil && access.Run != nil {
				if u := api.SameSite(cfg.BaseURL, access.Run.FavoritesURL); u != "" {
					page = u
				}
			}
			if u, err := url.Parse(page); err == nil {
				openURL(a, u)
			}
		},
	}
	watched := func() []config.Folder { return hh.MergeFolders(hh.Detect(), cfg.Folders, cfg.Excluded) }
	// Tant que les droits ne sont pas lus, les textes annoncent les tables finales : ne pas dire moins que ce qui part.
	finalsOn = func() bool { return (access == nil || access.SendsFinals()) && stars.FinalsOn() }
	finalsCheck := widget.NewCheck(i18n.T("Send my final tables to Run after each tournament"), nil)
	finalsNote := wrapped(i18n.T("Every hand of the final table is sent as your poker room wrote it, screen names included. "+
		"No calculation starts on its own."), true)
	finalsBox := container.NewVBox(widget.NewSeparator(), finalsCheck, finalsNote)
	finalsBox.Hide()
	showFinals := func() {
		changed := hands.finals != finalsOn()
		hands.finals = finalsOn()
		finalsCheck.Checked = stars.FinalsOn()
		finalsCheck.Refresh()
		if access.SendsFinals() {
			finalsBox.Show()
		} else {
			finalsBox.Hide()
		}
		if changed && syncMode() == api.SyncStarredOnly {
			updateSendState() // les textes disent ce qui part
			hands.rebuild()
		}
	}
	finalsCheck.OnChanged = func(on bool) {
		if err := stars.SetFinals(on, time.Now()); err != nil {
			showError(err, w)
		}
		showFinals()
		syncer.Kick()
	}
	feed = live.NewFeed(watched,
		func() {
			fyne.Do(func() {
				hands.refresh()
				mini.update()
			})
		})
	finder := &live.Finder{Folders: watched, Live: feed.Hands}
	syncer = starred.NewSyncer(stars, starred.Hooks{
		Finals: finder.Find,
		Remote: func() (starred.Remote, string) {
			t := target.Load().(linkedTo)
			return api.NewClient(t.base, t.token), t.token
		},
		Changed: func() {
			fyne.Do(func() {
				showFinals() // le réglage est celui du compte relié
				hands.refresh()
				mini.paint()
			})
		},
		Access: func(token string, who *api.WhoAmI, err error) {
			fyne.Do(func() {
				if cfg.Token != token {
					return
				}
				if errors.Is(err, api.ErrUnauthorized) {
					unlinked()
					return
				}
				if err != nil || who == nil {
					return // hors ligne : rien ne change, l'essai suivant est déjà prévu
				}
				access = who
				if !sending.Load() { // sinon l'envoi en cours applique lui-même le mode
					before := syncMode()
					upload.ApplyMode(cfg, who.Mode())
					if syncMode() != before {
						config.Save(cfg)
						updateSendState()
						if before == api.SyncStarredOnly {
							sendNow() // abonnement pris : l'historique peut partir
						}
					}
				}
				showFinals()
				hands.setAccess(who, syncMode())
				mini.paint()
			})
		},
	})
	mini = &miniWindow{
		session: session{on: !cfg.Mini.Manual}, tab: hands, hands: feed.Hands, last: feed.LastPlayed,
		newWindow: func() fyne.Window {
			if d, ok := a.Driver().(desktop.Driver); ok {
				return d.CreateSplashWindow()
			}
			return a.NewWindow("LeakPok")
		},
		x: cfg.Mini.X, y: cfg.Mini.Y, placed: cfg.Mini.Placed,
	}
	mini.openApp = func() {
		showLarge()
		openHands()
	}
	mini.save = func() {
		cfg.Mini.X, cfg.Mini.Y, cfg.Mini.Placed = mini.x, mini.y, mini.placed
		config.Save(cfg)
	}
	hands.flipped = mini.update
	hotkey := &hotkeySetting{cfg: cfg, pressed: func() { fyne.Do(mini.shortcut) }, fail: func(err error) { showError(err, w) }}
	hands.inPlay = widget.NewCheck(i18n.T("Show my hands while I play (small icon above the tables)"), nil)
	hands.inPlay.SetChecked(mini.on)
	hands.inPlay.OnChanged = func(on bool) {
		cfg.Mini.Manual = !on
		if err := config.Save(cfg); err != nil {
			showError(err, w)
		}
		mini.check(on)
		hotkey.apply()
	}
	hands.finals = finalsOn()
	handsView := hands.view()
	hands.setAccess(nil, syncMode())

	// ── Onglet Dossiers ─────────────────────────────────────────────────────────────────────
	foldersIntro := widget.NewLabel(i18n.T("Folders detected automatically (« auto » badge) are " +
		"scanned on every upload. Add your other rooms here: iPoker and PartyGaming " +
		"cannot be detected automatically."))
	foldersIntro.Wrapping = fyne.TextWrapWord
	foldersIntro.Importance = widget.LowImportance

	// folderRow : deux lignes — badge de room + compte en gras (l'info décisive), puis le
	// chemin COMPLET qui se replie sur plusieurs lignes au lieu d'être tronqué : un chemin coupé
	// cacherait précisément la fin, là où se lit le pseudo.
	folderRow := func(f config.Folder, trailing fyne.CanvasObject) fyne.CanvasObject {
		name := f.Pseudo
		if name == "" {
			name = filepath.Base(f.Path)
		}
		// Room vide = dossier manuel sans repli : chaque fichier sera identifié à son format.
		var head fyne.CanvasObject
		if f.Room == "" {
			auto := widget.NewLabel("auto")
			auto.Importance = widget.LowImportance
			head = auto
		} else {
			head = roomBadge(f.Room)
		}
		title := container.NewHBox(head,
			widget.NewLabelWithStyle(name, fyne.TextAlignLeading, fyne.TextStyle{Bold: true}))
		path := widget.NewLabel(f.Path)
		path.Wrapping = fyne.TextWrapBreak
		path.Importance = widget.LowImportance
		return container.NewBorder(nil, nil, nil, trailing, container.NewVBox(title, path))
	}

	// sendNow : envoi complet immédiat si l'app est prête (token + au moins un dossier). Appelé
	// après la validation du token et après l'ajout d'un dossier ; si un envoi tourne déjà, il
	// est relancé à la fin (rerun).
	sendNow = func() {
		if config.ValidToken(cfg.Token) && folderCount > 0 {
			doSend(true)
		}
	}

	foldersArea := container.NewVBox()
	var refreshFolders func()
	refreshFolders = func() {
		foldersArea.RemoveAll()
		allAuto := hh.Detect()
		var auto, excludedAuto []config.Folder
		for _, f := range allAuto {
			if cfg.IsExcluded(f.Path) {
				excludedAuto = append(excludedAuto, f)
			} else {
				auto = append(auto, f)
			}
		}
		for _, f := range auto {
			path := f.Path
			badge := widget.NewLabel("auto")
			badge.Importance = widget.LowImportance
			// Retirer un dossier auto = l'inscrire en exclusion persistée. Sans ça il
			// reviendrait au scan suivant, l'autodetect le retrouvant à chaque lancement.
			foldersArea.Add(folderRow(f, container.NewHBox(badge,
				widget.NewButtonWithIcon("", theme.DeleteIcon(), func() {
					cfg.Excluded = append(cfg.Excluded, path)
					if err := config.Save(cfg); err != nil {
						showError(err, w)
					}
					refreshFolders()
				}))))
		}
		for i, f := range cfg.Folders {
			idx := i
			foldersArea.Add(folderRow(f,
				widget.NewButtonWithIcon("", theme.DeleteIcon(), func() {
					cfg.Folders = append(cfg.Folders[:idx], cfg.Folders[idx+1:]...)
					if err := config.Save(cfg); err != nil {
						showError(err, w)
					}
					refreshFolders()
				}),
			))
		}
		// Dossiers auto exclus : listés discrètement, réactivables — sinon aucune voie de retour.
		for _, f := range excludedAuto {
			path := f.Path
			ignoredLbl := widget.NewLabel(f.Pseudo + "  " + i18n.T("(ignored)"))
			ignoredLbl.Importance = widget.LowImportance
			lbl := container.NewHBox(roomBadge(f.Room), ignoredLbl)
			restore := widget.NewButtonWithIcon(i18n.T("Re-enable"), theme.ViewRefreshIcon(), func() {
				var keep []string
				for _, e := range cfg.Excluded {
					if !strings.EqualFold(e, path) {
						keep = append(keep, e)
					}
				}
				cfg.Excluded = keep
				if err := config.Save(cfg); err != nil {
					showError(err, w)
				}
				refreshFolders()
				sendNow() // fichiers anciens : l'envoi périodique ne les verrait pas
			})
			foldersArea.Add(container.NewBorder(nil, nil, nil, restore, lbl))
		}
		if len(auto) == 0 && len(cfg.Folders) == 0 {
			hint := widget.NewLabel(i18n.T("No folder detected on this computer. Add the folder where your poker " +
				"room saves its hand histories."))
			hint.Wrapping = fyne.TextWrapWord
			foldersArea.Add(hint)
		}
		foldersArea.Refresh()

		// Résumé affiché sur l'onglet Envoi + visibilité du bouton d'envoi.
		total := len(auto) + len(cfg.Folders)
		switch {
		case total == 0:
			foldersSummary.SetText(i18n.T("No folder watched: see the Folders tab."))
		case len(cfg.Folders) == 0:
			foldersSummary.SetText(i18n.T("%d folder(s) watched, all auto-detected.", total))
		default:
			foldersSummary.SetText(i18n.T("%d folder(s) watched (%d auto, %d manual).",
				total, len(auto), len(cfg.Folders)))
		}
		folderCount = total
		updateSendState()
	}

	// addFolder : boîte de dialogue NATIVE Windows (zenity, bloquante → goroutine), puis le
	// formulaire de room sur le thread UI. after : appelé une fois le dossier ajouté.
	var askRoomAndAdd func(path string, after func())
	addFolder := func(after func()) {
		go func() {
			path, err := zenity.SelectFile(zenity.Directory(),
				zenity.Title(i18n.T("Hand history folder")))
			if err != nil {
				return // annulé (ErrCanceled) ou dialogue indisponible : ne rien faire
			}
			fyne.Do(func() { askRoomAndAdd(path, after) })
		}()
	}
	addFolderBtn := widget.NewButtonWithIcon(i18n.T("Add a folder…"), theme.FolderNewIcon(), func() {
		// Envoi complet tout de suite : les fichiers d'un dossier ajouté sont souvent anciens,
		// l'envoi périodique (qui ne regarde que l'activité récente) les ignorerait.
		addFolder(sendNow)
	})
	askRoomAndAdd = func(path string, after func()) {
		// La room est déduite du contenu de chaque fichier au scan : un dossier peut en
		// mélanger plusieurs. Ce champ n'est donc qu'un repli facultatif, pour les fichiers
		// dont aucune signature connue ne matcherait.
		roomSel := widget.NewSelectEntry(append([]string{""}, knownRooms...))
		roomSel.PlaceHolder = i18n.T("auto-detect")
		pathLbl := widget.NewLabel(path)
		pathLbl.Wrapping = fyne.TextWrapBreak
		hint := widget.NewLabel(i18n.T("Each file’s room is recognised from its format.\n" +
			"Only fill this in to force a fallback."))
		hint.Wrapping = fyne.TextWrapWord
		hint.Importance = widget.LowImportance
		items := []*widget.FormItem{
			widget.NewFormItem(i18n.T("Folder"), pathLbl),
			widget.NewFormItem(i18n.T("Room"), roomSel),
			widget.NewFormItem("", hint),
		}
		dialog.ShowForm(i18n.T("New hand history folder"), i18n.T("Add"), i18n.T("Cancel"), items, func(ok bool) {
			if !ok {
				return
			}
			room := strings.TrimSpace(strings.ToLower(roomSel.Text))
			// Doublon (même chemin, insensible à la casse) : on ignore silencieusement.
			for _, f := range cfg.Folders {
				if strings.EqualFold(f.Path, path) {
					return
				}
			}
			cfg.Folders = append(cfg.Folders, config.Folder{Room: room, Path: path})
			if err := config.Save(cfg); err != nil {
				showError(err, w)
				return
			}
			refreshFolders()
			if after != nil {
				after()
			}
		}, w)
	}

	foldersTab := container.NewPadded(container.NewVScroll(container.NewVBox(
		foldersIntro,
		widget.NewSeparator(),
		foldersArea,
		addFolderBtn,
	)))

	// ── Onglet Réglages : token, langue, application ────────────────────────────────────────
	// Page du site où l'on génère le token : /profile, section « Desktop import ».
	tokenPage, _ := url.Parse(cfg.BaseURL + "/profile")
	tokenLink := func() *widget.Hyperlink {
		h := widget.NewHyperlink(i18n.T("Open leakpok.com/profile"), tokenPage)
		h.OnTapped = func() { openURL(a, tokenPage) }
		return h
	}

	tokenState := widget.NewLabel("")
	tokenState.Wrapping = fyne.TextWrapWord
	accountLinkBtn := widget.NewButtonWithIcon(i18n.T("Link my account"), theme.LoginIcon(),
		func() { link.Start(sendNow) })
	accountLinkBtn.Importance = widget.HighImportance
	var unlinkBtn *widget.Button
	refreshTokenState = func() {
		switch {
		case !config.ValidToken(cfg.Token):
			text := i18n.T("Not linked.")
			if cfg.TokenUnreadable {
				text += " " + i18n.T("The saved link cannot be read on this computer: link the app again.")
			}
			tokenState.SetText(text)
		case cfg.Account != "":
			tokenState.SetText(i18n.T("Linked to %s", cfg.Account) + "  (" + config.MaskToken(cfg.Token) + ")")
		default:
			tokenState.SetText(i18n.T("Linked") + "  (" + config.MaskToken(cfg.Token) + ")")
		}
		if t := (linkedTo{cfg.BaseURL, cfg.Token}); target.Swap(t) != any(t) {
			access = nil
			showFinals()
			hands.setAccess(nil, syncMode())
			syncer.Kick()
		}
		if unlinkBtn == nil {
			return
		}
		if config.ValidToken(cfg.Token) {
			accountLinkBtn.Hide()
			unlinkBtn.Show()
		} else {
			accountLinkBtn.Show()
			unlinkBtn.Hide()
		}
	}
	// Délier : oubli local du token. L'accès ne disparaît du serveur qu'une fois l'appareil révoqué
	// sur le site, d'où le rappel.
	unlinkBtn = widget.NewButtonWithIcon(i18n.T("Unlink this device"), theme.LogoutIcon(), func() {
		dialog.ShowCustomConfirm(i18n.T("Unlink this device?"), i18n.T("Unlink"), i18n.T("Cancel"),
			wrapped(i18n.T("LeakPok Agent forgets its token and stops sending your hands. To remove this "+
				"computer's access for good, also revoke it on leakpok.com/profile (« Linked devices »)."), false),
			func(ok bool) {
				if !ok {
					return
				}
				if sendCancel != nil {
					sendCancel()
				}
				cfg.SetToken("")
				cfg.Account = ""
				if err := config.Save(cfg); err != nil {
					showError(err, w)
				}
				refreshTokenState()
				updateSendState()
			}, w)
	})
	refreshTokenState()
	link.linked = func() {
		refreshTokenState()
		updateSendState()
		if tabs != nil {
			tabs.SelectIndex(0)
			if syncMode() == api.SyncStarredOnly {
				tabs.SelectIndex(1)
			}
		}
	}

	// checkToken : fait authentifier le token par le serveur AVANT de l'enregistrer. Partagé par
	// l'accueil et la fenêtre de saisie ; done est appelé sur le thread de l'interface.
	checkToken := func(t string, done func(tokenCheck)) {
		if !config.ValidToken(t) {
			done(tokenCheck{msg: i18n.T("This doesn't look like an upload token: it starts with lfu_.\n" +
				"Paste the whole token generated on leakpok.com/profile (section « Desktop import »).")})
			return
		}
		go func() {
			who, err := api.NewClient(cfg.BaseURL, t).CheckToken()
			fyne.Do(func() {
				r := tokenCheck{saved: true}
				switch {
				case errors.Is(err, api.ErrUnauthorized):
					done(tokenCheck{msg: i18n.T("This token was not accepted by LeakPok (mis-copied or revoked).\n\n" +
						"On leakpok.com/profile, section « Desktop import », generate a new token and paste the " +
						"whole token. It starts with lfu_.")})
					return
				case errors.Is(err, api.ErrSubscriptionInactive):
					// Token valide : on le garde, l'envoi reprendra à la réactivation.
					r.title = i18n.T("Token valid, subscription inactive")
					r.msg = i18n.T("This token is valid, but the LeakPok subscription for its format is not active.\n" +
						"Uploads will start on their own once it is reactivated.")
				case err != nil:
					// Serveur injoignable : on ne peut ni valider ni invalider. On enregistre
					// quand même (l'utilisateur est peut-être hors ligne) en le disant.
					r.title = i18n.T("Token saved, not verified")
					r.msg = i18n.T("LeakPok could not be reached to check this token (%v).\n"+
						"It is saved; the app will try again with the next upload.", err)
				default:
					r.verified = true
					r.title = i18n.T("Token verified")
					r.msg = i18n.T("Token verified. This app is now linked to your LeakPok account.")
					if who.Describe() != "" {
						r.msg = i18n.T("Token verified. This app is now linked to %s.", who.Describe())
					}
				}
				cfg.SetToken(t)
				cfg.Account = who.Describe()
				upload.ApplyMode(cfg, who.Mode())
				if errSave := config.Save(cfg); errSave != nil {
					done(tokenCheck{msg: errSave.Error()})
					return
				}
				refreshTokenState()
				if r.verified {
					access = who
					showFinals()
				}
				updateSendState()
				done(r)
			})
		}()
	}

	tokenWhat := i18n.T("Your upload token is a key that links this app to your LeakPok account.")
	// Pas de flèche → : la police de Fyne ne l'affiche pas proprement (glyphe de remplacement).
	tokenWhere := i18n.T("Where to find it: on leakpok.com/profile, section « Desktop import », click « Generate token » " +
		"and copy it right away (it is shown only once). The token uploads into the format selected on the site.")

	tokenDialog = func() {
		entry := widget.NewPasswordEntry()
		entry.SetPlaceHolder(i18n.T("lfu_…  (paste with Ctrl+V)"))
		content := container.NewVBox(
			wrapped(tokenWhat, false),
			wrapped(tokenWhere, true),
			tokenLink(),
			entry,
			wrapped(i18n.T("Then click Save: the app checks the token right away and tells you if it works."), true),
		)
		d := dialog.NewCustomConfirm(i18n.T("Upload token"), i18n.T("Save"), i18n.T("Cancel"), content, func(ok bool) {
			if !ok {
				return
			}
			status.SetText(i18n.T("Checking token…"))
			checkToken(strings.TrimSpace(entry.Text), func(r tokenCheck) {
				if !r.saved {
					status.SetText(i18n.T("Token rejected."))
					d := newError(errors.New(r.msg), w)
					d.SetOnClosed(func() { tokenDialog() })
					d.Show()
					return
				}
				status.SetText(r.title + ".")
				if !r.verified {
					showInfo(r.title, r.msg, w)
					return
				}
				if tabs != nil {
					tabs.SelectIndex(0) // retour à l'essentiel une fois configuré
				}
				showInfo(r.title, r.msg+"\n\n"+whatIsSent(syncMode(), access.SendsFinals()), w)
				sendNow() // envoi complet tout de suite, sans attendre un clic ni le prochain tick
			})
		}, w)
		d.Resize(fyne.NewSize(500, 340))
		d.Show()
		w.Canvas().Focus(entry)
	}

	manualBtn := widget.NewButtonWithIcon(i18n.T("Enter a token manually"), theme.DocumentCreateIcon(),
		func() { tokenDialog() })
	manualBtn.Importance = widget.LowImportance
	tokenCard := widget.NewCard(i18n.T("Account"), "",
		container.NewVBox(
			tokenState,
			container.NewHBox(accountLinkBtn, unlinkBtn),
			widget.NewSeparator(),
			container.NewHBox(manualBtn),
		))
	refreshTokenState()

	// Langue : celle de Windows par défaut. Le changement redémarre l'app, plus simple et plus sûr
	// que de reconstruire chaque écran à chaud.
	langCodes := []string{""}
	langNames := []string{i18n.T("Windows language")}
	for _, l := range i18n.Languages {
		langCodes = append(langCodes, l.Code)
		langNames = append(langNames, l.Name)
	}
	langSel := widget.NewSelect(langNames, nil)
	for i, c := range langCodes {
		if c == cfg.Language {
			langSel.SetSelectedIndex(i)
		}
	}
	langSel.OnChanged = func(string) {
		code := langCodes[langSel.SelectedIndex()]
		if code == cfg.Language {
			return
		}
		cfg.Language = code
		if err := config.Save(cfg); err != nil {
			showError(err, w)
			return
		}
		if i18n.Resolve(code) == i18n.Current() {
			return
		}
		dialog.ShowCustomConfirm(i18n.T("Language"), i18n.T("Restart now"), i18n.T("Later"),
			wrapped(i18n.T("LeakPok restarts to switch language."), false), func(ok bool) {
				if ok {
					relaunch(selfExe)
				}
			}, w)
	}

	// Autostart : case décochée par défaut, ne touche au registre que sur action de l'utilisateur.
	autostartCheck := widget.NewCheck(i18n.T("Start with Windows (in the notification area)"), func(on bool) {
		if err := platform.SetAutostart(on); err != nil {
			showError(err, w)
		}
	})
	autostartCheck.SetChecked(platform.AutostartEnabled())
	if !platform.AutostartSupported() {
		autostartCheck.Disable()
	}

	// Mise à jour (update.go) : vérification sur les releases GitHub. Une version plus récente
	// n'est téléchargée et installée qu'après l'accord de l'utilisateur, puis seulement si l'exe est
	// signé SecureMyData et que son SHA-256 est celui publié.
	updateStatus := widget.NewLabel("")
	updateStatus.Wrapping = fyne.TextWrapWord
	updateStatus.Importance = widget.LowImportance
	updateLink := widget.NewHyperlink(i18n.T("Download it from GitHub"), nil)
	updateLink.OnTapped = func() { openURL(a, updateLink.URL) }
	updateLink.Hide()
	checkNow := make(chan struct{}, 1)
	checkUpdateBtn := widget.NewButtonWithIcon(i18n.T("Check for updates"), theme.ViewRefreshIcon(), func() {
		select {
		case checkNow <- struct{}{}:
		default:
		}
	})
	if !update.Supported() {
		checkUpdateBtn.Disable()
	}
	appBox := container.NewVBox(
		container.NewBorder(nil, nil, widget.NewLabel(i18n.T("Language")), nil, langSel),
		widget.NewSeparator(),
		autostartCheck,
		widget.NewSeparator(),
		hotkey.view(),
		finalsBox,
		widget.NewSeparator(),
		container.NewBorder(nil, nil, nil, checkUpdateBtn, updateStatus),
		updateLink,
	)
	// Désinstaller : seulement depuis la copie installée (c'est elle que Windows liste aussi).
	if install.IsInstalledCopy() {
		uninstallBtn := widget.NewButtonWithIcon(i18n.T("Uninstall LeakPok…"), theme.DeleteIcon(), func() {
			if err := platform.Launch(selfExe, "--uninstall"); err != nil {
				showError(err, w)
			}
		})
		uninstallBtn.Importance = widget.LowImportance
		appBox.Add(widget.NewSeparator())
		appBox.Add(container.NewHBox(uninstallBtn))
	}

	footer := widget.NewLabel("LeakPok Agent v" + version.Version)
	footer.Alignment = fyne.TextAlignCenter
	footer.Importance = widget.LowImportance

	settingsTab := container.NewPadded(container.NewVScroll(container.NewVBox(
		tokenCard,
		widget.NewCard(i18n.T("Application"), "", appBox),
		footer,
	)))

	tabs = container.NewAppTabs(
		container.NewTabItemWithIcon(i18n.T("Upload"), theme.UploadIcon(), sendTab),
		container.NewTabItemWithIcon(i18n.T("Hands"), theme.ListIcon(), handsView),
		container.NewTabItemWithIcon(i18n.T("Folders"), theme.FolderIcon(), foldersTab),
		container.NewTabItemWithIcon(i18n.T("Settings"), theme.SettingsIcon(), settingsTab),
	)

	refreshFolders()
	updateSendState()

	// ── Tray : l'app vit dans la zone de notification ; fermer la fenêtre ne quitte pas ─────
	if desk, ok := a.(desktop.App); ok {
		openHands = func() { tabs.SelectIndex(1) }
		trayMenu := fyne.NewMenu("LeakPok",
			fyne.NewMenuItem(i18n.T("Open"), showWindow),
			fyne.NewMenuItem(i18n.T("Send now"), func() {
				showWindow()
				doSend(true)
			}),
		) // Fyne ajoute lui-même l'entrée « Quitter »
		desk.SetSystemTrayMenu(trayMenu)
		desk.SetSystemTrayIcon(fyne.NewStaticResource("tray.png", iconPNG))

		firstHide := true
		w.SetCloseIntercept(func() {
			w.Hide()
			visible.Store(false)
			if firstHide {
				firstHide = false
				notify(a, i18n.T("LeakPok keeps running in the background: see the notification area."))
			}
		})
	}

	// ── Envoi automatique : toutes les 10 min s'il y a de nouvelles mains ───────────────────
	stopWatch := make(chan struct{})
	defer close(stopWatch)
	parseTime := func(s string) time.Time {
		t, err := time.Parse(time.RFC3339, s)
		if err != nil {
			return time.Time{} // jamais : toute activité comptera, la vérification complète est due
		}
		return t
	}
	go upload.Watch(upload.WatchHooks{
		Folders:       func() []config.Folder { return hh.MergeFolders(hh.Detect(), cfg.Folders, cfg.Excluded) },
		LastSend:      func() time.Time { return parseTime(cfg.LastSend) },
		LastFullCheck: func() time.Time { return parseTime(cfg.LastFullCheck) },
		SentFolders:   func() []string { return cfg.SentFolders },
		Send: func(full bool) {
			// Pas de notification système : en pleine session, une toast toutes les 10 min
			// gênerait le jeu. Le statut de la fenêtre suffit.
			if !config.ValidToken(cfg.Token) {
				return
			}
			fyne.Do(func() {
				// Étoiles seules, ou import unique pas encore lancé : rien à envoyer d'ici. Un
				// changement de droits arrive par la synchronisation des étoiles.
				if syncMode() == api.SyncStarredOnly || syncMode() == api.SyncFirstImport && !cfg.ImportConfirmed {
					return
				}
				doSend(full)
			})
		},
	}, stopWatch)

	liveCtx, stopLive := context.WithCancel(context.Background())
	defer stopLive()
	go feed.Run(liveCtx)
	// Fin de session : c'est l'absence de main qui masque la mini-fenêtre, donc rien n'arrive à ce moment.
	go func() {
		t := time.NewTicker(20 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-t.C:
				fyne.Do(mini.update)
			case <-liveCtx.Done():
				return
			}
		}
	}()
	defer hotkey.off()
	go syncer.Run(liveCtx)

	updCtx, stopUpdater := context.WithCancel(context.Background())
	defer stopUpdater()
	if update.Supported() {
		go update.Run(updCtx, update.Hooks{
			Busy: sending.Load,
			Status: func(msg string) {
				fyne.Do(func() { updateStatus.SetText(msg) })
			},
			Manual: func(info *update.Info) {
				u, err := url.Parse(info.PageURL)
				if err != nil {
					return
				}
				fyne.Do(func() {
					updateLink.SetText(i18n.T("Download version %s from GitHub", info.Version.String()))
					updateLink.SetURL(u)
					updateLink.Show()
				})
			},
			// Confirm : la question est posée dans la fenêtre ; si l'app est dans la zone de
			// notification, une notification invite à l'ouvrir. Sans réponse, rien n'est installé.
			Confirm: func(ctx context.Context, info *update.Info) bool {
				ans := make(chan bool, 1)
				fyne.Do(func() {
					if !visible.Load() {
						notify(a, i18n.T("LeakPok Agent %s is available: open LeakPok to install it.", info.Version.String()))
					}
					dialog.ShowCustomConfirm(i18n.T("Update available"), i18n.T("Install"), i18n.T("Later"),
						wrapped(i18n.T("LeakPok Agent %s is available (you have %s). Install it now? LeakPok restarts "+
							"by itself; hands already sent are not affected.", info.Version.String(), version.Version), false),
						func(ok bool) { ans <- ok }, w)
				})
				select {
				case ok := <-ans:
					return ok
				case <-ctx.Done():
					return false
				}
			},
			Install: func(staged string, info *update.Info) error {
				// Sur le thread de l'interface : aucun envoi ne peut démarrer pendant le remplacement.
				res := make(chan error, 1)
				fyne.Do(func() {
					if sending.Load() {
						res <- update.ErrDeferred
						return
					}
					if err := update.Apply(staged, !visible.Load()); err != nil {
						res <- errors.New(installErrorText(err))
						return
					}
					res <- nil
					a.Quit()
				})
				return <-res
			},
		}, checkNow)
	}

	mainView := container.NewBorder(header, nil, nil, nil, tabs)
	onStarted := func() {}
	switch {
	case opts.Installed && config.ValidToken(cfg.Token):
		// Utilisateur existant installé par la mise à jour : on lui dit où retrouver l'app.
		onStarted = func() {
			notify(a, i18n.T("LeakPok is now installed: find it in the Start menu."))
		}
	case opts.Updated:
		onStarted = func() {
			notify(a, i18n.T("LeakPok Agent was updated to version %s.", version.Version))
		}
	}
	a.Lifecycle().SetOnStarted(onStarted)

	if config.ValidToken(cfg.Token) {
		w.SetContent(watch.wrap(mainView))
	} else {
		// Pas de token : l'accueil guide l'installation, le token et les dossiers, puis lance le
		// premier envoi. Il s'ouvre même au démarrage avec Windows, l'app étant inutilisable sans.
		ob := &onboarding{
			startAt:    0,
			canInstall: install.Supported() && install.Eligible() && !install.IsInstalledCopy(),
			// Hors du thread de l'interface : l'installation peut attendre la fermeture d'une instance
			// ou la fin d'une analyse antivirus (plusieurs secondes).
			install: func(desktopLink bool, failed func()) {
				autostart := platform.AutostartEnabled() || !cfg.AutostartConfigured
				go func() {
					target, err := install.Install(install.Options{Desktop: desktopLink, Autostart: autostart})
					fyne.Do(func() {
						if err != nil {
							failed()
							showError(errors.New(installErrorText(err)), w)
							return
						}
						relaunch(target, "--installed")
					})
				}()
			},
			setLanguage: func(code string) {
				cfg.Language = code
				if err := config.Save(cfg); err != nil {
					showError(err, w)
					return
				}
				relaunch(selfExe)
			},
			checkToken: checkToken,
			link:       func(after func()) { link.Start(after) },
			unreadable: cfg.TokenUnreadable,
			tokenOK:    func() bool { return config.ValidToken(cfg.Token) },
			account:    func() string { return cfg.Account },
			mode:       syncMode,
			finals:     finalsOn,
			folders: func() []config.Folder {
				return hh.MergeFolders(hh.Detect(), cfg.Folders, cfg.Excluded)
			},
			folderRow: func(f config.Folder) fyne.CanvasObject { return folderRow(f, nil) },
			addFolder: addFolder,
			openURL:   func() { openURL(a, tokenPage) },
			finish: func() {
				w.SetContent(watch.wrap(mainView))
				w.Resize(windowSize)
				tabs.SelectIndex(0)
				refreshFolders()
				if syncMode() == api.SyncStarredOnly {
					tabs.SelectIndex(1)
					return
				}
				sendNow()
			},
		}
		if opts.Installed {
			ob.startAt = 1 // l'installation vient d'avoir lieu : on reprend au token
		}
		w.SetContent(watch.wrap(container.NewBorder(header, nil, nil, nil, ob.view())))
		opts.Hidden = false
	}
	w.Resize(windowSize)
	if starErr != nil {
		firstShow = func() {
			showError(errors.New(i18n.T("Your saved stars could not be read (%v). Those already sent are still on LeakPok.", starErr)), w)
		}
	}
	if !opts.Hidden {
		showWindow()
		if opts.InstallError != nil {
			showError(errors.New(installErrorText(opts.InstallError)), w)
		}
	}
	a.Run()
}

// tokenCheck : résultat de la vérification d'un token. saved : il a été enregistré (valide, ou
// serveur injoignable) ; verified : le serveur l'a accepté.
type tokenCheck struct {
	saved, verified bool
	title, msg      string
}

func wrapped(text string, low bool) *widget.Label {
	l := widget.NewLabel(text)
	l.Wrapping = fyne.TextWrapWord
	if low {
		l.Importance = widget.LowImportance
	}
	return l
}

// Dialogues aux libellés traduits par l'agent : ceux de Fyne suivent la langue de Windows, qui
// peut différer de celle choisie dans les réglages.
func showInfo(title, msg string, w fyne.Window) {
	d := dialog.NewCustom(title, i18n.T("OK"), wrapped(msg, false), w)
	d.Resize(fyne.NewSize(460, 0))
	d.Show()
}

func newError(err error, w fyne.Window) dialog.Dialog {
	d := dialog.NewCustom(i18n.T("Error"), i18n.T("OK"), wrapped(err.Error(), false), w)
	d.Resize(fyne.NewSize(460, 0))
	return d
}

func showError(err error, w fyne.Window) { newError(err, w).Show() }

// whatIsSent : ce que l'app envoie, selon les droits du compte.
// finals : les tables finales aussi.
func whatIsSent(mode api.SyncMode, finals bool) string {
	if finals && mode == api.SyncStarredOnly {
		return i18n.T("Only the hands you star and your final tables are sent. Everything else stays on this computer. " +
			"Final tables can be turned off in Settings.")
	}
	switch mode {
	case api.SyncFull:
		return i18n.T("Your hand histories are being sent now. The first upload sends " +
			"your whole history and can take a while: leave the app open (it keeps running in the " +
			"notification area).")
	case api.SyncFirstImport:
		return i18n.T("Your free account includes one import of your whole history. After it, only the hands you star and your final tables are sent.")
	case api.SyncStarredOnly:
		return i18n.T("Only the hands you star in the Hands tab are sent. Everything else stays on this computer.")
	}
	return i18n.T("LeakPok is checking what your account may send.")
}

func starredOnlyText(who *api.WhoAmI, finals bool) string {
	if !finals && who != nil && who.Sync != nil && who.Sync.Reason == "free_import_done" {
		return i18n.T("Your free import has been used. Only the hands you star in the Hands tab are sent now.")
	}
	return whatIsSent(api.SyncStarredOnly, finals)
}

func lastSendText(cfg *config.Config) string {
	if cfg.LastSend == "" {
		return i18n.T("No upload from this computer yet.")
	}
	if t, err := time.Parse(time.RFC3339, cfg.LastSend); err == nil {
		return i18n.T("Last upload: %s", t.Format("2006-01-02 15:04"))
	}
	return i18n.T("Last upload: %s", cfg.LastSend)
}

func doneText(res *upload.SendResult) string {
	switch {
	case res.Scanned == 0 && res.Full:
		return i18n.T("No hand history file found.")
	case res.Scanned == 0:
		return i18n.T("No new hands since the last upload.")
	case res.Missing == 0:
		return i18n.T("Nothing new: everything is already on the server.")
	default:
		return i18n.T("Upload complete: %d new files sent.", res.Received)
	}
}

func summaryText(res *upload.SendResult) string {
	var s string
	if res.Full {
		s = i18n.T("Full check: %d files checked, %d new, %d received.", res.Scanned, res.Missing, res.Received)
	} else {
		s = i18n.T("Recent files checked: %d, new: %d, received: %d.", res.Scanned, res.Missing, res.Received)
	}
	s += "\n"
	if res.Skipped > 0 {
		s += i18n.T("%d file(s) changed during the upload: they will be sent next time.", res.Skipped) + "\n"
	}
	if res.RejectedChunks > 0 {
		s += i18n.T("Warning: %d part(s) permanently rejected.", res.RejectedChunks) + "\n"
	}
	if n := len(res.UnknownPseudos); n > 0 {
		s += i18n.T("Next step: confirm %d screen name(s) on leakpok.com/welcome, your analysis starts after that:", n) + "\n"
		for _, p := range res.UnknownPseudos {
			s += "  • " + p.Pseudo + " (" + p.Room + ")\n"
		}
	}
	return s
}
