package agent

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mbrosenberg/nodekeep/internal/agent/apps"
	"github.com/mbrosenberg/nodekeep/internal/agent/backup"
	"github.com/mbrosenberg/nodekeep/internal/agent/change"
	"github.com/mbrosenberg/nodekeep/internal/agent/debian"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/platform"
	"github.com/mbrosenberg/nodekeep/internal/agent/registry"
	"github.com/mbrosenberg/nodekeep/internal/agent/scan"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	"github.com/mbrosenberg/nodekeep/internal/agent/vault"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/internal/text"
)

const (
	// packagesLock keeps two runs from changing packages of the node at once.
	packagesLock = "packages"
	// maxAcceptance is how long a risk can be accepted.
	maxAcceptance = 366 * 24 * time.Hour
)

func (s *service) registerSecurity() {
	s.Changes.Handle("scan", s.planScan)
	s.Changes.Handle("apply_patches", s.planPatches)
	s.Changes.Handle("restore_packages", s.planRestorePackages)
	s.Changes.Handle("restore_release", func(ctx context.Context, user store.User, c *nodekeepv1.Change) (*change.Plan, error) {
		service, ok := platform.Find(c.GetRestoreRelease().GetService())
		if !ok || service.Image == "" {
			return nil, fault.Missing("There is no such service.")
		}
		release := platform.Release{Image: service.Image}
		if version := c.GetRestoreRelease().GetVersion(); version > 0 {
			var err error
			if release, _, err = store.LoadVersion[platform.Release](ctx, s.Store, platform.KindService, service.Name, int(version)); err != nil {
				return nil, err
			}
		}
		return s.planRelease(ctx, user, service, release)
	})
	s.Changes.Handle("accept_vulnerability", s.planAccept)
	s.Changes.Handle("accept_vulnerabilities", func(ctx context.Context, user store.User, c *nodekeepv1.Change) (*change.Plan, error) {
		view, err := s.security(ctx)
		if err != nil {
			return nil, err
		}
		return s.planAcceptAll(view, user, c.GetAcceptVulnerabilities())
	})
	s.Changes.Handle("end_acceptance", func(ctx context.Context, user store.User, c *nodekeepv1.Change) (*change.Plan, error) {
		return s.planEndAcceptance(ctx, user, c.GetEndAcceptance())
	})
}

// hasDatabase reports whether an image keeps data that a version with a new first number
// cannot read.
func hasDatabase(image string) bool { return apps.Service{Image: image}.Database() != nil }

// pinOf returns the pin of the image of a target.
func (s *service) pinOf(ctx context.Context, target *target) platform.Pin {
	for _, w := range target.workloads {
		if w.service != nil {
			if release, _, err := s.Platform.Release(ctx, *w.service); err == nil && release.Image == target.image {
				return release.Pin
			}
		} else if app, _, err := s.Apps.Load(ctx, w.name); err == nil {
			if pin, ok := app.Images[target.image]; ok {
				return pin
			}
		}
	}
	return platform.Pin{}
}

// imageChange gives an image another version, or newer packages.
type imageChange struct {
	from, to string
	pin      platform.Pin
}

// workloadChange is what changes in one app or service.
type workloadChange struct {
	workload
	images []imageChange
}

