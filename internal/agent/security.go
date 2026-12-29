package agent

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mbrosenberg/nodekeep/internal/agent/debian"
	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/platform"
	"github.com/mbrosenberg/nodekeep/internal/agent/scan"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
)

// nodeTarget is the ID of the node among the targets of a scan. All others are names of
// images.
const nodeTarget = "node"

// Kinds of facts.
const (
	factReport   = "report"   // a scan.Report by target
	factNewer    = "newer"    // a newerImage by image
	factUpgrades = "upgrades" // the packages that apt would install, for the node
	factPending  = "pending"  // what still uses an older package, for the node
	factThreats  = "threats"  // what is known about attacks, by vulnerability
	factScan     = "scan"     // when somebody has looked at everything
)

// kindAccepted are the documents about accepted risks.
const kindAccepted = "accepted"

// acceptedRisk is a vulnerability in one target that somebody has accepted.
type acceptedRisk struct {
	ID       string        `json:"id"`
	Target   string        `json:"target"`
	Reason   string        `json:"reason"`
	Actor    string        `json:"actor"`
	At       time.Time     `json:"at"`
	Until    time.Time     `json:"until"`
	Severity scan.Severity `json:"severity"`
}

func acceptedName(id, target string) string { return id + " " + target }

// newerImage is an image that can replace another one.
type newerImage struct {
	// Image has another tag, or the same one if it was built again.
	Image  string `json:"image"`
	Digest string `json:"digest"`
	// Remaining are the vulnerabilities that it has, or nil if it was not scanned.
	Remaining []string `json:"remaining"`
}

// target is the node, or an image that runs on it.
type target struct {
	id, title  string
	workloads  []workload // without those that nobody manages
	containers []docker.Container
	reach      nodekeepv1.Reach
	report     scan.Report
	scanned    bool
}

func (t target) platform() bool { return len(t.workloads) > 0 && t.workloads[0].service != nil }

// patch is a newer version of one thing.
type patch struct {
	id, title, from, to string
	target              *target
	kind                nodekeepv1.PatchKind
	closes              []scan.Finding
	// major tells that the first number of the version is new. It does not hide smaller patches.
	major bool
	// upgrades are the packages of the node.
	upgrades []debian.Upgrade
	// newer replaces the image of the target.
	newer newerImage
	// parts are the packages in the image of the target.
	parts []string
}

// securityView is all that is known about vulnerabilities.
type securityView struct {
	targets  []*target
	patches  []*patch
	accepted map[string]acceptedRisk
	threats  map[string]scan.Threat
	closing  map[string]*patch // by target and finding
}

func (v *securityView) target(id string) *target {
	i := slices.IndexFunc(v.targets, func(t *target) bool { return t.id == id })
	if i < 0 {
		return nil
	}
	return v.targets[i]
}

// acceptance returns the risk that covers a finding, or nil. It ends with its time, and also
// if the vulnerability turns out to be worse.
func (v *securityView) acceptance(target string, finding scan.Finding) *acceptedRisk {
	risk, ok := v.accepted[acceptedName(finding.ID, target)]
	if !ok || time.Now().After(risk.Until) || finding.Severity > risk.Severity {
		return nil
	}
	return &risk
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
	all, services, _, err := s.group(ctx, containers)
	if err != nil {
		return nil, err
	}
	routes, err := s.Platform.Routes(ctx)
	if err != nil {
		return nil, err
	}
	hostname, _ := s.Host.Name()
	targets := []*target{{id: nodeTarget, title: cmp.Or(hostname, "The node")}}
	open := false // whether somebody can reach an app from the internet
	for _, route := range routes {
		open = open || route.Internet
	}
	for _, container := range containers {
		i := slices.IndexFunc(targets, func(t *target) bool { return t.id == container.Image })
		if i < 0 {
			i = len(targets)
			targets = append(targets, &target{id: container.Image})
		}
		found := targets[i]
		found.containers = append(found.containers, container)
		reach := nodekeepv1.Reach_REACH_CONTAINERS
		if container.Published {
			reach = nodekeepv1.Reach_REACH_HOME
		}
		for _, route := range routes {
			if route.Container == container.Name {
				reach = max(reach, reachOf(route.Internet))
			}
		}
		for _, w := range append(slices.Clone(services), all...) {
			if !slices.ContainsFunc(w.containers, func(c docker.Container) bool { return c.ID == container.ID }) {
				continue
			}
			if !slices.ContainsFunc(found.workloads, func(other workload) bool { return other.name == w.name }) {
				found.workloads = append(found.workloads, w)
			}
			if w.service != nil && w.service.Essential {
				reach = max(reach, reachOf(open))
			}
		}
		found.reach = max(found.reach, reach)
	}
	for _, found := range targets[1:] {
		var titles []string
		for _, w := range found.workloads {
			title := w.title
			// The other images of the app have patches of their own.
			if name := nameOfImage(found.id); name != w.name && slices.ContainsFunc(w.containers, func(c docker.Container) bool { return c.Image != found.id }) {
				title += " (" + name + ")"
			}
			titles = append(titles, title)
		}
		if len(titles) == 0 {
			titles = namesOf(found.containers)
		}
		found.title = strings.Join(titles, ", ")
	}
	slices.SortStableFunc(targets[1:], func(a, b *target) int { return cmp.Compare(a.title, b.title) })
	return targets, nil
}

