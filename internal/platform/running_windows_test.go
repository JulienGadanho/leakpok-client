//go:build windows

package platform

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// Processus auxiliaire : ce binaire de test, relancé depuis une copie, qui attend (et écoute
// éventuellement la demande d'arrêt).
func TestMain(m *testing.M) {
	switch os.Getenv("LEAKPOK_TEST_HELPER") {
	case "listen":
		quitEventName = os.Getenv("LEAKPOK_TEST_QUIT_EVENT")
		done := make(chan struct{})
		ListenQuit(func() { close(done) })
		select {
		case <-done:
		case <-time.After(30 * time.Second):
		}
		os.Exit(0)
	case "deaf":
		time.Sleep(30 * time.Second)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func startHelper(t *testing.T, mode, event string) (string, *exec.Cmd) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(t.TempDir(), "leakpok-agent.exe")
	in, _ := os.Open(self)
	out, _ := os.Create(exe)
	io.Copy(out, in)
	in.Close()
	out.Close()
	cmd := exec.Command(exe, "-test.run=^$")
	cmd.Env = append(os.Environ(), "LEAKPOK_TEST_HELPER="+mode, "LEAKPOK_TEST_QUIT_EVENT="+event)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cmd.Process.Kill(); cmd.Wait() })
	// L'auxiliaire doit avoir créé son événement avant qu'on le signale.
	for i := 0; i < 50 && len(runningFrom(exe)) == 0; i++ {
		time.Sleep(100 * time.Millisecond)
	}
	time.Sleep(500 * time.Millisecond)
	return exe, cmd
}

func useTestQuitEvent(t *testing.T) string {
	prev := quitEventName
	quitEventName = fmt.Sprintf(`Local\LeakPokQuitTest-%d`, os.Getpid())
	t.Cleanup(func() { quitEventName = prev })
	return quitEventName
}

// Une instance lancée depuis l'exe à remplacer se ferme à la demande.
func TestCloseInstancesListening(t *testing.T) {
	ev := useTestQuitEvent(t)
	exe, _ := startHelper(t, "listen", ev)
	if n := len(runningFrom(exe)); n != 1 {
		t.Fatalf("found %d instance(s), want 1", n)
	}
	if err := CloseInstancesOf(exe, 10*time.Second); err != nil {
		t.Fatal(err)
	}
	if n := len(runningFrom(exe)); n != 0 {
		t.Fatalf("%d instance(s) still running", n)
	}
}

// Une instance qui n'écoute pas (ancienne version, ligne de commande) : délai dépassé.
func TestCloseInstancesDeaf(t *testing.T) {
	ev := useTestQuitEvent(t)
	exe, _ := startHelper(t, "deaf", ev)
	if err := CloseInstancesOf(exe, 300*time.Millisecond); !errors.Is(err, ErrStillRunning) {
		t.Fatalf("err = %v, want ErrStillRunning", err)
	}
}

// Rien ne tourne depuis cet emplacement (ni ce processus lui-même) : rien à faire.
func TestCloseInstancesNone(t *testing.T) {
	self, _ := os.Executable()
	if err := CloseInstancesOf(filepath.Join(t.TempDir(), "leakpok-agent.exe"), time.Second); err != nil {
		t.Fatal(err)
	}
	if n := len(runningFrom(self)); n != 0 {
		t.Fatalf("own process counted: %d", n)
	}
}