func (s *service) planPatches(ctx context.Context, user store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	view, err := s.security(ctx)
	if err != nil {
		return nil, err
	}
	ids := c.GetApplyPatches().GetPatchIds()
	replaced := map[*target]bool{}
	var chosen []*patch
	for _, patch := range view.patches {
		if slices.Contains(ids, patch.id) {
			chosen = append(chosen, patch)
			replaced[patch.target] = replaced[patch.target] || patch.newer.Image != ""
		}
	}
	if len(ids) == 0 || len(chosen) < len(slices.Compact(slices.Sorted(slices.Values(ids)))) {
		return nil, fault.New("There is no such patch any more. Scan again.")
	}
	// A newer image has the newest packages itself, and those of the older one may not fit.
	chosen = slices.DeleteFunc(chosen, func(p *patch) bool { return p.newer.Image == "" && replaced[p.target] })

	var plans []*change.Plan
	var upgrades []debian.Upgrade
	for _, patch := range chosen {
		upgrades = append(upgrades, patch.upgrades...)
	}
	if len(upgrades) > 0 {
		plan, err := s.planUpgrades(ctx, upgrades)
		if err != nil {
			return nil, err
		}
		plans = append(plans, plan)
	}
	changes := s.workloadChanges(ctx, chosen)
	var held, titles []string
	var problems []error
	if len(plans)+len(changes) > 1 { // A single one can take the place of its repair.
		changes = slices.DeleteFunc(changes, func(item workloadChange) bool {
			err := s.waits(item.name)
			if err != nil {
				held, titles, problems = append(held, item.name), append(titles, item.title), append(problems, fault.Newf("%s: %w", item.title, err))
			}
			return err != nil
		})
	}
	if len(plans)+len(changes) == 0 && len(problems) > 0 {
		return nil, problems[0]
	}
	for _, item := range changes {
		plan, err := s.planWorkload(ctx, user, item.name, item.images)
		if err != nil {
			return nil, err
		}
		plans = append(plans, plan)
	}
	isHeld := func(w workload) bool { return slices.Contains(held, w.name) }
	chosen = slices.DeleteFunc(chosen, func(p *patch) bool {
		workloads := p.target.workloads
		return len(workloads) > 0 && !slices.ContainsFunc(workloads, func(w workload) bool { return !isHeld(w) })
	})
	plan := change.Merge(plans...)
	plan.Title = titleOfPatches(chosen)
	for _, patch := range chosen {
		if patch.newer.Doubt != "" {
			plan.Warnings = append(plan.Warnings, patch.newer.Doubt)
		}
	}
	leaveOut(plan, titles, problems)
	// What one of several apps keeps is not closed.
	s.finishPatches(plan, slices.DeleteFunc(chosen, func(p *patch) bool { return slices.ContainsFunc(p.target.workloads, isHeld) }), "")
	return plan, nil
}

// finishPatches adds to a plan what its patches close, there if they do so in one place only,
// and a new scan.
func (s *service) finishPatches(plan *change.Plan, patches []*patch, there string) {
	closes, node := 0, false
	var applied []appliedPatch
	for _, patch := range patches {
		closes, node = closes+len(patch.closes), node || len(patch.upgrades) > 0
		if len(patch.closes) > 0 {
			applied = append(applied, appliedPatch{Title: patch.title, Risk: patch.worst})
		}
		for _, finding := range patch.closes {
			plan.Lines = append(plan.Lines, "It closes "+finding.ID+": "+finding.Title)
		}
	}
	if closes > 0 {
		plan.Summary = text.Count(closes, "vulnerability is", "vulnerabilities are") + " closed" + there + ". " + plan.Summary
	}
	plan.Steps = append(plan.Steps, s.scanAgain(node, applied...))
	plan.Topics = append(plan.Topics, nodekeepv1.Topic_TOPIC_SECURITY)
}

// startOrder says where a service of the platform comes in the order of its start. Apps are
// before all of them.
func startOrder(name string) int {
	return slices.IndexFunc(platform.Services, func(s platform.Service) bool { return s.Name == name })
}

// workloadChanges returns what patches change in the apps and services. The images of one
// app change together, and the services come in the order of their start.
func (s *service) workloadChanges(ctx context.Context, patches []*patch) []workloadChange {
	images := map[*target]*imageChange{}
	for _, patch := range patches {
		target := patch.target
		if target.image == "" {
			continue
		}
		if patch.newer.Image != "" {
			images[target] = &imageChange{from: target.image, to: patch.newer.Image, pin: platform.Pin{Digest: patch.newer.Digest}}
			continue
		}
		if images[target] == nil {
			pin := s.pinOf(ctx, target)
			if pin.Digest == "" {
				pin.Digest = s.digestOf(ctx, target)
			}
			images[target] = &imageChange{from: target.image, to: target.image, pin: pin}
		}
		pin := &images[target].pin
		pin.Tool, pin.At = target.report.Tool, time.Now().UTC().Truncate(time.Second)
		pin.Packages = slices.Compact(slices.Sorted(slices.Values(append(slices.Clone(pin.Packages), patch.parts...))))
	}
	var changes []workloadChange
	for target, image := range images {
		for _, w := range target.workloads {
			i := slices.IndexFunc(changes, func(c workloadChange) bool { return c.name == w.name })
			if i < 0 {
				i = len(changes)
				changes = append(changes, workloadChange{workload: w})
			}
			changes[i].images = append(changes[i].images, *image)
		}
	}
	slices.SortFunc(changes, func(a, b workloadChange) int {
		return cmp.Or(cmp.Compare(startOrder(a.name), startOrder(b.name)), cmp.Compare(a.name, b.name))
	})
	for _, item := range changes {
		slices.SortFunc(item.images, func(a, b imageChange) int { return cmp.Compare(a.from, b.from) })
	}
	return changes
}

