package agent

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mbrosenberg/nodekeep/internal/agent/change"
	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/platform"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	"github.com/mbrosenberg/nodekeep/internal/agent/vault"
	"github.com/mbrosenberg/nodekeep/internal/choices"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
)

const (
	// networkLock is for the settings and all addresses.
	networkLock = "network"
	// moveTrials is how many times longer than another trial the one of a new domain takes.
	// The user has to add a passkey first.
	moveTrials    = 5
	lookUpTimeout = 5 * time.Second
)

var errNetworkChanged = fault.New("The network has changed in the meantime. Make the change again.")

func (s *service) registerNetwork() {
	s.Changes.Handle("set_route", s.planSetRoute)
	s.Changes.Handle("remove_route", s.planRemoveRoute)
	s.Changes.Handle("set_name", s.planSetName)
	s.Changes.Handle("remove_name", s.planRemoveName)
	s.Changes.Handle("change_settings", s.planChangeSettings)
}

func settingsToProto(settings platform.Settings) *nodekeepv1.Settings {
	return &nodekeepv1.Settings{
		Domain: settings.Domain, Address: settings.Address, Resolver: settings.Resolver, Internet: settings.Internet, PublicRecord: settings.PublicRecord,
		Certificate: &nodekeepv1.Certificate{Method: settings.Certificate.Method, Email: settings.Certificate.Email, Provider: settings.Certificate.Provider},
	}
}

func (s *service) GetNetwork(ctx context.Context, _ *connect.Request[nodekeepv1.GetNetworkRequest]) (*connect.Response[nodekeepv1.GetNetworkResponse], error) {
	settings, err := s.Platform.Settings(ctx)
	if err != nil {
		return nil, err
	}
	routes, err := s.Platform.Routes(ctx)
	if err != nil {
		return nil, err
	}
	hosted, err := s.Apps.All(ctx)
	if err != nil {
		return nil, err
	}
	containers, err := s.Docker.List(ctx)
	if err != nil {
		return nil, err
	}
	response := &nodekeepv1.GetNetworkResponse{Settings: settingsToProto(settings), Authority: s.Platform.Authority()}
	response.Address, _ = platform.HomeAddress() // Without a network, there is none.
	if settings.PublicRecord {
		record, err := s.Platform.PublicRecord(ctx)
		if err != nil {
			return nil, err
		}
		response.PublicRecord = &nodekeepv1.PublicRecord{Name: settings.PublicName(), Address: record.Address, Problem: record.Problem}
		if !record.Checked.IsZero() {
			response.PublicRecord.CheckTime = timestamppb.New(record.Checked)
		}
	}
	add := func(route platform.Route, title string) {
		response.Addresses = append(response.Addresses, &nodekeepv1.Address{
			Route: routeToProto(route), Title: title,
			Running: slices.ContainsFunc(containers, func(c docker.Container) bool { return c.Name == route.Container && runs(c) }),
		})
	}
	for _, own := range settings.Routes(routes) {
		service, _ := platform.Find(own.App)
		own.App = ""
		add(own, service.Title)
	}
	for _, route := range routes {
		add(route, cmp.Or(hosted[route.App].Title, route.App))
	}
	var jobs sync.WaitGroup
	for _, address := range response.Addresses {
		jobs.Go(func() {
			if served, err := s.Platform.Served(ctx, address.GetRoute().GetHost()); err == nil {
				issuer := cmp.Or(strings.Join(served.Issuer.Organization, " "), served.Issuer.CommonName)
				address.Certificate = &nodekeepv1.ServedCertificate{Issuer: issuer, EndTime: timestamppb.New(served.NotAfter)}
			}
		})
	}
	jobs.Wait()
	for _, record := range settings.Records {
		response.Names = append(response.Names, &nodekeepv1.Name{Name: record.Name, Address: record.Address})
	}
	for _, provider := range choices.Providers {
		response.DnsProviders = append(response.DnsProviders, &nodekeepv1.Option{Id: provider.ID, Title: provider.Title})
	}
	for _, resolver := range choices.Resolvers {
		response.Resolvers = append(response.Resolvers, &nodekeepv1.Option{Id: resolver.ID, Title: resolver.Title})
	}
	return connect.NewResponse(response), nil
}

