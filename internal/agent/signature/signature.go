// Package signature finds out who has signed a container image. It knows the signatures of
// Sigstore, which name the workflow that has built an image, and which a public log records.
package signature

import (
	"cmp"
	"context"
	"encoding/hex"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/sigstore/sigstore-go/pkg/bundle"
	"github.com/sigstore/sigstore-go/pkg/fulcio/certificate"
	"github.com/sigstore/sigstore-go/pkg/root"
	"github.com/sigstore/sigstore-go/pkg/tuf"
	"github.com/sigstore/sigstore-go/pkg/verify"

	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/registry"
)

const (
	bundleType = "application/vnd.dev.sigstore.bundle.v0.3+json"
	// trustPeriod is how long the keys of Sigstore are used before the agent asks for new ones.
	trustPeriod = 24 * time.Hour
)

// statements are those that vouch for an image. Others only describe it, for example what a
// scan has found in it.
var statements = []string{"https://sigstore.dev/cosign/sign/v1", "https://slsa.dev/provenance/v1"}

// Checker checks signatures. It is safe for concurrent use.
type Checker struct {
	Registry *registry.Client
	// Verifier returns what knows whose certificates and logs count.
	Verifier func(ctx context.Context) (*verify.Verifier, error)
}

// Sigstore trusts the public Sigstore, and keeps its keys in a folder.
func Sigstore(folder string) func(context.Context) (*verify.Verifier, error) {
	var mu sync.Mutex
	var verifier *verify.Verifier
	var since time.Time
	return func(ctx context.Context) (*verify.Verifier, error) {
		mu.Lock()
		defer mu.Unlock()
		if verifier != nil && time.Since(since) < trustPeriod {
			return verifier, nil
		}
		options := tuf.DefaultOptions().WithCachePath(filepath.Join(folder, "sigstore")).WithContext(ctx)
		trusted, err := root.FetchTrustedRootWithOptions(options)
		if err != nil {
			return nil, fault.New("the keys of Sigstore cannot be downloaded")
		}
		// A public log has the certificate, another one the signature with its time.
		fresh, err := verify.NewVerifier(trusted, verify.WithSignedCertificateTimestamps(1), verify.WithTransparencyLog(1), verify.WithObserverTimestamps(1))
		if err != nil {
			return nil, err
		}
		verifier, since = fresh, time.Now()
		return verifier, nil
	}
}

// Signers returns who has signed the image with a digest, such as
// "github.com/example/photos". It is empty if nobody has, or if no signature is right.
func (c *Checker) Signers(ctx context.Context, image registry.Reference, digest string) ([]string, error) {
	files, err := c.Registry.Attached(ctx, image, digest, bundleType)
	if err != nil || len(files) == 0 {
		return nil, err
	}
	verifier, err := c.Verifier(ctx)
	if err != nil {
		return nil, err
	}
	sum, err := hex.DecodeString(strings.TrimPrefix(digest, "sha256:"))
	if err != nil {
		return nil, err
	}
	// The caller compares the names, so that any may stand here.
	policy := verify.NewPolicy(verify.WithArtifactDigest("sha256", sum), verify.WithoutIdentitiesUnsafe())
	var signers []string
	for _, file := range files {
		var signed bundle.Bundle
		if signed.UnmarshalJSON(file) != nil {
			continue
		}
		result, err := verifier.Verify(&signed, policy)
		if err != nil || result.Signature == nil || result.Signature.Certificate == nil || !slices.Contains(statements, result.Statement.GetPredicateType()) {
			continue
		}
		signers = append(signers, name(result.Signature.Certificate))
	}
	slices.Sort(signers)
	return slices.Compact(signers), nil
}

// name returns the repository whose workflow has signed something, because the name of the
// workflow changes with each version. Without a repository, it is a person or a service.
func name(signer *certificate.Summary) string {
	return strings.TrimPrefix(cmp.Or(signer.SourceRepositoryURI, signer.SubjectAlternativeName+" ("+strings.TrimPrefix(signer.Issuer, "https://")+")"), "https://")
}
