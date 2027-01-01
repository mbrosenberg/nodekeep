package agent

import (
	"cmp"
	"context"
	"errors"
	"iter"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mbrosenberg/nodekeep/internal/agent/debian"
	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/platform"
	"github.com/mbrosenberg/nodekeep/internal/agent/postgres"
	"github.com/mbrosenberg/nodekeep/internal/agent/registry"
	"github.com/mbrosenberg/nodekeep/internal/agent/scan"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/internal/text"
)

// nodeTarget is the ID of the node among the targets of a scan. No image can have this name.
const nodeTarget = "@node"

// Kinds of facts. Those about an image have its ID in their name, so that they are still
// known if somebody goes back to it.
const (
	factReport   = "report"   // a scan.Report
	factDetails  = "details"  // what the report leaves out, by vulnerability
	factNewer    = "newer"    // a newerImage
	factSigners  = "signers"  // the names of who has signed an image
	factSigned   = "signed"   // a signed, by the digest that a registry has for an image
	factUpstream = "upstream" // the apps.Upstream of an app
	factSeen     = "seen"     // since when a target has its findings
	factUpgrades = "upgrades" // the packages that apt would install, for the node
	factPending  = "pending"  // what still uses an older package, for the node
	factThreats  = "threats"  // what is known about attacks, by vulnerability
	factScan     = "scan"     // when somebody has looked at everything
	factDays     = "days"     // what the scans of the last days have found
)

// maxDays is how many days the course of the risk covers.
const maxDays = 366

// kindAccepted are the documents about accepted risks.
const kindAccepted = "accepted"

// acceptedRisk is a vulnerability in one target that somebody has accepted.
type acceptedRisk struct {
	ID       string        `json:"id"`
	Target   string        `json:"target"`
	Reason   string        `json:"reason"`
	Actor    string        `json:"actor"`
	Until    time.Time     `json:"until"`
	Severity scan.Severity `json:"severity"`
}

func acceptedName(id, target string) string { return id + " " + target }

// newerImage is an image that can replace another one.
type newerImage struct {
	// Image has another tag, or the same one if it was built again.
	Image  string `json:"image"`
	Digest string `json:"digest"`
	// Findings are what it has, or nil if it was not scanned.
	Findings []scan.Finding `json:"findings"`
	// Notes is the address of the page that says what is new, if Nodekeep knows it.
	Notes string `json:"notes,omitempty"`
	// Doubt says why it may be from somebody else than the image that runs.
	Doubt string `json:"doubt,omitempty"`
	// unchecked is why Nodekeep does not know whether there is a doubt.
	unchecked error
}

// securityDay is how it was at the end of a day.
type securityDay struct {
	At time.Time `json:"at"`
	// Risk is the highest of all targets.
	Risk            int32 `json:"risk"`
	Vulnerabilities int32 `json:"vulnerabilities"`
	// Found is the vulnerability that made the risk that high, if a scan of this day saw it for
	// the first time. Patched are all patches that were applied.
	Found   string         `json:"found,omitempty"`
	Patched []appliedPatch `json:"patched,omitempty"`
}

// appliedPatch is what a day keeps about a patch.
type appliedPatch struct {
	Title string `json:"title"`
	// Risk is the highest of what it has closed.
	Risk int32 `json:"risk"`
}

// loweredBy returns the titles of the patches that have brought the risk down from that of the
// day before. Something else can have done so too, such as an accepted risk. Then there are none.
func (d securityDay) loweredBy(before int32) []string {
	var titles []string
	worst := int32(0)
	for _, patch := range d.Patched {
		if patch.Risk > d.Risk && !slices.Contains(titles, patch.Title) {
			titles, worst = append(titles, patch.Title), max(worst, patch.Risk)
		}
	}
	if worst < before {
		return nil
	}
	return titles
}

// target is the node, or an image that runs on it.
type target struct {
	id, title string
	kind      nodekeepv1.TargetKind
	// image is a name, which can stand for several images. Both are empty for the node.
	image, imageID string
	workloads      []workload // without those that nobody manages
	containers     []docker.Container
	hosts          []string // addresses that lead to it
	reach          nodekeepv1.Reach
	report         scan.Report
	counts         counts // without accepted ones
	// risk is that of its worst finding, and patchedRisk what stays of it with all patches
	// that somebody can apply without a second thought.
	risk, patchedRisk int32
	update            *patch // to a newer version of the image, or nil
	signers           []string
	versions          versionCheck
}

