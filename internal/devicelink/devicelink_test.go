package devicelink

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/JulienGadanho/leakpok-client/internal/api"
)

const (
	secretDeviceCode = "dc_SECRET_device_code_do_not_log_0123456789"
	testToken        = "lfu_0123456789abcdef0123456789abcdef"
)

// reply : une réponse scriptée de /api/device/poll. status 0 : couper la connexion (erreur réseau).
type reply struct {
	status int
	body   string
	header map[string]string
}

// script : serveur httptest qui rejoue les réponses dans l'ordre et note les appels.
type script struct {
	mu      sync.Mutex
	replies []reply
	calls   int
	bodies  []string
	authHdr []string
}

func newServer(t *testing.T, replies ...reply) (*script, *api.Client) {
	t.Helper()
	s := &script{replies: replies}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		b, _ := io.ReadAll(r.Body)
		s.bodies = append(s.bodies, string(b))
		s.authHdr = append(s.authHdr, r.Header.Get("Authorization"))
		if r.URL.Path != "/api/device/poll" || len(s.replies) == 0 {
			w.WriteHeader(http.StatusTeapot)
			return
		}
		rep := s.replies[0]
		if len(s.replies) > 1 {
			s.replies = s.replies[1:]
		}
		s.calls++
		if rep.status == 0 {
			hj, _ := w.(http.Hijacker)
			conn, _, _ := hj.Hijack()
			conn.Close()
			return
		}
		for k, v := range rep.header {
			w.Header().Set(k, v)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(rep.status)
		io.WriteString(w, rep.body)
	}))
	t.Cleanup(srv.Close)
	return s, api.NewClient(srv.URL, "")
}

func pending(interval int) reply {
	return reply{status: 400, body: fmt.Sprintf(`{"error":"authorization_pending","interval":%d}`, interval)}
}

func errReply(code string) reply {
	return reply{status: 400, body: `{"error":"` + code + `"}`}
}

func success() reply {
	return reply{status: 200, body: `{"token":"` + testToken + `","account_label":"j***@x.com","format":"mtt","device_name":"PC"}`}
}

// clock : horloge factice ; Sleep avance le temps et note chaque attente.
type clock struct {
	t      time.Time
	sleeps []time.Duration
	logs   []string
	onPoll func(n int) // appelé à chaque attente, pour annuler en cours de route
}

func (c *clock) opts() Options {
	return Options{
		Now: func() time.Time { return c.t },
		Sleep: func(ctx context.Context, d time.Duration) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			c.sleeps = append(c.sleeps, d)
			if c.onPoll != nil {
				c.onPoll(len(c.sleeps))
			}
			c.t = c.t.Add(d)
			return ctx.Err()
		},
		Logf: func(f string, a ...any) { c.logs = append(c.logs, fmt.Sprintf(f, a...)) },
	}
}

func start(expires, interval int) *api.DeviceStart {
	return &api.DeviceStart{DeviceCode: secretDeviceCode, UserCode: "BCDF-GHJK", ExpiresIn: expires, Interval: interval}
}

func secs(ns ...int) []time.Duration {
	out := make([]time.Duration, len(ns))
	for i, n := range ns {
		out[i] = time.Duration(n) * time.Second
	}
	return out
}

func sameSleeps(t *testing.T, got, want []time.Duration) {
	t.Helper()
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("sleeps = %v, want %v", got, want)
	}
}

func TestPendingThenSuccess(t *testing.T) {
	s, c := newServer(t, pending(3), pending(3), success())
	ck := &clock{t: time.Unix(1e9, 0)}
	r := Wait(context.Background(), c, start(600, 3), ck.opts())
	if r.Outcome != Linked || r.Token != testToken || r.AccountLabel != "j***@x.com" || r.Format != "mtt" {
		t.Fatalf("result = %+v", r)
	}
	if s.calls != 3 {
		t.Fatalf("calls = %d, want 3 (token received once, no extra poll)", s.calls)
	}
	sameSleeps(t, ck.sleeps, secs(3, 3, 3))
	for i, b := range s.bodies {
		if !strings.Contains(b, secretDeviceCode) {
			t.Fatalf("poll %d: device_code not sent: %s", i, b)
		}
		if s.authHdr[i] != "" {
			t.Fatalf("poll %d: Authorization header sent", i)
		}
	}
}

func TestPendingIntervalHonoured(t *testing.T) {
	_, c := newServer(t, pending(7), success())
	ck := &clock{t: time.Unix(1e9, 0)}
	if r := Wait(context.Background(), c, start(600, 3), ck.opts()); r.Outcome != Linked {
		t.Fatalf("result = %+v", r)
	}
	sameSleeps(t, ck.sleeps, secs(3, 7))
}

func TestSlowDown(t *testing.T) {
	_, c := newServer(t,
		reply{status: 400, body: `{"error":"slow_down","interval":8}`},
		reply{status: 400, body: `{"error":"slow_down"}`}, // sans intervalle : +5 s
		success())
	ck := &clock{t: time.Unix(1e9, 0)}
	if r := Wait(context.Background(), c, start(600, 3), ck.opts()); r.Outcome != Linked {
		t.Fatalf("result = %+v", r)
	}
	sameSleeps(t, ck.sleeps, secs(3, 8, 13))
}

