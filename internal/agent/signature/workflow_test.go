package signature_test

import (
	"strings"
	"testing"

	"github.com/sigstore/sigstore-go/pkg/fulcio/certificate"

	"github.com/mbrosenberg/nodekeep/internal/agent/signature"
	"github.com/mbrosenberg/nodekeep/test/fake"
)

func TestBuilt(t *testing.T) {
	const repository, id, file, name = "https://github.com/example/photos", "42", ".github/workflows/release.yml", "photos_1.1.0.tar.gz"
	sum := strings.Repeat("a", 64)
	verifier, err := fake.Verifier()
	if err != nil {
		t.Fatal(err)
	}
	workflow := signature.Workflow{Repository: repository, ID: id, File: file}
	right := fake.Workflow(repository, id, file, "refs/heads/main")
	changed := func(change func(*certificate.Summary)) certificate.Summary {
		signer := right
		change(&signer)
		return signer
	}
	for title, test := range map[string]struct {
		signer               certificate.Summary
		name, sum, statement string
		change               func(string) string
		problem              string
	}{
		"from main":                {signer: right},
		"from the tag":             {signer: fake.Workflow(repository, id, file, "refs/tags/v1.1.0")},
		"from another tag":         {signer: fake.Workflow(repository, id, file, "refs/tags/v1.0.0"), problem: "it is from"},
		"from another branch":      {signer: fake.Workflow(repository, id, file, "refs/heads/main2"), problem: "it is from"},
		"from another workflow":    {signer: fake.Workflow(repository, id, ".github/workflows/ci.yml", "refs/heads/main"), problem: "it is from"},
		"from another repository":  {signer: fake.Workflow("https://github.com/example/photos2", id, file, "refs/heads/main"), problem: "it is from"},
		"from another owner":       {signer: fake.Workflow(repository, "43", file, "refs/heads/main"), problem: "it is from"},
		"from no workflow":         {signer: fake.Account("release@example.com"), problem: "it is from release@example.com"},
		"from another issuer":      {signer: changed(func(s *certificate.Summary) { s.Issuer = "https://accounts.example.com" }), problem: "it is from"},
		"from a borrowed workflow": {signer: changed(func(s *certificate.Summary) { s.SourceRepositoryURI = "https://github.com/example/other" }), problem: "it is from"},
		"for another ref than the workflow": {
			signer: changed(func(s *certificate.Summary) { s.SubjectAlternativeName = repository + "/" + file + "@refs/heads/other" }), problem: "it is from",
		},
		"for another file":      {signer: right, sum: strings.Repeat("b", 64), problem: "digest"},
		"for another name":      {signer: right, name: "photos_1.0.0.tar.gz", problem: "another name"},
		"for another statement": {signer: right, statement: fake.Signed, problem: "what has built"},
		"changed":               {signer: right, change: func(s string) string { return strings.Replace(s, `"sig":"`, `"sig":"AAAA`, 1) }, problem: "verif"},
		"no signature at all":   {signer: right, change: func(string) string { return "{}" }, problem: " "},
	} {
		t.Run(title, func(t *testing.T) {
			if test.name == "" {
				test.name = name
			}
			if test.sum == "" {
				test.sum = sum
			}
			if test.statement == "" {
				test.statement = fake.Built
			}
			signed, err := fake.Signature(test.signer, test.name, test.sum, test.statement)
			if err != nil {
				t.Fatal(err)
			}
			if test.change != nil {
				signed = []byte(test.change(string(signed)))
			}
			commit, err := workflow.Built(verifier, signed, name, sum, "refs/heads/main", "refs/tags/v1.1.0")
			if test.problem == "" {
				if err != nil || commit != strings.Repeat("c", 40) {
					t.Errorf("Built() = %q, %v", commit, err)
				}
			} else if err == nil || !strings.Contains(err.Error(), test.problem) {
				t.Errorf("Built() = %q, %v; want %q", commit, err, test.problem)
			}
		})
	}
}
