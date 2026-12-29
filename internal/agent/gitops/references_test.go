package gitops

import (
	"maps"
	"slices"
	"testing"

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
