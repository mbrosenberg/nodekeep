package agent

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mbrosenberg/nodekeep/internal/agent/backup"
	"github.com/mbrosenberg/nodekeep/internal/agent/daemons"
	"github.com/mbrosenberg/nodekeep/internal/agent/debian"
	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/events"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	"github.com/mbrosenberg/nodekeep/internal/agent/system"
	"github.com/mbrosenberg/nodekeep/internal/agent/vault"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
)

// area is a part of the product that the overview has a line for.
type area struct {
	name string
	// look finds out how the area is. It fills in only its own part of the answer.
	look func(*pass, context.Context, *nodekeepv1.GetOverviewResponse) error
	// topics say what the answer depends on. Until one of them changes, it stays for as long as keep
	// says, which depends on how much work it is, and on how fast something changes that has no topic.
	topics []nodekeepv1.Topic
	keep   time.Duration
}

// areas are all that the overview looks at. Every open page asks for it each minute, and a small node
// has to bear that.
var areas = []area{
	{"apps", (*pass).lookAtApps, []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_WORKLOADS, nodekeepv1.Topic_TOPIC_NETWORK}, overviewPeriod},
	{"network", (*pass).lookAtNetwork, []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_NETWORK, nodekeepv1.Topic_TOPIC_FIREWALL, nodekeepv1.Topic_TOPIC_WORKLOADS, nodekeepv1.Topic_TOPIC_NODE}, 5 * time.Minute},
	{"people", (*pass).lookAtPeople, []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_PEOPLE}, 10 * time.Minute},
	{"secrets", (*pass).lookAtSecrets, []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_SECRETS, nodekeepv1.Topic_TOPIC_WORKLOADS}, 10 * time.Minute},
	{"security", (*pass).lookAtSecurity, []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_SECURITY, nodekeepv1.Topic_TOPIC_HARDENING, nodekeepv1.Topic_TOPIC_WORKLOADS}, 10 * time.Minute},
	{"backups", (*pass).lookAtBackups, []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_BACKUPS, nodekeepv1.Topic_TOPIC_WORKLOADS}, 5 * time.Minute},
	// Each run can be that of a job.
	{"automation", (*pass).lookAtAutomation, []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_AUTOMATION, nodekeepv1.Topic_TOPIC_RUNS}, 5 * time.Minute},
	{"storage", (*pass).lookAtStorage, []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_NODE, nodekeepv1.Topic_TOPIC_DOCKER}, 5 * time.Minute},
	{"node", (*pass).lookAtNode, []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_NODE, nodekeepv1.Topic_TOPIC_HARDENING, nodekeepv1.Topic_TOPIC_WORKLOADS, nodekeepv1.Topic_TOPIC_SETTINGS}, overviewPeriod},
	// What an app mounts, and what a playbook does, can need a service.
	{"services", (*pass).lookAtServices, []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_NODE, nodekeepv1.Topic_TOPIC_WORKLOADS, nodekeepv1.Topic_TOPIC_AUTOMATION}, 5 * time.Minute},
}

const (
	// overviewPeriod is a little less than the minute after which a page asks again.
	overviewPeriod = 50 * time.Second
	// overviewTimeout is how long one area can take, so that the others do not wait for it forever.
	overviewTimeout = 8 * time.Second
	// removableTimeout is how long it can take to find out what a clean-up frees. Docker can need much
	// longer for that on an SD card, and the rest about the storage does not wait for it.
	removableTimeout = 5 * time.Second
	// servicesTimeout is how long it can take to find out which services nobody needs. Once the
	// packages have changed, a small computer needs much longer, and LearnServices does that ahead.
	servicesTimeout = 3 * time.Second
)

// pass is one look at the areas. What several of them need is found out at most once in it.
type pass struct {
	*service
	problems func() ([]*nodekeepv1.HealthProblem, error)
	// changed tells that this look has found other problems of the node than the one before.
	changed bool
	hosted  func() (hosted, error)
}

// hosted are the containers by what they belong to, and why some of them have ended.
type hosted struct {
	apps, services []workload
	unmanaged      []docker.Container
	crashes        map[string]string
	// known tells that Docker has answered.
	known bool
}

