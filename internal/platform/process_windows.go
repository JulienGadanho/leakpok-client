//go:build windows

package platform

import (
	"os/exec"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

// Launch démarre exe avec args et n'attend pas sa fin (relance, copie installée, désinstallation).
func Launch(exe string, args ...string) error {
	cmd := exec.Command(exe, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.DETACHED_PROCESS}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

// Demande d'arrêt adressée à l'instance en cours (désinstallation) : un événement nommé de la
// session, que l'instance GUI attend en tâche de fond.
// Variable : les tests prennent un nom à eux, pour ne jamais fermer un LeakPok réellement lancé.
var quitEventName = `Local\LeakPokQuit`

// ListenQuit appelle onQuit quand une désinstallation demande l'arrêt.
func ListenQuit(onQuit func()) {
	name, err := windows.UTF16PtrFromString(quitEventName)
	if err != nil {
		return
	}
	h, err := windows.CreateEvent(nil, 1, 0, name)
	if err != nil {
		return
	}
	go func() {
		if ev, _ := windows.WaitForSingleObject(h, windows.INFINITE); ev == windows.WAIT_OBJECT_0 {
			onQuit()
		}
	}()
}

// RequestQuit signale l'arrêt à l'instance en cours, s'il y en a une, et lui laisse le temps de
// se fermer (le mutex d'instance se libère alors).
func RequestQuit(wait time.Duration) {
	if signalQuit() {
		instanceGone(wait)
	}
}

// signalQuit : demande l'arrêt à l'instance qui écoute. false : aucune n'écoute.
func signalQuit() bool {
	name, err := windows.UTF16PtrFromString(quitEventName)
	if err != nil {
		return false
	}
	h, err := windows.OpenEvent(windows.EVENT_MODIFY_STATE, false, name)
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	return windows.SetEvent(h) == nil
}

// instanceGone attend que le mutex d'instance disparaisse.
func instanceGone(wait time.Duration) {
	name, err := windows.UTF16PtrFromString(instanceMutexName)
	if err != nil {
		return
	}
	deadline := time.Now().Add(wait)
	for time.Now().Before(deadline) {
		h, err := windows.OpenMutex(windows.SYNCHRONIZE, false, name)
		if err != nil {
			return
		}
		windows.CloseHandle(h)
		time.Sleep(200 * time.Millisecond)
	}
}
