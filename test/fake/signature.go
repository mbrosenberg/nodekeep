package fake

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/secure-systems-lab/go-securesystemslib/dsse"
	protobundle "github.com/sigstore/protobuf-specs/gen/pb-go/bundle/v1"
	protocommon "github.com/sigstore/protobuf-specs/gen/pb-go/common/v1"
	protodsse "github.com/sigstore/protobuf-specs/gen/pb-go/dsse"
	protorekor "github.com/sigstore/protobuf-specs/gen/pb-go/rekor/v1"
	"github.com/sigstore/sigstore-go/pkg/fulcio/certificate"
	"github.com/sigstore/sigstore-go/pkg/root"
	"github.com/sigstore/sigstore-go/pkg/testing/ca"
	"github.com/sigstore/sigstore-go/pkg/verify"
	"google.golang.org/protobuf/encoding/protojson"
)

// sigstore signs with keys that only the tests trust. Its own authority for certificates can
// name a workflow, which the one of the library cannot.
type sigstore struct {
	*ca.VirtualSigstore
	authority *root.FulcioCertificateAuthority
	key       *ecdsa.PrivateKey

	mu sync.Mutex
	// clocks say when something was signed. The certificate of each of them is valid for five
	// minutes only, and tests can take longer.
	clocks  []*ca.VirtualSigstore
	renewal time.Time
}

// TimestampingAuthorities implements [root.TrustedMaterial].
func (s *sigstore) TimestampingAuthorities() []root.TimestampingAuthority {
	s.mu.Lock()
	defer s.mu.Unlock()
	var all []root.TimestampingAuthority
	for _, clock := range s.clocks {
		all = append(all, clock.TimestampingAuthorities()...)
	}
	return all
}

// TimestampResponse returns the time at which something was signed.
func (s *sigstore) TimestampResponse(signature []byte) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if now := time.Now(); !now.Before(s.renewal) {
		clock, err := ca.NewVirtualSigstore()
		if err != nil {
			return nil, err
		}
		s.clocks, s.renewal = append(s.clocks, clock), now.Add(4*time.Minute)
	}
	return s.clocks[len(s.clocks)-1].TimestampResponse(signature)
}

// FulcioCertificateAuthorities implements [root.TrustedMaterial].
func (s *sigstore) FulcioCertificateAuthorities() []root.CertificateAuthority {
	return []root.CertificateAuthority{s.authority}
}

var newSigstore = sync.OnceValues(func() (*sigstore, error) {
	logs, err := ca.NewVirtualSigstore()
	if err != nil {
		return nil, err
	}
	first, firstKey, err := ca.GenerateRootCa()
	if err != nil {
		return nil, err
	}
	second, key, err := ca.GenerateFulcioIntermediate(first, firstKey)
	if err != nil {
		return nil, err
	}
	return &sigstore{VirtualSigstore: logs, authority: &root.FulcioCertificateAuthority{Root: first, Intermediates: []*x509.Certificate{second}}, key: key}, nil
})

// Verifier trusts these signatures. Their certificates are in no log.
func Verifier() (*verify.Verifier, error) {
	trusted, err := newSigstore()
	if err != nil {
		return nil, err
	}
	return verify.NewVerifier(trusted, verify.WithTransparencyLog(1), verify.WithObserverTimestamps(1))
}

// The statements that somebody vouches for an image, and that a workflow has built a file.
const (
	Signed = "https://sigstore.dev/cosign/sign/v1"
	Built  = "https://slsa.dev/provenance/v1"
)

// Workflow returns who signs in a run of a workflow of a repository on GitHub, for a ref such
// as "refs/heads/main".
func Workflow(repository, id, file, ref string) certificate.Summary {
	return certificate.Summary{
		SubjectAlternativeName: repository + "/" + file + "@" + ref,
		Extensions: certificate.Extensions{
			Issuer: "https://token.actions.githubusercontent.com", SourceRepositoryURI: repository, SourceRepositoryIdentifier: id,
			SourceRepositoryRef: ref, SourceRepositoryDigest: strings.Repeat("c", 40),
		},
	}
}

