package gui

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
	"github.com/JulienGadanho/leakpok-client/internal/api"
	"github.com/JulienGadanho/leakpok-client/internal/i18n"
	"github.com/JulienGadanho/leakpok-client/internal/live"
	"github.com/JulienGadanho/leakpok-client/internal/starred"
)

// handsTab : les mains de la session et leurs étoiles. Tout tourne sur le thread de l'interface ;
// refresh est à appeler par fyne.Do depuis une goroutine.
type handsTab struct {
	hands   func() []live.Hand
	store   *starred.Store
	kick    func() // synchroniser les étoiles
	openRun func()
	fail    func(error)
	flipped func() // une étoile a changé

	starOff  bool // le compte n'a pas droit aux étoiles
	starWait bool // le site ne connaît pas encore les étoiles : elles attendent sur ce PC
	mode     api.SyncMode
	finals   bool // les tables finales partent d'elles-mêmes

	rows     []handRow
	parsed   map[string]live.Hand // mains étoilées relues depuis leur texte
	selected string               // uid
	favOnly  bool
	room     string    // "" : toutes
	lastMove time.Time // dernier mouvement de souris sur la liste
	waiting  bool

	inPlay  *widget.Check // « Voir les mains en jeu » : pilote la mini-fenêtre
	rooms   *widget.Select
	list    *widget.List
	notice  *widget.Label
	empty   *widget.Label
	runBtn  *widget.Button
	detail  *fyne.Container
	state   *widget.Label
	players *widget.Entry
	hint    *widget.Label
	editRow *fyne.Container
	typing  *time.Timer
	setting bool // SetText du code, pas une saisie
}

type handRow struct {
	hand  live.Hand
	known bool // false : étoile posée depuis un autre PC, sans le texte ici
	entry starred.Entry
	star  bool
}

// calm : tant que la souris bouge sur la liste, elle ne change pas d'ordre. Sans cela, une main qui
// arrive au moment du clic ferait étoiler sa voisine.
const calm = 2 * time.Second

func (t *handsTab) view() fyne.CanvasObject {
	t.parsed = map[string]live.Hand{}
	t.notice = wrapped("", true)
	t.empty = wrapped("", false)
	t.empty.Alignment = fyne.TextAlignCenter

	all, fav := i18n.T("All"), i18n.T("Favorites")
	filter := widget.NewRadioGroup([]string{all, fav}, nil)
	filter.Horizontal, filter.Required = true, true
	filter.SetSelected(all)
	t.rooms = widget.NewSelect(nil, nil)

	t.list = widget.NewList(
		func() int { return len(t.rows) },
		func() fyne.CanvasObject { return newRowView(t) },
		func(i widget.ListItemID, o fyne.CanvasObject) {
			if i < len(t.rows) {
				o.(*rowView).set(t.rows[i])
			}
		})
	t.list.OnSelected = func(i widget.ListItemID) {
		if i < len(t.rows) && t.rows[i].hand.UID != t.selected {
			t.pick(t.rows[i].hand.UID)
		}
	}
	filter.OnChanged = func(s string) {
		t.favOnly = s == fav
		t.rebuild()
		t.list.ScrollToTop()
	}
	t.rooms.OnChanged = func(s string) {
		room := ""
		for id, name := range roomName {
			if name == s {
				room = id
			}
		}
		if room != t.room { // rebuild remplit aussi le menu
			t.room = room
			t.rebuild()
			t.list.ScrollToTop()
		}
	}

	t.runBtn = widget.NewButtonWithIcon(i18n.T("Review my favorites in Run"), theme.ComputerIcon(), func() { t.openRun() })
	t.runBtn.Importance = widget.HighImportance
	t.runBtn.Hide()

	t.state = widget.NewLabel("")
	t.state.Truncation = fyne.TextTruncateEllipsis
	t.players = widget.NewEntry()
	t.players.OnChanged = func(string) { t.typed() }
	t.hint = widget.NewLabel("")
	t.hint.Importance = widget.WarningImportance
	t.editRow = container.NewHBox(widget.NewLabel(i18n.T("Players left (optional):")),
		container.NewGridWrap(fyne.NewSize(80, 38), t.players), t.hint)
	t.detail = container.NewVBox(widget.NewSeparator(), t.state, t.editRow)
	t.detail.Hide()

	t.rebuild()
	return container.NewPadded(container.NewBorder(
		container.NewVBox(t.inPlay, t.notice, container.NewHBox(filter, container.NewGridWrap(fyne.NewSize(165, 36), t.rooms))),
		container.NewVBox(t.detail, t.runBtn), nil, nil,
		container.NewStack(t.list, container.NewCenter(container.NewGridWrap(fyne.NewSize(440, 120), t.empty)))))
}