func titleOfPatches(patches []*patch) string {
	if len(patches) > 1 {
		return "Apply " + text.Count(len(patches), "patch", "patches")
	}
	switch only := patches[0]; {
	case len(only.closes) == 0:
		return "Update " + only.title
	case only.kind == nodekeepv1.PatchKind_PATCH_KIND_IMAGE_PACKAGE:
		return "Apply patch to " + only.title + " in " + only.target.title
	default:
		return "Apply patch to " + only.title
	}
}

// digestOf returns the digest with which the registry knows the image of a target. Another
// one can have the same image with another digest.
func (s *service) digestOf(ctx context.Context, target *target) string {
	image, err := s.Docker.Image(ctx, target.imageID)
	if err != nil {
		return ""
	}
	wanted := readImage(target.image)
	for _, name := range image.Names {
		if other, err := registry.Parse(name); err == nil && other.Registry == wanted.Registry && other.Repository == wanted.Repository {
			return other.Digest
		}
	}
	return ""
}

// scanAgain scans the images that are new, and the node if its packages are. What was done
// before stays if that fails. applied are the patches that close something.
func (s *service) scanAgain(node bool, applied ...appliedPatch) change.Step {
	return change.Step{Title: "Scan again", Extra: true, Do: func(ctx context.Context, run *change.Run) error {
		view, err := s.scanned(ctx)
		if err != nil {
			run.Warn(err.Error())
			return nil
		}
		look := s.Apps.Registry.Look()
		for _, target := range view.targets {
			var err error
			switch {
			case target.kind == nodekeepv1.TargetKind_TARGET_KIND_NODE && node:
				err = errors.Join(s.scanTarget(ctx, target), s.saveUpgrades(ctx))
			case target.kind != nodekeepv1.TargetKind_TARGET_KIND_NODE && len(target.workloads) > 0 && !target.scanned():
				err = s.scanTarget(ctx, target)
				if target.canUpdate() {
					err = errors.Join(err, s.findImage(ctx, look, target, false, run))
				}
			}
			if err != nil {
				run.Warn(err.Error())
			}
		}
		// They can have vulnerabilities that were not here before.
		if err := s.findThreats(ctx); err != nil {
			run.Warn(err.Error())
		}
		if view, err = s.security(ctx); err == nil {
			err = s.saveDay(ctx, view, applied...)
		}
		if err != nil {
			run.Warn(err.Error())
		}
		return nil
	}}
}

// planWorkload plans other images for an app, or another one for a service of the platform.
func (s *service) planWorkload(ctx context.Context, user store.User, name string, changes []imageChange) (*change.Plan, error) {
	if service, ok := platform.Find(name); ok {
		return s.planRelease(ctx, user, service, platform.Release{Image: changes[0].to, Pin: changes[0].pin})
	}
	return s.planImages(ctx, user, name, changes)
}

// planImages plans other images for an app.
func (s *service) planImages(ctx context.Context, user store.User, name string, changes []imageChange) (*change.Plan, error) {
	before, version, err := s.loadApp(ctx, name)
	if err != nil {
		return nil, err
	}
	names := map[string]string{}
	for _, item := range changes {
		if item.to != item.from {
			names[item.from] = item.to
		}
	}
	values, err := s.Apps.Values(ctx, name)
	if err != nil {
		return nil, err
	}
	compose, values, err := apps.ReplaceImages(before.Compose, values, names)
	if err != nil {
		return nil, fault.Newf("%s: %w", before.Title, err)
	}
	var plan *change.Plan
	if values != nil {
		if compose != before.Compose || len(names) < len(changes) {
			return nil, fault.Newf("%s has some of its versions in Secrets, and the others in its compose.yaml. Update one container after the other.", before.Title)
		}
		plan, err = s.planStoredVersions(ctx, user, name, before, version, values, changes)
	} else {
		plan, err = s.planAppVersion(ctx, user, "Patch", name, int32(version), func(app *apps.App) error { //nolint:gosec // It counts up from one.
			app.Compose, app.Images = compose, maps.Clone(app.Images)
			if app.Images == nil {
				app.Images = map[string]platform.Pin{}
			}
			for _, item := range changes {
				app.Images[item.to] = item.pin
			}
			return nil
		})
	}
	if err != nil {
		return nil, err
	}
	for _, item := range changes {
		plan.Differences = append(plan.Differences, item.difference())
		if warning := item.warning(); warning != "" {
			plan.Warnings = append(plan.Warnings, warning)
		}
	}
	return plan, nil
}

