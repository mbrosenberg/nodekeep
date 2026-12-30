// Package signature finds out who has signed a container image. It knows the signatures of
// Sigstore, which name the workflow that has built an image, and which a public log records.
package signature

import (
	"cmp"
	"context"
	"encoding/hex"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/sigstore/sigstore-go/pkg/bundle"
	"github.com/sigstore/sigstore-go/pkg/fulcio/certificate"
	"github.com/sigstore/sigstore-go/pkg/root"
	"github.com/sigstore/sigstore-go/pkg/tuf"
	"github.com/sigstore/sigstore-go/pkg/verify"
	"github.com/theupdateframework/go-tuf/v2/metadata/fetcher"

	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/registry"
)

const (
	bundleType = "application/vnd.dev.sigstore.bundle.v0.3+json"
	// github issues the certificates of the workflows on GitHub.
	github = "https://token.actions.githubusercontent.com"
	// trustPeriod is how long the keys of Sigstore are used before the agent asks for new ones,
	// and retryPeriod how long it waits if there is no answer.
	trustPeriod = 24 * time.Hour
	retryPeriod = 5 * time.Minute
	// checkTimeout bounds how long a slow registry can hold up the check of one image.
	checkTimeout = time.Minute
)

// statements are those that vouch for an image. Others only describe it, for example what a
// scan has found in it.
var statements = []string{"https://sigstore.dev/cosign/sign/v1", "https://slsa.dev/provenance/v1"}

// Signer is who has signed an image.
type Signer struct {
	// Name is for people, such as "github.com/example/photos".
	Name string `json:"name"`
	// ID stays the same if a repository gets another name, and is another one if somebody else
	// takes over the name.
	ID string `json:"id"`
}

// Checker checks signatures. It is safe for concurrent use.
type Checker struct {
	Registry *registry.Client
	// Verifier returns what knows whose certificates and logs count.
	Verifier func() (*verify.Verifier, error)
}

// Sigstore trusts the public Sigstore, and keeps its keys in a folder. The client needs a
// timeout, because everybody else waits meanwhile.
func Sigstore(folder string, client *http.Client) func() (*verify.Verifier, error) {
	var mu sync.Mutex
	var verifier *verify.Verifier
	var problem error
	var next time.Time
	return func() (*verify.Verifier, error) {
		mu.Lock()
		defer mu.Unlock()
		if time.Now().Before(next) {
			return verifier, problem
		}
		options := func() *tuf.Options {
			downloads := fetcher.NewDefaultFetcher()
			downloads.SetHTTPClient(client)
			return tuf.DefaultOptions().WithCachePath(folder).WithFetcher(downloads)
		}
		verifier, problem = trust(options())
		next = time.Now().Add(trustPeriod)
		if problem != nil {
			next = time.Now().Add(retryPeriod)
			// Those in the folder count for some more days.
			verifier, problem = trust(options().WithForceCache())
		}
		return verifier, problem
	}
}

func trust(options *tuf.Options) (*verify.Verifier, error) {
	trusted, err := root.FetchTrustedRootWithOptions(options)
	if err != nil {
		return nil, fault.New("the keys of Sigstore cannot be downloaded")
	}
	// A public log has the certificate, another one the signature with its time.
	return verify.NewVerifier(trusted, verify.WithSignedCertificateTimestamps(1), verify.WithTransparencyLog(1), verify.WithObserverTimestamps(1))
}

// Signers returns who has signed the image with a digest. There is nobody if no signature is
// right. With an error, there may be more than those that it returns.
func (c *Checker) Signers(ctx context.Context, image registry.Reference, digest string) ([]Signer, error) {
	sum, err := hex.DecodeString(strings.TrimPrefix(digest, "sha256:"))
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	// The caller compares the signers, so that any may stand here.
	policy := verify.NewPolicy(verify.WithArtifactDigest("sha256", sum), verify.WithoutIdentitiesUnsafe())
	var signers []Signer
	for file, err := range c.Registry.Attached(ctx, image, digest, bundleType, vouches) {
		if err != nil {
			return signers, err
		}
		var signed bundle.Bundle
		if signed.UnmarshalJSON(file) != nil {
			continue
		}
		verifier, err := c.Verifier()
		if err != nil {
			return signers, err
		}
		result, err := verifier.Verify(&signed, policy)
		if err != nil || result.Signature == nil || result.Signature.Certificate == nil || !slices.Contains(statements, result.Statement.GetPredicateType()) {
			continue
		}
		if signer := read(result.Signature.Certificate); !slices.Contains(signers, signer) {
			signers = append(signers, signer)
		}
	}
	slices.SortFunc(signers, func(a, b Signer) int { return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.ID, b.ID)) })
	return signers, nil
}

// vouches reports whether a file can have one of the statements. Most tools write next to it
// which one it has.
func vouches(annotations map[string]string) bool {
	statement, ok := annotations["dev.sigstore.bundle.predicateType"]
	return !ok || slices.Contains(statements, statement)
}

// read returns the repository whose workflow has signed something, because the name of the
// workflow changes with each version. A service that gives a repository no number of its own may
// let everybody name any repository, so its account counts there, like that of a person.
func read(signer *certificate.Summary) Signer {
	name, id := signer.SubjectAlternativeName, signer.SubjectAlternativeName
	if signer.SourceRepositoryURI != "" && signer.SourceRepositoryIdentifier != "" {
		name, id = strings.TrimPrefix(signer.SourceRepositoryURI, "https://"), signer.SourceRepositoryIdentifier
	}
	if signer.Issuer != github {
		name += " (" + strings.TrimPrefix(signer.Issuer, "https://") + ")"
	}
	return Signer{Name: name, ID: signer.Issuer + " " + id}
}
