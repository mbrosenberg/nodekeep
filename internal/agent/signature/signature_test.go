package signature_test

import (
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/sigstore/sigstore-go/pkg/root"
	"github.com/sigstore/sigstore-go/pkg/verify"

	"github.com/mbrosenberg/nodekeep/internal/agent/registry"
	"github.com/mbrosenberg/nodekeep/internal/agent/signature"
	"github.com/mbrosenberg/nodekeep/test/fake"
)

type answers func(path string) (body []byte, ok bool)

func (a answers) RoundTrip(r *http.Request) (*http.Response, error) {
	body, ok := a(r.URL.Path)
	status := http.StatusOK
	if !ok {
		status = http.StatusNotFound
	}
	return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(string(body))), Request: r}, nil
}

func TestSigners(t *testing.T) {
	const signer = "release@example.com"
	digest, other := "sha256:"+strings.Repeat("a", 64), "sha256:"+strings.Repeat("b", 64)
	sign := func(digest, statement string) []byte {
		file, err := fake.Signature(fake.Account(signer), "", digest, statement)
		if err != nil {
			t.Fatal(err)
		}
		return file
	}
	right := sign(digest, fake.Signed)
	for name, test := range map[string]struct {
		files     [][]byte
		untrusted bool
		want      []string
	}{
		"signed":                  {files: [][]byte{right, right}, want: []string{signer + " (accounts.example.com)"}},
		"not signed":              {},
		"another image is signed": {files: [][]byte{sign(other, fake.Signed)}},
		"only described":          {files: [][]byte{sign(digest, "https://cosign.sigstore.dev/attestation/vuln/v1")}},
		"changed":                 {files: [][]byte{[]byte(strings.Replace(string(right), `"sig":"`, `"sig":"AAAA`, 1))}},
		"no signature at all":     {files: [][]byte{[]byte("{}"), []byte("x")}},
		"keys of somebody else":   {files: [][]byte{right}, untrusted: true},
	} {
		t.Run(name, func(t *testing.T) {
			checker := &signature.Checker{Verifier: fake.Verifier, Registry: &registry.Client{HTTP: &http.Client{Transport: answers(func(path string) ([]byte, bool) {
				return attached(path, digest, test.files)
			})}}}
			if test.untrusted {
				checker.Verifier = func() (*verify.Verifier, error) {
					return verify.NewVerifier(&root.TrustedRoot{}, verify.WithObserverTimestamps(1))
				}
			}
			image, err := registry.Parse("ghcr.io/example/photos:2.4")
			if err != nil {
				t.Fatal(err)
			}
			signers, err := checker.Signers(t.Context(), image, digest)
			var got []string
			for _, signer := range signers {
				got = append(got, signer.Name)
			}
			if err != nil || !slices.Equal(got, test.want) {
				t.Errorf("got %q, %v; want %q", got, err, test.want)
			}
		})
	}
}

// TestSigstoreDoesNotAnswer checks that Nodekeep does not wait for it with each image.
func TestSigstoreDoesNotAnswer(t *testing.T) {
	requests := 0
	verifier := signature.Sigstore(t.TempDir(), &http.Client{Transport: answers(func(string) ([]byte, bool) {
		requests++
		return nil, false
	})})
	if _, err := verifier(); err == nil || requests == 0 {
		t.Fatalf("after %d requests, err = %v", requests, err)
	}
	before := requests
	if _, err := verifier(); err == nil || requests != before {
		t.Errorf("after %d more requests, err = %v", requests-before, err)
	}
}

// attached answers like a registry that keeps the list of files under a tag.
func attached(path, digest string, files [][]byte) ([]byte, bool) {
	const list, manifest, blob = "/v2/example/photos/manifests/sha256-", "/v2/example/photos/manifests/sha256:", "/v2/example/photos/blobs/sha256:"
	number := func(name string) string { return strings.Repeat(name, 64) }
	type item struct{ MediaType, Digest string }
	switch {
	case path == list+strings.TrimPrefix(digest, "sha256:") && files != nil:
		var items []item
		for i := range files {
			items = append(items, item{Digest: "sha256:" + number(string(rune('0'+i)))})
		}
		body, _ := json.Marshal(map[string]any{"manifests": items})
		return body, true
	case strings.HasPrefix(path, manifest):
		body, _ := json.Marshal(map[string]any{"layers": []item{{"application/vnd.dev.sigstore.bundle.v0.3+json", "sha256:" + strings.TrimPrefix(path, manifest)}}})
		return body, true
	case strings.HasPrefix(path, blob):
		return files[strings.TrimPrefix(path, blob)[0]-'0'], true
	}
	return nil, false
}
