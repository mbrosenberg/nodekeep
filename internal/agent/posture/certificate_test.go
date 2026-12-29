package posture

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

var issued = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

// newCertificate returns a self-signed certificate in PEM format.
func newCertificate(t *testing.T, template x509.Certificate) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template.SerialNumber, template.NotBefore, template.BasicConstraintsValid = big.NewInt(1), issued, true
	issuer := x509.Certificate{Subject: pkix.Name{CommonName: "R1", Organization: []string{"Example CA"}}}
	der, err := x509.CreateCertificate(rand.Reader, &template, &issuer, key.Public(), key)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
}

func leaf(name string, days int) x509.Certificate {
	return x509.Certificate{DNSNames: []string{name, "*." + name}, NotAfter: issued.AddDate(0, 0, days)}
}

func write(t *testing.T, text string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "certificate")
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestReadCertificate(t *testing.T) {
	authority := x509.Certificate{Subject: pkix.Name{CommonName: "Example CA"}, IsCA: true, NotAfter: issued.AddDate(0, 0, 40)}
	const key = "-----BEGIN PRIVATE KEY-----\nMAA=\n-----END PRIVATE KEY-----\n"
	path := write(t, key+newCertificate(t, leaf("home.example.dev", 90))+newCertificate(t, authority))
	got := ReadCertificate(path, issued.Add(29*day+time.Hour))
	if got.State != CertificateValid || got.Subject != "home.example.dev" || !slices.Equal(got.DNSNames, []string{"home.example.dev", "*.home.example.dev"}) ||
		got.Issuer != "Example CA R1" || !got.ExpiresAt.Equal(issued.AddDate(0, 0, 90)) || got.Days != 60 || got.Problem != "" {
		t.Errorf("certificate = %+v", got)
	}

	for _, tt := range []struct {
		lifetime, age int
		state         CertificateState
		days          int
	}{
		{90, 60, CertificateValid, 30},
		{90, 68, CertificateExpiring, 22},
		{6, 3, CertificateValid, 3},
		{6, 5, CertificateExpiring, 1},
		{365, 300, CertificateValid, 65},
		{365, 340, CertificateExpiring, 25},
		{90, 92, CertificateExpired, -2},
	} {
		path := write(t, newCertificate(t, leaf("home.example.dev", tt.lifetime)))
		if got := ReadCertificate(path, issued.AddDate(0, 0, tt.age)); got.State != tt.state || got.Days != tt.days || (got.Problem == "") != (tt.state == CertificateValid) {
			t.Errorf("certificate for %d days after %d days = %+v", tt.lifetime, tt.age, got)
		}
	}
	// Even an hour after the end, no full day is left.
	if got := ReadCertificate(path, issued.AddDate(0, 0, 90).Add(time.Hour)); got.State != CertificateExpired || got.Days != -1 {
		t.Errorf("certificate after an hour = %+v", got)
	}
}

func TestReadACMECertificate(t *testing.T) {
	entry := func(name string, days int) string {
		text := base64.StdEncoding.EncodeToString([]byte(newCertificate(t, leaf(name, days))))
		return fmt.Sprintf(`{"domain": {"main": %q}, "certificate": %q, "key": "c2VjcmV0"}`, name, text)
	}
	path := write(t, fmt.Sprintf(`{"cloudflare": {"Account": {}, "Certificates": [%s, %s]}, "empty": {"Certificates": null}}`,
		entry("home.example.dev", 90), entry("node.example.net", 61)))
	if got := ReadCertificate(path, issued); got.State != CertificateValid || got.Subject != "node.example.net" || got.Days != 61 {
		t.Errorf("certificate = %+v, want the one that expires first", got)
	}
}

func TestUnreadableCertificates(t *testing.T) {
	if got := ReadCertificate("", issued); got.State != CertificateNotConfigured || got.Problem != "" {
		t.Errorf("without a path = %+v", got)
	}
	const secret = "hunter2"
	for name, path := range map[string]string{
		"missing": filepath.Join(t.TempDir(), "missing"),
		"empty":   write(t, ""),
		"other":   write(t, secret),
		"json":    write(t, `{"resolver": "`+secret+`"}`),
		"no list": write(t, `{"resolver": {"Certificates": []}}`),
		"broken":  write(t, "-----BEGIN CERTIFICATE-----\nMAA=\n-----END CERTIFICATE-----\n"),
		"large":   write(t, strings.Repeat("x", maxCertificateBytes+1)),
	} {
		if got := ReadCertificate(path, issued); got.State != CertificateUnavailable || !strings.Contains(got.Problem, path) || strings.Contains(got.Problem, secret) || !got.ExpiresAt.IsZero() {
			t.Errorf("%s = %+v", name, got)
		}
	}
}

// Whoever issues a certificate chooses its names. They must not carry anything
// into the interface or a terminal that changes how they are shown.
func TestCertificateNamesAreCleaned(t *testing.T) {
	template := leaf("home.example.dev", 90)
	template.Subject = pkix.Name{CommonName: "home.example.dev\x1b[2J\u202eved"}
	template.DNSNames = []string{"home.example.dev\nroot", "plain.example.dev"}
	got := ReadCertificate(write(t, newCertificate(t, template)), issued)
	if got.Subject != "home.example.dev ved" || !slices.Equal(got.DNSNames, []string{"home.example.dev root", "plain.example.dev"}) {
		t.Errorf("certificate = %+v", got)
	}
}
