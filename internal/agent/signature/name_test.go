package signature

import (
	"testing"

	"github.com/sigstore/sigstore-go/pkg/fulcio/certificate"
)

func TestName(t *testing.T) {
	for want, signer := range map[string]certificate.Summary{
		"github.com/example/photos": {
			SubjectAlternativeName: "https://github.com/example/photos/.github/workflows/release.yml@refs/tags/v2.4.1",
			Extensions:             certificate.Extensions{Issuer: "https://token.actions.githubusercontent.com", SourceRepositoryURI: "https://github.com/example/photos"},
		},
		"release@example.com (accounts.example.com)": {
			SubjectAlternativeName: "release@example.com", Extensions: certificate.Extensions{Issuer: "https://accounts.example.com"},
		},
	} {
		if got := name(&signer); got != want {
			t.Errorf("name() = %q, want %q", got, want)
		}
	}
}
