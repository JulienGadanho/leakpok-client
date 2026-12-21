package api

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestModeFailsSafe(t *testing.T) {
	for in, want := range map[SyncMode]SyncMode{
		SyncFull: SyncFull, SyncFirstImport: SyncFirstImport, SyncStarredOnly: SyncStarredOnly, "": "", "everything": "",
	} {
		if got := (&WhoAmI{Sync: &Sync{Mode: in}}).Mode(); got != want {
			t.Errorf("Mode(%q) = %q, want %q", in, got, want)
		}
	}
	if (&WhoAmI{}).Mode() != "" || (*WhoAmI)(nil).Mode() != "" {
		t.Error("a missing mode must never allow an upload")
	}
}

func TestSameSite(t *testing.T) {
	const base = "https://leakpok.com"
	if u := SameSite(base, "https://leakpok.com/run/app/favoris"); u == "" {
		t.Error("own page refused")
	}
	for _, bad := range []string{"", "http://leakpok.com/x", "https://leakpok.com.evil.com/x", "https://a@leakpok.com/x",
		"file:///C:/x.exe", "https://evil.com", "/run"} {
		if u := SameSite(base, bad); u != "" {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestImportFinishAndRateLimit(t *testing.T) {
	limited := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if limited {
			w.Header().Set("Retry-After", "90")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		if r.Method != "POST" || r.URL.Path != "/api/hh/import/finish" {
			t.Errorf("%s %s", r.Method, r.URL.Path)
		}
		w.Write([]byte(`{"sync":{"mode":"starred_only","reason":"free_import_done"}}`))
	}))
	defer srv.Close()
	c := NewClient(srv.URL, "lfu_test_token")
	s, err := c.FinishImport()
	if err != nil || s == nil || s.Mode != SyncStarredOnly {
		t.Fatalf("%+v, %v", s, err)
	}
	limited = true
	var limit *RateLimitError
	if _, err := c.FinishImport(); !errors.As(err, &limit) || limit.After != 90*time.Second {
		t.Fatalf("err = %v", err)
	}
}
