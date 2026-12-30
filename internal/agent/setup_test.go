package agent

import (
	"slices"
	"testing"

	"github.com/mbrosenberg/nodekeep/internal/agent/change"
	"github.com/mbrosenberg/nodekeep/internal/agent/platform"
)

// TestSetUpOrder checks that Pocket ID has an account before anybody else can reach it. Its
// first visitor could otherwise become its administrator.
func TestSetUpOrder(t *testing.T) {
	s := &service{Options: Options{Platform: &platform.Platform{}}}
	steps := s.platformSteps(nil, change.Step{Title: "Create the account"})
	index := func(title string) int {
		return slices.IndexFunc(steps, func(step change.Step) bool { return step.Title == title })
	}
	if signIn, account, traefik := index("Prepare the sign-in with passkeys"), index("Create the account"), index("Start Traefik"); signIn < 0 || account != signIn+1 || traefik < account {
		t.Errorf("the steps have the places %d, %d, and %d", signIn, account, traefik)
	}
}