// planStoredVersions plans other images for an app whose Compose file takes their versions from
// Secrets. values are all secrets of the app after that.
func (s *service) planStoredVersions(ctx context.Context, user store.User, name string, before apps.App, version int, values map[string]string, changes []imageChange) (*change.Plan, error) {
	definition, err := s.Apps.Definition(ctx, name, before)
	if err != nil {
		return nil, err
	}
	// The image of now keeps its pin, because the way back only changes the value.
	after := before
	after.Images = map[string]platform.Pin{}
	for _, service := range definition.Services {
		if pin, ok := before.Images[service.Image]; ok {
			after.Images[service.Image] = pin
		}
	}
	for _, item := range changes {
		after.Images[item.to] = item.pin
	}
	plan, err := s.planSecrets(ctx, vault.App(name), "Update", false, func(now map[string]string) error {
		clear(now)
		maps.Copy(now, values)
		return nil
	})
	if err != nil {
		return nil, err
	}
	first := &change.Plan{}
	if err := s.backupFirst(ctx, name, before.Title, first); err != nil {
		return nil, err
	}
	guard, start := plan.Steps[0].Guard, &plan.Steps[len(plan.Steps)-1]
	start.Settles = false
	start.Do = func(ctx context.Context, run *change.Run) error { return s.Apps.Deploy(ctx, name, after, run.Log) }
	// The app reads the new names from OpenBao, so they are there before the download.
	plan.Steps = slices.Insert(plan.Steps, 1, change.Step{Title: "Download the images", Guard: guard, Do: func(ctx context.Context, run *change.Run) error {
		return s.Apps.Pull(ctx, name, after, run.Log)
	}})
	plan.Steps = append(plan.Steps, change.Step{Title: "Save the new version", Guard: guard, Settles: true, Do: func(ctx context.Context, _ *change.Run) error {
		return s.Apps.Save(ctx, user.Actor(), name, after)
	}, Undo: func(ctx context.Context, _ *change.Run) error { return s.Apps.Save(ctx, user.Actor(), name, before) }})
	plan.Steps = append(first.Steps, plan.Steps...)
	plan.Locks, plan.Topics, plan.Warnings = append(plan.Locks, first.Locks...), append(plan.Topics, first.Topics...), append(plan.Warnings, first.Warnings...)
	plan.Summary = before.Title + " works."
	plan.Expect(func(ctx context.Context) error { return s.sameApp(ctx, name, version) })
	return plan, nil
}

// warning says why the new version may not understand the data of the one of before, or nothing.
func (c imageChange) warning() string {
	if platform.Follows(c.from, c.to) {
		return ""
	}
	from, to := readImage(c.from).Version(), readImage(c.to).Version()
	reason := "Nobody can say whether " + to + " is newer than " + from
	if registry.Older(from, to) {
		reason = to + " has a new first number"
	} else if registry.Older(to, from) {
		reason = to + " is older than " + from
	}
	return fmt.Sprintf("%s. Read its release notes before, because it may not understand the data of %s.", reason, from)
}

func (c imageChange) difference() *nodekeepv1.Difference {
	from := readImage(c.from)
	item := &nodekeepv1.Difference{Label: from.Name(), Before: from.Version(), After: readImage(c.to).Version()}
	switch {
	case len(c.pin.Packages) > 0:
		item.After += ", with the newest " + strings.Join(c.pin.Packages, ", ")
	case c.from == c.to:
		item.After += ", built again"
	}
	return item
}

// packageDifference compares two versions of a package. An empty one is no version.
func packageDifference(name, before, after string) *nodekeepv1.Difference {
	return &nodekeepv1.Difference{Label: name, Before: cmp.Or(before, "not installed"), After: cmp.Or(after, "removed")}
}

