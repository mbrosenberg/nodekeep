package agent

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/mbrosenberg/nodekeep/internal/agent/change"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/platform"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	"github.com/mbrosenberg/nodekeep/internal/agent/vault"
	"github.com/mbrosenberg/nodekeep/internal/choices"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
)

func (s *service) registerSetup() { s.Changes.Handle("set_up", s.planSetup) }

// planSetup plans the installation of the platform. Each step can be repeated, so that
// another attempt continues where the last one has stopped.
func (s *service) planSetup(ctx context.Context, user store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	if user.Subject != rootSubject {
		return nil, fault.New("Only root on the node can set it up. Run this there: sudo nodekeepctl setup")
	}
	request := c.GetSetUp()
	settings, err := s.setupSettings(ctx, request)
	if err != nil {
		return nil, err
	}
	token := strings.TrimSpace(request.GetDnsToken())
	if settings.Certificate.Method == choices.CertificateDNS && token == "" && s.checkToken(ctx, settings, "") != nil {
		return nil, fault.New("The certificate needs a token of the DNS provider. Name the domain again to enter it, or use --dns-token-file.")
	}
	if token != "" {
		if err := s.Platform.CheckProviderToken(ctx, settings, token); err != nil {
			return nil, err
		}
	}
	admin := strings.TrimSpace(request.GetAdminName())
	if admin == "" {
		admin = "Admin"
	}
	plan := &change.Plan{
		Title: "Set up Nodekeep for " + settings.Domain,
		Steps: slices.Concat([]change.Step{
			{Title: "Save the settings", Do: func(ctx context.Context, _ *change.Run) error {
				// A restoration that has not brought back any settings must not go on in a node
				// that is set up in another way.
				if _, err := s.Platform.Settings(ctx); errors.Is(err, platform.ErrNoSettings) {
					if err := s.Backups.EndRestoration(ctx); err != nil {
						return err
					}
				}
				if err := s.Platform.SaveSettings(ctx, user.Actor(), settings); err != nil {
					return err
				}
				// The authority for the certificate visits Traefik as soon as it starts.
				return s.HoldFirewall(ctx)
			}},
			{Title: "Install Docker, and the tools of Nodekeep", Do: func(ctx context.Context, run *change.Run) error {
				return s.Platform.InstallTools(ctx, run.Log)
			}},
		}, s.platformSteps(func(ctx context.Context) error { return s.checkToken(ctx, settings, token) }, change.Step{
			Title: "Create the account of " + admin, Do: func(ctx context.Context, run *change.Run) error {
				link, err := s.Platform.AddFirstAdmin(ctx, admin)
				if err == nil && link != "" {
					run.SetResult(change.Result{Label: "Link for the first sign-in", Value: link, Link: true, Hint: "Open it once within 24 hours, and add a passkey."})
				}
				return err
			},
		})),
		Locks:   networkLocks(),
		Topics:  []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_WORKLOADS},
		Summary: "Nodekeep runs at " + settings.URL() + ".",
	}
	return plan, nil
}

// platformSteps start all services on a new node. withVault is done as soon as OpenBao works,
// and withPeople before anybody else reaches Pocket ID: until there is an account, it gives the
// first visitor one that may do everything.
func (s *service) platformSteps(withVault func(context.Context) error, withPeople ...change.Step) []change.Step {
	var steps []change.Step
	for _, service := range platform.Services {
		if service.Name != platform.OpenBao {
			step := s.deployStep(service.Name)
			step.Disconnects = false // Nobody has a page open yet.
			steps = append(steps, step)
		} else {
			steps = append(steps, change.Step{Title: "Start OpenBao, and prepare it", Do: func(ctx context.Context, run *change.Run) error {
				if err := s.Platform.SetUpVault(ctx, run.Log); err != nil {
					return err
				}
				return withVault(ctx)
			}})
		}
		if service.Name == platform.PocketID {
			steps = append(append(steps, s.signInStep()), withPeople...)
		}
	}
	return steps
}

// networkLocks are for a change of the network and all services, with others next to it.
func networkLocks(others ...string) []string {
	locks := append([]string{networkLock}, others...)
	for _, service := range platform.Services {
		locks = append(locks, workloadLock(service.Name))
	}
	return locks
}

func (s *service) signInStep() change.Step {
	return change.Step{Title: "Prepare the sign-in with passkeys", Do: func(ctx context.Context, _ *change.Run) error { return s.Platform.SetUpSignIn(ctx) }}
}

// setupSettings returns the settings of the request, or those of an earlier attempt.
func (s *service) setupSettings(ctx context.Context, request *nodekeepv1.SetUp) (platform.Settings, error) {
	settings, err := s.Platform.Settings(ctx)
	wanted := request.GetSettings()
	if wanted == nil {
		if errors.Is(err, platform.ErrNoSettings) {
			return settings, fault.New("This node has no settings yet. Name a domain.")
		}
		return settings, err
	}
	if err != nil && !errors.Is(err, platform.ErrNoSettings) {
		return settings, err
	}
	settings.Domain = wanted.GetDomain()
	readSettings(&settings, wanted)
	if settings.Address == "" {
		if settings.Address, err = platform.HomeAddress(); err != nil {
			return settings, fault.New("The address of this node in the network is not known. Name it.")
		}
	}
	if err := settings.Check(); err != nil {
		return settings, err
	}
	return settings, nil
}

// readSettings takes what every request says, but the domain.
func readSettings(settings *platform.Settings, wanted *nodekeepv1.Settings) {
	certificate := wanted.GetCertificate()
	settings.Address, settings.Resolver = wanted.GetAddress(), wanted.GetResolver()
	settings.Certificate = platform.Certificate{Method: certificate.GetMethod(), Email: certificate.GetEmail(), Provider: certificate.GetProvider()}
}

// checkToken stores the token of the DNS provider, or checks that there is one.
func (s *service) checkToken(ctx context.Context, settings platform.Settings, token string) error {
	if settings.Certificate.Method != choices.CertificateDNS {
		return nil
	}
	path := vault.Service(platform.Traefik)
	if token != "" {
		return s.Platform.Vault.Set(ctx, path, platform.DNSToken, token)
	}
	values, err := s.Platform.Vault.Values(ctx, path)
	if err != nil {
		return err
	}
	if values[platform.DNSToken] == "" {
		return fault.New("the certificate needs a token of the DNS provider")
	}
	return nil
}