func (s *service) newPass(ctx context.Context) *pass {
	p := &pass{
		service: s,
		hosted: sync.OnceValues(func() (found hosted, err error) {
			containers, err := s.Docker.List(ctx)
			if err != nil {
				return found, err
			}
			found.known = true
			if found.apps, found.services, found.unmanaged, err = s.group(ctx, containers); err != nil {
				return found, err
			}
			found.crashes = s.crashesOf(ctx, containers)
			return found, nil
		}),
	}
	p.problems = sync.OnceValues(func() (found []*nodekeepv1.HealthProblem, err error) {
		found, p.changed, err = s.healthNow(ctx)
		return found, err
	})
	return p
}

// overview remembers how each area is. The zero value knows nothing yet.
type overview struct {
	mu      sync.Mutex
	changes *events.Listener
	known   map[string]knownArea
}

type knownArea struct {
	*nodekeepv1.GetOverviewResponse
	at time.Time
}

func (s *service) GetOverview(ctx context.Context, _ *connect.Request[nodekeepv1.GetOverviewRequest]) (*connect.Response[nodekeepv1.GetOverviewResponse], error) {
	response, err := s.overviewNow(ctx)
	if err != nil {
		return nil, err
	}
	s.address(ctx, response)
	return connect.NewResponse(response), nil
}

// overviewNow looks at each area that may have changed. One that cannot be looked at is absent.
func (s *service) overviewNow(ctx context.Context) (*nodekeepv1.GetOverviewResponse, error) {
	s.overview.mu.Lock()
	defer s.overview.mu.Unlock()
	if s.overview.changes == nil {
		s.overview.changes, s.overview.known = s.Events.Listen(), map[string]knownArea{}
	}
	// What changes from now on counts for the next look.
	changed := s.overview.changes.Take()
	now := time.Now()
	// The next page needs the answer too, if this one has gone away.
	looking, cancel := context.WithTimeout(context.WithoutCancel(ctx), overviewTimeout)
	defer cancel()
	pass := s.newPass(looking)
	found, old := make([]knownArea, len(areas)), make([]bool, len(areas))
	var looks sync.WaitGroup
	for i, area := range areas {
		known, ok := s.overview.known[area.name]
		if ok && now.Sub(known.at) < area.keep && !slices.ContainsFunc(area.topics, func(topic nodekeepv1.Topic) bool { return slices.Contains(changed, topic) }) {
			found[i], old[i] = known, true
			continue
		}
		delete(s.overview.known, area.name)
		looks.Go(func() {
			part := &nodekeepv1.GetOverviewResponse{}
			if err := area.look(pass, looking, part); err != nil {
				slog.Warn("cannot find out how an area is", "area", area.name, "error", err)
				return
			}
			found[i] = knownArea{part, now}
		})
	}
	looks.Wait()
	response := &nodekeepv1.GetOverviewResponse{}
	var last time.Time
	for i, area := range areas {
		part := found[i]
		if part.GetOverviewResponse == nil {
			continue
		}
		s.overview.known[area.name] = part
		// It may not know of the new problem yet. Those that were looked at now do.
		if pass.changed && old[i] && slices.Contains(area.topics, nodekeepv1.Topic_TOPIC_NODE) {
			delete(s.overview.known, area.name)
		}
		proto.Merge(response, part.GetOverviewResponse)
		if part.at.After(last) {
			last = part.at
		}
	}
	response.CheckTime = optionalTimestamp(last)
	return response, ctx.Err()
}

// address says what is about the user who asks. All of them share the rest.
func (s *service) address(ctx context.Context, response *nodekeepv1.GetOverviewResponse) {
	who := callerFrom(ctx)
	for _, app := range response.GetApps().GetApps() {
		app.StoppedByUser = app.GetStoppedBy() != "" && app.GetStoppedBy() == who.Actor()
	}
	people := slices.Concat(response.GetPeople().GetWithoutPasskey(), response.GetPeople().GetWithOnePasskey())
	for _, device := range response.GetPeople().GetNewDevices() {
		people = append(people, device.GetPerson())
	}
	for _, person := range people {
		person.Own = person.GetId() == who.Subject
	}
}