// name is what the user calls it, also after a new version with the same tag.
func (t *target) name() string { return cmp.Or(t.image, nodeTarget) }

// fact is the name of the facts about it.
func (t *target) fact() string { return cmp.Or(t.imageID, nodeTarget) }

// version is the name of the fact about a newer version. Which one that is depends on the tag.
func (t *target) version() string { return t.imageID + " " + t.image }

// canUpdate reports whether Nodekeep looks for a newer image. That of the web interface comes
// with Nodekeep.
func (t *target) canUpdate() bool {
	return len(t.workloads) > 0 && !t.belongsTo(platform.Nodekeep)
}

// belongsTo reports whether an app or a service has the image of the target.
func (t *target) belongsTo(name string) bool {
	return slices.ContainsFunc(t.workloads, func(w workload) bool { return w.name == name })
}

func (t *target) scanned() bool { return !t.report.At.IsZero() }

// counts are numbers of findings by severity.
type counts [scan.Critical + 1]int32

// worseFirst compares two counts.
func (c counts) worseFirst(other counts) int {
	for severity := scan.Critical; severity >= 0; severity-- {
		if c[severity] != other[severity] {
			return cmp.Compare(other[severity], c[severity])
		}
	}
	return 0
}

// patch is a newer version of one thing.
type patch struct {
	id, title, from, to string
	target              *target
	kind                nodekeepv1.PatchKind
	closes              []scan.Finding
	counts              counts
	// before and after are the risk of what it changes: the whole image, or only the packages
	// whose vulnerabilities it closes.
	before, after int32
	// worst is the highest risk of what it closes.
	worst     int32
	exploited bool
	// major tells that the first number of the version is new. It does not hide smaller patches.
	major bool
	// upgrades are the packages of the node, and source is the version of their source.
	upgrades []debian.Upgrade
	source   string
	// newer replaces the image of the target.
	newer newerImage
	// parts are the packages in the image of the target.
	parts []string
}

// harmless reports whether somebody can apply the patch without a second thought. Settings
// of a version with a new first number can be other ones.
func (p *patch) harmless() bool { return len(p.closes) > 0 && !p.major && p.newer.Doubt == "" }

// securityView is all that is known about vulnerabilities.
type securityView struct {
	targets  []*target
	patches  []*patch
	accepted map[string]acceptedRisk
	threats  map[string]scan.Threat
	closing  map[string]*patch // by target and finding
}

// target finds a target by its ID, or by the name of its image.
func (v *securityView) target(id string) *target {
	i := slices.IndexFunc(v.targets, func(t *target) bool { return t.id == id || t.name() == id })
	if i < 0 {
		return nil
	}
	return v.targets[i]
}

// severityOf returns how bad a vulnerability is in a target, and whether it is there at all.
func (v *securityView) severityOf(id, name string) (severity scan.Severity, there bool) {
	target := v.target(name)
	if target == nil {
		return 0, false
	}
	for _, finding := range target.report.Findings {
		if finding.ID == id { // It can be in several packages.
			severity, there = max(severity, finding.Severity), true
		}
	}
	return severity, there
}

// acceptance returns the risk that covers a finding, or nil. It ends with its time, and also
// if the vulnerability turns out to be worse.
func (v *securityView) acceptance(target *target, finding scan.Finding) *acceptedRisk {
	risk, ok := v.accepted[acceptedName(finding.ID, target.name())]
	if !ok || time.Now().After(risk.Until) || finding.Severity > risk.Severity {
		return nil
	}
	return &risk
}

// exposures are how much it matters from where somebody reaches a target.
var exposures = map[nodekeepv1.Reach]scan.Exposure{
	nodekeepv1.Reach_REACH_CONTAINERS: scan.FromContainers, nodekeepv1.Reach_REACH_HOME: scan.FromHome, nodekeepv1.Reach_REACH_INTERNET: scan.FromInternet,
}

// risk says how urgent a finding is in a target.
func (v *securityView) risk(target *target, finding scan.Finding) scan.Risk {
	return v.threats[finding.ID].Risk(finding, exposures[target.reach])
}

// open goes through those of some findings that nobody has accepted in a target.
func (v *securityView) open(target *target, findings []scan.Finding) iter.Seq[scan.Finding] {
	return func(yield func(scan.Finding) bool) {
		for _, finding := range findings {
			if v.acceptance(target, finding) == nil && !yield(finding) {
				return
			}
		}
	}
}

