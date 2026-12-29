package gitops

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/secrets"
)

func TestSecretReferences(t *testing.T) {
	r := newRepository(t)
	r.commit(r.local, "Mention secrets", map[string]string{
		"stacks/docs/compose.yaml": "x-nodekeep-secrets:\n  - secret/apps/docs/oidc\n  - secret/apps/docs/oidc\n  - \"secret/data/platform/pocket-id/encryption\"\n" + compose("1.8.0"),
		// Invalid stacks may use secrets too.
		"stacks/notes/compose.yaml":  "include: [x.yaml] # secret/apps/docs/oidc, http://localhost/v1/secret/data/apps/notes/db\n",
		"stacks/photos/compose.yaml": "# secret/apps/photos/db/more secret/apps/photos my-secret/apps/photos/db secret/other/photos/db secret/apps/photos/dbBackup secret/apps/../x\n",
	})
	e, _ := r.engine(&fakeDocker{}, "")
	got, err := e.SecretReferences(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	want := map[secrets.Path][]string{
		{Scope: "apps", Target: "docs", Topic: "oidc"}:                {"docs", "notes"},
		{Scope: "platform", Target: "pocket-id", Topic: "encryption"}: {"docs"},
		{Scope: "apps", Target: "notes", Topic: "db"}:                 {"notes"},
	}
	if !maps.EqualFunc(got, want, slices.Equal) {
		t.Errorf("SecretReferences() = %v, want %v", got, want)
	}
	if list, err := e.Stacks(t.Context()); err != nil || list.Stacks[0].Drift == DriftFailed {
		t.Errorf("a stack with an extension field is invalid: %+v, %v", list.Stacks, err)
	}

	r.commit(r.local, "Break the settings", map[string]string{"nodekeep.yaml": "version: 9\n"})
	if _, err := e.SecretReferences(t.Context()); err == nil {
		t.Error("SecretReferences() of a broken repository succeeded")
	}
}

// TestMentionedSecretsIsBounded covers a file that consists of paths of secrets.
func TestMentionedSecretsIsBounded(t *testing.T) {
	var content strings.Builder
	count := 0
	for ; content.Len() < maxFileBytes; count++ {
		fmt.Fprintf(&content, "secret/apps/a/%d\n", count)
	}
	paths := map[secrets.Path]struct{}{}
	elapsed, _ := measure(func() { mentionedSecrets([]byte(content.String()), paths) })
	if len(paths) != count || elapsed > 3*time.Second {
		t.Errorf("found %d of %d paths in %s", len(paths), count, elapsed)
	}
}
