package agent

import (
	"cmp"
	"context"
	"crypto/x509"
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
	"github.com/mbrosenberg/nodekeep/internal/agent/homenet"
	"github.com/mbrosenberg/nodekeep/internal/agent/messages"
	"github.com/mbrosenberg/nodekeep/internal/agent/platform"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	"github.com/mbrosenberg/nodekeep/internal/agent/vault"
	"github.com/mbrosenberg/nodekeep/internal/choices"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/internal/text"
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

// addressNow returns the address at home that the node has now, which the router may have changed. Without a
// network, there is none.
func addressNow(settings platform.Settings) string {
	if platform.HasAddress(settings.Address) {
		return settings.Address
	}
	address, _ := platform.HomeAddress()
	return address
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
	response.Address = addressNow(settings)
	if network := homenet.Around(response.Address, homenet.Local(nil)); network.IsValid() {
		response.HomeNetwork, response.HomeDevices = network.String(), int32(homenet.Neighbours(s.Firewall.Root, network)) //nolint:gosec // The kernel knows a few thousand at most.
	}
	if settings.PublicRecord {
		record, err := s.Platform.PublicRecord(ctx)
		if err != nil {
			return nil, err
		}
		response.PublicRecord = &nodekeepv1.PublicRecord{Names: settings.PublicNames(), Address: record.Address, Problem: record.Problem}
		if !record.Checked.IsZero() {
			response.PublicRecord.CheckTime = timestamppb.New(record.Checked)
		}
	}
	refused, err := s.refusedAt(ctx)
	if err != nil {
		return nil, err
	}
	others, err := s.Platform.OtherCertificates(ctx, routes)
	if err != nil {
		return nil, err
	}
	add := func(route platform.Route, title string) {
		answer := s.answers.of(route)
		address := &nodekeepv1.Address{
			Route: routeToProto(route), Title: title, Problem: answer.lasting(),
			Running: route.Device != nil || slices.ContainsFunc(containers, func(c docker.Container) bool { return c.Name == route.Container && runs(c) }),
		}
		if answer.took > 0 {
			address.AnswerTime = durationpb.New(answer.took)
		}
		if route.Device != nil && route.Device.Certificate != nil {
			address.DeviceCertificate = certificateToProto(*route.Device.Certificate)
		}
		if other, ok := others[route.Host]; ok {
			address.OtherCertificate = certificateToProto(other)
		}
		if !route.Internet {
			address.TunnelTime, address.ContainerTime = optionalTimestamp(refused[route.Host].Tunnel), optionalTimestamp(refused[route.Host].Container)
		}
		response.Addresses = append(response.Addresses, address)
	}
	for _, own := range settings.Routes(routes) {
		service, _ := platform.Find(own.App)
		own.App = ""
		add(own, service.Title)
	}
	for _, route := range routes {
		add(route, targetTitle(route, hosted))
	}
	s.addCertificates(ctx, response.Addresses)
	for _, record := range platform.OwnNames(settings, routes) {
		response.Names = append(response.Names, &nodekeepv1.Name{Name: record.Name, Address: record.Address, Own: true})
	}
	for _, record := range settings.Records {
		response.Names = append(response.Names, &nodekeepv1.Name{Name: record.Name, Address: record.Address})
	}
	for _, provider := range choices.Providers {
		response.DnsProviders = append(response.DnsProviders, &nodekeepv1.Option{Id: provider.ID, Title: provider.Title, KeepsRecord: provider.Records})
	}
	for _, resolver := range choices.Resolvers {
		response.Resolvers = append(response.Resolvers, &nodekeepv1.Option{Id: resolver.ID, Title: resolver.Title})
	}
	return connect.NewResponse(response), nil
}

// addCertificates looks at what a browser gets at each address.
func (s *service) addCertificates(ctx context.Context, addresses []*nodekeepv1.Address) {
	hosts := make([]string, len(addresses))
	for i, address := range addresses {
		hosts[i] = address.GetRoute().GetHost()
	}
	for i, served := range s.servedCertificates(ctx, hosts) {
		if served != nil {
			issuer := cmp.Or(strings.Join(served.Issuer.Organization, " "), served.Issuer.CommonName)
			addresses[i].Certificate = &nodekeepv1.ServedCertificate{Issuer: issuer, EndTime: timestamppb.New(served.NotAfter), Overdue: platform.Overdue(served)}
		}
	}
}

// servedCertificates returns the certificates that a browser gets for some names, or nil for
// one that has none. Often, that of the first name, which is Nodekeep itself, is that of all
// others.
func (s *service) servedCertificates(ctx context.Context, hosts []string) []*x509.Certificate {
	certificates := make([]*x509.Certificate, len(hosts))
	shared, err := s.Platform.Served(ctx, hosts[0])
	var jobs sync.WaitGroup
	for i, host := range hosts {
		if err == nil && shared.VerifyHostname(host) == nil {
			certificates[i] = shared
			continue
		}
		jobs.Go(func() {
			if served, err := s.Platform.Served(ctx, host); err == nil {
				certificates[i] = served
			}
		})
	}
	jobs.Wait()
	return certificates
}

// certificateProblem returns which certificates should have been renewed already, and when each
// of them ends, by the first address that has it.
func (s *service) certificateProblem(ctx context.Context, known lasting) (*problem, map[string]time.Time, error) {
	settings, err := s.Platform.Settings(ctx)
	if err != nil || settings.Domain == "" {
		return nil, nil, err
	}
	routes, err := s.Platform.Routes(ctx)
	if err != nil {
		return nil, nil, err
	}
	var hosts, lines []string
	for _, route := range slices.Concat(settings.Routes(routes), routes) {
		hosts = append(hosts, route.Host)
	}
	ends, old := map[string]time.Time{}, map[string]time.Time{}
	certificates := s.servedCertificates(ctx, hosts)
	for i, served := range certificates {
		host := hosts[i]
		if served == nil {
			if before, ok := known.Of[host]; ok { // Nobody can see now whether it is renewed.
				old[host] = before
			}
			continue
		}
		ends[host] = served.NotAfter
		if !platform.Overdue(served) || slices.ContainsFunc(certificates[:i], served.Equal) {
			continue
		}
		old[host] = served.NotAfter
		if time.Now().After(served.NotAfter) {
			lines = append(lines, "The certificate of "+host+" has ended. Browsers warn about the address.")
		} else {
			lines = append(lines, "The certificate of "+host+" ends "+text.When(served.NotAfter)+".")
		}
	}
	if len(old) == 0 {
		return nil, ends, nil
	}
	if reason := s.Platform.CertificateProblem(ctx); reason != "" {
		lines = append(lines, "Traefik says: "+reason)
	}
	return &problem{lasting{Kind: aboutProblems, Over: "The certificates are renewed", Of: old}, messages.Message{
		Title: "A certificate has not been renewed", Text: strings.Join(lines, "\n"), Link: "/network/domain",
	}}, ends, nil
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
	addresses, err := s.Platform.LookUp(ctx, server, name)
	answer := &nodekeepv1.Answer{Addresses: addresses, Time: durationpb.New(time.Since(start))}
	var problem *net.DNSError
	if err != nil && (!errors.As(err, &problem) || !problem.IsNotFound) {
		answer.Error = server + " does not answer."
	}
	return answer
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
	plan.Undo = &nodekeepv1.Change{Change: &nodekeepv1.Change_RemoveName{RemoveName: &nodekeepv1.RemoveName{Name: record.Name}}}
	var old platform.Record
	if name := request.GetOldName(); name == "" {
		after.Records = append(after.Records, record)
	} else {
		i := recordIndex(before, name)
		if i < 0 {
			return nil, fault.Missing("There is no name %s.", name)
		}
		old, after.Records[i] = before.Records[i], record
		plan.Title = "Change " + old.Name
		plan.Undo = &nodekeepv1.Change{Change: &nodekeepv1.Change_SetName{SetName: &nodekeepv1.SetName{OldName: record.Name, Name: &nodekeepv1.Name{Name: old.Name, Address: old.Address}}}}
	}
	if !strings.HasSuffix(record.Name, "."+before.Domain) {
		plan.Warnings = []string{"At home, this address replaces the one that " + record.Name + " and all names below it have on the internet."}
	}
	return s.planRecords(ctx, user, plan, before, after, old, record)
}

func (s *service) planRemoveName(ctx context.Context, user store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	before, err := s.Platform.Settings(ctx)
	if err != nil {
		return nil, err
	}
	name := c.GetRemoveName().GetName()
	i := recordIndex(before, name)
	if i < 0 {
		return nil, fault.Missing("There is no name %s.", name)
	}
	old, after := before.Records[i], before
	after.Records = slices.Delete(slices.Clone(before.Records), i, i+1)
	plan := &change.Plan{Title: "Remove " + name, Summary: "Nodekeep does not know " + name + " any more."}
	plan.Undo = &nodekeepv1.Change{Change: &nodekeepv1.Change_SetName{SetName: &nodekeepv1.SetName{Name: &nodekeepv1.Name{Name: old.Name, Address: old.Address}}}}
	return s.planRecords(ctx, user, plan, before, after, old, platform.Record{})
}

// planRecords completes the plan for other names at home. old and record are the one that
// changes.
func (s *service) planRecords(ctx context.Context, user store.User, plan *change.Plan, before, after platform.Settings, old, record platform.Record) (*change.Plan, error) {
	routes, err := s.Platform.Routes(ctx)
	if err != nil {
		return nil, err
	}
	if err := platform.CheckNetwork(&after, routes); err != nil {
		return nil, err
	}
	if reflect.DeepEqual(before, after) {
		return nil, change.ErrNothing
	}
	plan.Differences = differences([3]string{"Name", old.Name, record.Name}, [3]string{"Leads to", old.Address, record.Address})
	plan.Locks, plan.Topics = []string{networkLock}, []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_NETWORK}
	plan.Steps = []change.Step{{Title: "Save the names", Check: func(ctx context.Context) error { return s.sameSettings(ctx, before) }, Do: func(ctx context.Context, _ *change.Run) error {
		return s.Platform.SaveSettings(ctx, user.Actor(), after)
	}, Undo: func(ctx context.Context, _ *change.Run) error {
		return errors.Join(s.Platform.SaveSettings(ctx, user.Actor(), before), s.refreshNetwork(ctx))
	}}, s.refreshStep()}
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
	after, routes := before.Move(wanted.GetDomain(), oldRoutes)
	readSettings(&after, wanted)
	after.Internet, after.PublicRecord, after.Previous = wanted.GetInternet(), wanted.GetPublicRecord(), ""
	moves, repair := before.Domain != after.Domain, user.Subject == change.Recoverer
	// Root and a repair have nobody who could sign in at the new domain.
	trial := moves && !repair && user.Subject != rootSubject
	during := after
	if trial { // An address must not be the one that Nodekeep has until the end.
		during.Previous = before.Domain
	}
	if err := platform.CheckNetwork(&during, routes); err != nil {
		return nil, err
	}
	after = during
	after.Previous = ""
	if reflect.DeepEqual(before, after) && token == "" && !repair {
		return nil, change.ErrNothing
	}
	certificate := moves || repair || token != "" || before.Certificate != after.Certificate
	if after.Certificate.Method != choices.CertificateDNS {
		token = ""
	} else if token == "" && !repair { // A repair must not fail because of a token that nobody has any more.
		if before.Certificate.Method == choices.CertificateDNS && before.Certificate.Provider != after.Certificate.Provider || s.checkToken(ctx, after, "") != nil {
			return nil, fault.New("The certificate needs a token of the DNS provider.")
		}
	} else if token != "" {
		if err := s.Platform.CheckProviderToken(ctx, after, token); err != nil {
			return nil, err
		}
	}

	plan := &change.Plan{
		Title: "Change the settings of the network", Locks: networkLocks(), Topics: []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_NETWORK, nodekeepv1.Topic_TOPIC_WORKLOADS},
		Differences: settingsDifferences(before, after, token), Summary: "The settings of the network are in effect.",
		Spares: repair,
	}
	for i, route := range routes {
		if route.Host != oldRoutes[i].Host {
			plan.Differences = append(plan.Differences, &nodekeepv1.Difference{Label: "Address of " + targetTitle(route, nil), Before: oldRoutes[i].Host, After: route.Host})
		}
	}
	if plan.Warnings, err = s.networkWarnings(ctx, before, after); err != nil {
		return nil, err
	}
	if after.Certificate.Unproven(token) {
		plan.Warnings = append(plan.Warnings, "Only the next certificate shows whether the token is right. Nodekeep cannot ask "+after.Certificate.ProviderTitle()+".")
	}
	asChange := func(settings platform.Settings) *nodekeepv1.Change {
		return &nodekeepv1.Change{Change: &nodekeepv1.Change_ChangeSettings{ChangeSettings: &nodekeepv1.ChangeSettings{Settings: settingsToProto(settings)}}}
	}
	back := asChange(before)
	if token == "" { // Nobody knows the old token any more.
		plan.Undo = back
	}

	var asking []string
	if before.Address != after.Address || repair { // The start of one of them may be what was interrupted.
		if asking, err = s.askingApps(ctx); err != nil {
			return nil, err
		}
		for _, app := range asking {
			plan.Locks = append(plan.Locks, workloadLock(app))
		}
	}
	effects := s.settingsEffects(before, after, asking, repair, certificate)
	replaced := &replacedToken{token: token}
	var newIssuer []change.Step
	var signOns map[string]platform.SignOn
	if moves || repair && before.Address == after.Address { // Another address of the node leaves the issuer as it is.
		if signOns, err = s.Platform.SignOns(ctx); err != nil {
			return nil, err
		}
		if len(signOns) > 0 {
			newIssuer = []change.Step{s.newIssuerStep(user)}
		}
		for app := range signOns {
			plan.Locks = append(plan.Locks, workloadLock(app))
		}
	}
	save := s.settingsStep(user, before, during, oldRoutes, routes, replaced, slices.Concat(effects, newIssuer))
	save.UndoTimeout = time.Duration(1+len(signOns)+len(asking)) * change.UndoTimeout // It starts these apps again too.
	save.Recovery = back
	if token != "" && !moves { // The old settings would need the old token.
		save.Recovery = asChange(after)
	}
	plan.Steps = append([]change.Step{save}, effects...)
	if certificate {
		plan.Steps = append(plan.Steps, change.Step{Title: "Wait for the certificate", Do: func(ctx context.Context, _ *change.Run) error {
			return s.Platform.WaitForCertificate(ctx, after)
		}})
	}
	plan.Steps = append(plan.Steps, newIssuer...)
	if trial {
		plan.Title, plan.Summary = "Move to "+after.Domain, "Nodekeep runs at "+after.URL()+"."
		plan.Steps = append(plan.Steps, s.tryDomainStep(user, after, asChange(after)), change.Step{Title: "Let go of " + before.Domain, Do: func(ctx context.Context, _ *change.Run) error {
			return errors.Join(s.Platform.SaveSettings(ctx, user.Actor(), after), s.refreshNetwork(ctx))
		}})
	}
	plan.Steps = append(plan.Steps, s.publicRecordSteps(before, after, replaced)...)
	plan.Expect(func(ctx context.Context) error {
		now, err := s.Platform.Routes(ctx)
		if err == nil && !reflect.DeepEqual(now, oldRoutes) {
			err = errNetworkChanged
		}
		return errors.Join(err, s.sameSettings(ctx, before))
	})
	return plan, nil
}