func TestTerminalErrors(t *testing.T) {
	for _, tc := range []struct {
		code string
		want Outcome
	}{
		{"access_denied", Denied},
		{"expired_token", Expired},
		{"invalid_grant", Expired},
		{"unsupported_grant_type", Failed},
	} {
		t.Run(tc.code, func(t *testing.T) {
			s, c := newServer(t, pending(3), errReply(tc.code))
			ck := &clock{t: time.Unix(1e9, 0)}
			r := Wait(context.Background(), c, start(600, 3), ck.opts())
			if r.Outcome != tc.want || r.Token != "" {
				t.Fatalf("result = %+v, want outcome %d", r, tc.want)
			}
			if s.calls != 2 {
				t.Fatalf("calls = %d, polling must stop", s.calls)
			}
		})
	}
}

func TestDeadline(t *testing.T) {
	// Toujours en attente : on s'arrête à expires_in, sans dépasser.
	s, c := newServer(t, pending(3))
	ck := &clock{t: time.Unix(1e9, 0)}
	t0 := ck.t
	r := Wait(context.Background(), c, start(10, 3), ck.opts())
	if r.Outcome != Expired || r.Token != "" {
		t.Fatalf("result = %+v", r)
	}
	if got := ck.t.Sub(t0); got != 10*time.Second {
		t.Fatalf("stopped after %s, want exactly 10s", got)
	}
	if s.calls != 3 {
		t.Fatalf("calls = %d, want 3 (at 3s, 6s, 9s)", s.calls)
	}
	sameSleeps(t, ck.sleeps, secs(3, 3, 3, 1))
}

func TestBackoffOnServerAndNetworkErrors(t *testing.T) {
	_, c := newServer(t,
		reply{status: 500, body: `oops`},
		reply{status: 0}, // connexion coupée
		reply{status: 502},
		reply{status: 503, body: `{"error":"temporarily_unavailable"}`},
		reply{status: 500},
		pending(3), // le retour à la normale remet le délai à zéro
		reply{status: 503, body: `{"error":"temporarily_unavailable","retry_after":20}`},
		success())
	ck := &clock{t: time.Unix(1e9, 0)}
	var lost int
	o := ck.opts()
	o.OnProgress = func(p Progress, _ time.Duration) {
		if p == ConnectionLost {
			lost++
		}
	}
	if r := Wait(context.Background(), c, start(600, 3), o); r.Outcome != Linked {
		t.Fatalf("result = %+v", r)
	}
	//                 1er  500 net 502 503 500 pending 503(retry 20)
	sameSleeps(t, ck.sleeps, secs(3, 3, 6, 12, 24, 30, 3, 20))
	if lost != 6 {
		t.Fatalf("ConnectionLost reported %d times, want 6", lost)
	}
}

func TestRateLimitedRetryAfter(t *testing.T) {
	_, c := newServer(t,
		reply{status: 429, header: map[string]string{"Retry-After": "42"}},
		reply{status: 429, body: `<html>proxy</html>`}, // sans Retry-After : 10 s
		success())
	ck := &clock{t: time.Unix(1e9, 0)}
	if r := Wait(context.Background(), c, start(600, 3), ck.opts()); r.Outcome != Linked {
		t.Fatalf("result = %+v", r)
	}
	sameSleeps(t, ck.sleeps, secs(3, 42, 10))
}

func TestCancel(t *testing.T) {
	s, c := newServer(t, pending(3))
	ctx, cancel := context.WithCancel(context.Background())
	ck := &clock{t: time.Unix(1e9, 0)}
	ck.onPoll = func(n int) {
		if n == 3 {
			cancel()
		}
	}
	r := Wait(ctx, c, start(600, 3), ck.opts())
	if r.Outcome != Cancelled || r.Token != "" {
		t.Fatalf("result = %+v", r)
	}
	if s.calls != 2 {
		t.Fatalf("calls = %d, want 2 (no poll after cancel)", s.calls)
	}
}

func TestCancelRealSleep(t *testing.T) {
	_, c := newServer(t, pending(3))
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	t0 := time.Now()
	r := Wait(ctx, c, start(600, 3), Options{})
	if r.Outcome != Cancelled {
		t.Fatalf("result = %+v", r)
	}
	if time.Since(t0) > 2*time.Second {
		t.Fatal("cancel did not interrupt the wait")
	}
}

