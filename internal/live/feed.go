package live

import (
	"context"
	"io"
	"io/fs"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/JulienGadanho/leakpok-client/internal/config"
	"github.com/JulienGadanho/leakpok-client/internal/hh"
)

const (
	// pollEvery : relecture des fichiers déjà connus (une main apparaît en 2 à 3 secondes).
	pollEvery = 2500 * time.Millisecond
	// walkEvery : recherche de nouveaux fichiers (nouvelle table). Le parcours d'un gros dossier
	// coûte plus cher qu'une relecture, d'où un rythme plus lent.
	walkEvery = 15 * time.Second
	// Window : ancienneté des mains affichées.
	Window = 12 * time.Hour
	// settle : une dernière main sans ligne vide finale est prise quand le fichier ne bouge plus.
	settle = 5 * time.Second
	// maxRead : au premier passage, seule la fin d'un très gros fichier est lue.
	maxRead  = 16 << 20
	maxHands = 5000
)

type tail struct {
	offset  int64 // début de ce qui n'a pas encore été rendu
	size    int64
	changed time.Time // dernière fois que la taille a bougé
	waiting bool      // une main sans fin nette attend que le fichier se stabilise
}

// Feed suit les fichiers de mains des dossiers surveillés. Hands peut être appelé de partout.
type Feed struct {
	folders  func() []config.Folder
	onChange func()

	files    map[string]*tail // goroutine de Run uniquement
	lastWalk time.Time

	mu    sync.Mutex
	hands []Hand // la plus récente d'abord
	seen  map[string]bool
	last  map[string]time.Time // par room
}

// NewFeed : onChange est appelé depuis la goroutine de Run à chaque nouvelle main.
func NewFeed(folders func() []config.Folder, onChange func()) *Feed {
	return &Feed{folders: folders, onChange: onChange, files: map[string]*tail{}, seen: map[string]bool{},
		last: map[string]time.Time{}}
}

// Hands : les mains des 12 dernières heures, la plus récente d'abord.
func (f *Feed) Hands() []Hand {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.hands)
}

// LastPlayed : quand la dernière main lue s'est jouée, rooms de skip mises à part. Zéro : aucune depuis
// le lancement.
func (f *Feed) LastPlayed(skip map[string]bool) time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	var last time.Time
	for room, at := range f.last {
		if !skip[room] && at.After(last) {
			last = at
		}
	}
	return last
}