// settingsEffects are what brings other settings into effect. asking are the apps that ask the
// node for the addresses of names. With all, no service is as it should be.
func (s *service) settingsEffects(before, after platform.Settings, asking []string, all, certificate bool) []change.Step {
	all = all || before.Domain != after.Domain
	var steps []change.Step
	if all || before.Address != after.Address {
		steps = append(steps, s.deployStep(platform.CoreDNS))
	}
	if len(asking) > 0 {
		steps = append(steps, s.deployAskingStep(asking))
	}
	if all {
		steps = append(steps, s.deployStep(platform.PocketID), s.signInStep())
	}
	if certificate {
		steps = append(steps, s.deployStep(platform.Traefik))
	}
	if all {
		steps = append(steps, s.deployStep(platform.Nodekeep))
	}
	return append(steps, s.refreshStep())
}

func (s *service) deployStep(name string) change.Step {
	service, _ := platform.Find(name)
	return change.Step{Title: "Start " + service.Title, Disconnects: service.Front, Do: func(ctx context.Context, run *change.Run) error {
		return s.Platform.Deploy(ctx, name, run.Log)
	}}
}

// replacedToken is a token of the DNS provider that takes the place of an old one. An empty
// one replaces nothing.
type replacedToken struct {
	token, old string
	done       bool
}

