package platform

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"io/fs"
	"math/big"
	"os"
	"path/filepath"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/owner"
	"github.com/mbrosenberg/nodekeep/internal/agent/vault"
	"github.com/mbrosenberg/nodekeep/internal/choices"
)

const (
	authorityLifetime = 10 * 365 * 24 * time.Hour
	// ownLifetime is below the limit of Apple for authorities that a user has added.
	ownLifetime = 800 * 24 * time.Hour
	renewBefore = 60 * 24 * time.Hour
	// routesFile is what Traefik reads again whenever it changes, within its stack.
	routesFile = "dynamic/routes.yaml"
)

// ownCertificate makes a certificate for the domain, signed by an authority of this
// node, if the settings want that and there is none for long enough.
func (p *Platform) ownCertificate(ctx context.Context) error {
	settings, err := p.Settings(ctx)
	if err != nil || settings.Certificate.Method != choices.CertificateOwn {
		return err
	}
	certFile, keyFile := filepath.Join(p.data(Traefik), "own.crt"), filepath.Join(p.data(Traefik), "own.key")
	if data, err := os.ReadFile(certFile); err == nil {
		if block, _ := pem.Decode(data); block != nil {
			current, err := x509.ParseCertificate(block.Bytes)
			if err == nil && time.Until(current.NotAfter) > renewBefore && current.VerifyHostname(settings.Host()) == nil {
				return nil
			}
		}
	}
	values, err := p.Vault.Ensure(ctx, vault.Service("authority"), map[string]func() string{"AUTHORITY": func() string { return newAuthority() }})
	if err != nil {
		return err
	}
	authority, authorityKey, err := parsePair(values["AUTHORITY"])
	if err != nil {
		return err
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	leaf := certificate(settings.Domain, ownLifetime)
	leaf.DNSNames = []string{settings.Domain, "*." + settings.Domain}
	leaf.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}
	der, err := x509.CreateCertificate(rand.Reader, leaf, authority, &key.PublicKey, authorityKey)
	if err != nil {
		return err
	}
	keyPEM, err := encodeKey(key)
	if err != nil {
		return err
	}
	chain := append(encodeCertificate(der), encodeCertificate(authority.Raw)...)
	err = errors.Join(
		os.WriteFile(filepath.Join(p.Dir, "authority.crt"), encodeCertificate(authority.Raw), 0o644),
		os.WriteFile(keyFile, keyPEM, 0o600), owner.Set(keyFile, traefikUID, traefikUID),
		os.WriteFile(certFile, chain, 0o644),
	)
	if err != nil {
		return err
	}
	return touch(filepath.Join(p.Compose.Path(Traefik), routesFile))
}

// RenewCertificate replaces the certificate that ownCertificate has made, if it ends soon.
func (p *Platform) RenewCertificate(ctx context.Context) error {
	if _, err := os.Stat(filepath.Join(p.data(Traefik), "own.crt")); errors.Is(err, fs.ErrNotExist) {
		return nil // not set up yet, or another kind of certificate
	}
	return p.ownCertificate(ctx)
}

// touch writes a file again as it is, if it exists. Traefik reads a certificate only
// when it reads the file with the routes, and it does that after each write.
func touch(path string) error {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}

func certificate(name string, lifetime time.Duration) *x509.Certificate {
	serial, _ := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 120)) // never fails
	now := time.Now()
	return &x509.Certificate{
		SerialNumber: serial, Subject: pkix.Name{CommonName: name}, NotBefore: now.Add(-time.Hour), NotAfter: now.Add(lifetime),
		KeyUsage: x509.KeyUsageDigitalSignature, BasicConstraintsValid: true,
	}
}

// newAuthority returns the certificate and the key of a new authority. It returns
// nothing if that fails, which parsePair reports.
func newAuthority() string {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return ""
	}
	authority := certificate("Nodekeep", authorityLifetime)
	authority.IsCA, authority.MaxPathLenZero, authority.KeyUsage = true, true, x509.KeyUsageCertSign
	der, err := x509.CreateCertificate(rand.Reader, authority, authority, &key.PublicKey, key)
	if err != nil {
		return ""
	}
	keyPEM, err := encodeKey(key)
	if err != nil {
		return ""
	}
	return string(append(encodeCertificate(der), keyPEM...))
}

func encodeCertificate(der []byte) []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}

func encodeKey(key *ecdsa.PrivateKey) ([]byte, error) {
	der, err := x509.MarshalPKCS8PrivateKey(key)
	return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), err
}

func parsePair(text string) (*x509.Certificate, *ecdsa.PrivateKey, error) {
	problem := errors.New("the authority of this node cannot be read")
	first, rest := pem.Decode([]byte(text))
	if first == nil {
		return nil, nil, problem
	}
	second, _ := pem.Decode(rest)
	if second == nil {
		return nil, nil, problem
	}
	parsed, err := x509.ParseCertificate(first.Bytes)
	if err != nil {
		return nil, nil, problem
	}
	key, err := x509.ParsePKCS8PrivateKey(second.Bytes)
	private, ok := key.(*ecdsa.PrivateKey)
	if err != nil || !ok {
		return nil, nil, problem
	}
	return parsed, private, nil
}