// planRelease plans another image for a service of the platform.
func (s *service) planRelease(ctx context.Context, user store.User, service platform.Service, after platform.Release) (*change.Plan, error) {
	before, version, err := s.Platform.Release(ctx, service)
	if err != nil {
		return nil, err
	}
	if !platform.Follows(service.Image, after.Image) {
		return nil, fault.Newf("Nodekeep does not work with this version of %s.", service.Title)
	}
	deploy := func(release platform.Release) func(context.Context, *change.Run) error {
		return func(ctx context.Context, run *change.Run) error {
			if err := s.Platform.SaveRelease(ctx, user.Actor(), service.Name, release); err != nil {
				return err
			}
			return s.Platform.Deploy(ctx, service.Name, run.Log)
		}
	}
	plan := &change.Plan{
		Title: "Apply patch to " + service.Title, Replaces: true, Locks: []string{workloadLock(service.Name)}, Topics: []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_WORKLOADS},
		Differences: []*nodekeepv1.Difference{imageChange{from: before.Image, to: after.Image, pin: after.Pin}.difference()},
		Downtime:    service.Title + " is not reachable for a few seconds.",
		Undo:        &nodekeepv1.Change{Change: &nodekeepv1.Change_RestoreRelease{RestoreRelease: &nodekeepv1.RestoreRelease{Service: service.Name, Version: int32(version)}}}, //nolint:gosec // It counts up from one.
		Summary:     service.Title + " works.",
	}
	setBack(plan, service.Title, []string{before.Image}, []string{after.Image})
	if service.Stateful {
		if err := s.backupFirst(ctx, backup.Node, "Nodekeep", plan); err != nil {
			return nil, err
		}
		warnOfData(plan, len(plan.Steps) > 0)
	}
	plan.Steps = append(plan.Steps,
		change.Step{Title: "Get the image of " + service.Title, Do: func(ctx context.Context, run *change.Run) error {
			return s.Platform.EnsureImage(ctx, after.Image, after.Pin, run.Log)
		}},
		change.Step{Title: "Start " + service.Title + ", and test it", Do: deploy(after), Undo: deploy(before), Disconnects: service.Front, Settles: true, Guard: func(context.Context) (*nodekeepv1.Change, error) {
			release := int32(version) //nolint:gosec // It counts up from one.
			return repairChange(&nodekeepv1.RepairWorkload{Workload: service.Name, Release: &release}), nil
		}},
	)
	plan.Expect(s.unchanged(platform.KindService, service.Name, version, service.Title))
	return plan, nil
}

// planUpgrades plans newer packages for the node.
func (s *service) planUpgrades(ctx context.Context, wanted []debian.Upgrade) (*change.Plan, error) {
	names := make([]string, 0, len(wanted))
	for _, upgrade := range wanted {
		names = append(names, upgrade.Package)
	}
	needed, err := s.Packages.Needed(ctx, names)
	if err != nil {
		return nil, err
	}
	if len(needed) == 0 {
		return nil, fault.New("The packages are up to date already. Scan again.")
	}
	kept := change.NewID()
	dir := filepath.Join(s.copies(), kept)
	plan := &change.Plan{
		Title: "Apply patches to the node", Locks: []string{packagesLock},
		Undo:    &nodekeepv1.Change{Change: &nodekeepv1.Change_RestorePackages{RestorePackages: &nodekeepv1.RestorePackages{KeptId: kept}}},
		Summary: "The node has the new packages.",
	}
	engine := false
	for _, upgrade := range needed {
		plan.Differences = append(plan.Differences, packageDifference(upgrade.Package, upgrade.From, upgrade.To))
		engine = engine || upgrade.RestartsDocker()
		if upgrade.Kernel() && len(plan.Warnings) == 0 {
			plan.Warnings = append(plan.Warnings, "The new kernel runs only after the next restart of the node.")
		}
	}
	if engine {
		plan.Downtime = "All apps and this page are not reachable for up to a minute, because Docker restarts."
	}
	plan.Steps = []change.Step{
		{Title: "Keep the packages of today", Check: func(ctx context.Context) error {
			now, err := s.Packages.Needed(ctx, names)
			if err == nil && !slices.Equal(now, needed) {
				err = fault.New("There are other versions in the meantime. Make the change again.")
			}
			return err
		}, Do: func(ctx context.Context, run *change.Run) error { return s.Packages.Keep(ctx, dir, needed, run.Log) }},
		{Title: "Install " + text.Count(len(needed), "package", "packages"), Disconnects: engine, Do: func(ctx context.Context, run *change.Run) error {
			return s.Packages.Upgrade(ctx, needed, run.Log)
		}, Undo: func(ctx context.Context, run *change.Run) error { return s.Packages.Restore(ctx, dir, run.Log) }},
		s.restartServicesStep(),
	}
	return plan, nil
}