func overviewOf(w workload, crashes map[string]string) *nodekeepv1.WorkloadOverview {
	return &nodekeepv1.WorkloadOverview{
		Name: w.name, Title: w.title, Problem: w.problem(crashes), WaitsForDisk: slices.ContainsFunc(w.containers, waitsForDisk), Interrupted: w.owed != nil,
		Runs:       slices.ContainsFunc(w.containers, runs),
		NeedsStart: !slices.ContainsFunc(w.containers, runs) || slices.ContainsFunc(w.containers, func(c docker.Container) bool { return c.Failed && !runs(c) }),
		Stopped:    !w.stopped.IsZero(), StoppedBy: w.stopper,
	}
}

func (s *pass) lookAtApps(ctx context.Context, found *nodekeepv1.GetOverviewResponse) error {
	all, err := s.hosted()
	if err != nil {
		return err
	}
	changed, err := s.changedSources(ctx)
	if err != nil {
		return err
	}
	found.Apps = &nodekeepv1.AppsOverview{}
	for _, app := range all.apps {
		item := overviewOf(app, all.crashes)
		item.SourceChanged = changed[app.name]
		found.Apps.Apps = append(found.Apps.Apps, item)
	}
	for _, container := range all.unmanaged {
		if problemWith(container) != "" {
			found.Apps.BrokenContainers = append(found.Apps.BrokenContainers, container.Name)
		}
	}
	return nil
}

func (s *pass) lookAtNetwork(ctx context.Context, found *nodekeepv1.GetOverviewResponse) error {
	answer, err := s.GetNetwork(ctx, connect.NewRequest(&nodekeepv1.GetNetworkRequest{}))
	if err != nil {
		return err
	}
	state, err := s.firewallState(ctx)
	if err != nil {
		return err
	}
	ports, err := s.openPorts(ctx, state)
	if err != nil {
		return err
	}
	vpn, err := s.loadVPN(ctx)
	if err != nil {
		return err
	}
	network := &nodekeepv1.NetworkOverview{Addresses: int32(len(answer.Msg.GetAddresses())), Firewall: state.On} //nolint:gosec // Nobody has that many.
	for _, address := range answer.Msg.GetAddresses() {
		route := address.GetRoute()
		if route.GetInternet() {
			network.InternetAddresses++
		}
		if address.GetCertificate().GetOverdue() {
			network.OverdueCertificates = append(network.OverdueCertificates, route.GetHost())
		}
		if address.GetTunnelTime() != nil || address.GetContainerTime() != nil {
			network.RefusingAddresses = append(network.RefusingAddresses, route.GetHost())
		}
		if address.GetOtherCertificate() != nil {
			network.OtherCertificates = append(network.OtherCertificates, route.GetHost())
		} else if route.GetDevice() != nil && address.GetProblem() != "" {
			network.SilentDevices = append(network.SilentDevices, route.GetHost())
		}
	}
	open := map[string]bool{}
	for _, port := range ports {
		if port.GetReach() >= nodekeepv1.Reach_REACH_HOME {
			open[fmt.Sprint(port.GetPort(), port.GetProtocol())] = true
		}
	}
	network.OpenPorts = int32(len(open)) //nolint:gosec // There are only 65535 of each protocol.
	if vpn.managed() {
		network.Vpn = vpn.state
	}
	if network.GetVpn() == nodekeepv1.VpnState_VPN_STATE_ON {
		if end := vpn.Self.SignInEnd; !end.IsZero() && time.Until(end) < signInWarning {
			network.VpnEndTime = timestamppb.New(end)
		}
		network.VpnMisled = vpn.config.Moved && !vpn.Self.Leads(vpn.config.Address)
	}
	found.Network = network
	return nil
}

func (s *pass) lookAtPeople(ctx context.Context, found *nodekeepv1.GetOverviewResponse) error {
	all, err := s.directory(ctx)
	if err != nil {
		return err
	}
	devices, err := s.Store.Devices(ctx, time.Now())
	if err != nil {
		return err
	}
	people := &nodekeepv1.PeopleOverview{People: int32(len(all.people)), Groups: int32(len(all.groups))} //nolint:gosec // Nobody knows that many.
	for _, user := range all.people {
		person := &nodekeepv1.PersonOverview{Id: user.ID, Name: user.DisplayName}
		for _, device := range devices {
			if device.Subject == user.ID && !device.Known {
				people.NewDevices = append(people.NewDevices, &nodekeepv1.NewDevice{Person: proto.CloneOf(person), Device: deviceToProto(device, "")})
			}
		}
		if user.Disabled {
			continue
		}
		passkeys, err := s.Platform.People.Passkeys(ctx, user.ID)
		if err != nil {
			return err
		}
		switch len(passkeys) {
		case 0:
			people.WithoutPasskey = append(people.WithoutPasskey, person)
		case 1:
			people.WithOnePasskey = append(people.WithOnePasskey, person)
		}
	}
	found.People = people
	return nil
}