// Account returns somebody who signs with an account that has an address.
func Account(address string) certificate.Summary {
	return certificate.Summary{SubjectAlternativeName: address, Extensions: certificate.Extensions{Issuer: "https://accounts.example.com"}}
}

// Signature returns the file with which somebody states something about another file, or about
// an image, which has no name.
func Signature(signer certificate.Summary, name, digest, statement string) ([]byte, error) {
	body, err := json.Marshal(map[string]any{
		"_type":         "https://in-toto.io/Statement/v1",
		"subject":       []any{map[string]any{"name": name, "digest": map[string]string{"sha256": strings.TrimPrefix(digest, "sha256:")}}},
		"predicateType": statement,
		"predicate":     map[string]any{},
	})
	if err != nil {
		return nil, err
	}
	service, err := newSigstore()
	if err != nil {
		return nil, err
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	leaf, err := service.certify(signer, &key.PublicKey)
	if err != nil {
		return nil, err
	}
	const kind = "application/vnd.in-toto+json"
	hash := sha256.Sum256(dsse.PAE(kind, body))
	sum, err := ecdsa.SignASN1(rand.Reader, key, hash[:])
	if err != nil {
		return nil, err
	}
	stamp, err := service.TimestampResponse(sum)
	if err != nil {
		return nil, err
	}
	logged, err := service.GenerateTlogEntry(leaf, &dsse.Envelope{
		PayloadType: kind, Payload: base64.StdEncoding.EncodeToString(body), Signatures: []dsse.Signature{{Sig: base64.StdEncoding.EncodeToString(sum)}},
	}, sum, time.Now().Unix(), true)
	if err != nil {
		return nil, err
	}
	entry := logged.TransparencyLogEntry()
	entry.KindVersion = &protorekor.KindVersion{Kind: "dsse", Version: "0.0.1"}
	return protojson.Marshal(&protobundle.Bundle{
		MediaType: "application/vnd.dev.sigstore.bundle.v0.3+json",
		VerificationMaterial: &protobundle.VerificationMaterial{
			Content:                   &protobundle.VerificationMaterial_Certificate{Certificate: &protocommon.X509Certificate{RawBytes: leaf.Raw}},
			TlogEntries:               []*protorekor.TransparencyLogEntry{entry},
			TimestampVerificationData: &protobundle.TimestampVerificationData{Rfc3161Timestamps: []*protocommon.RFC3161SignedTimestamp{{SignedTimestamp: stamp}}},
		},
		Content: &protobundle.Bundle_DsseEnvelope{DsseEnvelope: &protodsse.Envelope{Payload: body, PayloadType: kind, Signatures: []*protodsse.Signature{{Sig: sum}}}},
	})
}

// certify returns a certificate that says who has a key.
func (s *sigstore) certify(signer certificate.Summary, key *ecdsa.PublicKey) (*x509.Certificate, error) {
	leaf := &x509.Certificate{
		SerialNumber: big.NewInt(1), NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(10 * time.Minute),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageCodeSigning},
	}
	if address, err := url.Parse(signer.SubjectAlternativeName); err == nil && address.IsAbs() {
		leaf.URIs = []*url.URL{address}
	} else {
		leaf.EmailAddresses = []string{signer.SubjectAlternativeName}
	}
	for _, extension := range []struct {
		id    asn1.ObjectIdentifier
		value string
	}{
		{certificate.OIDIssuerV2, signer.Issuer},
		{certificate.OIDSourceRepositoryURI, signer.SourceRepositoryURI},
		{certificate.OIDSourceRepositoryIdentifier, signer.SourceRepositoryIdentifier},
		{certificate.OIDSourceRepositoryRef, signer.SourceRepositoryRef},
		{certificate.OIDSourceRepositoryDigest, signer.SourceRepositoryDigest},
	} {
		if extension.value == "" {
			continue
		}
		value, err := asn1.MarshalWithParams(extension.value, "utf8")
		if err != nil {
			return nil, err
		}
		leaf.ExtraExtensions = append(leaf.ExtraExtensions, pkix.Extension{Id: extension.id, Value: value})
	}
	raw, err := x509.CreateCertificate(rand.Reader, leaf, s.authority.Intermediates[0], key, s.key)
	if err != nil {
		return nil, err
	}
	return x509.ParseCertificate(raw)
}
