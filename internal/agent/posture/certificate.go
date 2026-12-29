package posture

import (
	"bytes"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/runs"
)

const (
	// maxCertificateBytes bounds the file with certificates.
	maxCertificateBytes = 4 << 20
	// maxNotice is the earliest warning before a certificate expires.
	maxNotice = 30 * 24 * time.Hour

	day = 24 * time.Hour
)

// CertificateState is the state of a TLS certificate.
type CertificateState int

// Certificate states.
const (
	CertificateNotConfigured CertificateState = iota
	CertificateValid
	CertificateExpiring
	CertificateExpired
	CertificateUnavailable
)

// Certificate describes a TLS certificate.
type Certificate struct {
	State           CertificateState
	Subject, Issuer string
	DNSNames        []string
	// ExpiresAt is zero if the certificate cannot be read.
	ExpiresAt time.Time
	// Days is the number of full days until then. It is negative after that.
	Days int
	// Problem explains a state that needs attention.
	Problem string
}

// ReadCertificate describes the certificate in a file, which is a PEM file or
// the acme.json of Traefik. If there are several, it returns the one that expires
// first. Private keys in the file are ignored.
func ReadCertificate(path string, now time.Time) Certificate {
	if path == "" {
		return Certificate{}
	}
	data, err := readFile(path)
	if err != nil {
		return Certificate{State: CertificateUnavailable, Problem: err.Error()}
	}
	chains := [][]byte{data}
	if text := bytes.TrimSpace(data); len(text) > 0 && text[0] == '{' {
		if chains, err = acmeCertificates(text); err != nil {
			return Certificate{State: CertificateUnavailable, Problem: fmt.Sprintf("%s: %s", path, err)}
		}
	}
	var first *x509.Certificate
	for _, chain := range chains {
		leaf, err := firstToExpire(chain)
		if err != nil {
			return Certificate{State: CertificateUnavailable, Problem: fmt.Sprintf("%s: %s", path, err)}
		}
		if leaf != nil && (first == nil || leaf.NotAfter.Before(first.NotAfter)) {
			first = leaf
		}
	}
	if first == nil {
		return Certificate{State: CertificateUnavailable, Problem: path + " contains no certificate"}
	}
	return describe(first, now)
}

func readFile(path string) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxCertificateBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxCertificateBytes {
		return nil, fmt.Errorf("%s is too large", path)
	}
	return data, nil
}

// acmeCertificates returns the PEM chains in an acme.json file, which has an entry
// for each certificate resolver of Traefik.
func acmeCertificates(data []byte) ([][]byte, error) {
	var resolvers map[string]struct {
		Certificates []struct {
			Certificate []byte `json:"certificate"`
		}
	}
	// The error is not used, because it may quote a private key.
	if json.Unmarshal(data, &resolvers) != nil {
		return nil, errors.New("the file is neither PEM nor the acme.json of Traefik")
	}
	var chains [][]byte
	for _, resolver := range resolvers {
		for _, item := range resolver.Certificates {
			chains = append(chains, item.Certificate)
		}
	}
	return chains, nil
}

// firstToExpire returns the certificate in a PEM file that expires first, or nil
// if there is none. Those of certificate authorities count only if there is no
// other, because the chain of a certificate contains them.
func firstToExpire(data []byte) (*x509.Certificate, error) {
	var first *x509.Certificate
	for {
		var block *pem.Block
		if block, data = pem.Decode(data); block == nil {
			return first, nil
		}
		if block.Type != "CERTIFICATE" {
			continue
		}
		certificate, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return nil, errors.New("a certificate cannot be parsed")
		}
		if first == nil || (first.IsCA && !certificate.IsCA) || (first.IsCA == certificate.IsCA && certificate.NotAfter.Before(first.NotAfter)) {
			first = certificate
		}
	}
}

func describe(certificate *x509.Certificate, now time.Time) Certificate {
	left := certificate.NotAfter.Sub(now)
	result := Certificate{
		State: CertificateValid, Subject: certificate.Subject.CommonName, DNSNames: certificate.DNSNames, Issuer: certificate.Issuer.CommonName,
		ExpiresAt: certificate.NotAfter.UTC(), Days: int(left / day),
	}
	if left < 0 && left%day != 0 {
		result.Days--
	}
	// Authorities no longer put a name into each certificate.
	if result.Subject == "" && len(result.DNSNames) > 0 {
		result.Subject = result.DNSNames[0]
	}
	if organization := strings.Join(certificate.Issuer.Organization, ", "); !strings.Contains(result.Issuer, organization) {
		result.Issuer = strings.TrimSpace(organization + " " + result.Issuer)
	}
	// Whoever issued the certificate chose these texts.
	result.Subject, result.Issuer = runs.CleanText(result.Subject), runs.CleanText(result.Issuer)
	result.DNSNames = slices.Clone(result.DNSNames)
	for i, name := range result.DNSNames {
		result.DNSNames[i] = runs.CleanText(name)
	}
	// Clients renew a certificate when a third of its lifetime is left.
	notice := min(certificate.NotAfter.Sub(certificate.NotBefore)/4, maxNotice)
	switch {
	case left <= 0:
		result.State, result.Problem = CertificateExpired, "the certificate has expired"
	case left < notice:
		result.State, result.Problem = CertificateExpiring, "the certificate expires soon and has not been renewed"
	}
	return result
}