func (s *pass) lookAtSecrets(ctx context.Context, found *nodekeepv1.GetOverviewResponse) error {
	answer, err := s.ListSecrets(ctx, connect.NewRequest(&nodekeepv1.ListSecretsRequest{}))
	if err != nil {
		return err
	}
	secrets := &nodekeepv1.SecretsOverview{Secrets: int32(len(answer.Msg.GetSecrets())), RefusedReads: answer.Msg.RefusedReads} //nolint:gosec // Nobody has that many.
	for _, secret := range answer.Msg.GetSecrets() {
		name := vault.Name(secret.GetPath())
		if !strings.HasPrefix(secret.GetPath(), vault.ScopePlatform) && len(secret.GetContainers()) == 0 {
			secrets.Unused++
		}
		if len(secret.GetOutdatedContainers()) > 0 && !slices.ContainsFunc(secrets.GetOutdatedApps(), func(app *nodekeepv1.WorkloadOverview) bool { return app.GetName() == name }) {
			secrets.OutdatedApps = append(secrets.OutdatedApps, &nodekeepv1.WorkloadOverview{Name: name, Title: secret.GetOwner()})
		}
	}
	found.Secrets = secrets
	return nil
}

func (s *pass) lookAtSecurity(ctx context.Context, found *nodekeepv1.GetOverviewResponse) error {
	view, err := s.security(ctx)
	if err != nil {
		return err
	}
	security := &nodekeepv1.SecurityOverview{Totals: view.totals()}
	if security.ScanTime, err = s.scanTime(ctx); err != nil {
		return err
	}
	worst := int32(-1)
	for _, target := range view.targets {
		if target.report.Problem != "" {
			security.FailedTargets = append(security.FailedTargets, target.proto())
		}
		if target.update != nil {
			for _, workload := range target.workloads {
				security.Updates = append(security.Updates, &nodekeepv1.WorkloadUpdate{Workload: workload.name, Title: titleIn(target, workload), Patch: target.update.proto()})
			}
		}
		for finding := range view.open(target, target.report.Findings) {
			if risk := view.risk(target, finding).Total(); view.threats[finding.ID].Exploited && risk > worst {
				worst, security.AttackedId, security.AttackedTitle = risk, finding.ID, target.title
			}
		}
	}
	for _, patch := range view.patches {
		if patch.harmless() {
			security.HarmlessPatches = append(security.HarmlessPatches, patch.id)
		}
	}
	report, err := store.OptionalFact[hardeningReport](ctx, s.Store, factHardening, nodeTarget)
	if err != nil {
		return err
	}
	decisions, err := s.decisions(ctx)
	if err != nil {
		return err
	}
	security.HardeningChecked = !report.At.IsZero()
	for id, rule := range report.Rules {
		if rule.state(decisions[id]) == nodekeepv1.HardeningState_HARDENING_STATE_OPEN {
			security.OpenRules++
		}
	}
	security.WorstNeedsLook = view.worstNeedsLook(security.GetTotals().GetRisk())
	found.Security = security
	return nil
}

// worstNeedsLook reports whether no harmless patch closes the worst vulnerability, but one that
// somebody has to look at first. risk is the worst one.
func (v *securityView) worstNeedsLook(risk int32) bool {
	patched := false
	for _, target := range v.targets {
		for finding := range v.open(target, target.report.Findings) {
			patch := v.patchOf(target, finding)
			if v.risk(target, finding).Total() < risk || patch != nil && patch.harmless() {
				continue
			}
			if patch == nil { // Then the risk stays in any case.
				return false
			}
			patched = true
		}
	}
	return patched
}

