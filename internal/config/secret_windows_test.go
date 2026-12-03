//go:build windows

package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const testToken = "lfu_0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func TestProtectRoundTrip(t *testing.T) {
	enc, err := protectToken(testToken)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(enc, "lfu_") || enc == "" {
		t.Fatalf("blob looks like plaintext: %q", enc)
	}
	got, err := unprotectToken(enc)
	if err != nil || got != testToken {
		t.Fatalf("round trip: %q %v", got, err)
	}
}

// configDir : une config isolée dans un dossier temporaire (%APPDATA% de test).
func configDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("APPDATA", dir)
	if err := os.MkdirAll(filepath.Join(dir, "LeakPok"), 0o700); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(dir, "LeakPok", "config.json")
}

func readRaw(t *testing.T, p string) map[string]any {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// Un config.json d'une version précédente, token en clair : au chargement il est chiffré, le
// champ en clair est vidé sur le disque, et le token reste utilisable.
func TestPlaintextTokenMigrated(t *testing.T) {
	p := configDir(t)
	os.WriteFile(p, []byte(`{"token":"`+testToken+`","base_url":"https://leakpok.com","account":"MTT · j***@x.com"}`), 0o600)

	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if c.Token != testToken {
		t.Fatalf("token lost in memory: %q", c.Token)
	}
	raw := readRaw(t, p)
	if raw["token"] != "" {
		t.Fatalf("plaintext token still on disk: %v", raw["token"])
	}
	if enc, _ := raw["token_dpapi"].(string); enc == "" {
		t.Fatal("token_dpapi not written")
	}
	if b, _ := os.ReadFile(p); strings.Contains(string(b), "lfu_") {
		t.Fatal("token visible in config.json")
	}
	// Relecture : le token chiffré se déchiffre.
	c, err = Load()
	if err != nil || c.Token != testToken {
		t.Fatalf("reload: %q %v", c.Token, err)
	}
}

// Blob corrompu (ou config venue d'un autre utilisateur) : non relié, sans panique ni erreur.
func TestCorruptedBlobNotLinked(t *testing.T) {
	p := configDir(t)
	for _, blob := range []string{"bm90IGEgZHBhcGkgYmxvYg==", "%%%not base64%%%", "AAAA"} {
		os.WriteFile(p, []byte(`{"token":"","token_dpapi":"`+blob+`","base_url":"https://leakpok.com","account":"MTT · j***@x.com"}`), 0o600)
		c, err := Load()
		if err != nil {
			t.Fatalf("%q: %v", blob, err)
		}
		if c.Token != "" || !c.TokenUnreadable || c.Account != "" {
			t.Fatalf("%q: should be not linked: %+v", blob, c)
		}
	}
}

// Délier : le blob disparaît du disque.
func TestUnlinkClearsBlob(t *testing.T) {
	p := configDir(t)
	if err := Save(&Config{Token: testToken, BaseURL: DefaultBaseURL}); err != nil {
		t.Fatal(err)
	}
	if enc, _ := readRaw(t, p)["token_dpapi"].(string); enc == "" {
		t.Fatal("token not stored")
	}
	if err := Save(&Config{BaseURL: DefaultBaseURL}); err != nil {
		t.Fatal(err)
	}
	if _, ok := readRaw(t, p)["token_dpapi"]; ok {
		t.Fatal("blob kept after unlink")
	}
}