func (s *service) restartServicesStep() change.Step {
	return change.Step{Title: "Restart what still uses the old files", Do: func(ctx context.Context, run *change.Run) error {
		if err := s.Packages.RestartServices(ctx, run.Log); err != nil {
			run.Warn(err.Error())
		}
		return nil
	}}
}

func (s *service) planRestorePackages(ctx context.Context, _ store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	id := c.GetRestorePackages().GetKeptId()
	if !validCopyID.MatchString(id) {
		return nil, debian.ErrNothingKept
	}
	dir := filepath.Join(s.copies(), id)
	kept, err := debian.Kept(dir)
	if err != nil {
		return nil, err
	}
	upgrades, gone, err := s.Packages.StillThere(ctx, kept)
	if err != nil {
		return nil, err
	}
	if len(upgrades) == 0 {
		return nil, change.Nothing("Somebody has removed these packages since, so there is nothing to bring back.")
	}
	plan := &change.Plan{
		Title: "Bring back older packages", Locks: []string{packagesLock}, Topics: []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_SECURITY},
		Warnings: []string{"The vulnerabilities of the older versions are back too."},
		Summary:  "The node has the packages from before.",
	}
	for _, upgrade := range upgrades {
		plan.Differences = append(plan.Differences, packageDifference(upgrade.Package, upgrade.To, upgrade.From))
	}
	if len(gone) > 0 {
		plan.Warnings = append(plan.Warnings, "Removed since, and not brought back: "+strings.Join(gone, ", ")+".")
	}
	plan.Steps = []change.Step{
		{Title: "Install the older packages", Do: func(ctx context.Context, run *change.Run) error { return s.Packages.Restore(ctx, dir, run.Log) }},
		s.restartServicesStep(), s.scanAgain(true),
	}
	return plan, nil
}

// maxReason bounds why something is accepted.
const maxReason = 500

func checkReason(reason string) (string, error) {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return "", fault.New("Say why, so that you still know it later.")
	}
	if len(reason) > maxReason {
		return "", fault.New("The reason is too long.")
	}
	return reason, nil
}

// checkUntil checks when somebody wants to look at a risk or a rule again.
func checkUntil(until time.Time) error {
	if !until.After(time.Now()) || until.After(time.Now().Add(maxAcceptance)) {
		return fault.New("Choose a day within the next year.")
	}
	return nil
}

// planAccept accepts one vulnerability. An undo brings back an older acceptance of one place only
// if it still holds. Otherwise the vulnerability is open again, as it would be without the run.
func (s *service) planAccept(ctx context.Context, user store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	request := c.GetAcceptVulnerability()
	view, err := s.security(ctx)
	if err != nil {
		return nil, err
	}
	for _, name := range request.GetTargets() {
		now, there := view.severityOf(request.GetId(), name)
		isWorse := request.Severity != nil && now > scan.Severity(request.GetSeverity())
		switch {
		case change.IsUndo(ctx) && (!there || isWorse || !request.GetUntilTime().AsTime().After(time.Now())):
			return s.planEndAcceptance(ctx, user, &nodekeepv1.AcceptedVulnerability{Id: request.GetId(), Target: name})
		case isWorse:
			return nil, fault.Newf("%s has turned out to be worse.", request.GetId())
		}
	}
	return s.planAcceptAll(view, user, &nodekeepv1.AcceptVulnerabilities{
		Vulnerabilities: []*nodekeepv1.VulnerabilityInPlaces{{Id: request.GetId(), Targets: request.GetTargets()}}, Reason: request.GetReason(), UntilTime: request.GetUntilTime(),
	})
}