func (s *service) LookUpName(ctx context.Context, req *connect.Request[nodekeepv1.LookUpNameRequest]) (*connect.Response[nodekeepv1.LookUpNameResponse], error) {
	settings, err := s.Platform.Settings(ctx)
	if err != nil {
		return nil, err
	}
	name := settings.Below(req.Msg.GetName())
	if !platform.ValidName(name) {
		return nil, fault.Newf("%q is not a name", req.Msg.GetName())
	}
	response := &nodekeepv1.LookUpNameResponse{Name: name}
	var jobs sync.WaitGroup
	jobs.Go(func() { response.Home = s.lookUp(ctx, settings.Address, name) })
	jobs.Go(func() { response.Internet = s.lookUp(ctx, settings.PublicResolver(), name) })
	jobs.Wait()
	return connect.NewResponse(response), nil
}

func (s *service) lookUp(ctx context.Context, server, name string) *nodekeepv1.Answer {
	ctx, cancel := context.WithTimeout(ctx, lookUpTimeout)
	defer cancel()
	start := time.Now()
	addresses, err := s.LookUp(ctx, server, name)
	answer := &nodekeepv1.Answer{Addresses: addresses, Time: durationpb.New(time.Since(start))}
	var problem *net.DNSError
	if err != nil && (!errors.As(err, &problem) || !problem.IsNotFound) {
		answer.Error = server + " does not answer."
	}
	return answer
}

// LookUp asks a DNS server for the addresses of a name.
func LookUp(ctx context.Context, server, name string) ([]string, error) {
	resolver := net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, net.JoinHostPort(server, "53"))
	}}
	// The dot keeps the resolver from adding a domain.
	return resolver.LookupHost(ctx, name+".")
}

func recordIndex(settings platform.Settings, name string) int {
	return slices.IndexFunc(settings.Records, func(r platform.Record) bool { return r.Name == name })
}

func (s *service) planSetName(ctx context.Context, user store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	request := c.GetSetName()
	before, err := s.Platform.Settings(ctx)
	if err != nil {
		return nil, err
	}
	after := before
	after.Records = slices.Clone(before.Records)
	record := platform.Record{Name: before.Below(request.GetName().GetName()), Address: strings.TrimSpace(request.GetName().GetAddress())}
	plan := &change.Plan{Title: "Add " + record.Name, Summary: "At home, " + record.Name + " leads to " + record.Address + "."}
	undo := &nodekeepv1.Change{Change: &nodekeepv1.Change_RemoveName{RemoveName: &nodekeepv1.RemoveName{Name: record.Name}}}
	var old platform.Record
	if name := request.GetOldName(); name == "" {
		after.Records = append(after.Records, record)
	} else {
		i := recordIndex(before, name)
		if i < 0 {
			return nil, fault.Newf("There is no name %s.", name)
		}
		old, after.Records[i] = before.Records[i], record
		plan.Title = "Change " + old.Name
		undo = &nodekeepv1.Change{Change: &nodekeepv1.Change_SetName{SetName: &nodekeepv1.SetName{OldName: record.Name, Name: &nodekeepv1.Name{Name: old.Name, Address: old.Address}}}}
	}
	if _, _, err := store.Load[platform.Route](ctx, s.Store, platform.KindRoute, record.Name); err == nil {
		return nil, fault.Newf("%s leads to an app already.", record.Name)
	} else if !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	if !strings.HasSuffix(record.Name, "."+before.Domain) {
		plan.Warnings = []string{"At home, this address replaces the one that " + record.Name + " and all names below it have on the internet."}
	}
	return s.planRecords(user, plan, before, after, old, record, undo)
}

func (s *service) planRemoveName(ctx context.Context, user store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	before, err := s.Platform.Settings(ctx)
	if err != nil {
		return nil, err
	}
	name := c.GetRemoveName().GetName()
	i := recordIndex(before, name)
	if i < 0 {
		return nil, fault.Newf("There is no name %s.", name)
	}
	old, after := before.Records[i], before
	after.Records = slices.Delete(slices.Clone(before.Records), i, i+1)
	plan := &change.Plan{Title: "Remove " + name, Summary: "Nodekeep does not know " + name + " any more."}
	undo := &nodekeepv1.Change{Change: &nodekeepv1.Change_SetName{SetName: &nodekeepv1.SetName{Name: &nodekeepv1.Name{Name: old.Name, Address: old.Address}}}}
	return s.planRecords(user, plan, before, after, old, platform.Record{}, undo)
}