func (f *Feed) Run(ctx context.Context) {
	t := time.NewTicker(pollEvery)
	defer t.Stop()
	for {
		if f.poll(ctx, time.Now()) && f.onChange != nil {
			f.onChange()
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// poll : un passage. true si la liste a changé.
func (f *Feed) poll(ctx context.Context, now time.Time) bool {
	if now.Sub(f.lastWalk) >= walkEvery {
		f.lastWalk = now
		alive := map[string]bool{}
		for _, dir := range f.folders() {
			hh.Walk(ctx, dir.Path, false, now.Add(-Window), now, func(path string, info fs.FileInfo) error {
				if info.ModTime().Before(now.Add(-Window)) {
					return nil // archive recopiée : fichier récent, mains anciennes
				}
				if low := strings.ToLower(path); strings.HasSuffix(low, ".txt") || strings.HasSuffix(low, ".xml") {
					alive[path] = true
					if f.files[path] == nil {
						f.files[path] = &tail{}
					}
				}
				return nil
			})
		}
		if ctx.Err() != nil {
			return false
		}
		for path := range f.files {
			if !alive[path] { // plus actif, ou dossier retiré
				delete(f.files, path)
			}
		}
	}
	var fresh []Hand
	last := map[string]time.Time{}
	for path, t := range f.files {
		if ctx.Err() != nil {
			break
		}
		hands, written := t.read(path, now)
		for _, h := range hands {
			// Un fichier recopié est récent mais ses mains sont vieilles, et une heure sans fuseau peut se
			// tromper vers l'avant : la plus ancienne des deux dates, sauf si la main est « dans le futur ».
			played := written
			if h.PlayedAt.Before(played) {
				played = h.PlayedAt
			}
			if played.After(last[h.Room]) {
				last[h.Room] = played
			}
		}
		// Sans attendre la fin du passage : de gros fichiers peuvent n'avoir que quelques mains récentes.
		for _, h := range hands {
			if !h.PlayedAt.Before(now.Add(-Window)) {
				fresh = append(fresh, h)
			}
		}
	}
	return f.add(fresh, last, now)
}

func (f *Feed) add(fresh []Hand, last map[string]time.Time, now time.Time) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for room, at := range last {
		if at.After(f.last[room]) {
			f.last[room] = at
		}
	}
	oldest := now.Add(-Window)
	changed := false
	for _, h := range fresh {
		if h.PlayedAt.Before(oldest) || f.seen[h.UID] {
			continue
		}
		f.seen[h.UID] = true
		f.hands = append(f.hands, h)
		changed = true
	}
	if changed {
		slices.SortStableFunc(f.hands, func(a, b Hand) int { return b.PlayedAt.Compare(a.PlayedAt) })
	}
	keep := len(f.hands)
	for keep > 0 && (keep > maxHands || f.hands[keep-1].PlayedAt.Before(oldest)) {
		keep--
		delete(f.seen, f.hands[keep].UID)
		changed = true
	}
	clear(f.hands[keep:])
	f.hands = f.hands[:keep]
	if changed {
		finals := finalNow(f.hands)
		for i := range f.hands {
			f.hands[i].Final = finals[f.hands[i].UID]
		}
	}
	return changed
}

// read rend les mains terminées depuis le passage précédent, et la date d'écriture du fichier.
func (t *tail) read(path string, now time.Time) ([]Hand, time.Time) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, time.Time{}
	}
	size := info.Size()
	if size < t.offset { // fichier réécrit ou tronqué : on repart du début (doublons écartés par uid)
		t.offset, t.size = 0, 0
	}
	if size != t.size {
		t.size, t.changed = size, now
	} else if !t.waiting || now.Sub(t.changed) < settle {
		return nil, time.Time{}
	}
	xml := strings.HasSuffix(strings.ToLower(path), ".xml")
	if xml {
		t.offset = 0 // iPoker réécrit tout le fichier, en-tête compris : doublons écartés par uid
	}
	data, start := readFrom(path, t.offset)
	if data == nil {
		t.size = -1 // verrouillé par la room ou l'antivirus : on réessaie au passage suivant
		return nil, time.Time{}
	}
	var blocks []string
	if xml {
		blocks = splitIPoker(string(data))
	} else {
		var used int
		blocks, used, t.waiting = split(data, now.Sub(t.changed) >= settle)
		t.offset = start + int64(used)
	}
	var out []Hand
	for _, b := range blocks {
		if h, ok := Parse(b); ok {
			if h.PlayedAt.IsZero() {
				h.PlayedAt = info.ModTime()
			}
			out = append(out, h)
		}
	}
	return out, info.ModTime()
}

// readFrom : le contenu depuis offset et la position réelle de son début ; nil si le fichier ne se lit
// pas. D'un reste plus gros que maxRead, seule la fin est lue.
func readFrom(path string, offset int64) ([]byte, int64) {
	f, err := os.Open(path)
	if err != nil {
		return nil, 0
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, 0
	}
	start := max(offset, info.Size()-maxRead)
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		return nil, 0
	}
	data, err := io.ReadAll(io.LimitReader(f, maxRead))
	if err != nil {
		return nil, 0
	}
	return data, start // ReadAll ne rend jamais nil sans erreur
}

// split découpe data en mains terminées. used : octets consommés (le reste sera relu). Une main est
// terminée quand son récapitulatif est suivi d'une ligne vide ou d'une autre main ; settled accepte
// aussi une dernière main sans ligne vide. waiting : il en reste une dans ce cas.
func split(data []byte, settled bool) (blocks []string, used int, waiting bool) {
	heads := headerRE.FindAllIndex(data, -1)
	for i, h := range heads {
		end, last := len(data), i == len(heads)-1
		if !last {
			end = heads[i+1][0]
		}
		block := string(data[h[0]:end])
		sum := ended(block)
		if sum < 0 {
			if last {
				return blocks, h[0], false // main en cours d'écriture
			}
			used = end
			continue // interrompue (la room a été coupée)
		}
		if cut := blankRE.FindStringIndex(block[sum:]); cut != nil {
			block = block[:sum+cut[0]]
			// Rien n'est consommé au-delà de la ligne vide : l'en-tête suivant peut être à moitié écrit.
			used = h[0] + sum + cut[1]
			if !last {
				used = end
			}
		} else if last && !settled {
			return blocks, h[0], true
		} else {
			used = end
		}
		blocks = append(blocks, block)
	}
	return blocks, used, false
}