func (s *service) planAcceptAll(view *securityView, user store.User, request *nodekeepv1.AcceptVulnerabilities) (*change.Plan, error) {
	until, items := request.GetUntilTime().AsTime(), request.GetVulnerabilities()
	reason, err := checkReason(request.GetReason())
	if err == nil {
		err = checkUntil(until)
	}
	if err != nil {
		return nil, err
	}
	if len(items) == 0 {
		return nil, fault.New("Choose what to accept.")
	}
	plan := &change.Plan{Locks: []string{kindAccepted}, Topics: []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_SECURITY}}
	var risks []acceptedRisk
	var undos []*nodekeepv1.Change
	for _, item := range items {
		if len(item.GetTargets()) == 0 {
			return nil, fault.New("Choose where to accept it.")
		}
		var places []string
		for _, name := range item.GetTargets() {
			severity, there := view.severityOf(item.GetId(), name)
			if !there {
				return nil, fault.Newf("%s is not there any more.", item.GetId())
			}
			target := view.target(name)
			risk := acceptedRisk{ID: item.GetId(), Target: target.name(), Reason: reason, Actor: user.Actor(), Until: until, Severity: severity}
			risks, places = append(risks, risk), append(places, target.title)
			if before, ok := view.accepted[acceptedName(risk.ID, risk.Target)]; ok {
				undos = append(undos, before.again())
			} else {
				undos = append(undos, &nodekeepv1.Change{Change: &nodekeepv1.Change_EndAcceptance{EndAcceptance: &nodekeepv1.AcceptedVulnerability{Id: risk.ID, Target: risk.Target}}})
			}
		}
		label := item.GetId()
		if len(items) == 1 {
			label = "Where"
		}
		plan.Differences = append(plan.Differences, &nodekeepv1.Difference{Label: label, After: strings.Join(places, ", ")})
	}
	plan.Differences = append(plan.Differences, &nodekeepv1.Difference{Label: "Reason", After: reason}, &nodekeepv1.Difference{Label: "Until", After: text.Day(until)})
	what, are := text.Count(len(items), "CVE", "CVEs"), " are"
	if len(items) == 1 {
		what, are, plan.Subject = items[0].GetId(), " is", items[0].GetId()
	}
	plan.Title, plan.Summary = "Accept "+what, what+are+" accepted until "+text.Day(until)+"."
	plan.Undo = &nodekeepv1.Change{Change: &nodekeepv1.Change_Several{Several: &nodekeepv1.Several{Changes: undos}}}
	plan.Steps = []change.Step{{Title: plan.Title, Do: func(ctx context.Context, _ *change.Run) error {
		for _, risk := range risks {
			if err := store.Save(ctx, s.Store, user.Actor(), kindAccepted, acceptedName(risk.ID, risk.Target), risk); err != nil {
				return err
			}
		}
		return nil
	}}}
	return plan, nil
}

// again is the change that accepts the risk as it is.
func (r acceptedRisk) again() *nodekeepv1.Change {
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_AcceptVulnerability{AcceptVulnerability: &nodekeepv1.AcceptVulnerability{
		Id: r.ID, Targets: []string{r.Target}, Reason: r.Reason, UntilTime: timestamppb.New(r.Until), Severity: nodekeepv1.Severity(r.Severity).Enum(), //nolint:gosec // One of five.
	}}}
}

func (s *service) planEndAcceptance(ctx context.Context, user store.User, request *nodekeepv1.AcceptedVulnerability) (*change.Plan, error) {
	name := acceptedName(request.GetId(), request.GetTarget())
	risk, _, err := store.Load[acceptedRisk](ctx, s.Store, kindAccepted, name)
	if errors.Is(err, store.ErrNotFound) {
		return nil, change.Nothing("This risk is not accepted any more.")
	}
	if err != nil {
		return nil, err
	}
	where := risk.Target
	if where == nodeTarget {
		where = "The node"
	}
	return &change.Plan{
		Title: "End the acceptance of " + risk.ID, Subject: risk.ID, Locks: []string{kindAccepted}, Topics: []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_SECURITY},
		Differences: []*nodekeepv1.Difference{{Label: "Where", After: where}},
		Steps: []change.Step{{Title: "Put " + risk.ID + " back into the list", Do: func(ctx context.Context, _ *change.Run) error {
			return store.Remove(ctx, s.Store, user.Actor(), kindAccepted, name)
		}}},
		Undo:    risk.again(),
		Summary: risk.ID + " is in the list again.",
	}, nil
}