// rate says what a patch does to the risk of what it changes.
func (v *securityView) rate(patch *patch) {
	closed, packages := map[string]bool{}, map[string]bool{}
	for _, finding := range patch.closes {
		closed[finding.Key()], packages[finding.Package] = true, true
	}
	for finding := range v.open(patch.target, patch.target.report.Findings) {
		if patch.newer.Image == "" && !packages[finding.Package] {
			continue
		}
		risk := v.risk(patch.target, finding).Total()
		patch.before = max(patch.before, risk)
		if !closed[finding.Key()] && patch.newer.Findings == nil {
			patch.after = max(patch.after, risk)
		}
	}
	// A newer image can also have some that the older one does not have.
	for finding := range v.open(patch.target, patch.newer.Findings) {
		patch.after = max(patch.after, v.risk(patch.target, finding).Total())
	}
}

// patchOf returns the patch that closes a finding, or nil.
func (v *securityView) patchOf(target *target, finding scan.Finding) *patch {
	return v.closing[target.id+"|"+finding.Key()]
}

// scanTargets returns the node, and the images of all containers.
func (s *service) scanTargets(ctx context.Context) ([]*target, error) {
	containers, err := s.Docker.List(ctx)
	if err != nil {
		return nil, err
	}
	containers = slices.DeleteFunc(containers, postgres.Owns)
	apps, services, _, err := s.group(ctx, containers)
	if err != nil {
		return nil, err
	}
	workloads := slices.Concat(services, apps)
	routes, err := s.Platform.Routes(ctx)
	if err != nil {
		return nil, err
	}
	settings, err := s.Platform.Settings(ctx)
	if err != nil {
		return nil, err
	}
	firewall, err := s.firewallState(ctx)
	if err != nil {
		return nil, err
	}
	hostname, _ := s.Host.Name()
	open := settings.FacesInternet(routes)
	hosted, err := s.hostReach(ctx, firewall)
	if err != nil {
		return nil, err
	}
	var images []*target
	for _, container := range containers {
		i := slices.IndexFunc(images, func(t *target) bool { return t.image == container.Image && t.imageID == container.ImageID })
		if i < 0 {
			i = len(images)
			images = append(images, &target{id: container.Image, image: container.Image, imageID: container.ImageID, kind: nodekeepv1.TargetKind_TARGET_KIND_CONTAINER})
		}
		found := images[i]
		found.containers = append(found.containers, container)
		found.reach = max(found.reach, nodekeepv1.Reach_REACH_CONTAINERS)
		if container.HostNetwork {
			found.reach = max(found.reach, hosted)
		}
		for _, port := range container.Ports {
			found.reach = max(found.reach, firewall.reach(port.Number, port.Protocol))
		}
		for _, route := range routes {
			if route.Container == container.Name {
				found.hosts = append(found.hosts, route.Host)
				found.reach = max(found.reach, reachOf(route.Internet))
			}
		}
		i = slices.IndexFunc(workloads, func(w workload) bool { return w.name == container.Stack })
		if i < 0 {
			continue
		}
		w := workloads[i]
		if !found.belongsTo(w.name) {
			found.workloads = append(found.workloads, w)
		}
		if w.service == nil {
			found.kind = nodekeepv1.TargetKind_TARGET_KIND_APP
		} else {
			found.kind = nodekeepv1.TargetKind_TARGET_KIND_PLATFORM
			if w.service.Essential {
				found.reach = max(found.reach, reachOf(open))
			}
		}
	}
	for _, found := range images {
		if slices.ContainsFunc(images, func(t *target) bool { return t != found && t.image == found.image }) {
			found.id += " (" + strings.TrimPrefix(found.imageID, "sha256:")[:12] + ")"
		}
		found.title = titleOfImage(found)
	}
	slices.SortStableFunc(images, func(a, b *target) int { return cmp.Or(cmp.Compare(a.title, b.title), cmp.Compare(a.id, b.id)) })
	node := &target{id: nodeTarget, title: cmp.Or(hostname, "The node"), kind: nodekeepv1.TargetKind_TARGET_KIND_NODE, reach: hosted}
	return append([]*target{node}, images...), nil
}