// setAccess : droits du compte. who nil (serveur pas encore joint) ou sans Starred (site pas encore à
// jour) : les étoiles sont permises et attendront ici.
func (t *handsTab) setAccess(who *api.WhoAmI, mode api.SyncMode) {
	t.starOff = who != nil && who.Starred != nil && !who.Starred.Enabled
	t.starWait = who != nil && who.Starred == nil
	t.mode = mode
	if who != nil && who.Run != nil && who.Run.Access {
		t.runBtn.Show()
	} else {
		t.runBtn.Hide()
	}
	t.rebuild()
}

// refresh : de nouvelles mains, ou une étoile synchronisée. Attend que la souris soit au repos.
func (t *handsTab) refresh() {
	left := calm - time.Since(t.lastMove)
	if left <= 0 {
		t.rebuild()
		return
	}
	if !t.waiting {
		t.waiting = true
		later(left, func() {
			t.waiting = false
			t.refresh()
		})
	}
}

func (t *handsTab) rebuild() {
	stars := t.store.All()
	hands := t.hands()
	t.rows = nil
	if t.favOnly {
		recent := map[string]live.Hand{}
		for _, h := range hands {
			recent[h.UID] = h
		}
		for uid, e := range stars {
			h, ok := recent[uid]
			if !ok {
				h, ok = t.parse(e)
			}
			if !ok {
				h = live.Hand{UID: uid, Room: roomOf(uid), PlayedAt: e.StarredAt}
			}
			t.rows = append(t.rows, handRow{hand: h, known: ok, entry: e, star: true})
		}
		slices.SortFunc(t.rows, func(a, b handRow) int {
			if c := b.hand.PlayedAt.Compare(a.hand.PlayedAt); c != 0 {
				return c
			}
			return strings.Compare(a.hand.UID, b.hand.UID)
		})
	} else {
		for _, h := range hands {
			e, star := stars[h.UID]
			t.rows = append(t.rows, handRow{hand: h, known: true, entry: e, star: star})
		}
	}
	t.filterRoom()

	if t.starOff {
		t.notice.SetText(i18n.T("Your LeakPok account does not include starred hands yet."))
	} else if t.starWait {
		t.notice.SetText(i18n.T("LeakPok.com does not receive starred hands yet. Your stars are saved on this computer and will be sent as soon as it does."))
	} else if t.finals && t.mode == api.SyncStarredOnly {
		t.notice.SetText(i18n.T("Star a hand to find it in your Run favorites. Your final tables are sent to Run too, " +
			"after each tournament (see Settings). Hands are sent as your poker room wrote them, screen names included."))
	} else if t.mode == api.SyncStarredOnly {
		t.notice.SetText(i18n.T("Star a hand to find it in your Run favorites. Only starred hands are sent, " +
			"exactly as your poker room wrote them, screen names included."))
	} else {
		t.notice.SetText(i18n.T("Star a hand to find it in your Run favorites. It is sent exactly as your poker " +
			"room wrote it, screen names included."))
	}
	if t.room != "" {
		t.empty.SetText(i18n.T("No hand from %s here.", roomName[t.room]))
	} else if t.favOnly {
		t.empty.SetText(i18n.T("No favorite yet. Click the star of a hand."))
	} else {
		t.empty.SetText(i18n.T("Your tournament hands appear here a few seconds after they end (last 12 hours, for rooms that save each hand on this computer)."))
	}
	if len(t.rows) == 0 {
		t.empty.Show()
	} else {
		t.empty.Hide()
	}

	t.list.Refresh()
	// La sélection suit la main, pas le numéro de ligne. Pas de List.Select : il ferait défiler la
	// liste à chaque main reçue.
	t.showDetail()
}

