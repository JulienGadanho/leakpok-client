package config

import (
	"testing"
	"time"
)

func TestNormalizeBaseURL(t *testing.T) {
	cases := []struct {
		in, want string
		changed  bool
	}{
		{"", DefaultBaseURL, true},
		{"https://leakpok.com", DefaultBaseURL, false},
		{"https://leakpok.com/", DefaultBaseURL, true},
		{"http://leakpok.com", DefaultBaseURL, true},
		{"http://203.0.113.7", DefaultBaseURL, true},
		{"https://203.0.113.7", DefaultBaseURL, true},
		{"https://203.0.113.7:8443/", DefaultBaseURL, true},
		{"http://localhost:8080", "http://localhost:8080", false},
		{"http://127.0.0.1:8080", "http://127.0.0.1:8080", false},
		{"https://staging.example.com", "https://staging.example.com", false},
	}
	for _, c := range cases {
		got, changed := normalizeBaseURL(c.in)
		if got != c.want || changed != c.changed {
			t.Errorf("normalizeBaseURL(%q) = %q, %v ; attendu %q, %v", c.in, got, changed, c.want, c.changed)
		}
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
