package gui

import (
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
	"github.com/JulienGadanho/leakpok-client/internal/api"
	"github.com/JulienGadanho/leakpok-client/internal/config"
	"github.com/JulienGadanho/leakpok-client/internal/i18n"
)

// onboarding : l'accueil d'un utilisateur sans token, en trois écrans.
//
//  0. Bienvenue : ce que fait l'app, la langue, l'installation (exe lancé depuis un téléchargement).
//  1. Compte : « Relier mon compte » (code confirmé sur le site), ou le token collé à la main.
//  2. Dossiers : ceux trouvés sur le poste, l'ajout d'un autre, puis le premier envoi.
//
// L'installation relance la copie installée, qui reprend à l'écran du token. Tout ce qui touche à
// la config passe par les fonctions fournies par Run.
type onboarding struct {
	startAt    int
	canInstall bool

	install     func(desktopLink bool, failed func()) // failed : sur le thread de l'interface
	setLanguage func(code string)
	checkToken  func(t string, done func(tokenCheck))
	link        func(after func())
	unreadable  bool // un token chiffré était là mais ne se lit pas sur ce PC
	tokenOK     func() bool
	account     func() string
	mode        func() api.SyncMode
	finals      func() bool // les tables finales partent aussi
	folders     func() []config.Folder
	folderRow   func(config.Folder) fyne.CanvasObject
	addFolder   func(after func())
	openURL     func()
	finish      func()

	body *fyne.Container
}

func (o *onboarding) view() fyne.CanvasObject {
	o.body = container.NewStack()
	o.show(o.startAt)
	return o.body
}

func (o *onboarding) show(step int) {
	var page fyne.CanvasObject
	switch step {
	case 0:
		page = o.welcome()
	case 1:
		page = o.token()
	default:
		page = o.foldersPage()
	}
	o.body.Objects = []fyne.CanvasObject{page}
	o.body.Refresh()
}