// hostReach says from where somebody reaches the programs in the network of the node, which
// are its own ones and those of some containers. Nobody knows whose is whose, so the one that
// is the most open counts.
func (s *service) hostReach(ctx context.Context, state firewallState) (nodekeepv1.Reach, error) {
	reach := nodekeepv1.Reach_REACH_HOME
	listeners, err := s.Firewall.Listeners(ctx)
	for _, listener := range listeners {
		reach = max(reach, state.reach(listener.Port, listener.Protocol))
	}
	return reach, err
}

// titleOfImage says what an image is for.
func titleOfImage(image *target) string {
	if len(image.workloads) == 0 {
		return strings.Join(namesOf(image.containers), ", ")
	}
	var titles []string
	for _, w := range image.workloads {
		titles = append(titles, titleIn(image, w))
	}
	return strings.Join(titles, ", ")
}

// titleIn says what an image is for in one app or service.
func titleIn(image *target, w workload) string {
	// The other images of the app have patches of their own.
	if name := readImage(image.image).Base(); name != w.name && slices.ContainsFunc(w.containers, func(c docker.Container) bool { return c.Image != image.image }) {
		return w.title + " (" + name + ")"
	}
	return w.title
}

// readImage reads the name of an image that runs, so it is a valid one.
func readImage(name string) registry.Reference {
	reference, _ := registry.Parse(name)
	return reference
}

func reachOf(internet bool) nodekeepv1.Reach {
	if internet {
		return nodekeepv1.Reach_REACH_INTERNET
	}
	return nodekeepv1.Reach_REACH_HOME
}

// scanned returns what the last scans have found, without what to do about it.
func (s *service) scanned(ctx context.Context) (*securityView, error) {
	targets, err := s.scanTargets(ctx)
	if err != nil {
		return nil, err
	}
	accepted, err := store.LoadAll[acceptedRisk](ctx, s.Store, kindAccepted)
	if err != nil {
		return nil, err
	}
	view := &securityView{targets: targets, accepted: accepted}
	for _, target := range targets {
		if target.report, err = store.OptionalFact[scan.Report](ctx, s.Store, factReport, target.fact()); err != nil {
			return nil, err
		}
		for finding := range view.open(target, target.report.Findings) {
			target.counts[finding.Severity]++
		}
	}
	return view, nil
}

func (s *service) security(ctx context.Context) (*securityView, error) {
	view, err := s.scanned(ctx)
	if err != nil {
		return nil, err
	}
	if view.threats, err = store.OptionalFact[map[string]scan.Threat](ctx, s.Store, factThreats, "all"); err != nil {
		return nil, err
	}
	newer := map[*target]newerImage{}
	for _, target := range view.targets {
		if target.image == "" || len(target.workloads) == 0 {
			continue
		}
		image, err := store.OptionalFact[newerImage](ctx, s.Store, factNewer, target.version())
		if err != nil {
			return nil, err
		}
		if target.signers, err = store.OptionalFact[[]string](ctx, s.Store, factSigners, target.fact()); err != nil {
			return nil, err
		}
		if target.versions, err = store.OptionalFact[versionCheck](ctx, s.Store, factVersions, target.image); err != nil {
			return nil, err
		}
		newer[target] = image
	}
	shareDoubts(newer)
	for _, target := range view.targets {
		if target.kind == nodekeepv1.TargetKind_TARGET_KIND_NODE {
			upgrades, err := store.OptionalFact[[]debian.Upgrade](ctx, s.Store, factUpgrades, nodeTarget)
			if err != nil {
				return nil, err
			}
			view.patches = append(view.patches, nodePatches(target, upgrades)...)
		} else if image, ok := newer[target]; ok {
			view.patches = append(view.patches, imagePatches(target, image)...)
		}
	}
	view.compare()
	return view, nil
}

// shareDoubts puts all images with the same name in doubt if one of them is, because a new
// version replaces the name everywhere in an app.
func shareDoubts(newer map[*target]newerImage) {
	doubts := map[string]string{}
	for target, image := range newer {
		doubts[target.image] = max(doubts[target.image], image.Doubt)
	}
	for target, image := range newer {
		image.Doubt = doubts[target.image]
		newer[target] = image
	}
}

