package main

import "testing"

func TestNormalizeBaseURL(t *testing.T) {
	cases := []struct {
		in, want string
		changed  bool
	}{
		{"", defaultBaseURL, true},
		{"https://leakpok.com", defaultBaseURL, false},
		{"https://leakpok.com/", defaultBaseURL, true},
		{"http://leakpok.com", defaultBaseURL, true},
		{"http://203.0.113.7", defaultBaseURL, true},
		{"https://203.0.113.7", defaultBaseURL, true},
		{"https://203.0.113.7:8443/", defaultBaseURL, true},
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