// planRecords completes the plan for other names at home. old and record are the one that
// changes.
func (s *service) planRecords(user store.User, plan *change.Plan, before, after platform.Settings, old, record platform.Record, undo *nodekeepv1.Change) (*change.Plan, error) {
	if err := after.Check(); err != nil {
		return nil, err
	}
	if reflect.DeepEqual(before, after) {
		return nil, fault.New("Nothing would change.")
	}
	for _, item := range [][3]string{{"Name", old.Name, record.Name}, {"Leads to", old.Address, record.Address}} {
		if item[1] != item[2] {
			plan.Differences = append(plan.Differences, &nodekeepv1.Difference{Label: item[0], Before: item[1], After: item[2]})
		}
	}
	plan.Undo, plan.Locks, plan.Topics = undo, []string{networkLock}, []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_NETWORK}
	plan.Steps = guarded([]change.Step{{Title: "Save the names", Do: func(ctx context.Context, _ *change.Run) error {
		return s.Platform.SaveSettings(ctx, user.Actor(), after)
	}, Undo: func(ctx context.Context, _ *change.Run) error {
		return errors.Join(s.Platform.SaveSettings(ctx, user.Actor(), before), s.Platform.Refresh(ctx))
	}}, {Title: "Tell CoreDNS", Do: func(ctx context.Context, _ *change.Run) error { return s.Platform.Refresh(ctx) }}}, func(ctx context.Context) error {
		return s.sameSettings(ctx, before)
	})
	return plan, nil
}

func (s *service) sameSettings(ctx context.Context, settings platform.Settings) error {
	now, err := s.Platform.Settings(ctx)
	if err == nil && !reflect.DeepEqual(now, settings) {
		err = errNetworkChanged
	}
	return err
}

func (s *service) planChangeSettings(ctx context.Context, user store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	wanted, token := c.GetChangeSettings().GetSettings(), strings.TrimSpace(c.GetChangeSettings().GetDnsToken())
	before, err := s.Platform.Settings(ctx)
	if err != nil {
		return nil, err
	}
	oldRoutes, err := s.Platform.Routes(ctx)
	if err != nil {
		return nil, err
	}
	after, routes := before.Move(strings.ToLower(strings.Trim(wanted.GetDomain(), ". ")), oldRoutes)
	readSettings(&after, wanted)
	after.Internet, after.PublicRecord, after.Previous = wanted.GetInternet(), wanted.GetPublicRecord(), ""
	if err := checkNetwork(&after, routes); err != nil {
		return nil, err
	}
	repair := user.Subject == change.Recoverer
	if reflect.DeepEqual(before, after) && token == "" && !repair {
		return nil, fault.New("Nothing would change.")
	}
	moves := before.Domain != after.Domain
	certificate := moves || repair || token != "" || before.Certificate != after.Certificate
	if after.Certificate.Method != choices.CertificateDNS {
		token = ""
	} else if token == "" {
		if before.Certificate.Method == choices.CertificateDNS && before.Certificate.Provider != after.Certificate.Provider || s.checkToken(ctx, after, "") != nil {
			return nil, fault.New("The certificate needs a token of the DNS provider.")
		}
	}

	plan := &change.Plan{
		Title: "Change the settings of the network", Locks: []string{networkLock}, Topics: []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_NETWORK, nodekeepv1.Topic_TOPIC_WORKLOADS},
		Differences: settingsDifferences(before, after, token), Summary: "The settings of the network are in effect.",
	}
	for _, service := range platform.Services {
		plan.Locks = append(plan.Locks, workloadLock(service.Name))
	}
	for i, route := range routes {
		if route.Host != oldRoutes[i].Host {
			plan.Differences = append(plan.Differences, &nodekeepv1.Difference{Label: "Address of " + route.App, Before: oldRoutes[i].Host, After: route.Host})
		}
	}
	if plan.Warnings, err = s.networkWarnings(ctx, before, after); err != nil {
		return nil, err
	}
	back := &nodekeepv1.Change{Change: &nodekeepv1.Change_ChangeSettings{ChangeSettings: &nodekeepv1.ChangeSettings{Settings: settingsToProto(before)}}}
	if token == "" { // Nobody knows the old token any more.
		plan.Undo = back
	}

	// Root and a repair have nobody who could sign in at the new domain.
	trial := moves && !repair && user.Subject != rootSubject
	during := after
	if trial {
		during.Previous = before.Domain
	}
	var effects []change.Step
	if moves || repair || before.Address != after.Address {
		effects = append(effects, s.deployStep(platform.CoreDNS, false))
	}
	if moves || repair {
		effects = append(effects, s.deployStep(platform.PocketID, false),
			change.Step{Title: "Prepare the sign-in with passkeys", Do: func(ctx context.Context, _ *change.Run) error { return s.Platform.SetUpSignIn(ctx) }})
	}
	if certificate {
		effects = append(effects, s.deployStep(platform.Traefik, true))
	}
	if moves || repair {
		effects = append(effects, s.deployStep(platform.Nodekeep, true))
	}
	effects = append(effects, s.refreshStep())

	save := s.settingsStep(user, before, during, oldRoutes, routes, token, effects)
	save.Recovery = back
	plan.Steps = append([]change.Step{save}, effects...)
	if certificate {
		plan.Steps = append(plan.Steps, change.Step{Title: "Wait for the certificate", Do: func(ctx context.Context, _ *change.Run) error {
			return s.Platform.WaitForCertificate(ctx, after)
		}})
	}
	if trial {
		plan.Title, plan.Summary = "Move to "+after.Domain, "Nodekeep runs at "+after.URL()+"."
		plan.Steps = append(plan.Steps, s.tryDomainStep(user, after), change.Step{Title: "Let go of " + before.Domain, Do: func(ctx context.Context, _ *change.Run) error {
			return errors.Join(s.Platform.SaveSettings(ctx, user.Actor(), after), s.Platform.Refresh(ctx))
		}})
	}
	plan.Steps = append(plan.Steps, s.publicRecordSteps(before, after, moves)...)
	plan.Steps = guarded(plan.Steps, func(ctx context.Context) error {
		now, err := s.Platform.Routes(ctx)
		if err == nil && !reflect.DeepEqual(now, oldRoutes) {
			err = errNetworkChanged
		}
		return errors.Join(err, s.sameSettings(ctx, before))
	})
	return plan, nil
}

