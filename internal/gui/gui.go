package gui

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/app"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/driver/desktop"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
	"github.com/JulienGadanho/leakpok-client/internal/api"
	"github.com/JulienGadanho/leakpok-client/internal/config"
	"github.com/JulienGadanho/leakpok-client/internal/hh"
	"github.com/JulienGadanho/leakpok-client/internal/platform"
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

// Run : fenêtre compacte — bandeau wordmark, trois onglets (Envoi / Dossiers / Réglages).
//
// Parcours « token d'abord » : tant qu'aucun token n'est configuré, le bouton d'envoi est
// désactivé avec un raccourci vers la saisie, et le premier lancement ouvre directement le
// dialogue token. startHidden (lancement --tray, autostart Windows) : l'app démarre dans la
// zone de notification sans ouvrir la fenêtre. Fermer la fenêtre = la cacher ; on ne quitte
// que par le menu du tray. justUpdated (--updated) : lancé par une mise à jour automatique, on le
// signale par une notification. Tout le travail passe par upload.Run (engine.go) dans une goroutine ;
// les mises à jour d'UI repassent par fyne.Do (thread principal).
func Run(startHidden, justUpdated bool) {
	a := app.New()
	a.Settings().SetTheme(brandTheme{base: theme.DefaultTheme()})
	a.SetIcon(fyne.NewStaticResource("tray.png", iconPNG))
	w := a.NewWindow("LeakPok — Hand Import")
	// visible : la mise à jour relance la nouvelle version dans le même état (fenêtre ou tray).
	var visible atomic.Bool
	showWindow := func() {
		w.Show()
		visible.Store(true)
	}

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

	status := widget.NewLabelWithStyle("Ready.", fyne.TextAlignCenter, fyne.TextStyle{Bold: true})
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

	// Rappel token : visible sous le bouton d'envoi tant que rien n'est configuré.
	tokenSetupBtn := widget.NewButtonWithIcon("Set up upload token…", theme.WarningIcon(),
		func() { tokenDialog() })

	// Annulation : sans elle, un envoi long ne peut être arrêté que par la mort du process —
	// et fermer la fenêtre la masque dans le tray, ce qui donne l'illusion d'une app disparue.
	var sendCancel context.CancelFunc
	cancelBtn := widget.NewButtonWithIcon("Cancel", theme.CancelIcon(), func() {
		if sendCancel != nil {
			sendCancel()
		}
	})
	cancelBtn.Hide()

	var sendBtn *widget.Button
	folderCount := 0
	updateSendState := func() {
		if folderCount == 0 {
			// Aucun dossier de HH : rien à envoyer — le bouton disparaît au lieu d'être grisé.
			sendBtn.Hide()
			tokenSetupBtn.Hide()
			status.SetText("Add a hand history folder (Folders tab) to get started.")
			return
		}
		sendBtn.Show()
		if config.ValidToken(cfg.Token) {
			sendBtn.Enable()
			tokenSetupBtn.Hide()
		} else {
			sendBtn.Disable()
			tokenSetupBtn.Show()
			status.SetText("Set up your upload token to get started.")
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
	doSend = func(full bool) {
		if !config.ValidToken(cfg.Token) {
			tokenDialog()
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
						status.SetText(fmt.Sprintf("Scanning: %d files (%d MB)…", files, bytes/(1024*1024)))
					})
				},
				Zip: func(done, total int) {
					throttled(func() {
						busy.Hide()
						progress.Show()
						progress.SetValue(float64(done) / float64(total))
						status.SetText(fmt.Sprintf("Compressing: %d/%d files…", done, total))
					})
				},
				Chunk: func(i, n int) {
					fyne.Do(func() {
						busy.Hide()
						progress.Show()
						status.SetText(fmt.Sprintf("Uploading chunk %d/%d…", i, n))
						progress.SetValue(float64(i-1) / float64(n))
					})
				},
				ChunkDone: func(i, n, received int, chunkErr error) {
					fyne.Do(func() {
						progress.SetValue(float64(i) / float64(n))
						if chunkErr != nil {
							detail.SetText(detail.Text + fmt.Sprintf("Chunk %d rejected: %v\n", i, chunkErr))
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
					status.SetText("Upload cancelled. Files already received are kept.")
					updateSendState()
					return
				}
				if err != nil {
					status.SetText("Upload interrupted.")
					if errors.Is(err, api.ErrUnauthorized) {
						// Token révoqué : on le purge et on repropose la saisie.
						cfg.SetToken("")
						cfg.Account = ""
						config.Save(cfg)
						refreshTokenState()
						updateSendState()
						d := dialog.NewError(errors.New(
							"The server no longer accepts this upload token (it was revoked or replaced).\n"+
								"Generate a new one on leakpok.com/profile (section « Desktop import »), then paste it here."), w)
						d.SetOnClosed(func() { tokenDialog() })
						d.Show()
						return
					}
					if errors.Is(err, api.ErrSubscriptionInactive) {
						updateSendState()
						dialog.ShowError(errors.New(
							"Your LeakPok subscription for this format is not active, so the server refuses new hands.\n"+
								"Uploads resume on their own once it is reactivated."), w)
						return
					}
					updateSendState()
					dialog.ShowError(err, w)
					return
				}
				config.Save(cfg)
				updateSendState()
				lastSend.SetText(lastSendText(cfg))
				status.SetText(doneText(res))
				detail.SetText(summaryText(res) + detail.Text)
			})
		}()
	}
	sendBtn = widget.NewButtonWithIcon("Send new hands", theme.UploadIcon(), func() { doSend(true) })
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
		busy,
		progress,
		detail,
	)))

	// ── Onglet Dossiers ─────────────────────────────────────────────────────────────────────
	foldersIntro := widget.NewLabel("Folders detected automatically (« auto » badge) are " +
		"scanned on every upload. Add your other rooms here — iPoker and PartyGaming " +
		"cannot be detected automatically.")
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
	sendNow := func() {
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
						dialog.ShowError(err, w)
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
						dialog.ShowError(err, w)
					}
					refreshFolders()
				}),
			))
		}
		// Dossiers auto exclus : listés discrètement, réactivables — sinon aucune voie de retour.
		for _, f := range excludedAuto {
			path := f.Path
			ignoredLbl := widget.NewLabel(f.Pseudo + "  (ignored)")
			ignoredLbl.Importance = widget.LowImportance
			lbl := container.NewHBox(roomBadge(f.Room), ignoredLbl)
			restore := widget.NewButtonWithIcon("Re-enable", theme.ViewRefreshIcon(), func() {
				var keep []string
				for _, e := range cfg.Excluded {
					if !strings.EqualFold(e, path) {
						keep = append(keep, e)
					}
				}
				cfg.Excluded = keep
				if err := config.Save(cfg); err != nil {
					dialog.ShowError(err, w)
				}
				refreshFolders()
				sendNow() // fichiers anciens : l'envoi périodique ne les verrait pas
			})
			foldersArea.Add(container.NewBorder(nil, nil, nil, restore, lbl))
		}
		if len(auto) == 0 && len(cfg.Folders) == 0 {
			hint := widget.NewLabel("No folder detected on this computer. Add the folder where your poker " +
				"room saves its hand histories.")
			hint.Wrapping = fyne.TextWrapWord
			foldersArea.Add(hint)
		}
		foldersArea.Refresh()

		// Résumé affiché sur l'onglet Envoi + visibilité du bouton d'envoi.
		total := len(auto) + len(cfg.Folders)
		switch {
		case total == 0:
			foldersSummary.SetText("No folder watched — see the Folders tab.")
		case len(cfg.Folders) == 0:
			foldersSummary.SetText(fmt.Sprintf("%d folder(s) watched, all auto-detected.", total))
		default:
			foldersSummary.SetText(fmt.Sprintf("%d folder(s) watched (%d auto, %d manual).",
				total, len(auto), len(cfg.Folders)))
		}
		folderCount = total
		updateSendState()
	}

	var askRoomAndAdd func(path string)
	addFolderBtn := widget.NewButtonWithIcon("Add a folder…", theme.FolderNewIcon(), func() {
		// Boîte de dialogue NATIVE Windows, plutôt que le navigateur de fichiers de Fyne. zenity bloque → goroutine, puis retour au thread UI pour le formulaire room.
		go func() {
			path, err := zenity.SelectFile(zenity.Directory(),
				zenity.Title("Hand history folder"))
			if err != nil {
				return // annulé (ErrCanceled) ou dialogue indisponible : ne rien faire
			}
			fyne.Do(func() { askRoomAndAdd(path) })
		}()
	})
	askRoomAndAdd = func(path string) {
		{
			// La room est déduite du contenu de chaque fichier au scan : un dossier peut en
			// mélanger plusieurs. Ce champ n'est donc qu'un repli facultatif, pour les fichiers
			// dont aucune signature connue ne matcherait.
			roomSel := widget.NewSelectEntry(append([]string{""}, knownRooms...))
			roomSel.PlaceHolder = "auto-detect"
			pathLbl := widget.NewLabel(path)
			pathLbl.Wrapping = fyne.TextWrapBreak
			hint := widget.NewLabel("Each file’s room is recognised from its format.\n" +
				"Only fill this in to force a fallback.")
			hint.Wrapping = fyne.TextWrapWord
			hint.Importance = widget.LowImportance
			items := []*widget.FormItem{
				widget.NewFormItem("Folder", pathLbl),
				widget.NewFormItem("Room", roomSel),
				widget.NewFormItem("", hint),
			}
			dialog.ShowForm("New hand history folder", "Add", "Cancel", items, func(ok bool) {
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
					dialog.ShowError(err, w)
					return
				}
				refreshFolders()
				// Envoi complet tout de suite : les fichiers d'un dossier ajouté sont souvent
				// anciens, l'envoi périodique (qui ne regarde que l'activité récente) les ignorait.
				sendNow()
			}, w)
		}
	}

	foldersTab := container.NewPadded(container.NewVScroll(container.NewVBox(
		foldersIntro,
		widget.NewSeparator(),
		foldersArea,
		addFolderBtn,
	)))

	// ── Onglet Réglages : token + autostart ─────────────────────────────────────────────────
	// Page du site où l'on génère le token : /profile, section « Desktop import ».
	tokenPage, _ := url.Parse(cfg.BaseURL + "/profile")
	tokenLink := func() *widget.Hyperlink {
		return widget.NewHyperlink("Open leakpok.com/profile", tokenPage)
	}
	// Texte d'aide, identique dans la fenêtre de saisie et dans l'onglet Réglages (retour bêta :
	// « pas clair l'histoire de token »). Même vocabulaire que le site (/profile, « Desktop import »).
	tokenWhat := "Your upload token is a key that links this app to your LeakPok account."
	// Pas de flèche → : la police de Fyne ne l'affiche pas proprement (glyphe de remplacement).
	tokenWhere := "Where to find it: on leakpok.com/profile, section « Desktop import », click « Generate token » " +
		"and copy it right away (it is shown only once). The token uploads into the format selected on the site."
	wrapped := func(text string, low bool) *widget.Label {
		l := widget.NewLabel(text)
		l.Wrapping = fyne.TextWrapWord
		if low {
			l.Importance = widget.LowImportance
		}
		return l
	}

	tokenState := widget.NewLabel("")
	tokenState.Wrapping = fyne.TextWrapWord
	refreshTokenState = func() {
		switch {
		case !config.ValidToken(cfg.Token):
			tokenState.SetText("Not set — required before the first upload.")
		case cfg.Account != "":
			tokenState.SetText("Linked to " + cfg.Account + "  (" + config.MaskToken(cfg.Token) + ")")
		default:
			tokenState.SetText(config.MaskToken(cfg.Token))
		}
	}
	refreshTokenState()

	// verifyAndSave : fait authentifier le token par le serveur AVANT de l'enregistrer, et dit
	// clairement ce qui se passe. Succès = envoi complet lancé tout de suite.
	verifyAndSave := func(t string) {
		status.SetText("Checking token…")
		go func() {
			who, err := api.NewClient(cfg.BaseURL, t).CheckToken()
			fyne.Do(func() {
				save := func() bool {
					cfg.SetToken(t)
					cfg.Account = who.Describe()
					if errSave := config.Save(cfg); errSave != nil {
						dialog.ShowError(errSave, w)
						return false
					}
					refreshTokenState()
					updateSendState()
					return true
				}
				switch {
				case errors.Is(err, api.ErrUnauthorized):
					status.SetText("Token rejected.")
					d := dialog.NewError(errors.New(
						"This token was not accepted by LeakPok (mis-copied or revoked).\n\n"+
							"On leakpok.com/profile, section « Desktop import », generate a new token and paste the "+
							"whole token. It starts with lfu_."), w)
					d.SetOnClosed(func() { tokenDialog() })
					d.Show()
				case errors.Is(err, api.ErrSubscriptionInactive):
					// Token valide : on le garde, l'envoi reprendra à la réactivation.
					if !save() {
						return
					}
					status.SetText("Token valid — subscription not active.")
					dialog.ShowInformation("Token valid, subscription inactive",
						"This token is valid, but the LeakPok subscription for its format is not active.\n"+
							"Uploads will start on their own once it is reactivated.", w)
				case err != nil:
					// Serveur injoignable : on ne peut ni valider ni invalider. On enregistre
					// quand même (l'utilisateur est peut-être hors ligne) en le disant.
					if !save() {
						return
					}
					status.SetText("Token saved, but not verified (server unreachable).")
					dialog.ShowInformation("Token saved — not verified",
						"LeakPok could not be reached to check this token ("+err.Error()+").\n"+
							"It is saved; the app will try again with the next upload.", w)
				default:
					if !save() {
						return
					}
					msg := "Token verified. This app is now linked to your LeakPok account"
					if cfg.Account != "" {
						msg = "Token verified. This app is now linked to " + cfg.Account
					}
					status.SetText("Token verified.")
					if tabs != nil {
						tabs.SelectIndex(0) // retour à l'essentiel une fois configuré
					}
					dialog.ShowInformation("Token verified", msg+".\n\n"+
						"Your hand histories are being sent now. The first upload sends your whole history "+
						"and can take a while — leave the app open (it keeps running in the notification area).", w)
					sendNow() // envoi complet tout de suite, sans attendre un clic ni le prochain tick
				}
			})
		}()
	}

	tokenDialog = func() {
		entry := widget.NewPasswordEntry()
		entry.SetPlaceHolder("lfu_…  (paste with Ctrl+V)")
		content := container.NewVBox(
			wrapped(tokenWhat, false),
			wrapped(tokenWhere, true),
			tokenLink(),
			entry,
			wrapped("Then click Save: the app checks the token right away and tells you if it works.", true),
		)
		d := dialog.NewCustomConfirm("Upload token", "Save", "Cancel", content, func(ok bool) {
			if !ok {
				return
			}
			t := strings.TrimSpace(entry.Text)
			if !config.ValidToken(t) {
				d := dialog.NewError(errors.New(
					"This doesn't look like an upload token: it should start with lfu_.\n"+
						"Paste the whole token generated on leakpok.com/profile (section « Desktop import »)."), w)
				d.SetOnClosed(func() { tokenDialog() })
				d.Show()
				return
			}
			verifyAndSave(t)
		}, w)
		d.Resize(fyne.NewSize(500, 340))
		d.Show()
		w.Canvas().Focus(entry)
	}

	tokenCard := widget.NewCard("Upload token", "",
		container.NewVBox(
			container.NewBorder(nil, nil, nil,
				widget.NewButtonWithIcon("Change…", theme.SettingsIcon(), func() { tokenDialog() }),
				tokenState,
			),
			widget.NewSeparator(),
			wrapped(tokenWhat, true),
			wrapped(tokenWhere, true),
			tokenLink(),
		))

	// Autostart : case décochée par défaut, ne touche au registre que sur action de l'utilisateur.
	autostartCheck := widget.NewCheck("Start with Windows (in the notification area)", func(on bool) {
		if err := platform.SetAutostart(on); err != nil {
			dialog.ShowError(err, w)
		}
	})
	autostartCheck.SetChecked(platform.AutostartEnabled())
	if !platform.AutostartSupported() {
		autostartCheck.Disable()
	}

	// Mise à jour automatique (update.go) : vérification sur les releases GitHub, installation
	// silencieuse d'un exe signé SecureMyData et plus récent. Décochée : on signale seulement.
	updateStatus := widget.NewLabel("")
	updateStatus.Wrapping = fyne.TextWrapWord
	updateStatus.Importance = widget.LowImportance
	updateLink := widget.NewHyperlink("Download it from GitHub", nil)
	updateLink.Hide()
	checkNow := make(chan struct{}, 1)
	autoUpdateCheck := widget.NewCheck("Install updates automatically", func(on bool) {
		if cfg.DisableAutoUpdate == !on {
			return
		}
		cfg.DisableAutoUpdate = !on
		config.Save(cfg)
	})
	autoUpdateCheck.SetChecked(!cfg.DisableAutoUpdate)
	checkUpdateBtn := widget.NewButtonWithIcon("Check for updates", theme.ViewRefreshIcon(), func() {
		select {
		case checkNow <- struct{}{}:
		default:
		}
	})
	if !update.Supported() {
		autoUpdateCheck.Disable()
		checkUpdateBtn.Disable()
	}
	updateBox := container.NewVBox(
		autoUpdateCheck,
		container.NewBorder(nil, nil, nil, checkUpdateBtn, updateStatus),
		updateLink,
	)

	footer := widget.NewLabel("LeakPok Agent v" + version.Version)
	footer.Alignment = fyne.TextAlignCenter
	footer.Importance = widget.LowImportance

	settingsTab := container.NewPadded(container.NewVScroll(container.NewVBox(
		tokenCard,
		widget.NewCard("Application", "", container.NewVBox(autostartCheck, widget.NewSeparator(), updateBox)),
		footer,
	)))

	tabs = container.NewAppTabs(
		container.NewTabItemWithIcon("Upload", theme.UploadIcon(), sendTab),
		container.NewTabItemWithIcon("Folders", theme.FolderIcon(), foldersTab),
		container.NewTabItemWithIcon("Settings", theme.SettingsIcon(), settingsTab),
	)

	refreshFolders()
	updateSendState()

	// ── Tray : l'app vit dans la zone de notification ; fermer la fenêtre ne quitte pas ─────
	if desk, ok := a.(desktop.App); ok {
		trayMenu := fyne.NewMenu("LeakPok",
			fyne.NewMenuItem("Open", showWindow),
			fyne.NewMenuItem("Send now", func() {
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
				a.SendNotification(fyne.NewNotification("LeakPok",
					"LeakPok keeps running in the background — see the notification area."))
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
			fyne.Do(func() { doSend(full) })
		},
	}, stopWatch)

	updCtx, stopUpdater := context.WithCancel(context.Background())
	defer stopUpdater()
	if update.Supported() {
		go update.Run(updCtx, update.Hooks{
			Enabled: func() bool { return !cfg.DisableAutoUpdate },
			Busy:    sending.Load,
			Status: func(msg string) {
				fyne.Do(func() { updateStatus.SetText(msg) })
			},
			Manual: func(info *update.Info) {
				u, err := url.Parse(info.PageURL)
				if err != nil {
					return
				}
				fyne.Do(func() {
					updateLink.SetText("Download version " + info.Version.String() + " from GitHub")
					updateLink.SetURL(u)
					updateLink.Show()
				})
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
						res <- err
						return
					}
					res <- nil
					a.Quit()
				})
				return <-res
			},
		}, checkNow)
	}
	if justUpdated {
		a.Lifecycle().SetOnStarted(func() {
			a.SendNotification(fyne.NewNotification("LeakPok",
				"LeakPok Agent was updated to version "+version.Version+"."))
		})
	}

	w.SetContent(container.NewBorder(header, nil, nil, nil, tabs))
	w.Resize(fyne.NewSize(580, 540))
	if !startHidden {
		showWindow()
		// Premier lancement sans token : la saisie s'ouvre d'elle-même — le token se configure
		// avant toute chose.
		if !config.ValidToken(cfg.Token) {
			tokenDialog()
		}
	}
	a.Run()
}