// compare finds what the patches close, and how the risk is before and after them.
func (v *securityView) compare() {
	v.closing = map[string]*patch{}
	for _, patch := range v.patches {
		if patch.newer.Image != "" {
			patch.target.update = patch
		}
		for _, finding := range patch.closes {
			v.closing[patch.target.id+"|"+finding.Key()] = patch
		}
		patch.closes = slices.DeleteFunc(patch.closes, func(f scan.Finding) bool { return v.acceptance(patch.target, f) != nil })
		for _, finding := range patch.closes {
			patch.counts[finding.Severity]++
			patch.worst = max(patch.worst, v.risk(patch.target, finding).Total())
			patch.exploited = patch.exploited || v.threats[finding.ID].Exploited
		}
		v.rate(patch)
	}
	for _, target := range v.targets {
		for finding := range v.open(target, target.report.Findings) {
			risk := v.risk(target, finding).Total()
			target.risk = max(target.risk, risk)
			if patch := v.patchOf(target, finding); patch == nil || !patch.harmless() {
				target.patchedRisk = max(target.patchedRisk, risk)
			}
		}
		// A newer image comes instead of patches for the packages in the older one.
		if target.update != nil && target.update.harmless() {
			target.patchedRisk = target.update.after
		}
	}
	slices.SortStableFunc(v.patches, func(a, b *patch) int {
		return cmp.Or(cmp.Compare(b.before, a.before), a.counts.worseFirst(b.counts), cmp.Compare(a.title, b.title))
	})
}

// nodePatches makes one patch for all packages that are built from the same source.
func nodePatches(node *target, upgrades []debian.Upgrade) []*patch {
	var patches []*patch
	bySource := map[string]*patch{}
	for _, upgrade := range upgrades {
		if upgrade.From == "" { // It only comes along with another one.
			continue
		}
		found := bySource[upgrade.Source]
		if found == nil {
			found = &patch{id: "node/" + upgrade.Source, title: upgrade.Source, target: node, kind: nodekeepv1.PatchKind_PATCH_KIND_PACKAGE}
			if upgrade.Kernel() {
				found.title = "Linux kernel"
			}
			bySource[upgrade.Source] = found
			patches = append(patches, found)
		}
		found.upgrades = append(found.upgrades, upgrade)
		if found.from == "" || upgrade.Package == upgrade.Source {
			found.from, found.to, found.source = upgrade.From, upgrade.To, cmp.Or(upgrade.SourceTo, upgrade.To)
		}
	}
	for _, finding := range node.report.Findings {
		if found := bySource[finding.Package]; found != nil && finding.Fixed != "" && debian.Compare(found.source, finding.Fixed) >= 0 {
			found.closes = append(found.closes, finding)
		}
	}
	return patches
}

// imagePatches returns the newer version of an image, and a patch for each package of the
// distribution in it that is fixed without a new version.
func imagePatches(image *target, newer newerImage) []*patch {
	var patches []*patch
	remaining := map[string]bool{}
	for _, finding := range newer.Findings {
		remaining[finding.ID] = true
	}
	closed := func(f scan.Finding) bool { return newer.Findings != nil && !remaining[f.ID] }
	major := newer.Image != "" && !platform.Follows(image.image, newer.Image)
	if newer.Image != "" {
		found := &patch{
			id: "image/" + image.id, title: image.title, target: image, kind: nodekeepv1.PatchKind_PATCH_KIND_VERSION,
			from: readImage(image.image).Version(), to: readImage(newer.Image).Version(), newer: newer, major: major,
		}
		if newer.Doubt != "" {
			// Whoever has chosen the patch before there was a doubt, or another image, does not
			// get this one.
			found.id += "@" + newer.Digest
		}
		if newer.Image == image.image {
			found.kind = nodekeepv1.PatchKind_PATCH_KIND_REBUILD
		}
		for _, finding := range image.report.Findings {
			if closed(finding) {
				found.closes = append(found.closes, finding)
			}
		}
		patches = append(patches, found)
	}
	byPackage := map[string]*patch{}
	for _, finding := range image.report.Findings {
		if finding.Library || finding.Fixed == "" || image.report.Tool == "" || newer.Image != "" && !major && newer.Doubt == "" && closed(finding) {
			continue
		}
		found := byPackage[finding.Package]
		if found == nil {
			found = &patch{
				id: "package/" + image.id + "/" + finding.Package, title: finding.Package, target: image, kind: nodekeepv1.PatchKind_PATCH_KIND_IMAGE_PACKAGE,
				from: finding.Installed, to: finding.Fixed,
			}
			byPackage[finding.Package] = found
			patches = append(patches, found)
		}
		if debian.Compare(finding.Fixed, found.to) > 0 {
			found.to = finding.Fixed
		}
		found.closes = append(found.closes, finding)
		for _, part := range finding.Parts {
			if !slices.Contains(found.parts, part) {
				found.parts = append(found.parts, part)
			}
		}
	}
	return patches
}