// filterRoom propose les rooms présentes dans la liste, et ne garde que celle choisie.
func (t *handsTab) filterRoom() {
	var names []string
	for _, r := range t.rows {
		if n := roomName[r.hand.Room]; n != "" && !slices.Contains(names, n) {
			names = append(names, n)
		}
	}
	if n := roomName[t.room]; n != "" && !slices.Contains(names, n) {
		names = append(names, n) // le choix reste, même sans main à montrer
	}
	slices.Sort(names)
	all := i18n.T("All rooms")
	t.rooms.Options = append([]string{all}, names...)
	t.rooms.Selected = all
	if t.room != "" {
		t.rooms.Selected = roomName[t.room]
		t.rows = slices.DeleteFunc(t.rows, func(r handRow) bool { return r.hand.Room != t.room })
	}
	t.rooms.Refresh()
	if len(names) == 0 {
		t.rooms.Hide()
	} else {
		t.rooms.Show()
	}
}

// roomOf : la room d'une étoile venue d'un autre PC, dont seul l'identifiant est connu.
func roomOf(uid string) string {
	room, _, _ := strings.Cut(uid, ":")
	if room == "888" {
		return "888poker"
	}
	return room
}

func (t *handsTab) parse(e starred.Entry) (live.Hand, bool) {
	if h, ok := t.parsed[e.UID]; ok {
		return h, true
	}
	h, ok := live.Parse(e.Raw)
	if ok {
		h.UID = e.UID
		if h.PlayedAt.IsZero() {
			h.PlayedAt = e.StarredAt
		}
		t.parsed[e.UID] = h
	}
	return h, ok
}

func (t *handsTab) current() (handRow, bool) {
	for _, r := range t.rows {
		if r.hand.UID == t.selected {
			return r, true
		}
	}
	return handRow{}, false
}

// pick : une autre main passe dans le panneau du bas ; la saisie en cours est d'abord enregistrée.
func (t *handsTab) pick(uid string) {
	if t.typing != nil {
		t.savePlayers(t.selected)
	}
	t.selected = uid
	t.list.UnselectAll() // le surlignage est celui de la ligne (rowView)
	t.fillPlayers()
	t.rebuild()
}

func (t *handsTab) toggle(uid string) {
	i := slices.IndexFunc(t.rows, func(r handRow) bool { return r.hand.UID == uid })
	if i < 0 || (t.starOff && !t.rows[i].star) {
		return
	}
	t.flip(t.rows[i].hand)
	t.pick(uid)
}

func (t *handsTab) toggleStar(uid string) { t.toggle(uid) }
func (t *handsTab) moved()                { t.lastMove = time.Now() }
func (t *handsTab) left()                 {}

// flip pose ou retire l'étoile d'une main, depuis l'onglet ou la mini-fenêtre.
func (t *handsTab) flip(h live.Hand) {
	_, on := t.store.All()[h.UID]
	if t.starOff && !on {
		return
	}
	var err error
	if on {
		err = t.store.Unstar(h.UID)
	} else {
		err = t.store.Star(h)
		// Table finale : ceux qui restent sont ceux assis à la table.
		if n := len(h.Seat.Names); err == nil && h.Final && n >= 2 && t.store.All()[h.UID].PlayersLeft == nil {
			err = t.store.SetPlayers(h.UID, &n, h.Raw)
		}
	}
	if err != nil {
		t.fail(err)
	}
	t.kick()
	t.refresh()
	if t.flipped != nil {
		t.flipped()
	}
}

// setPlayers : nombre de joueurs restants donné dans la mini-fenêtre.
func (t *handsTab) setPlayers(h live.Hand, n int) {
	if err := t.store.SetPlayers(h.UID, &n, h.Raw); err != nil {
		t.fail(err)
		return
	}
	t.kick()
	t.refresh()
}

