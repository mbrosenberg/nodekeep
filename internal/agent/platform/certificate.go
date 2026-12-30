package platform

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"io/fs"
	"math/big"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/atomicfile"
	"github.com/mbrosenberg/nodekeep/internal/agent/wait"

	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/vault"
	"github.com/mbrosenberg/nodekeep/internal/choices"
	"github.com/mbrosenberg/nodekeep/internal/text"
)

const (
	authorityLifetime = 10 * 365 * 24 * time.Hour
	// ownLifetime is below the limit of Apple for authorities that a user has added.
	ownLifetime = 800 * 24 * time.Hour
	renewBefore = 60 * 24 * time.Hour
	// overdueBefore is how long a certificate is still valid when it should have been renewed
	// for some time. Traefik does that 30 days before the end.
	overdueBefore = 14 * 24 * time.Hour
	// routesFile is what Traefik reads again whenever it changes, within its stack.
	routesFile = "dynamic/routes.yaml"
	// authorityName is the issuer of the certificates that this node makes itself.
	authorityName = "Nodekeep"

	serveTimeout        = 5 * time.Second
	certificateInterval = 2 * time.Second
	// certificateTimeout is how long an authority may take. A new record at a DNS provider
	// needs a while to arrive everywhere.
	certificateTimeout = 5 * time.Minute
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
			if err == nil && time.Until(current.NotAfter) > renewBefore && slices.Equal(current.DNSNames, ownNames(settings)) {
				return nil
			}
		}
	}
	authority, authorityKey, err := p.authority(ctx)
	if err != nil {
		return err
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	leaf := certificate(settings.Domain, ownLifetime)
	leaf.DNSNames = ownNames(settings)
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
		atomicfile.WriteAs(keyFile, string(keyPEM), 0o600, traefikUID, traefikUID),
		atomicfile.Write(certFile, string(chain), 0o644),
	)
	if err != nil {
		return err
	}
	return touch(filepath.Join(p.Compose.Path(Traefik), routesFile))
}

func ownNames(settings Settings) []string {
	names := []string{settings.Domain, settings.allBelow()}
	if settings.Previous != "" {
		names = append(names, settings.Previous, settings.previous().allBelow())
	}
	return names
}

// authority returns the authority of this node, and makes it the first time.
func (p *Platform) authority(ctx context.Context) (*x509.Certificate, *ecdsa.PrivateKey, error) {
	values, err := p.Vault.Ensure(ctx, vault.Service("authority"), map[string]func() string{"AUTHORITY": newAuthority})
	if err != nil {
		return nil, nil, err
	}
	return parsePair(values["AUTHORITY"])
}

func (p *Platform) authorityFile() string { return filepath.Join(p.Dir, "authority.crt") }

// saveAuthority writes the certificate of the authority to a file, for the devices that
// should trust it. They need it before the first certificate that it signs.
func (p *Platform) saveAuthority(ctx context.Context) error {
	authority, _, err := p.authority(ctx)
	if err != nil {
		// It never changes, so Traefik does not have to wait for OpenBao.
		if p.Authority() != "" {
			return nil
		}
		return err
	}
	return os.WriteFile(p.authorityFile(), encodeCertificate(authority.Raw), 0o644)
}

// Authority returns the certificate of the authority, or nothing if there is none yet.
func (p *Platform) Authority() string {
	data, _ := os.ReadFile(p.authorityFile())
	return string(data)
}

// Served returns the certificate that a browser gets for a name.
func (p *Platform) Served(ctx context.Context, host string) (*x509.Certificate, error) {
	ctx, cancel := context.WithTimeout(ctx, serveTimeout)
	defer cancel()
	conn, err := p.Dial(ctx, "tcp", "traefik:443")
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	// The caller only wants to know the certificate, whoever has signed it.
	client := tls.Client(conn, &tls.Config{ServerName: host, InsecureSkipVerify: true})
	if err := client.HandshakeContext(ctx); err != nil {
		return nil, err
	}
	served := client.ConnectionState().PeerCertificates[0]
	// Traefik makes one of its own as long as it has no other one.
	if served.VerifyHostname(host) != nil {
		return nil, fault.New("there is no certificate yet")
	}
	return served, nil
}

// Overdue reports whether a certificate should have been renewed already.
func Overdue(served *x509.Certificate) bool { return time.Until(served.NotAfter) < overdueBefore }

// WaitForCertificate waits until a browser gets the kind of certificate that the settings
// want, for Nodekeep and for the sign-in. That of a domain above can cover Nodekeep alone.
func (p *Platform) WaitForCertificate(ctx context.Context, settings Settings) error {
	own := settings.Certificate.Method == choices.CertificateOwn
	hosts := []string{settings.Host(), settings.PeopleHost()}
	ctx, cancel := context.WithTimeout(ctx, certificateTimeout)
	defer cancel()
	for {
		if !slices.ContainsFunc(hosts, func(host string) bool {
			served, err := p.Served(ctx, host)
			return err != nil || (served.Issuer.CommonName == authorityName) != own
		}) {
			return nil
		}
		if wait.For(ctx, certificateInterval) != nil {
			problem := "there is no certificate after five minutes"
			if reason := p.CertificateProblem(context.WithoutCancel(ctx)); reason != "" {
				problem += "; Traefik says: " + reason
			}
			return fault.New(problem)
		}
	}
}

// CertificateProblem returns why the authority has made no certificate, as the log of Traefik
// says it. It is empty if the log says nothing.
func (p *Platform) CertificateProblem(ctx context.Context) (reason string) {
	if container, err := p.Docker.Named(ctx, Traefik); err == nil {
		_, _ = p.Docker.Logs(ctx, container.ID, docker.LogQuery{Tail: 5000}, func(line docker.LogLine) error {
			// The requests of visitors are in the same log, in JSON. They can say anything.
			if !strings.HasPrefix(line.Message, "{") && strings.Contains(line.Message, "ERR") && strings.Contains(line.Message, "acme") {
				reason = line.Message
			}
			return nil
		})
	}
	return text.Truncate(text.Clean(reason), 400)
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
	authority := certificate(authorityName, authorityLifetime)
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