// totals sums up all targets. A vulnerability that is in several places counts once.
func (v *securityView) totals() *nodekeepv1.SecurityTotals {
	totals, patched := &nodekeepv1.SecurityTotals{}, map[string]bool{}
	for _, target := range v.targets {
		totals.Risk, totals.PatchedRisk = max(totals.Risk, target.risk), max(totals.PatchedRisk, target.patchedRisk)
		for finding := range v.open(target, target.report.Findings) {
			patched[finding.ID] = patched[finding.ID] || v.patchOf(target, finding) != nil
		}
	}
	for _, closed := range patched {
		totals.Vulnerabilities++
		if closed {
			totals.Fixable++
		}
	}
	return totals
}

// days returns the course of the risk, with what is known now as the end of this day. There is
// none before everything was scanned once.
func (s *service) days(ctx context.Context, view *securityView) ([]securityDay, error) {
	if at, err := s.scanTime(ctx); err != nil || at == nil {
		return nil, err
	}
	days, err := store.OptionalFact[[]securityDay](ctx, s.Store, factDays, "all")
	if err != nil {
		return nil, err
	}
	now, totals := time.Now(), view.totals()
	today := securityDay{At: now.UTC(), Risk: totals.GetRisk(), Vulnerabilities: totals.GetVulnerabilities()}
	days = slices.DeleteFunc(days, func(day securityDay) bool {
		isToday := text.Day(day.At) == text.Day(now)
		if isToday {
			today.Patched = day.Patched
			// Whatever has changed the risk since the scan, it was not what the scan has found.
			if day.Risk == today.Risk {
				today.Found = day.Found
			}
		}
		return isToday || now.Sub(day.At) > maxDays*24*time.Hour
	})
	return append(days, today), nil
}

// newestWorst returns the vulnerability that makes the risk as high as it is, or nothing if it was
// there before the day of a time already.
func (s *service) newestWorst(ctx context.Context, view *securityView, at time.Time) (string, error) {
	highest, newest := view.totals().GetRisk(), ""
	if highest == 0 {
		return "", nil
	}
	for _, target := range view.targets {
		if target.risk < highest {
			continue
		}
		seen, err := store.OptionalFact[map[string]time.Time](ctx, s.Store, factSeen, target.name())
		if err != nil {
			return "", err
		}
		for finding := range view.open(target, target.report.Findings) {
			if view.risk(target, finding).Total() < highest {
				continue
			}
			if first := seen[finding.Key()]; first.IsZero() || text.Day(first) != text.Day(at) {
				return "", nil
			}
			newest = cmp.Or(newest, finding.ID)
		}
	}
	return newest, nil
}

// saveDay keeps how it is now for the days after this one, with the patches that were applied
// right before.
func (s *service) saveDay(ctx context.Context, view *securityView, applied ...appliedPatch) error {
	days, err := s.days(ctx, view)
	if err != nil || days == nil {
		return err
	}
	today := &days[len(days)-1]
	today.Patched = append(today.Patched, applied...)
	if len(days) > 1 { // On the first day, everything is new.
		if today.Found, err = s.newestWorst(ctx, view, today.At); err != nil {
			return err
		}
	}
	return s.Store.SaveFact(ctx, factDays, "all", days)
}

func (s *service) GetSecuritySummary(ctx context.Context, _ *connect.Request[nodekeepv1.GetSecuritySummaryRequest]) (*connect.Response[nodekeepv1.GetSecuritySummaryResponse], error) {
	view, err := s.security(ctx)
	if err != nil {
		return nil, err
	}
	response := &nodekeepv1.GetSecuritySummaryResponse{Totals: view.totals()}
	if response.ScanTime, err = s.scanTime(ctx); err != nil {
		return nil, err
	}
	for _, target := range view.targets {
		response.Targets = append(response.Targets, target.proto())
	}
	for _, patch := range view.patches {
		if patch.kind == nodekeepv1.PatchKind_PATCH_KIND_PACKAGE {
			response.NodePatches++
			if patch.harmless() {
				response.NodeClosingPatches++
				response.NodeClosed += int32(len(patch.closes)) //nolint:gosec // A report has far fewer.
			}
		} else {
			response.ContainerPatches++
		}
	}
	return connect.NewResponse(response), nil
}