func (s *pass) lookAtBackups(ctx context.Context, found *nodekeepv1.GetOverviewResponse) error {
	status, err := s.Backups.Status(ctx)
	if err != nil {
		return err
	}
	answer, err := s.describeBackups(ctx, status)
	if err != nil {
		return err
	}
	backups := &nodekeepv1.BackupsOverview{Problem: answer.GetProblem(), SecondProblem: answer.GetSecond().GetProblem(), OnOneDisk: answer.GetTarget().GetWithApps()}
	if answer.GetTarget() != nil {
		backups.Places++
	}
	if answer.GetSecond() != nil {
		backups.Places++
		backups.OnOneDisk = backups.GetOnOneDisk() && answer.GetSecond().GetTarget().GetWithApps()
	}
	var ofNode *timestamppb.Timestamp
	for _, item := range answer.GetItems() {
		if item.GetProblem() != "" {
			backups.Failed = append(backups.Failed, item.GetTitle())
		}
		if item.GetOverdue() {
			backups.Overdue = append(backups.Overdue, item.GetTitle())
		}
		// One from before a change of an app says nothing about the others.
		regular := slices.IndexFunc(item.GetBackups(), func(saved *nodekeepv1.Backup) bool { return !saved.GetBeforeChange() })
		switch {
		case !item.GetPresent():
		case regular < 0:
			backups.Missing = append(backups.Missing, item.GetTitle())
		case item.GetName() == backup.Node:
			ofNode = item.GetBackups()[regular].GetCreateTime()
		default:
			backups.Apps++
			if at := item.GetBackups()[regular].GetCreateTime(); backups.GetLastTime() == nil || at.AsTime().Before(backups.GetLastTime().AsTime()) {
				backups.LastTime = at
			}
		}
		var tested *nodekeepv1.Backup // The one that was tested last.
		for _, saved := range item.GetBackups() {
			if saved.GetTestTime() != nil && (tested == nil || saved.GetTestTime().AsTime().After(tested.GetTestTime().AsTime())) {
				tested = saved
			}
		}
		if tested != nil {
			backups.Tested = true
		}
		if tested.GetTestProblem() != "" {
			backups.Broken = append(backups.Broken, item.GetTitle())
		}
	}
	backups.LastTime = cmp.Or(backups.GetLastTime(), ofNode)
	found.Backups = backups
	return nil
}

func (s *pass) lookAtAutomation(ctx context.Context, found *nodekeepv1.GetOverviewResponse) error {
	jobs, err := s.jobs(ctx)
	if err != nil {
		return err
	}
	runs, err := s.Store.LastJobs(ctx)
	if err != nil {
		return err
	}
	automation := &nodekeepv1.AutomationOverview{Jobs: int32(len(jobs))} //nolint:gosec // Nobody has that many.
	for _, job := range jobs {
		if !job.On { // Somebody wants it to be like that.
			continue
		}
		state, err := store.OptionalFact[jobState](ctx, s.Store, factJob, job.name)
		if err != nil {
			return err
		}
		run, ran := runs[job.name]
		problem, unchecked, err := s.problemOf(ctx, job, state, run)
		if err != nil {
			return err
		}
		if problem != "" {
			automation.Stuck = append(automation.Stuck, &nodekeepv1.StuckJob{Name: job.name, Title: job.Title, Problem: problem})
		}
		if ran && run.Status == store.RunFailed {
			automation.Failed = append(automation.Failed, &nodekeepv1.FailedJob{
				Name: job.name, Title: job.Title, RunId: run.ID, EndTime: optionalTimestamp(*cmp.Or(run.FinishedAt, &run.StartedAt)), CanRetry: !unchecked && s.Changes.CanRetry(run.ID),
				WentBack: slices.ContainsFunc(run.Steps, func(step store.Step) bool { return step.GoesBack && step.Status == store.StepDone }),
			})
		}
	}
	slices.SortStableFunc(automation.Failed, func(a, b *nodekeepv1.FailedJob) int { return b.GetEndTime().AsTime().Compare(a.GetEndTime().AsTime()) })
	found.Automation = automation
	return nil
}

// ofDisks are the problems of the node that belong to its storage.
var ofDisks = []nodekeepv1.HealthProblemKind{
	nodekeepv1.HealthProblemKind_HEALTH_PROBLEM_KIND_DISK_FAILS, nodekeepv1.HealthProblemKind_HEALTH_PROBLEM_KIND_DISK_MISSING,
	nodekeepv1.HealthProblemKind_HEALTH_PROBLEM_KIND_DISK_WEAK, nodekeepv1.HealthProblemKind_HEALTH_PROBLEM_KIND_DISK_FULL,
}

