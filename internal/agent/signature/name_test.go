package signature

import (
	"testing"

	"github.com/sigstore/sigstore-go/pkg/fulcio/certificate"
)

func TestRead(t *testing.T) {
	const repository, codefresh = "https://github.com/example/photos", "https://g.codefresh.io/example/photos:1/2"
	for want, signer := range map[Signer]certificate.Summary{
		{Name: "github.com/example/photos", ID: github + " 42"}: {
			SubjectAlternativeName: repository + "/.github/workflows/release.yml@refs/tags/v2.4.1",
			Extensions:             certificate.Extensions{Issuer: github, SourceRepositoryURI: repository, SourceRepositoryIdentifier: "42"},
		},
		{Name: "github.com/example/photos (gitlab.example.com)", ID: "https://gitlab.example.com 42"}: {
			SubjectAlternativeName: repository, Extensions: certificate.Extensions{Issuer: "https://gitlab.example.com", SourceRepositoryURI: repository, SourceRepositoryIdentifier: "42"},
		},
		// Whoever has an account there says which repository it is.
		{Name: codefresh + " (oidc.codefresh.io)", ID: "https://oidc.codefresh.io " + codefresh}: {
			SubjectAlternativeName: codefresh, Extensions: certificate.Extensions{Issuer: "https://oidc.codefresh.io", SourceRepositoryURI: repository},
		},
		{Name: "release@example.com (accounts.example.com)", ID: "https://accounts.example.com release@example.com"}: {
			SubjectAlternativeName: "release@example.com", Extensions: certificate.Extensions{Issuer: "https://accounts.example.com"},
		},
	} {
		if got := read(&signer); got != want {
			t.Errorf("read() = %+v, want %+v", got, want)
		}
	}
}