// scanTime returns when everything was scanned last, or nil if it never was.
func (s *service) scanTime(ctx context.Context) (*timestamppb.Timestamp, error) {
	at, err := store.OptionalFact[time.Time](ctx, s.Store, factScan, "all")
	if err != nil || at.IsZero() {
		return nil, err
	}
	return timestamppb.New(at), nil
}

func (s *service) ListVulnerabilities(ctx context.Context, _ *connect.Request[nodekeepv1.ListVulnerabilitiesRequest]) (*connect.Response[nodekeepv1.ListVulnerabilitiesResponse], error) {
	view, err := s.security(ctx)
	if err != nil {
		return nil, err
	}
	response := &nodekeepv1.ListVulnerabilitiesResponse{Totals: view.totals()}
	if response.ScanTime, err = s.scanTime(ctx); err != nil {
		return nil, err
	}
	for _, target := range view.targets {
		response.Targets = append(response.Targets, target.proto())
		for _, finding := range target.report.Findings {
			risk := view.acceptance(target, finding)
			if risk == nil {
				response.Vulnerabilities = append(response.Vulnerabilities, view.proto(target, finding))
			} else if !slices.ContainsFunc(response.Accepted, func(a *nodekeepv1.AcceptedVulnerability) bool { // It can be in several packages.
				return a.GetId() == risk.ID && a.GetTarget() == risk.Target
			}) {
				response.Accepted = append(response.Accepted, risk.proto(target.title))
			}
		}
	}
	slices.SortStableFunc(response.Vulnerabilities, func(a, b *nodekeepv1.Vulnerability) int {
		return cmp.Or(cmp.Compare(b.GetRisk(), a.GetRisk()), cmp.Compare(b.GetSeverity(), a.GetSeverity()), cmp.Compare(b.GetLikelihood(), a.GetLikelihood()), cmp.Compare(a.GetId(), b.GetId()))
	})
	days, err := s.days(ctx, view)
	if err != nil {
		return nil, err
	}
	before := int32(0)
	for _, day := range days {
		response.Days = append(response.Days, &nodekeepv1.SecurityDay{Time: timestamppb.New(day.At), Risk: day.Risk, Vulnerabilities: day.Vulnerabilities, Found: day.Found, Patched: day.loweredBy(before)})
		before = day.Risk
	}
	for _, patch := range view.patches {
		response.Patches = append(response.Patches, patch.proto())
	}
	return connect.NewResponse(response), nil
}

func (s *service) GetVulnerability(ctx context.Context, req *connect.Request[nodekeepv1.GetVulnerabilityRequest]) (*connect.Response[nodekeepv1.GetVulnerabilityResponse], error) {
	view, err := s.security(ctx)
	if err != nil {
		return nil, err
	}
	response := &nodekeepv1.GetVulnerabilityResponse{}
	for _, target := range view.targets {
		findings := slices.DeleteFunc(slices.Clone(target.report.Findings), func(f scan.Finding) bool { return f.ID != req.Msg.GetId() })
		if len(findings) == 0 {
			continue
		}
		// The details of a target are large, and those of the first one that has any are enough.
		if response.Description == "" {
			details, err := store.OptionalFact[map[string]scan.Detail](ctx, s.Store, factDetails, target.fact())
			if err != nil {
				return nil, err
			}
			detail := details[req.Msg.GetId()]
			response.Description, response.Links = detail.Description, detail.References
			if !detail.Published.IsZero() {
				response.PublishTime = timestamppb.New(detail.Published)
			}
		}
		seen, err := store.OptionalFact[map[string]time.Time](ctx, s.Store, factSeen, target.name())
		if err != nil {
			return nil, err
		}
		root, err := s.runsAsRoot(ctx, target)
		if err != nil {
			return nil, err
		}
		for _, finding := range findings {
			risk := view.risk(target, finding)
			place := &nodekeepv1.VulnerablePlace{
				Vulnerability: view.proto(target, finding), Target: target.proto(), Parts: finding.Parts, Hosts: target.hosts, Root: root, Volumes: target.volumes(),
				ScorePercent: risk.Score, AttackPercent: risk.Attack, ReachPercent: risk.Reach,
			}
			if patch := view.patchOf(target, finding); patch != nil {
				place.Patch = patch.proto()
			}
			if accepted := view.acceptance(target, finding); accepted != nil {
				place.Accepted = accepted.proto(target.title)
			}
			if at := seen[finding.Key()]; !at.IsZero() {
				place.FirstSeenTime = timestamppb.New(at)
			}
			response.Places = append(response.Places, place)
		}
	}
	if len(response.Places) == 0 {
		return nil, fault.Missing("This node does not have this vulnerability any more.")
	}
	return connect.NewResponse(response), nil
}

