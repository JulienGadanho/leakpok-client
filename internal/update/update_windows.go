//go:build windows

package update

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"
	"unsafe"

	"github.com/JulienGadanho/leakpok-client/internal/swap"
	"github.com/JulienGadanho/leakpok-client/internal/version"
	"golang.org/x/sys/windows"
)

func Supported() bool { return true }

// verifyAuthenticode : signature valide pour Windows (chaîne jusqu'à une racine de confiance,
// usage « signature de code », révocation, horodatage), sans aucune interface.
func verifyAuthenticode(path string) error {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	data := &windows.WinTrustData{
		Size:             uint32(unsafe.Sizeof(windows.WinTrustData{})),
		UIChoice:         windows.WTD_UI_NONE,
		RevocationChecks: windows.WTD_REVOKE_WHOLECHAIN,
		UnionChoice:      windows.WTD_CHOICE_FILE,
		StateAction:      windows.WTD_STATEACTION_VERIFY,
		ProvFlags:        windows.WTD_REVOCATION_CHECK_CHAIN_EXCLUDE_ROOT,
		FileOrCatalogOrBlobOrSgnrOrCert: unsafe.Pointer(&windows.WinTrustFileInfo{
			Size:     uint32(unsafe.Sizeof(windows.WinTrustFileInfo{})),
			FilePath: p,
		}),
	}
	verr := windows.WinVerifyTrustEx(windows.InvalidHWND, &windows.WINTRUST_ACTION_GENERIC_VERIFY_V2, data)
	data.StateAction = windows.WTD_STATEACTION_CLOSE
	windows.WinVerifyTrustEx(windows.InvalidHWND, &windows.WINTRUST_ACTION_GENERIC_VERIFY_V2, data)
	if verr != nil {
		return fmt.Errorf("invalid signature: %w", verr)
	}
	return nil
}

// fileVersion : version x.y.z inscrite dans les ressources de l'exe (versioninfo.json). Elle fait
// partie du fichier signé : elle ne peut pas être modifiée sans invalider la signature.
func fileVersion(path string) (semver, error) {
	size, err := windows.GetFileVersionInfoSize(path, nil)
	if err != nil {
		return semver{}, err
	}
	buf := make([]byte, size)
	if err := windows.GetFileVersionInfo(path, 0, size, unsafe.Pointer(&buf[0])); err != nil {
		return semver{}, err
	}
	var fixed *windows.VS_FIXEDFILEINFO
	var n uint32
	if err := windows.VerQueryValue(unsafe.Pointer(&buf[0]), `\`, unsafe.Pointer(&fixed), &n); err != nil {
		return semver{}, err
	}
	if fixed == nil || n < uint32(unsafe.Sizeof(*fixed)) || fixed.Signature != 0xFEEF04BD {
		return semver{}, errors.New("no version information")
	}
	return semver{int(fixed.FileVersionMS >> 16), int(fixed.FileVersionMS & 0xFFFF), int(fixed.FileVersionLS >> 16)}, nil
}

// verifySignedBy : signature Windows valide ET éditeur SecureMyData.
func verifySignedBy(path string) error {
	if err := verifyAuthenticode(path); err != nil {
		return err
	}
	c, err := peSignerCertificate(path)
	if err != nil {
		return err
	}
	return checkPublisher(c)
}

// verifyUpdateFile : contrôle complet d'un exe téléchargé avant installation.
func verifyUpdateFile(path string, want semver) error {
	if err := verifySignedBy(path); err != nil {
		return err
	}
	got, err := fileVersion(path)
	if err != nil {
		return err
	}
	if got != want {
		return fmt.Errorf("exe reports version %s, release says %s", got, want)
	}
	cur, ok := parseVersion(version.Version)
	if !ok || !got.newerThan(cur) {
		return fmt.Errorf("version %s is not newer than %s", got, version.Version)
	}
	return nil
}

// selfIsReleaseBuild : seul un exe officiel se met à jour. Un build local (non signé) ne doit pas
// être remplacé par la release à l'insu du développeur.
func selfIsReleaseBuild() bool {
	exe, err := os.Executable()
	return err == nil && verifySignedBy(exe) == nil
}

// stagedUpdatePath : l'exe téléchargé est posé à côté de l'exe courant, pour que le remplacement
// soit un simple renommage sur le même volume.
func stagedUpdatePath() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	return exe + ".new", nil
}

// Apply : remplace l'exe courant par staged puis lance la nouvelle version. Windows interdit
// d'écraser un exe en cours d'exécution mais autorise à le renommer : l'ancien devient .old (effacé
// au lancement suivant), avec reprises si l'antivirus analyse encore le fichier téléchargé
// (swap.File). En cas d'échec, tout est remis en place et l'ancienne version continue. L'appelant
// doit quitter dès que Apply a réussi.
func Apply(staged string, startHidden bool) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	old, err := swap.File(staged, exe, swap.Options{})
	if err != nil {
		return err
	}
	args := []string{"--updated"}
	if startHidden {
		args = append(args, "--tray")
	}
	cmd := exec.Command(exe, args...)
	if err := cmd.Start(); err != nil {
		os.Rename(exe, staged)
		os.Rename(old, exe)
		os.Remove(staged)
		return fmt.Errorf("cannot start the new version: %w", err)
	}
	cmd.Process.Release()
	return nil
}

// cleanupUpdateLeftovers : efface l'ancien exe (.old, .old-N) et un téléchargement abandonné
// (.new). L'ancienne instance peut mettre quelques secondes à se terminer : on réessaie un moment.
func cleanupUpdateLeftovers() {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	for i := 0; i < 30; i++ {
		swap.Cleanup(exe)
		if err := os.Remove(exe + ".new"); err != nil && !errors.Is(err, os.ErrNotExist) {
			time.Sleep(time.Second)
			continue
		}
		if left, _ := filepath.Glob(exe + ".old*"); len(left) == 0 {
			return
		}
		time.Sleep(time.Second)
	}
}

// SelfIsRelease : l'exe en cours est une build officielle signée SecureMyData.
func SelfIsRelease() bool { return selfIsReleaseBuild() }

// OlderThanSelf : la version écrite dans l'exe path est antérieure à celle qui tourne. Un exe
// illisible ou sans version compte comme plus ancien (il sera remplacé).
func OlderThanSelf(path string) bool {
	got, err := fileVersion(path)
	if err != nil {
		return true
	}
	cur, ok := parseVersion(version.Version)
	return ok && cur.newerThan(got)
}
