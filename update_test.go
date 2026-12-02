package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"math/big"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
)

func TestParseVersion(t *testing.T) {
	for _, c := range []struct {
		in string
		ok bool
		v  semver
	}{
		{"1.0.4", true, semver{1, 0, 4}},
		{"v1.0.4", true, semver{1, 0, 4}},
		{"v10.20.30", true, semver{10, 20, 30}},
		{"1.0", false, semver{}},
		{"1.0.4-rc1", false, semver{}},
		{"v1.0.4 ", true, semver{1, 0, 4}},
		{"x1.0.4", false, semver{}},
		{"", false, semver{}},
	} {
		v, ok := parseVersion(c.in)
		if ok != c.ok || v != c.v {
			t.Errorf("parseVersion(%q) = %v, %v; want %v, %v", c.in, v, ok, c.v, c.ok)
		}
	}
}

func TestNewerThan(t *testing.T) {
	for _, c := range []struct {
		a, b semver
		want bool
	}{
		{semver{1, 0, 4}, semver{1, 0, 3}, true},
		{semver{1, 0, 3}, semver{1, 0, 3}, false},
		{semver{1, 0, 2}, semver{1, 0, 3}, false},
		{semver{1, 1, 0}, semver{1, 0, 9}, true},
		{semver{2, 0, 0}, semver{1, 9, 9}, true},
		{semver{1, 0, 10}, semver{1, 0, 9}, true},
	} {
		if got := c.a.newerThan(c.b); got != c.want {
			t.Errorf("%v.newerThan(%v) = %v", c.a, c.b, got)
		}
	}
}

func releaseJSON(tag, exeURL, shaURL string, size int, extra string) []byte {
	return []byte(`{"tag_name":"` + tag + `","draft":false,"prerelease":false` + extra + `,"assets":[` +
		`{"name":"leakpok-agent.exe","browser_download_url":"` + exeURL + `","size":` + itoa(size) + `},` +
		`{"name":"leakpok-agent.exe.sha256","browser_download_url":"` + shaURL + `","size":64}]}`)
}

func itoa(n int) string { return big.NewInt(int64(n)).String() }

func TestParseRelease(t *testing.T) {
	base := "https://github.com/JulienGadanho/leakpok-client/releases/download/v1.0.4/"
	ok := releaseJSON("v1.0.4", base+"leakpok-agent.exe", base+"leakpok-agent.exe.sha256", 25_000_000, "")
	info, err := parseRelease(ok)
	if err != nil {
		t.Fatalf("valid release refused: %v", err)
	}
	if info.Version != (semver{1, 0, 4}) || info.Size != 25_000_000 || info.ExeURL != base+"leakpok-agent.exe" {
		t.Fatalf("unexpected info %+v", info)
	}

	bad := map[string][]byte{
		"foreign repo": releaseJSON("v1.0.4", "https://github.com/evil/leakpok-client/releases/download/v1.0.4/leakpok-agent.exe",
			base+"leakpok-agent.exe.sha256", 1000, ""),
		"other host": releaseJSON("v1.0.4", "https://evil.example/leakpok-agent.exe", base+"leakpok-agent.exe.sha256", 1000, ""),
		"other tag": releaseJSON("v1.0.4", "https://github.com/JulienGadanho/leakpok-client/releases/download/v1.0.3/leakpok-agent.exe",
			base+"leakpok-agent.exe.sha256", 1000, ""),
		"http":       releaseJSON("v1.0.4", strings.Replace(base, "https", "http", 1)+"leakpok-agent.exe", base+"leakpok-agent.exe.sha256", 1000, ""),
		"too large":  releaseJSON("v1.0.4", base+"leakpok-agent.exe", base+"leakpok-agent.exe.sha256", maxUpdateSize+1, ""),
		"empty":      releaseJSON("v1.0.4", base+"leakpok-agent.exe", base+"leakpok-agent.exe.sha256", 0, ""),
		"bad tag":    releaseJSON("1.0.4", base+"leakpok-agent.exe", base+"leakpok-agent.exe.sha256", 1000, ""),
		"prerelease": []byte(`{"tag_name":"v1.0.4","prerelease":true,"assets":[]}`),
		"no sha":     []byte(`{"tag_name":"v1.0.4","assets":[{"name":"leakpok-agent.exe","browser_download_url":"` + base + `leakpok-agent.exe","size":10}]}`),
		"not json":   []byte(`<html>`),
	}
	for name, b := range bad {
		if _, err := parseRelease(b); err == nil {
			t.Errorf("%s: release accepted", name)
		}
	}
}

func TestAllowedDownloadHost(t *testing.T) {
	for raw, want := range map[string]bool{
		"https://github.com/x":                           true,
		"https://api.github.com/repos":                   true,
		"https://objects.githubusercontent.com/a":        true,
		"https://release-assets.githubusercontent.com/a": true,
		"http://github.com/x":                            false,
		"https://github.com.evil.example/x":              false,
		"https://evilgithubusercontent.com/x":            false,
		"https://githubusercontent.com.evil.example/x":   false,
		"https://leakpok.com/download":                   false,
	} {
		u, _ := url.Parse(raw)
		if got := allowedDownloadHost(u); got != want {
			t.Errorf("allowedDownloadHost(%s) = %v", raw, got)
		}
	}
}

