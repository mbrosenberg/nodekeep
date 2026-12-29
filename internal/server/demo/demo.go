// Package demo provides synthetic data, so that Nodekeep can be tried without a
// host agent or an identity provider. It also simulates operations: they go
// through the same runs, logs, and audit events as real ones, but change only
// data in memory. Nothing here describes a real system.
package demo

import (
	"time"

	"github.com/mbrosenberg/nodekeep/internal/server/launcher"
	"github.com/mbrosenberg/nodekeep/internal/server/rbac"
	"github.com/mbrosenberg/nodekeep/internal/server/store"
)

const (
	adminEmail  = "alex@example.com"
	memberEmail = "sam@example.com"
)

// Identity returns the synthetic user for a role.
func Identity(role rbac.Role) store.Identity {
	identity := store.Identity{Method: "demo", AuthenticatedAt: time.Now()}
	if role == rbac.Admin {
		identity.Subject, identity.DisplayName, identity.Email = "demo-admin", "Alex", adminEmail
		identity.Groups = []string{rbac.DefaultAdminGroup}
	} else {
		identity.Subject, identity.DisplayName, identity.Email = "demo-member", "Sam", memberEmail
		identity.Groups = []string{"nodekeep-users"}
	}
	return identity
}

// Launcher returns the synthetic applications.
func Launcher() launcher.Config {
	app := func(id, name, description string) launcher.Application {
		return launcher.Application{ID: id, Name: name, Description: description, URL: "https://" + id + ".home.example.dev/", Icon: id}
	}
	return launcher.Config{
		BaseDomain: "home.example.dev",
		Applications: []launcher.Application{
			app("budget", "Budget", "Household budget"),
			app("photos", "Photos", "Family albums"),
			app("recipes", "Recipes", "Meal planner"),
			app("notes", "Notes", "Shared notes"),
			app("docs", "Docs", "Manuals and papers"),
		},
		AdminLinks: map[string]string{
			"traefik":   "https://traefik.home.example.dev/",
			"pocket-id": "https://id.home.example.dev/",
			"openbao":   "https://openbao.home.example.dev/",
		},
	}
}
