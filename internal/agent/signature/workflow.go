package signature

import (
	"encoding/hex"
	"errors"
	"fmt"
	"slices"

	"github.com/sigstore/sigstore-go/pkg/bundle"
	"github.com/sigstore/sigstore-go/pkg/fulcio/certificate"
	"github.com/sigstore/sigstore-go/pkg/verify"
)

// provenance is the statement of GitHub that a workflow has built a file.
const provenance = "https://slsa.dev/provenance/v1"

// Workflow is a workflow of a repository on GitHub.
type Workflow struct {
	// Repository is its address, such as "https://github.com/example/photos".
	Repository string
	// ID is the number of the repository. Another one can take over the name, but not the number.
	ID string
	// File is the path of the workflow in the repository.
	File string
}

// Built checks that a run of the workflow for one of the refs has built the file with a name
// and a SHA-256. signed is what the run says about it. It returns the commit of the run.
func (w Workflow) Built(verifier *verify.Verifier, signed []byte, name, sum string, refs ...string) (commit string, err error) {
	digest, err := hex.DecodeString(sum)
	if err != nil {
		return "", err
	}
	var file bundle.Bundle
	if err := file.UnmarshalJSON(signed); err != nil {
		return "", err
	}
	// The error of a wrong identity would not say who has signed, so trusts looks at it below.
	result, err := verifier.Verify(&file, verify.NewPolicy(verify.WithArtifactDigest("sha256", digest), verify.WithoutIdentitiesUnsafe()))
	if err != nil {
		return "", err
	}
	if result.Signature == nil || result.Signature.Certificate == nil || result.Statement == nil {
		return "", errors.New("it does not say who has built the file")
	}
	signer := result.Signature.Certificate
	if !w.trusts(signer, refs) {
		return "", fmt.Errorf("it is from %s, for %s", signer.SubjectAlternativeName, signer.SourceRepositoryRef)
	}
	if result.Statement.GetPredicateType() != provenance {
		return "", errors.New("it does not say what has built the file")
	}
	for _, subject := range result.Statement.GetSubject() {
		// The digest alone also fits a file that somebody has given another name.
		if subject.GetName() == name && subject.GetDigest()["sha256"] == sum {
			return signer.SourceRepositoryDigest, nil
		}
	}
	return "", fmt.Errorf("it is for a file with another name than %s", name)
}

// trusts reports whether a certificate belongs to a run of the workflow for one of the refs.
func (w Workflow) trusts(signer *certificate.Summary, refs []string) bool {
	return signer.Issuer == github &&
		signer.SourceRepositoryURI == w.Repository && signer.SourceRepositoryIdentifier == w.ID &&
		slices.Contains(refs, signer.SourceRepositoryRef) &&
		signer.SubjectAlternativeName == w.Repository+"/"+w.File+"@"+signer.SourceRepositoryRef
}