// Le device_code et le token ne passent jamais dans le journal, quel que soit le chemin suivi.
func TestSecretsNeverLogged(t *testing.T) {
	_, c := newServer(t,
		pending(3),
		reply{status: 400, body: `{"error":"slow_down","interval":8}`},
		reply{status: 500},
		reply{status: 0},
		reply{status: 429},
		reply{status: 400, body: `{"error":"weird"}`})
	ck := &clock{t: time.Unix(1e9, 0)}
	r := Wait(context.Background(), c, start(600, 3), ck.opts())
	_, c2 := newServer(t, success())
	ck2 := &clock{t: time.Unix(1e9, 0)}
	r2 := Wait(context.Background(), c2, start(600, 3), ck2.opts())

	logs := strings.Join(append(ck.logs, ck2.logs...), "\n")
	if len(ck.logs) == 0 {
		t.Fatal("expected some diagnostic logs")
	}
	for _, s := range []string{secretDeviceCode, "dc_SECRET", testToken, "lfu_"} {
		if strings.Contains(logs, s) {
			t.Fatalf("log contains %q:\n%s", s, logs)
		}
	}
	if r.Err != nil && strings.Contains(r.Err.Error(), secretDeviceCode) {
		t.Fatalf("error contains device_code: %v", r.Err)
	}
	if r2.Err != nil {
		t.Fatalf("unexpected error: %v", r2.Err)
	}
}

func TestBrowserURL(t *testing.T) {
	ok := []struct{ base, want string }{
		{"https://leakpok.com", "https://leakpok.com/link?code=BCDF-GHJK"},
		{"https://leakpok.com/", "https://leakpok.com/link?code=BCDF-GHJK"},
		{"https://LEAKPOK.COM", "https://leakpok.com/link?code=BCDF-GHJK"},
		{"http://localhost:8080", "http://localhost:8080/link?code=BCDF-GHJK"},
	}
	for _, tc := range ok {
		got, err := BrowserURL(tc.base, "BCDF-GHJK")
		if err != nil || got != tc.want {
			t.Fatalf("%q: %q %v, want %q", tc.base, got, err, tc.want)
		}
	}
	for _, base := range []string{
		"https://evil.com", "http://leakpok.com", "https://leakpok.com.evil.com", "https://user@leakpok.com",
		"https://leakpok.com/phish", "https://leakpok.com?x=1", "javascript:alert(1)", "file:///C:/x", "",
	} {
		if got, err := BrowserURL(base, "BCDF-GHJK"); err == nil {
			t.Fatalf("base %q accepted: %q", base, got)
		}
	}
	for _, code := range []string{
		"", "bcdf-ghjk", "ABCD-EFGH", "BCDF-GHJ", "BCDFGHJK", "BCDF-GHJK&x=1", "BCDF-GHJK\n", "BCDF-GHJK/../x",
		"https://evil.com/link?code=BCDF-GHJK",
	} {
		if got, err := BrowserURL("https://leakpok.com", code); err == nil {
			t.Fatalf("code %q accepted: %q", code, got)
		}
	}
}

// La verification_uri_complete du serveur n'est jamais utilisée : même piégée, l'adresse ouverte
// est celle construite depuis l'URL configurée.
func TestMaliciousVerificationURIIgnored(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"device_code":"`+secretDeviceCode+`","user_code":"BCDF-GHJK",`+
			`"verification_uri":"https://evil.example/link",`+
			`"verification_uri_complete":"https://evil.example/link?code=BCDF-GHJK","expires_in":600,"interval":3}`)
	}))
	defer srv.Close()
	s, err := api.NewClient(srv.URL, "").StartDeviceLink(context.Background(), "PC", "1.1.0")
	if err != nil {
		t.Fatal(err)
	}
	got, err := BrowserURL("https://leakpok.com", s.UserCode)
	if err != nil || got != "https://leakpok.com/link?code=BCDF-GHJK" {
		t.Fatalf("got %q %v", got, err)
	}
	if strings.Contains(got, "evil") {
		t.Fatal("server-provided URL used")
	}
}

// Un user_code qui ne respecte pas le format est refusé dès /start.
func TestStartRejectsBadUserCode(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"device_code":"x","user_code":"BCDF-GHJK&next=https://evil.example","expires_in":600,"interval":3}`)
	}))
	defer srv.Close()
	if _, err := api.NewClient(srv.URL, "").StartDeviceLink(context.Background(), "PC", "1.1.0"); err == nil {
		t.Fatal("bad user_code accepted")
	}
}

func TestStartErrors(t *testing.T) {
	for _, tc := range []struct {
		status int
		header string
		body   string
		kind   api.StartErrorKind
		retry  time.Duration
	}{
		{429, "", `{"error":"rate_limited","retry_after":3600}`, api.StartRateLimited, time.Hour},
		{429, "120", ``, api.StartRateLimited, 2 * time.Minute},
		{503, "", `{"error":"temporarily_unavailable","retry_after":60}`, api.StartUnavailable, time.Minute},
		{500, "", ``, api.StartUnreachable, 0},
		{400, "", `{"error":"invalid_request"}`, api.StartInvalid, 0},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if tc.header != "" {
				w.Header().Set("Retry-After", tc.header)
			}
			w.WriteHeader(tc.status)
			io.WriteString(w, tc.body)
		}))
		_, err := api.NewClient(srv.URL, "").StartDeviceLink(context.Background(), "PC", "1.1.0")
		srv.Close()
		se, ok := err.(*api.StartError)
		if !ok || se.Kind != tc.kind || se.RetryAfter != tc.retry {
			t.Fatalf("%d: %#v", tc.status, err)
		}
	}
}