// page : étape, titre, contenu défilant, boutons en bas à droite.
func page(step, title string, content fyne.CanvasObject, buttons ...fyne.CanvasObject) fyne.CanvasObject {
	t := widget.NewLabelWithStyle(title, fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
	t.SizeName = theme.SizeNameSubHeadingText
	top := container.NewVBox()
	if step != "" {
		s := widget.NewLabel(step)
		s.Importance = widget.LowImportance
		top.Add(s)
	}
	top.Add(t)
	bar := container.NewHBox(layout.NewSpacer())
	for _, b := range buttons {
		bar.Add(b)
	}
	return container.NewPadded(container.NewBorder(top, bar, nil, nil, container.NewVScroll(content)))
}

func (o *onboarding) welcome() fyne.CanvasObject {
	langSel := widget.NewSelect(nil, nil)
	var codes []string
	for _, l := range i18n.Languages {
		codes = append(codes, l.Code)
		langSel.Options = append(langSel.Options, l.Name)
	}
	for i, c := range codes {
		if c == i18n.Current() {
			langSel.SetSelectedIndex(i)
		}
	}
	langSel.OnChanged = func(string) {
		if c := codes[langSel.SelectedIndex()]; c != i18n.Current() {
			o.setLanguage(c)
		}
	}

	content := container.NewVBox(
		wrapped(i18n.T("LeakPok Agent reads your poker hand histories, and nothing else on your computer. With "+
			"LeakFinder, it sends them to your LeakPok account to be analysed. With LeakPok Run, it sends only the "+
			"hands you star and your final tables."), false),
		container.NewBorder(nil, nil, widget.NewLabel(i18n.T("Language")), nil, langSel),
	)
	if !o.canInstall {
		start := widget.NewButtonWithIcon(i18n.T("Get started"), theme.NavigateNextIcon(), func() { o.show(1) })
		start.Importance = widget.HighImportance
		return page("", i18n.T("Welcome to LeakPok"), content, start)
	}

	desktopLink := widget.NewCheck(i18n.T("Add a shortcut on the desktop"), nil)
	desktopLink.SetChecked(true)
	content.Add(widget.NewSeparator())
	content.Add(wrapped(i18n.T("LeakPok installs itself in your user folder (no administrator rights needed) and "+
		"starts with Windows, in the notification area next to the clock. It can be removed from Windows "+
		"settings, like any app."), false))
	content.Add(desktopLink)

	var installBtn *widget.Button
	installBtn = widget.NewButtonWithIcon(i18n.T("Install"), theme.DownloadIcon(), func() {
		installBtn.Disable()
		installBtn.SetText(i18n.T("Installing…"))
		o.install(desktopLink.Checked, func() { // échec ; sinon l'app redémarre
			installBtn.Enable()
			installBtn.SetText(i18n.T("Install"))
		})
	})
	installBtn.Importance = widget.HighImportance
	skip := widget.NewButton(i18n.T("Run without installing"), func() { o.show(1) })
	skip.Importance = widget.LowImportance
	return page("", i18n.T("Welcome to LeakPok"), content, skip, installBtn)
}

func (o *onboarding) token() fyne.CanvasObject {
	entry := widget.NewPasswordEntry()
	entry.SetPlaceHolder(i18n.T("lfu_…  (paste with Ctrl+V)"))
	result := wrapped("", false)
	result.Hide()

	next := widget.NewButtonWithIcon(i18n.T("Next"), theme.NavigateNextIcon(), func() { o.show(2) })
	next.Importance = widget.HighImportance
	next.Disable()
	showResult := func(text string, ok bool) {
		result.SetText(text)
		result.Importance = widget.DangerImportance
		if ok {
			result.Importance = widget.SuccessImportance
		}
		result.Show()
		result.Refresh()
	}
	if o.tokenOK() {
		// Retour en arrière depuis les dossiers : le token est déjà là.
		next.Enable()
		if a := o.account(); a != "" {
			showResult(i18n.T("Linked to %s", a), true)
		}
	}

	// Relié par le code : on enchaîne sur les dossiers, ou directement sur le premier envoi si
	// l'app en a déjà trouvé.
	linkBtn := widget.NewButtonWithIcon(i18n.T("Link my account"), theme.LoginIcon(), func() {
		o.link(func() {
			if !o.tokenOK() {
				return
			}
			if len(o.folders()) > 0 {
				o.finish()
				return
			}
			o.show(2)
		})
	})
	linkBtn.Importance = widget.HighImportance

	var check *widget.Button
	check = widget.NewButtonWithIcon(i18n.T("Check"), theme.ConfirmIcon(), func() {
		check.Disable()
		showResult(i18n.T("Checking token…"), true)
		result.Importance = widget.MediumImportance
		result.Refresh()
		o.checkToken(strings.TrimSpace(entry.Text), func(r tokenCheck) {
			check.Enable()
			if !r.saved {
				showResult(r.msg, false)
				next.Disable()
				return
			}
			showResult(r.msg, true)
			next.Enable()
		})
	})
	entry.OnSubmitted = func(string) { check.OnTapped() }

	open := widget.NewButtonWithIcon(i18n.T("Open leakpok.com/profile"), theme.ComputerIcon(), o.openURL)
	manual := container.NewVBox(
		widget.NewSeparator(),
		wrapped(i18n.T("1. Open your LeakPok profile:"), false),
		container.NewHBox(open),
		wrapped(i18n.T("2. In « Desktop import », click « Generate token » and copy it right away (it is "+
			"shown only once)."), false),
		wrapped(i18n.T("3. Paste it here, then click Check:"), false),
		container.NewBorder(nil, nil, nil, check, entry),
	)
	manual.Hide()
	var manualBtn *widget.Button
	manualBtn = widget.NewButton(i18n.T("I already have a token"), func() {
		manualBtn.Hide()
		manual.Show()
		o.body.Refresh()
	})
	manualBtn.Importance = widget.LowImportance

	content := container.NewVBox(
		wrapped(i18n.T("Click the button: your browser opens on LeakPok with a code. Check that it is the same "+
			"code as here, then authorize this computer."), false),
	)
	if o.unreadable {
		notice := wrapped(i18n.T("The saved link cannot be read on this computer: link the app again."), false)
		notice.Importance = widget.WarningImportance
		content.Add(notice)
	}
	content.Add(container.NewHBox(linkBtn))
	content.Add(result)
	content.Add(container.NewHBox(manualBtn))
	content.Add(manual)
	back := widget.NewButtonWithIcon(i18n.T("Back"), theme.NavigateBackIcon(), func() { o.show(0) })
	return page(i18n.T("Step %d of %d", 1, 2), i18n.T("Link this app to your account"), content, back, next)
}

func (o *onboarding) foldersPage() fyne.CanvasObject {
	folders := o.folders()
	content := container.NewVBox()
	if len(folders) > 0 {
		content.Add(wrapped(i18n.T("LeakPok found these folders:"), false))
		for _, f := range folders {
			content.Add(o.folderRow(f))
		}
	} else {
		content.Add(wrapped(i18n.T("No hand history folder was found automatically. Add the folder where your "+
			"poker room saves its hand histories."), false))
	}
	content.Add(wrapped(i18n.T("iPoker and PartyGaming cannot be detected automatically: add their folder yourself."), true))
	content.Add(container.NewHBox(widget.NewButtonWithIcon(i18n.T("Add a folder…"), theme.FolderNewIcon(), func() {
		o.addFolder(func() { o.show(2) })
	})))
	content.Add(widget.NewSeparator())
	if m := o.mode(); m == api.SyncFull {
		content.Add(wrapped(i18n.T("The first upload sends your whole history and can take a few minutes. LeakPok then "+
			"keeps running in the notification area, next to the clock."), true))
	} else {
		content.Add(wrapped(whatIsSent(m, o.finals()), true))
	}

	start := widget.NewButtonWithIcon(i18n.T("Start"), theme.NavigateNextIcon(), o.finish)
	start.Importance = widget.HighImportance
	if len(folders) == 0 {
		start.Disable()
	}
	back := widget.NewButtonWithIcon(i18n.T("Back"), theme.NavigateBackIcon(), func() { o.show(1) })
	return page(i18n.T("Step %d of %d", 2, 2), i18n.T("Your hand histories"), content, back, start)
}