func (t *handsTab) fillPlayers() {
	text := ""
	if e, ok := t.store.All()[t.selected]; ok && e.PlayersLeft != nil {
		text = strconv.Itoa(*e.PlayersLeft)
	}
	if t.players.Text != text {
		t.setting = true
		t.players.SetText(text)
		t.setting = false
	}
	t.hint.SetText("")
}

// typed : enregistré peu après la dernière touche, sans bouton à cliquer en pleine partie.
func (t *handsTab) typed() {
	if t.setting {
		return
	}
	if t.typing != nil {
		t.typing.Stop()
	}
	uid := t.selected
	var timer *time.Timer
	timer = time.AfterFunc(700*time.Millisecond, func() {
		fyne.Do(func() {
			if t.typing == timer {
				t.savePlayers(uid)
			}
		})
	})
	t.typing = timer
}

func (t *handsTab) savePlayers(uid string) {
	if t.typing != nil {
		t.typing.Stop()
		t.typing = nil
	}
	var n *int
	if s := strings.TrimSpace(t.players.Text); s != "" {
		v, err := strconv.Atoi(s)
		if err != nil || v < 2 || v > 1_000_000 {
			t.hint.SetText(i18n.T("At least 2"))
			return
		}
		n = &v
	}
	t.hint.SetText("")
	raw := ""
	for _, r := range t.rows {
		if r.hand.UID == uid {
			raw = r.hand.Raw
		}
	}
	if err := t.store.SetPlayers(uid, n, raw); err != nil {
		t.fail(err)
		return
	}
	t.kick()
	t.rebuild()
}

func (t *handsTab) showDetail() {
	r, ok := t.current()
	if !ok {
		t.detail.Hide()
		t.notice.Show()
		return
	}
	t.detail.Show()
	if !t.starOff {
		t.notice.Hide() // place à la liste ; le texte revient quand rien n'est choisi
	}
	text, bad := i18n.T("Click the star to add this hand to your favorites."), false
	if r.star {
		text, bad = starText(r.entry)
		if t.starWait && !bad && r.entry.Pending {
			text = i18n.T("Saved here. It will be sent when LeakPok.com accepts starred hands.")
		}
	}
	t.state.Importance = widget.LowImportance
	if bad {
		t.state.Importance = widget.WarningImportance
	}
	t.state.SetText(text)
	if !r.star || !r.known {
		t.editRow.Hide() // texte de la main absent de ce PC : à modifier sur le site
		return
	}
	t.editRow.Show()
	if r.hand.Spin() { // tous à la table
		t.editRow.Hide()
	}
	// Valeur changée sur le site : affichée, sauf pendant une saisie ici.
	if t.typing == nil && t.hint.Text == "" {
		t.fillPlayers()
	}
}

// starText : où en est l'étoile. bad : elle a été refusée.
func starText(e starred.Entry) (text string, bad bool) {
	switch e.Error {
	case "":
	case "not_holdem", "room_not_supported", "unknown_room":
		return i18n.T("Not accepted: Run does not support this game or room."), true
	default:
		return i18n.T("Not accepted: LeakPok could not read this hand."), true
	}
	if e.Pending {
		if !e.RetryAt.IsZero() {
			return i18n.T("Saved here. LeakPok will try to send it again later."), false
		}
		return i18n.T("Saved here, being sent…"), false
	}
	text = i18n.T("In your Run favorites.")
	switch e.PrizePool {
	case "found":
		text += " " + i18n.T("Prize pool found.")
	case "searching", "waiting_end":
		text += " " + i18n.T("Looking for the prize pool.")
	}
	return text, false
}

func nonEmpty(v ...string) []string {
	return slices.DeleteFunc(v, func(s string) bool { return s == "" })
}

func bbText(v float64, sign bool) string {
	prec := 1
	if v >= 100 || v <= -100 {
		prec = 0
	}
	s := strings.TrimSuffix(strconv.FormatFloat(v, 'f', prec, 64), ".0")
	if s == "-0" {
		s = "0"
	}
	if sign && v > 0 && s != "0" {
		s = "+" + s
	}
	return s + " bb"
}