// runsAsRoot reports whether one of the containers of a target runs as root.
func (s *service) runsAsRoot(ctx context.Context, target *target) (bool, error) {
	for _, container := range target.containers {
		detail, err := s.Docker.Inspect(ctx, container.ID)
		if errors.Is(err, docker.ErrNotFound) {
			continue // It has ended meanwhile.
		}
		if err != nil || detail.Confinement.Root() {
			return err == nil, err
		}
	}
	return false, nil
}

// volumes returns the volumes and the folders of the node that the containers of a target can read.
func (t *target) volumes() []string {
	var names []string
	for _, container := range t.containers {
		names = slices.Concat(names, container.Volumes, container.Folders, container.ReadFolders)
	}
	slices.Sort(names)
	return slices.Compact(names)
}

func (t *target) proto() *nodekeepv1.ScanTarget {
	result := &nodekeepv1.ScanTarget{
		Id: t.id, Title: t.title, Kind: t.kind, Image: t.image, Containers: namesOf(t.containers), Reach: t.reach, Problem: t.report.Problem,
		Packages: int32(t.report.Packages), //nolint:gosec // Far below the limit.
		Critical: t.counts[scan.Critical], High: t.counts[scan.High], Medium: t.counts[scan.Medium], Low: t.counts[scan.Low] + t.counts[scan.Unknown],
		Risk: t.risk, PatchedRisk: t.patchedRisk, Signers: t.signers,
	}
	for _, w := range t.workloads {
		result.Workloads = append(result.Workloads, w.name)
	}
	if t.scanned() {
		result.ScanTime = timestamppb.New(t.report.At)
	}
	if t.update != nil {
		result.Update = t.update.proto()
	}
	if t.canUpdate() {
		result.VersionCheck = t.versions.proto(t.image)
		result.VersionCheck.DatabaseOffers = t.databaseOffers()
	}
	return result
}

func (v *securityView) proto(target *target, f scan.Finding) *nodekeepv1.Vulnerability {
	threat := v.threats[f.ID]
	result := &nodekeepv1.Vulnerability{
		Id: f.ID, Title: f.Title, Target: target.id, Package: f.Package, Installed: f.Installed, Fixed: f.Fixed, Refused: f.Refused,
		Severity: nodekeepv1.Severity(f.Severity), Score: f.Score, Exploited: threat.Exploited, Likelihood: threat.Likelihood, Library: f.Library, //nolint:gosec // One of five.
		Risk: v.risk(target, f).Total(),
	}
	if patch := v.patchOf(target, f); patch != nil {
		result.PatchId = patch.id
	}
	return result
}

func (p *patch) proto() *nodekeepv1.Patch {
	return &nodekeepv1.Patch{
		Id: p.id, Title: p.title, Target: p.target.id, From: p.from, To: p.to, Kind: p.kind, Exploited: p.exploited, Major: p.major, Harmless: p.harmless(),
		Risk: p.before, RemainingRisk: p.after, NotesUrl: p.newer.Notes, Doubt: p.newer.Doubt,
		Critical: p.counts[scan.Critical], High: p.counts[scan.High], Medium: p.counts[scan.Medium], Low: p.counts[scan.Low] + p.counts[scan.Unknown],
	}
}

func (r *acceptedRisk) proto(title string) *nodekeepv1.AcceptedVulnerability {
	return &nodekeepv1.AcceptedVulnerability{
		Id: r.ID, Target: r.Target, TargetTitle: title, Reason: r.Reason, Actor: r.Actor,
		UntilTime: timestamppb.New(r.Until), Severity: nodekeepv1.Severity(r.Severity), //nolint:gosec // One of five.
	}
}