func reachOf(internet bool) nodekeepv1.Reach {
	if internet {
		return nodekeepv1.Reach_REACH_INTERNET
	}
	return nodekeepv1.Reach_REACH_HOME
}

func (s *service) security(ctx context.Context) (*securityView, error) {
	targets, err := s.scanTargets(ctx)
	if err != nil {
		return nil, err
	}
	reports, err := store.Facts[scan.Report](ctx, s.Store, factReport)
	if err != nil {
		return nil, err
	}
	newer, err := store.Facts[newerImage](ctx, s.Store, factNewer)
	if err != nil {
		return nil, err
	}
	upgrades, err := store.Fact[[]debian.Upgrade](ctx, s.Store, factUpgrades, nodeTarget)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	threats, err := store.Fact[map[string]scan.Threat](ctx, s.Store, factThreats, "all")
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	accepted, err := store.LoadAll[acceptedRisk](ctx, s.Store, kindAccepted)
	if err != nil {
		return nil, err
	}
	view := &securityView{targets: targets, accepted: accepted, threats: threats, closing: map[string]*patch{}}
	for _, target := range targets {
		report, ok := reports[target.id]
		// The report is about another image if somebody has started a newer one meanwhile.
		if ok && (target.id == nodeTarget || slices.ContainsFunc(target.containers, func(c docker.Container) bool { return c.ImageID == report.ImageID })) {
			target.report, target.scanned = report, true
		}
		if target.id == nodeTarget {
			view.patches = append(view.patches, nodePatches(target, upgrades)...)
		} else if len(target.workloads) > 0 {
			view.patches = append(view.patches, imagePatches(target, newer[target.id])...)
		}
	}
	for _, patch := range view.patches {
		for _, finding := range patch.closes {
			view.closing[patch.target.id+"|"+finding.Key()] = patch
		}
		patch.closes = slices.DeleteFunc(patch.closes, func(f scan.Finding) bool { return view.acceptance(patch.target.id, f) != nil })
	}
	slices.SortStableFunc(view.patches, func(a, b *patch) int {
		x, y := count(a.closes), count(b.closes)
		return cmp.Or(compareBool(b.exploited(threats), a.exploited(threats)), cmp.Compare(y[scan.Critical], x[scan.Critical]), cmp.Compare(y[scan.High], x[scan.High]),
			cmp.Compare(y[scan.Medium], x[scan.Medium]), cmp.Compare(y[scan.Low], x[scan.Low]), cmp.Compare(a.title, b.title))
	})
	return view, nil
}

func compareBool(a, b bool) int {
	switch {
	case a == b:
		return 0
	case a:
		return 1
	}
	return -1
}

// count returns numbers of findings by severity.
func count(findings []scan.Finding) [scan.Critical + 1]int32 {
	var c [scan.Critical + 1]int32
	for _, finding := range findings {
		c[finding.Severity]++
	}
	return c
}