func lastSendText(cfg *config.Config) string {
	if cfg.LastSend == "" {
		return "No upload from this computer yet."
	}
	if t, err := time.Parse(time.RFC3339, cfg.LastSend); err == nil {
		return "Last upload: " + t.Format("2006-01-02 15:04")
	}
	return "Last upload: " + cfg.LastSend
}

func doneText(res *upload.SendResult) string {
	switch {
	case res.Scanned == 0 && res.Full:
		return "No hand history file found."
	case res.Scanned == 0:
		return "No new hands since the last upload."
	case res.Missing == 0:
		return "Nothing new — everything is already on the server."
	default:
		return fmt.Sprintf("Upload complete: %d new files sent.", res.Received)
	}
}

func summaryText(res *upload.SendResult) string {
	scope := "Recent files checked"
	if res.Full {
		scope = "Full check: files checked"
	}
	s := fmt.Sprintf("%s: %d, new: %d, received: %d.\n", scope, res.Scanned, res.Missing, res.Received)
	if res.Skipped > 0 {
		s += fmt.Sprintf("%d file(s) changed during the upload: they will be sent next time.\n", res.Skipped)
	}
	if res.RejectedChunks > 0 {
		s += fmt.Sprintf("Warning: %d chunk(s) permanently rejected.\n", res.RejectedChunks)
	}
	if n := len(res.UnknownPseudos); n > 0 {
		s += fmt.Sprintf("Warning: %d screen name(s) to confirm on leakpok.com/profile (« Your poker aliases »):\n", n)
		for _, p := range res.UnknownPseudos {
			s += "  • " + p.Pseudo + " (" + p.Room + ")\n"
		}
	}
	return s
}