// checkNetwork checks settings together with all addresses.
func checkNetwork(settings *platform.Settings, routes []platform.Route) error {
	if err := settings.Check(); err != nil {
		return err
	}
	taken := map[string]bool{}
	for _, record := range settings.Records {
		taken[record.Name] = true
	}
	for i := range routes {
		if err := routes[i].Check(*settings); err != nil {
			return err
		}
		if taken[routes[i].Host] {
			return fault.Newf("%s would lead to two places.", routes[i].Host)
		}
		taken[routes[i].Host] = true
	}
	return nil
}

func (s *service) deployStep(name string, disconnects bool) change.Step {
	service, _ := platform.Find(name)
	return change.Step{Title: "Start " + service.Title + " with the new settings", Disconnects: disconnects, Do: func(ctx context.Context, run *change.Run) error {
		return s.Platform.Deploy(ctx, name, run.Log)
	}}
}

// settingsStep saves other settings. effects are what brings them into effect, now and when
// they go back.
func (s *service) settingsStep(user store.User, before, after platform.Settings, oldRoutes, routes []platform.Route, token string, effects []change.Step) change.Step {
	oldToken := ""
	replace := func(ctx context.Context, settings platform.Settings, from, to []platform.Route) error {
		for i := range from {
			if from[i].Host != to[i].Host {
				if err := s.replaceRoute(ctx, user, &from[i], &to[i]); err != nil {
					return err
				}
			}
		}
		return s.Platform.SaveSettings(ctx, user.Actor(), settings)
	}
	return change.Step{Title: "Save the settings", Do: func(ctx context.Context, _ *change.Run) error {
		if token != "" {
			values, err := s.Platform.Vault.Values(ctx, vault.Service(platform.Traefik))
			if err != nil {
				return err
			}
			oldToken = values["DNS_TOKEN"]
			if err := s.checkToken(ctx, after, token); err != nil {
				return err
			}
		}
		return replace(ctx, after, oldRoutes, routes)
	}, Undo: func(ctx context.Context, run *change.Run) error {
		if oldToken != "" {
			if err := s.Platform.Vault.Set(ctx, vault.Service(platform.Traefik), "DNS_TOKEN", oldToken); err != nil {
				return err
			}
		}
		if err := replace(ctx, before, routes, oldRoutes); err != nil {
			return err
		}
		var problems []error
		for _, effect := range effects {
			problems = append(problems, effect.Do(ctx, run))
		}
		return errors.Join(problems...)
	}}
}

// tryDomainStep waits until the user has signed in at another domain. A passkey belongs to
// one domain, so the user needs a new one.
func (s *service) tryDomainStep(user store.User, after platform.Settings) change.Step {
	return change.Step{Title: "Sign in at " + after.Host(), Do: func(ctx context.Context, run *change.Run) error {
		link, err := s.Platform.SetupLink(ctx, after, user.Subject)
		if err == nil {
			run.SetResult(change.Result{Label: "Link for your new passkey", Value: link, Hint: "Open it in another tab, and add a passkey"})
		}
		return err
	}, Trial: &change.Trial{
		Question: "Add a passkey with the link below, and then sign in at " + after.URL() + ". Does it work?", Lifetime: moveTrials * s.Trial,
	}}
}

