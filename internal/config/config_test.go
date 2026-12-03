package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestNormalizeBaseURL(t *testing.T) {
	cases := []struct {
		in, want string
		changed  bool
	}{
		{"https://leakpok.com", DefaultBaseURL, false},
		{"https://LEAKPOK.com/", DefaultBaseURL, true},
		{"https://leakpok.com/", DefaultBaseURL, true},
		{"http://leakpok.com", DefaultBaseURL, true},
		{"http://localhost:8080", "http://localhost:8080", false},
		{"http://127.0.0.1:8080", "http://127.0.0.1:8080", false},
		{"http://[::1]:8080", "http://[::1]:8080", false},
		{"http://localhost.evil.com", DefaultBaseURL, true},
		{"http://127.0.0.1.evil.com", DefaultBaseURL, true},
		{"https://leakpok.com.evil.com", DefaultBaseURL, true},
		{"https://evilleakpok.com", DefaultBaseURL, true},
		{"https://user@leakpok.com", DefaultBaseURL, true},
		{"https://user:pw@leakpok.com", DefaultBaseURL, true},
		{"https://evil.com", DefaultBaseURL, true},
		{"https://staging.example.com", DefaultBaseURL, true},
		{"https://leakpok.com/api", DefaultBaseURL, true},
		{"https://leakpok.com/?x=1", DefaultBaseURL, true},
		{"https://leakpok.com/#x", DefaultBaseURL, true},
		{"https://leakpok.com:8443", DefaultBaseURL, true},
		{"ftp://leakpok.com", DefaultBaseURL, true},
		{"leakpok.com", DefaultBaseURL, true},
		{"http://203.0.113.7", DefaultBaseURL, true},
		{"https://203.0.113.7:8443/", DefaultBaseURL, true},
		{"", DefaultBaseURL, true},
	}
	for _, c := range cases {
		got, changed := normalizeBaseURL(c.in)
		if got != c.want || changed != c.changed {
			t.Errorf("normalizeBaseURL(%q) = %q, %v ; want %q, %v", c.in, got, changed, c.want, c.changed)
		}
	}
}

// Écriture atomique : pas de fichier temporaire laissé, mode 0600 hors Windows.
func TestSaveAtomic(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("APPDATA", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	if err := Save(&Config{BaseURL: DefaultBaseURL, Language: "fr"}); err != nil {
		t.Fatal(err)
	}
	if err := Save(&Config{BaseURL: DefaultBaseURL, Language: "es"}); err != nil {
		t.Fatal(err)
	}
	c, err := Load()
	if err != nil || c.Language != "es" {
		t.Fatalf("reload: %+v %v", c, err)
	}
	entries, _ := os.ReadDir(filepath.Join(dir, "LeakPok"))
	if len(entries) != 1 {
		t.Fatalf("leftover files: %v", entries)
	}
}

// Un autre token peut viser un autre compte ou format : tout est revérifié.
func TestSetTokenResets(t *testing.T) {
	ts := time.Now().Format(time.RFC3339)
	cfg := &Config{Token: "lfu_a", LastSend: ts, LastFullCheck: ts, SentFolders: []string{"x"}}
	cfg.SetToken("lfu_a")
	if cfg.LastSend == "" {
		t.Fatal("same token must keep the state")
	}
	cfg.SetToken("lfu_b")
	if cfg.Token != "lfu_b" || cfg.LastSend != "" || cfg.LastFullCheck != "" || cfg.SentFolders != nil {
		t.Fatalf("state not reset: %+v", cfg)
	}
}
