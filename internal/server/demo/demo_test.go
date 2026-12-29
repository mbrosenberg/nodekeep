package demo

import (
	"errors"
	"testing"

	"github.com/mbrosenberg/nodekeep/internal/server/launcher"
	"github.com/mbrosenberg/nodekeep/internal/server/rbac"
	"github.com/mbrosenberg/nodekeep/internal/server/store"
	"github.com/mbrosenberg/nodekeep/internal/server/telemetry"
)

func TestIdentitiesMapToTheirRoles(t *testing.T) {
	mapper := rbac.Mapper{AdminGroup: rbac.DefaultAdminGroup}
	for role, name := range map[rbac.Role]string{rbac.Admin: "Alex", rbac.Member: "Sam"} {
		identity := Identity(role)
		if got := mapper.RoleFor(identity.Groups); got != role || identity.DisplayName != name {
			t.Errorf("identity for %s = %+v with role %s", role, identity, got)
		}
	}
}

func TestSourceMatchesLauncher(t *testing.T) {
	source := NewSource()
	list, err := source.Containers(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for id, status := range Launcher().Statuses(list) {
		want := launcher.StatusRunning
		if id == "docs" {
			want = launcher.StatusStopped
		}
		if status != want {
			t.Errorf("%s is %s, want %s", id, status, want)
		}
	}
	for _, container := range list.Containers {
		lines, err := source.Logs(t.Context(), container.ID, 20)
		if err != nil || len(lines) != 20 {
			t.Errorf("Logs(%s) = %d lines, %v", container.Name, len(lines), err)
		}
	}
	if _, err := source.Logs(t.Context(), "ffffffffffff", 1); !errors.Is(err, telemetry.ErrNotFound) {
		t.Errorf("Logs() of an unknown container = %v, want ErrNotFound", err)
	}
}

func TestSeed(t *testing.T) {
	db, err := store.Open(t.Context(), store.Memory)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := Seed(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if count, err := db.VerifyAudit(t.Context()); err != nil || count == 0 {
		t.Errorf("VerifyAudit() = %d, %v", count, err)
	}
}