func (s *pass) lookAtStorage(ctx context.Context, found *nodekeepv1.GetOverviewResponse) error {
	mounts, err := s.System.Mounts()
	if err != nil {
		return err
	}
	problems, err := s.problems()
	if err != nil {
		return err
	}
	storage := &nodekeepv1.StorageOverview{}
	for _, mount := range mounts {
		storage.Mounts = append(storage.Mounts, &nodekeepv1.DiskMount{Path: mount.Path, UsedBytes: mount.Used, TotalBytes: mount.Total})
	}
	for _, problem := range problems {
		if slices.Contains(ofDisks, problem.GetKind()) {
			storage.Problems = append(storage.Problems, problem)
		}
	}
	isFull := func(problem *nodekeepv1.HealthProblem) bool {
		return problem.GetKind() == nodekeepv1.HealthProblemKind_HEALTH_PROBLEM_KIND_DISK_FULL && slices.Contains(problem.GetSubjects(), "/")
	}
	// It is much work to find that out, and only helps the disk of the system.
	if slices.ContainsFunc(storage.GetProblems(), isFull) {
		sizing, cancel := context.WithTimeout(ctx, removableTimeout)
		defer cancel()
		if use, err := s.usage(sizing); err != nil {
			slog.Warn("cannot find out how much space a clean-up frees", "error", err)
		} else {
			var size uint64
			for _, rest := range s.rests(use) {
				size += rest.size
			}
			storage.RemovableBytes = &size
		}
	}
	found.Storage = storage
	return nil
}

func (s *pass) lookAtNode(ctx context.Context, found *nodekeepv1.GetOverviewResponse) error {
	node := &nodekeepv1.NodeOverview{HostName: s.nodeName(), BootTime: optionalTimestamp(s.System.Started()), CpuCount: int32(runtime.NumCPU())} //nolint:gosec // No computer has that many.
	problems, err := s.problems()
	if err != nil {
		return err
	}
	for _, problem := range problems {
		if !slices.Contains(ofDisks, problem.GetKind()) {
			node.Problems = append(node.Problems, problem)
		}
	}
	pending, err := store.OptionalFact[debian.Pending](ctx, s.Store, factPending, nodeTarget)
	if err != nil {
		return err
	}
	node.RestartFor = pending.Node
	rules, err := s.rulesAfterRestart(ctx)
	if err != nil {
		return err
	}
	for _, rule := range rules {
		node.RestartForRules = append(node.RestartForRules, rule.Title)
	}
	release, err := s.newerRelease(ctx)
	if err != nil {
		return err
	}
	node.NewVersion = release.Version
	settings, err := s.Platform.Settings(ctx)
	if err != nil {
		return err
	}
	if now := addressNow(settings); now != "" && now != settings.Address {
		node.MovedSettings, node.OldAddress = settingsToProto(settings), settings.Address
		node.MovedSettings.Address = now
	}
	// Without Docker, the rest matters all the more.
	all, err := s.hosted()
	if err != nil {
		slog.Warn("cannot find out how the services of the platform are", "error", err)
		node.WithoutDocker = !all.known
	}
	for _, service := range all.services {
		if item := overviewOf(service, all.crashes); item.GetProblem() != "" || item.GetInterrupted() {
			node.BrokenServices = append(node.BrokenServices, item)
		}
	}
	found.Node = node
	return nil
}

func (s *pass) lookAtServices(ctx context.Context, found *nodekeepv1.GetOverviewResponse) error {
	ctx, cancel := context.WithTimeout(ctx, servicesTimeout)
	defer cancel()
	list, err := s.listDaemons(ctx)
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return nil
	}
	if err != nil {
		return err
	}
	services := &nodekeepv1.ServicesOverview{}
	for _, daemon := range list {
		switch daemon.Verdict {
		case daemons.NotNeeded:
			if daemon.Removal.Blocked == "" {
				services.Unneeded = append(services.Unneeded, daemon.Name)
			} else {
				services.UnneededStaying++
			}
		case daemons.Unknown, daemons.Unchecked:
			services.Unknown++
		}
		switch daemon.State {
		case system.Running:
			services.Running++
		case system.Failed:
			services.Failed = append(services.Failed, daemon.Name)
		}
		if len(daemon.Ports) > 0 {
			services.Listening++
		}
		services.PortsUnknown = services.PortsUnknown || daemon.PortsUnknown
	}
	found.Services = services
	return nil
}