func (p *patch) exploited(threats map[string]scan.Threat) bool {
	return slices.ContainsFunc(p.closes, func(f scan.Finding) bool { return threats[f.ID].Exploited })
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
			found = &patch{id: nodeTarget + "/" + upgrade.Source, title: upgrade.Source, target: node, kind: nodekeepv1.PatchKind_PATCH_KIND_PACKAGE}
			if strings.HasPrefix(upgrade.Source, "linux-signed-") || upgrade.Source == "linux" {
				found.title = "Linux kernel"
			}
			bySource[upgrade.Source] = found
			patches = append(patches, found)
		}
		found.upgrades = append(found.upgrades, upgrade)
		if found.from == "" || upgrade.Package == upgrade.Source {
			found.from, found.to = upgrade.From, upgrade.To
		}
	}
	for _, finding := range node.report.Findings {
		if found := bySource[finding.Package]; found != nil && finding.Fixed != "" && debian.Compare(found.to, finding.Fixed) >= 0 {
			found.closes = append(found.closes, finding)
		}
	}
	return patches
}

// imagePatches returns the newer version of an image, and a patch for each package of the
// distribution in it that is fixed without a new version.
func imagePatches(image *target, newer newerImage) []*patch {
	var patches []*patch
	closed := func(f scan.Finding) bool { return newer.Remaining != nil && !slices.Contains(newer.Remaining, f.ID) }
	major := newer.Image != "" && !platform.Follows(image.id, newer.Image)
	if newer.Image != "" {
		found := &patch{id: "image/" + image.id, title: image.title, target: image, kind: nodekeepv1.PatchKind_PATCH_KIND_VERSION, from: tagOf(image.id), to: tagOf(newer.Image), newer: newer, major: major}
		if newer.Image == image.id {
			found.kind, found.from, found.to = nodekeepv1.PatchKind_PATCH_KIND_REBUILD, tagOf(image.id), tagOf(image.id)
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
		if finding.Library || finding.Fixed == "" || image.report.Tool == "" || newer.Image != "" && !major && closed(finding) {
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

// splitImage returns the last part of the name of an image, and its version.
func splitImage(image string) (name, tag string) {
	name, _, _ = strings.Cut(image[strings.LastIndexByte(image, '/')+1:], "@")
	name, tag, _ = strings.Cut(name, ":")
	return name, cmp.Or(tag, "latest")
}

func nameOfImage(image string) string { name, _ := splitImage(image); return name }

func tagOf(image string) string { _, tag := splitImage(image); return tag }

func (s *service) ListVulnerabilities(ctx context.Context, _ *connect.Request[nodekeepv1.ListVulnerabilitiesRequest]) (*connect.Response[nodekeepv1.ListVulnerabilitiesResponse], error) {
	view, err := s.security(ctx)
	if err != nil {
		return nil, err
	}
	pending, err := store.Fact[debian.Pending](ctx, s.Store, factPending, nodeTarget)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	response := &nodekeepv1.ListVulnerabilitiesResponse{RestartFor: pending.Node}
	if at, err := store.Fact[time.Time](ctx, s.Store, factScan, "all"); err == nil {
		response.ScanTime = timestamppb.New(at)
	} else if !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	for _, target := range view.targets {
		response.Targets = append(response.Targets, target.proto())
		for _, finding := range target.report.Findings {
			if risk := view.acceptance(target.id, finding); risk != nil {
				response.Accepted = append(response.Accepted, risk.proto(target.title))
			} else {
				response.Vulnerabilities = append(response.Vulnerabilities, view.proto(target, finding))
			}
		}
	}
	slices.SortStableFunc(response.Vulnerabilities, func(a, b *nodekeepv1.Vulnerability) int {
		return cmp.Or(compareBool(b.GetExploited(), a.GetExploited()), cmp.Compare(b.GetSeverity(), a.GetSeverity()), cmp.Compare(b.GetLikelihood(), a.GetLikelihood()), cmp.Compare(b.GetScore(), a.GetScore()), cmp.Compare(a.GetId(), b.GetId()))
	})
	// One vulnerability can be in several packages of a target.
	response.Accepted = slices.CompactFunc(response.Accepted, func(a, b *nodekeepv1.AcceptedVulnerability) bool {
		return a.GetId() == b.GetId() && a.GetTarget() == b.GetTarget()
	})
	for _, patch := range view.patches {
		response.Patches = append(response.Patches, patch.proto(view.threats))
	}
	return connect.NewResponse(response), nil
}

func (s *service) GetVulnerability(ctx context.Context, req *connect.Request[nodekeepv1.GetVulnerabilityRequest]) (*connect.Response[nodekeepv1.GetVulnerabilityResponse], error) {
	view, err := s.security(ctx)
	if err != nil {
		return nil, err
	}
	routes, err := s.Platform.Routes(ctx)
	if err != nil {
		return nil, err
	}
	response := &nodekeepv1.GetVulnerabilityResponse{}
	for _, target := range view.targets {
		for _, finding := range target.report.Findings {
			if finding.ID != req.Msg.GetId() {
				continue
			}
			place := &nodekeepv1.VulnerablePlace{Vulnerability: view.proto(target, finding), Target: target.proto(), Parts: finding.Parts}
			if patch := view.patchOf(target, finding); patch != nil {
				place.Patch = patch.proto(view.threats)
			}
			if risk := view.acceptance(target.id, finding); risk != nil {
				place.Accepted = risk.proto(target.title)
			}
			for _, container := range target.containers {
				for _, route := range routes {
					if route.Container == container.Name {
						place.Hosts = append(place.Hosts, route.Host)
					}
				}
				detail, err := s.Docker.Inspect(ctx, container.ID)
				if errors.Is(err, docker.ErrNotFound) {
					continue
				} else if err != nil {
					return nil, err
				}
				user, _, _ := strings.Cut(detail.Confinement.User, ":")
				place.Root = place.Root || user == "" || user == "0" || user == "root"
			}
			response.Places = append(response.Places, place)
			response.Description = cmp.Or(response.Description, finding.Description)
			if response.Links == nil {
				response.Links = finding.References
			}
			if response.PublishTime == nil && !finding.Published.IsZero() {
				response.PublishTime = timestamppb.New(finding.Published)
			}
		}
	}
	if len(response.Places) == 0 {
		return nil, fault.Of(connect.CodeNotFound, "This node does not have this vulnerability any more.")
	}
	return connect.NewResponse(response), nil
}

func (t *target) proto() *nodekeepv1.ScanTarget {
	result := &nodekeepv1.ScanTarget{
		Id: t.id, Title: t.title, Containers: namesOf(t.containers), Reach: t.reach, Problem: t.report.Problem,
		Packages: int32(t.report.Packages), Platform: t.platform(), //nolint:gosec // Far below the limit.
	}
	for _, w := range t.workloads {
		result.Workloads = append(result.Workloads, w.name)
	}
	if t.scanned {
		result.ScanTime = timestamppb.New(t.report.At)
	}
	return result
}

func (v *securityView) proto(target *target, f scan.Finding) *nodekeepv1.Vulnerability {
	threat := v.threats[f.ID]
	result := &nodekeepv1.Vulnerability{
		Id: f.ID, Title: f.Title, Target: target.id, Package: f.Package, Installed: f.Installed, Fixed: f.Fixed, Refused: f.Refused,
		Severity: nodekeepv1.Severity(f.Severity), Score: f.Score, Exploited: threat.Exploited, Likelihood: threat.Likelihood, Library: f.Library, //nolint:gosec // One of five.
		FirstSeenTime: timestamppb.New(f.FirstSeen),
	}
	if patch := v.patchOf(target, f); patch != nil {
		result.PatchId = patch.id
	}
	return result
}

func (p *patch) proto(threats map[string]scan.Threat) *nodekeepv1.Patch {
	c := count(p.closes)
	return &nodekeepv1.Patch{
		Id: p.id, Title: p.title, Target: p.target.id, From: p.from, To: p.to, Kind: p.kind, Reach: p.target.reach, Exploited: p.exploited(threats),
		Major: p.major, Critical: c[scan.Critical], High: c[scan.High], Medium: c[scan.Medium], Low: c[scan.Low] + c[scan.Unknown],
	}
}

func (r *acceptedRisk) proto(title string) *nodekeepv1.AcceptedVulnerability {
	return &nodekeepv1.AcceptedVulnerability{
		Id: r.ID, Target: r.Target, TargetTitle: title, Reason: r.Reason, Actor: r.Actor,
		AcceptTime: timestamppb.New(r.At), UntilTime: timestamppb.New(r.Until), Severity: nodekeepv1.Severity(r.Severity), //nolint:gosec // One of five.
	}
}
