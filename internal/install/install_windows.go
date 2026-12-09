//go:build windows

package install

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"github.com/JulienGadanho/leakpok-client/internal/config"
	"github.com/JulienGadanho/leakpok-client/internal/platform"
	"github.com/JulienGadanho/leakpok-client/internal/swap"
	"github.com/JulienGadanho/leakpok-client/internal/update"
	"github.com/JulienGadanho/leakpok-client/internal/version"
)

const uninstallKey = `Software\Microsoft\Windows\CurrentVersion\Uninstall\LeakPok`

// layout : où tout est posé. Les tests en utilisent un sous un dossier temporaire.
type layout struct {
	dir             string // dossier d'installation
	startMenu       string // raccourci du menu Démarrer
	desktop         string // raccourci du bureau
	uninstallKey    string // sous HKCU
	autostart       func(exe string) error
	removeAutostart func() error
	// closeRunning : ferme une instance lancée depuis l'exe installé avant de le remplacer.
	closeRunning func(exe string) error
	swap         swap.Options // reprises sur fichier verrouillé (tests : sans attente réelle)
}

func (l layout) target() string { return filepath.Join(l.dir, exeName) }

func defaultLayout() (layout, error) {
	programs, err := windows.KnownFolderPath(windows.FOLDERID_UserProgramFiles, windows.KF_FLAG_CREATE)
	if err != nil {
		return layout{}, err
	}
	startMenu, err := windows.KnownFolderPath(windows.FOLDERID_Programs, 0)
	if err != nil {
		return layout{}, err
	}
	desktop, err := windows.KnownFolderPath(windows.FOLDERID_Desktop, 0)
	if err != nil {
		return layout{}, err
	}
	return layout{
		dir:             filepath.Join(programs, appName),
		startMenu:       filepath.Join(startMenu, linkName),
		desktop:         filepath.Join(desktop, linkName),
		uninstallKey:    uninstallKey,
		autostart:       platform.SetAutostartFor,
		removeAutostart: func() error { return platform.SetAutostart(false) },
		closeRunning:    func(exe string) error { return platform.CloseInstancesOf(exe, 15*time.Second) },
	}, nil
}

func Supported() bool { return true }

// Eligible : seule une build officielle s'installe. Un exe compilé localement tourne là où il est,
// sauf LEAKPOK_DEV_INSTALL=1 (tester l'installation sans signer).
func Eligible() bool {
	return update.SelfIsRelease() || os.Getenv("LEAKPOK_DEV_INSTALL") == "1"
}

func self() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	return exe
}

// samePath : même fichier, y compris via un nom court 8.3 ou une casse différente.
func samePath(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	if strings.EqualFold(filepath.Clean(a), filepath.Clean(b)) {
		return true
	}
	sa, errA := os.Stat(a)
	sb, errB := os.Stat(b)
	return errA == nil && errB == nil && os.SameFile(sa, sb)
}

// inDir : path est dans le dossier dir (sans sous-dossier).
func inDir(path, dir string) bool {
	return path != "" && samePath(filepath.Dir(path), dir)
}

// ErrInsideInstallFolder : l'exe lancé est déjà dans le dossier d'installation (copie renommée,
// reste d'une mise à jour) : il ne se recopie jamais sur lui-même ni à côté.
var ErrInsideInstallFolder = errors.New("already in the installation folder")

// IsInstalledCopy : l'exe en cours est la copie installée.
func IsInstalledCopy() bool {
	l, err := defaultLayout()
	return err == nil && samePath(self(), l.target())
}

// Options d'une installation.
type Options struct {
	Desktop   bool // raccourci sur le bureau
	Autostart bool // démarrer avec Windows
}

// Install copie l'exe en cours à sa place et crée raccourcis et entrées. Retourne le chemin de la
// copie installée, que l'appelant doit lancer avant de quitter.
func Install(o Options) (string, error) {
	l, err := defaultLayout()
	if err != nil {
		return "", err
	}
	return l.install(self(), o)
}

// install : copie src à sa place, puis raccourcis et entrées. L'exe est posé en premier ; s'il ne
// peut pas l'être, rien d'autre n'est fait et la copie installée existante reste intacte.
func (l layout) install(src string, o Options) (string, error) {
	target := l.target()
	if samePath(src, target) {
		return target, nil
	}
	if inDir(src, l.dir) {
		return "", ErrInsideInstallFolder
	}
	if err := os.MkdirAll(l.dir, 0o755); err != nil {
		return "", err
	}
	// Une instance lancée depuis la copie installée garde son exe ouvert : on lui demande de se
	// fermer avant de la remplacer.
	if l.closeRunning != nil {
		if _, err := os.Stat(target); err == nil {
			if err := l.closeRunning(target); err != nil {
				return "", err
			}
		}
	}
	// Copie à côté puis remplacement en deux temps (swap.File) : la copie installée n'est jamais
	// à moitié écrite. L'antivirus peut garder un .new précédent ouvert : reprises.
	staged := target + ".new"
	if err := swap.Retry(l.swap, func() error { return copyFile(src, staged) }); err != nil {
		os.Remove(staged)
		return "", lockedOr(err)
	}
	if _, err := swap.File(staged, target, l.swap); err != nil {
		return "", err
	}
	if err := createShortcut(l.startMenu, target, "", l.dir, "LeakPok"); err != nil {
		return "", fmt.Errorf("Start menu shortcut: %w", err)
	}
	if o.Desktop {
		if err := createShortcut(l.desktop, target, "", l.dir, "LeakPok"); err != nil {
			return "", fmt.Errorf("desktop shortcut: %w", err)
		}
	}
	if o.Autostart && l.autostart != nil {
		if err := l.autostart(target); err != nil {
			return "", err
		}
	}
	return target, l.register()
}