func TestParseSHA256(t *testing.T) {
	h := strings.Repeat("aB", 32)
	for in, ok := range map[string]bool{
		h:                         true,
		h + "\n":                  true,
		h + "  leakpok-agent.exe": true,
		h[:63]:                    false,
		"":                        false,
		strings.Repeat("zz", 32):  false,
	} {
		got, err := parseSHA256(in)
		if (err == nil) != ok {
			t.Errorf("parseSHA256(%q): err=%v", in, err)
		}
		if ok && got != strings.ToLower(h) {
			t.Errorf("parseSHA256(%q) = %q", in, got)
		}
	}
}

func TestGuiArgs(t *testing.T) {
	for _, c := range []struct {
		args               []string
		gui, tray, updated bool
	}{
		{nil, true, false, false},
		{[]string{"--tray"}, true, true, false},
		{[]string{"--updated"}, true, false, true},
		{[]string{"--updated", "--tray"}, true, true, true},
		{[]string{"send"}, false, false, false},
		{[]string{"--tray", "send"}, false, false, false},
	} {
		g, tr, u := guiArgs(c.args)
		if g != c.gui || tr != c.tray || u != c.updated {
			t.Errorf("guiArgs(%v) = %v %v %v", c.args, g, tr, u)
		}
	}
}

// makeCert : certificat signé par parent (ou auto-signé si parent est nil).
func makeCert(t *testing.T, subject pkix.Name, eku []x509.ExtKeyUsage, parent *x509.Certificate, parentKey *ecdsa.PrivateKey) (*x509.Certificate, *ecdsa.PrivateKey) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(time.Now().UnixNano()),
		Subject:               subject,
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		ExtKeyUsage:           eku,
		BasicConstraintsValid: true,
		IsCA:                  parent == nil,
	}
	if parent == nil {
		parent, parentKey = tmpl, key
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, parent, &key.PublicKey, parentKey)
	if err != nil {
		t.Fatal(err)
	}
	c, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return c, key
}

func TestCheckPublisher(t *testing.T) {
	msCA, msKey := makeCert(t, pkix.Name{CommonName: "Microsoft ID Verified CS EOC CA 04", Organization: []string{"Microsoft Corporation"}, Country: []string{"US"}}, nil, nil, nil)
	evilCA, evilKey := makeCert(t, pkix.Name{CommonName: "Some Other CA", Organization: []string{"Other"}}, nil, nil, nil)
	cs := []x509.ExtKeyUsage{x509.ExtKeyUsageCodeSigning}
	good := pkix.Name{CommonName: "SecureMyData", Organization: []string{"SecureMyData"}, Locality: []string{"ROCHE"}, Province: []string{"Isère"}, Country: []string{"FR"}}

	if c, _ := makeCert(t, good, cs, msCA, msKey); checkPublisher(c) != nil {
		t.Errorf("genuine publisher refused: %v", checkPublisher(c))
	}
	for name, c := range map[string]*x509.Certificate{
		"other CA":      first(makeCert(t, good, cs, evilCA, evilKey)),
		"other org":     first(makeCert(t, pkix.Name{CommonName: "SecureMyData", Organization: []string{"SecureMyData Ltd"}, Country: []string{"FR"}}, cs, msCA, msKey)),
		"other country": first(makeCert(t, pkix.Name{CommonName: "SecureMyData", Organization: []string{"SecureMyData"}, Country: []string{"US"}}, cs, msCA, msKey)),
		"other name":    first(makeCert(t, pkix.Name{CommonName: "Evil", Organization: []string{"SecureMyData"}, Country: []string{"FR"}}, cs, msCA, msKey)),
		"no code sign":  first(makeCert(t, good, []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, msCA, msKey)),
	} {
		if checkPublisher(c) == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func first(c *x509.Certificate, _ *ecdsa.PrivateKey) *x509.Certificate { return c }

func TestPESignerUnsigned(t *testing.T) {
	// Un fichier qui n'est pas un PE, puis un PE sans signature (l'exe de test lui-même).
	f, err := os.CreateTemp(t.TempDir(), "x*.exe")
	if err != nil {
		t.Fatal(err)
	}
	f.WriteString("not a PE")
	f.Close()
	if _, err := peSignerCertificate(f.Name()); err == nil {
		t.Error("non-PE file accepted")
	}
	if exe, err := os.Executable(); err == nil {
		if _, err := peSignerCertificate(exe); err == nil {
			t.Error("unsigned test binary reported as signed")
		}
	}
}

// TestSignedReleaseSigner : sur un vrai exe de release (LEAKPOK_SIGNED_EXE), le signataire extrait
// doit être SecureMyData. Lancé par la CI sur la dernière release, et par release.yml sur l'exe
// qui vient d'être signé, avant publication : une release que l'auto-update refuserait n'est pas
// publiée.
func TestSignedReleaseSigner(t *testing.T) {
	path := os.Getenv("LEAKPOK_SIGNED_EXE")
	if path == "" {
		t.Skip("LEAKPOK_SIGNED_EXE not set")
	}
	c, err := peSignerCertificate(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := checkPublisher(c); err != nil {
		t.Fatalf("%v (subject %s, issuer %s)", err, c.Subject, c.Issuer)
	}
}