// publicRecordSteps bring the record on the internet in line with the settings.
func (s *service) publicRecordSteps(before, after platform.Settings, moves bool) []change.Step {
	var steps []change.Step
	if after.PublicRecord && (moves || !before.PublicRecord) {
		steps = append(steps, change.Step{Title: "Lead " + after.PublicName() + " to your router", Do: func(ctx context.Context, run *change.Run) error {
			err := s.Platform.UpdatePublicRecord(ctx)
			if err != nil && moves { // The user has moved already. Nodekeep tries it again later.
				run.Warn(err.Error())
				return nil
			}
			return err
		}})
	}
	if before.PublicRecord && (moves || !after.PublicRecord) {
		steps = append(steps, change.Step{Title: "Remove " + before.PublicName() + " from the internet", Do: func(ctx context.Context, run *change.Run) error {
			if err := s.Platform.RemovePublicRecord(ctx, before); err != nil {
				run.Warn("It is still there, and you can remove it at Cloudflare: " + err.Error())
			}
			return nil
		}})
	}
	return steps
}

// networkWarnings says what the user has to do besides.
func (s *service) networkWarnings(ctx context.Context, before, after platform.Settings) ([]string, error) {
	var warnings []string
	if before.Domain != after.Domain {
		warnings = append(warnings, "A passkey belongs to one domain. Everyone needs a new one, and you begin: a link for yours appears when Nodekeep runs at the new address.")
		hosted, err := s.Apps.All(ctx)
		if err != nil {
			return nil, err
		}
		var mention []string
		for _, app := range hosted {
			if strings.Contains(app.Compose, before.Domain) {
				mention = append(mention, app.Title)
			}
		}
		if len(mention) > 0 {
			slices.Sort(mention)
			warnings = append(warnings, "These apps have the old domain in their Compose file. Change it there afterwards: "+strings.Join(mention, ", ")+".")
		}
	}
	if (before.Domain != after.Domain || before.Certificate.Method != after.Certificate.Method) && after.Certificate.Method == choices.CertificateHTTPS {
		warnings = append(warnings, "The authority visits each address from the internet. All of them have to lead to your router, and it has to forward port 443 to this node.")
	}
	if before.Certificate.Method != after.Certificate.Method && after.Certificate.Method == choices.CertificateOwn {
		warnings = append(warnings, "Browsers warn of these certificates until the device trusts the authority of this node. Install it on this device first.")
	}
	if home, err := platform.HomeAddress(); before.Address != after.Address && err == nil && home != after.Address {
		warnings = append(warnings, fmt.Sprintf("The node has the address %s right now. If it does not have %s too, this goes back.", home, after.Address))
	}
	if after.Internet && !before.Internet {
		warnings = append(warnings, "Everyone on the internet can open the sign-in of Nodekeep. Only administrators get further, with their passkey.")
	}
	return warnings, nil
}

func settingsDifferences(before, after platform.Settings, token string) []*nodekeepv1.Difference {
	yes := map[bool]string{true: "On", false: "Off"}
	methods := map[string]string{choices.CertificateHTTPS: "Let's Encrypt, over HTTPS", choices.CertificateDNS: "Let's Encrypt, over DNS", choices.CertificateOwn: "From this node"}
	var differences []*nodekeepv1.Difference
	for _, item := range [][3]string{
		{"Domain", before.Domain, after.Domain},
		{"Address of the node", before.Address, after.Address},
		{"DNS resolver", choices.ResolverTitle(before.Resolver), choices.ResolverTitle(after.Resolver)},
		{"Certificate", methods[before.Certificate.Method], methods[after.Certificate.Method]},
		{"DNS provider", choices.ProviderTitle(before.Certificate.Provider), choices.ProviderTitle(after.Certificate.Provider)},
		{"Email address", before.Certificate.Email, after.Certificate.Email},
		{"Nodekeep on the internet", yes[before.Internet], yes[after.Internet]},
		{"Record on the internet", yes[before.PublicRecord], yes[after.PublicRecord]},
	} {
		if item[1] != item[2] {
			differences = append(differences, &nodekeepv1.Difference{Label: item[0], Before: item[1], After: item[2]})
		}
	}
	if token != "" {
		differences = append(differences, &nodekeepv1.Difference{Label: "Token of the DNS provider", After: "Replaced"})
	}
	return differences
}