// settingsStep saves other settings. effects are what brings them into effect, now and when
// they go back.
func (s *service) settingsStep(user store.User, before, after platform.Settings, oldRoutes, routes []platform.Route, token *replacedToken, effects []change.Step) change.Step {
	path := vault.Service(platform.Traefik)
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
		if token.token != "" {
			values, err := s.Platform.Vault.Values(ctx, path)
			if err != nil {
				return err
			}
			token.old, token.done = values[platform.DNSToken], true
			if err := s.Platform.Vault.Set(ctx, path, platform.DNSToken, token.token); err != nil {
				return err
			}
		}
		if err := replace(ctx, after, oldRoutes, routes); err != nil {
			return err
		}
		// The authority for the certificate visits Traefik as soon as it starts.
		return s.HoldFirewall(ctx)
	}, Undo: func(ctx context.Context, run *change.Run) error {
		if token.done {
			if err := s.Platform.Vault.Set(ctx, path, platform.DNSToken, token.old); err != nil {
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
func (s *service) tryDomainStep(user store.User, after platform.Settings, finish *nodekeepv1.Change) change.Step {
	return change.Step{Title: "Sign in at " + after.Host(), Do: func(ctx context.Context, run *change.Run) error {
		link, err := s.Platform.SetupLink(ctx, after, user.Subject)
		if err == nil {
			run.SetResult(change.Result{Label: "Link for your new passkey", Value: link, Link: true, Hint: "Open it in another tab, and add a passkey"})
		}
		return err
	}, Trial: &change.Trial{
		Question: "Add a passkey with the link below, and then sign in at " + after.URL() + ". Does it work?", Lifetime: moveTrials * s.Trial, Finish: finish,
	}}
}

// publicRecordSteps bring the records on the internet in line with the settings.
func (s *service) publicRecordSteps(before, after platform.Settings, token *replacedToken) []change.Step {
	moves := before.Domain != after.Domain
	old, names := before.PublicNames(), after.PublicNames()
	remove := func(ctx context.Context, run *change.Run, settings platform.Settings, names []string, token string) {
		if err := s.Platform.RemovePublicRecords(ctx, settings, names, token); err != nil {
			run.Warn("Nodekeep cannot remove what leads " + strings.Join(names, " and ") + " to your router. You can do it at Cloudflare: " + err.Error())
		}
	}
	var steps []change.Step
	if added := without(names, old); len(added) > 0 {
		steps = append(steps, change.Step{Title: "Lead " + strings.Join(added, " and ") + " to your router", Do: func(ctx context.Context, run *change.Run) error {
			err := s.Platform.UpdatePublicRecord(ctx)
			if err != nil && moves { // The user has moved already. Nodekeep tries it again later.
				run.Warn(err.Error())
				return nil
			}
			return err
		}, Undo: func(ctx context.Context, run *change.Run) error { // One of them may be there already.
			remove(ctx, run, after, added, "")
			return nil
		}})
	}
	if gone := without(old, names); len(gone) > 0 {
		steps = append(steps, change.Step{Title: "Remove " + strings.Join(gone, " and ") + " from the internet", Do: func(ctx context.Context, run *change.Run) error {
			remove(ctx, run, before, gone, token.old)
			return nil
		}})
	}
	return steps
}

// networkWarnings says what the user has to do besides.
func (s *service) networkWarnings(ctx context.Context, before, after platform.Settings) ([]string, error) {
	var warnings []string
	moves := before.Domain != after.Domain
	if moves {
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
	if (moves || before.Certificate.Method != after.Certificate.Method) && after.Certificate.Method == choices.CertificateHTTPS {
		warnings = append(warnings, "The authority visits each address from the internet. All of them have to lead to your router, and it has to forward port 443 to this node.")
	}
	if before.Certificate.Method != after.Certificate.Method && after.Certificate.Method == choices.CertificateOwn {
		warnings = append(warnings, "Browsers warn of these certificates until the device trusts the authority of this node. Install it on this device first.")
	}
	if home, err := platform.HomeAddress(); before.Address != after.Address && err == nil && !platform.HasAddress(after.Address) {
		warnings = append(warnings, fmt.Sprintf("The node has the address %s right now. If it does not have %s too, this goes back.", home, after.Address))
	}
	if before.Address != after.Address {
		more, err := s.vpnWarnings(ctx)
		if err != nil {
			return nil, err
		}
		warnings = append(warnings, more...)
	}
	if after.Internet && !before.Internet {
		warnings = append(warnings, "Everyone on the internet can open the sign-in of Nodekeep. Only administrators get further, with their passkey.")
	}
	return warnings, nil
}

func settingsDifferences(before, after platform.Settings, token string) []*nodekeepv1.Difference {
	methods := map[string]string{choices.CertificateHTTPS: "Let's Encrypt, over HTTPS", choices.CertificateDNS: "Let's Encrypt, over DNS", choices.CertificateOwn: "From this node"}
	all := differences([][3]string{
		{"Domain", before.Domain, after.Domain},
		{"Address of the node", before.Address, after.Address},
		{"DNS resolver", before.ResolverTitle(), after.ResolverTitle()},
		{"Certificate", methods[before.Certificate.Method], methods[after.Certificate.Method]},
		{"DNS provider", before.Certificate.ProviderTitle(), after.Certificate.ProviderTitle()},
		{"Email address", before.Certificate.Email, after.Certificate.Email},
		{"Nodekeep on the internet", onOff[before.Internet], onOff[after.Internet]},
		{"Record on the internet", onOff[before.PublicRecord], onOff[after.PublicRecord]},
	}...)
	if token != "" {
		all = append(all, &nodekeepv1.Difference{Label: "Token of the DNS provider", After: "Replaced"})
	}
	return all
}