// lockedOr : une erreur de verrou (antivirus) devient swap.ErrLocked, pour le message affiché.
func lockedOr(err error) error {
	var le *swap.LockedError
	if errors.As(err, &le) || !swap.IsLocked(err) {
		return err
	}
	return &swap.LockedError{Op: "copy the new exe", Err: err}
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		os.Remove(dst)
		return err
	}
	return out.Close()
}

// Register tient à jour l'entrée « Applications installées » (version affichée après une mise à
// jour automatique). Appelé au démarrage de la copie installée.
func Register() error {
	l, err := defaultLayout()
	if err != nil {
		return err
	}
	return l.register()
}

func (l layout) register() error {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, l.uninstallKey, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	target := l.target()
	var sizeKB uint32
	if st, err := os.Stat(target); err == nil {
		sizeKB = uint32(st.Size() / 1024)
	}
	for name, v := range map[string]string{
		"DisplayName":     "LeakPok",
		"DisplayVersion":  version.Version,
		"Publisher":       "SecureMyData",
		"DisplayIcon":     target,
		"InstallLocation": l.dir,
		"UninstallString": `"` + target + `" --uninstall`,
		"URLInfoAbout":    "https://leakpok.com",
	} {
		if err := k.SetStringValue(name, v); err != nil {
			return err
		}
	}
	for name, v := range map[string]uint32{"NoModify": 1, "NoRepair": 1, "EstimatedSize": sizeKB} {
		if err := k.SetDWordValue(name, v); err != nil {
			return err
		}
	}
	return nil
}

// HasDesktopShortcut : l'utilisateur a gardé le raccourci du bureau (conservé à la réinstallation).
func HasDesktopShortcut() bool {
	l, err := defaultLayout()
	if err != nil {
		return false
	}
	_, err = os.Stat(l.desktop)
	return err == nil
}

// Route décide, avant d'ouvrir l'interface, quel exe doit tourner. "" : celui-ci. Sinon le chemin
// de la copie installée, que l'appelant lance avant de quitter ; installed : elle vient d'être
// (ré)installée.
//
//   - copie installée : elle tourne, et remet à jour son entrée et son démarrage avec Windows ;
//   - build non officielle : elle tourne là où elle est ;
//   - copie installée présente et au moins aussi récente : c'est elle qui tourne (double-clic
//     sur un vieux téléchargement) ;
//   - exe plus récent que la copie installée : il la remplace ;
//   - pas encore installé, mais un token est configuré (utilisateur d'une version sans
//     installation, arrivé ici par la mise à jour automatique) : installation sans question,
//     avec les mêmes réglages ;
//   - nouvel utilisateur : l'accueil propose l'installation.
func Route(cfg *config.Config) (next string, installed bool, err error) {
	l, err := defaultLayout()
	if err != nil {
		return "", false, err
	}
	src := self()
	if samePath(src, l.target()) {
		// Restes d'un remplacement précédent (.old que l'ancienne version gardait ouvert).
		swap.Cleanup(src)
		if platform.AutostartEnabled() {
			l.autostart(src)
		}
		l.register() // entrée « Applications installées » : rien de bloquant si elle échoue
		return "", false, nil
	}
	if inDir(src, l.dir) {
		return "", false, nil // copie renommée dans le dossier d'installation : elle tourne telle quelle
	}
	if !Eligible() {
		return "", false, nil
	}
	autostart := platform.AutostartEnabled() || !cfg.AutostartConfigured
	if _, err := os.Stat(l.target()); err == nil {
		if !update.OlderThanSelf(l.target()) {
			return l.target(), false, nil
		}
		next, err := l.install(src, Options{Desktop: HasDesktopShortcut(), Autostart: autostart})
		return next, err == nil, err
	}
	if config.ValidToken(cfg.Token) {
		next, err := l.install(src, Options{Desktop: true, Autostart: autostart})
		return next, err == nil, err
	}
	return "", false, nil
}

// Uninstall retire tout ce que l'installation a posé, plus la configuration locale (elle contient
// le token). Les mains déjà envoyées restent sur leakpok.com.
func Uninstall() error {
	l, err := defaultLayout()
	if err != nil {
		return err
	}
	cfgPath, err := config.Path()
	if err != nil {
		return err
	}
	return l.uninstall(self(), filepath.Dir(cfgPath))
}

func (l layout) uninstall(running, configDir string) error {
	var errs []error
	for _, p := range []string{l.startMenu, l.desktop} {
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	if l.removeAutostart != nil {
		if err := l.removeAutostart(); err != nil {
			errs = append(errs, err)
		}
	}
	if err := registry.DeleteKey(registry.CURRENT_USER, l.uninstallKey); err != nil && !errors.Is(err, registry.ErrNotExist) {
		errs = append(errs, err)
	}
	if configDir != "" {
		if err := os.RemoveAll(configDir); err != nil {
			errs = append(errs, err)
		}
	}
	// Windows interdit d'effacer un exe en cours d'exécution, mais permet de le renommer : il sort
	// du dossier (vers le dossier temporaire, même disque) pour que le dossier disparaisse.
	if samePath(filepath.Dir(running), l.dir) {
		moved := filepath.Join(os.TempDir(), fmt.Sprintf("leakpok-uninstall-%d.exe", os.Getpid()))
		if err := os.Rename(running, moved); err != nil {
			errs = append(errs, err)
		}
	}
	if err := os.RemoveAll(l.dir); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}
