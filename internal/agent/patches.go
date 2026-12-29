package agent

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mbrosenberg/nodekeep/internal/agent/apps"
	"github.com/mbrosenberg/nodekeep/internal/agent/change"
	"github.com/mbrosenberg/nodekeep/internal/agent/debian"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/platform"
	"github.com/mbrosenberg/nodekeep/internal/agent/scan"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/internal/text"
)

const (
	// packagesLock keeps two runs from changing packages of the node at once.
	packagesLock = "packages"
	// maxAcceptance is how long a risk can be accepted.
	maxAcceptance = 366 * 24 * time.Hour
)

var validKeptID = regexp.MustCompile(`^[a-z0-9]{26}$`)

func (s *service) registerSecurity() {
	s.Changes.Handle("scan", s.planScan)
	s.Changes.Handle("apply_patches", s.planPatches)
	s.Changes.Handle("restore_packages", s.planRestorePackages)
	s.Changes.Handle("restore_release", func(ctx context.Context, user store.User, c *nodekeepv1.Change) (*change.Plan, error) {
		service, ok := platform.Find(c.GetRestoreRelease().GetService())
		if !ok || service.Image == "" {
			return nil, fault.New("There is no such service.")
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
	s.Changes.Handle("end_acceptance", s.planEndAcceptance)
}

// hasDatabase reports whether an image keeps data that a version with a new first number
// cannot read.
func hasDatabase(image string) bool { return apps.Service{Image: image}.Database() != nil }

// pinOf returns the pin of the image of a target.
func (s *service) pinOf(ctx context.Context, target *target) platform.Pin {
	for _, w := range target.workloads {
		if w.service != nil {
			if release, _, err := s.Platform.Release(ctx, *w.service); err == nil && release.Image == target.id {
				return release.Pin
			}
		} else if app, _, err := s.Apps.Load(ctx, w.name); err == nil {
			if pin, ok := app.Images[target.id]; ok {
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

func (s *service) planPatches(ctx context.Context, user store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	view, err := s.security(ctx)
	if err != nil {
		return nil, err
	}
	var upgrades []debian.Upgrade
	var chosen []*patch
	images := map[*target]*imageChange{}
	for _, id := range slices.Compact(slices.Sorted(slices.Values(c.GetApplyPatches().GetPatchIds()))) {
		i := slices.IndexFunc(view.patches, func(p *patch) bool { return p.id == id })
		if i < 0 {
			return nil, fault.New("There is no such patch any more. Scan again.")
		}
		found := view.patches[i]
		if found.kind == nodekeepv1.PatchKind_PATCH_KIND_IMAGE_PACKAGE && slices.ContainsFunc(chosen, func(p *patch) bool { return p.target == found.target && p.newer.Image != "" }) {
			continue // The newer image, which comes before it, has its own packages.
		}
		chosen = append(chosen, found)
		if found.kind == nodekeepv1.PatchKind_PATCH_KIND_PACKAGE {
			upgrades = append(upgrades, found.upgrades...)
			continue
		}
		planned := images[found.target]
		if planned == nil {
			pin := s.pinOf(ctx, found.target)
			if pin.Digest == "" {
				pin.Digest = s.digestOf(ctx, found.target)
			}
			planned = &imageChange{from: found.target.id, to: found.target.id, pin: pin}
			images[found.target] = planned
		}
		if found.newer.Image != "" {
			// It has the newest packages itself, and those of the older one may not fit.
			planned.to, planned.pin = found.newer.Image, platform.Pin{Digest: found.newer.Digest}
			continue
		}
		planned.pin.Tool, planned.pin.At = found.target.report.Tool, time.Now().UTC().Truncate(time.Second)
		planned.pin.Packages = slices.Compact(slices.Sorted(slices.Values(append(slices.Clone(planned.pin.Packages), found.parts...))))
	}
	if len(chosen) == 0 {
		return nil, fault.New("Choose a patch.")
	}
	var plans []*change.Plan
	if len(upgrades) > 0 {
		plan, err := s.planUpgrades(ctx, upgrades)
		if err != nil {
			return nil, err
		}
		plans = append(plans, plan)
	}
	// The images of one workload change together.
	byWorkload := map[string][]imageChange{}
	workloads := map[string]workload{}
	for target, planned := range images {
		for _, w := range target.workloads {
			byWorkload[w.name], workloads[w.name] = append(byWorkload[w.name], *planned), w
		}
	}
	order := func(name string) int {
		return slices.IndexFunc(platform.Services, func(s platform.Service) bool { return s.Name == name })
	}
	names := slices.SortedFunc(maps.Keys(byWorkload), func(a, b string) int { return order(a) - order(b) })
	for _, name := range names {
		var plan *change.Plan
		if w := workloads[name]; w.service != nil {
			plan, err = s.planRelease(ctx, user, *w.service, platform.Release{Image: byWorkload[name][0].to, Pin: byWorkload[name][0].pin})
		} else {
			plan, err = s.planImages(ctx, user, name, byWorkload[name])
		}
		if err != nil {
			return nil, err
		}
		plans = append(plans, plan)
	}
	title := "Apply " + text.Count(len(chosen), "patch", "patches")
	if len(chosen) == 1 {
		title = "Patch " + chosen[0].title
		if chosen[0].kind == nodekeepv1.PatchKind_PATCH_KIND_IMAGE_PACKAGE {
			title += " in " + chosen[0].target.title
		}
		if len(chosen[0].closes) == 0 {
			title = "Update " + chosen[0].title
		}
	}
	plan := change.Merge(title, plans...)
	plan.Title = title
	for _, patch := range chosen {
		for _, finding := range patch.closes {
			plan.Closes = append(plan.Closes, &nodekeepv1.ClosedVulnerability{Id: finding.ID, Title: finding.Title, Severity: nodekeepv1.Severity(finding.Severity)}) //nolint:gosec // One of five.
		}
	}
	slices.SortStableFunc(plan.Closes, func(a, b *nodekeepv1.ClosedVulnerability) int { return int(b.GetSeverity() - a.GetSeverity()) })
	if len(plan.Closes) > 0 {
		plan.Summary = text.Count(len(plan.Closes), "vulnerability is", "vulnerabilities are") + " closed. " + plan.Summary
	}
	plan.Steps = append(plan.Steps, s.scanAgain(len(upgrades) > 0, slices.Collect(maps.Values(images))))
	plan.Topics = append(plan.Topics, nodekeepv1.Topic_TOPIC_SECURITY)
	return plan, nil
}

// digestOf returns the digest with which the registry knows the image of a target.
func (s *service) digestOf(ctx context.Context, target *target) string {
	image, err := s.Docker.Image(ctx, target.containers[0].ImageID)
	if err != nil {
		return ""
	}
	for _, name := range image.Digests {
		if _, digest, ok := strings.Cut(name, "@"); ok {
			return digest
		}
	}
	return ""
}

// scanAgain shows that the vulnerabilities are gone. The patch stays if that fails.
func (s *service) scanAgain(node bool, images []*imageChange) change.Step {
	return change.Step{Title: "Scan again", Do: func(ctx context.Context, run *change.Run) error {
		targets, err := s.scanTargets(ctx)
		if err != nil {
			return err
		}
		for _, target := range targets {
			changed := node && target.id == nodeTarget || slices.ContainsFunc(images, func(c *imageChange) bool { return c.to == target.id })
			if !changed {
				continue
			}
			if err := s.scanTarget(ctx, target.id, target.containers); err != nil {
				run.Warn(err.Error())
			}
			if target.id == nodeTarget {
				if err := s.saveUpgrades(ctx); err != nil {
					run.Warn(err.Error())
				}
			} else if err := s.findImage(ctx, target, false, run); err != nil {
				run.Warn(err.Error())
			}
		}
		return nil
	}}
}

// planImages plans other images for an app.
func (s *service) planImages(ctx context.Context, user store.User, name string, changes []imageChange) (*change.Plan, error) {
	plan, err := s.planAppVersion(ctx, user, "Patch", name, 0, func(app *apps.App) error {
		app.Images = maps.Clone(app.Images)
		if app.Images == nil {
			app.Images = map[string]platform.Pin{}
		}
		for _, item := range changes {
			if item.to != item.from {
				compose, found, err := apps.ReplaceImage(app.Compose, item.from, item.to)
				if err != nil {
					return err
				}
				if !found {
					return fault.Newf("The compose.yaml of %s makes the name %s of variables. Change it there.", app.Title, item.from)
				}
				app.Compose = compose
			}
			app.Images[item.to] = item.pin
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	for _, item := range changes {
		plan.Differences = append(plan.Differences, item.difference())
		if !platform.Follows(item.from, item.to) {
			plan.Warnings = append(plan.Warnings, tagOf(item.to)+" has a new first number. Read its release notes before, because it may not understand the data of "+tagOf(item.from)+".")
		}
	}
	return plan, nil
}

func (c imageChange) difference() *nodekeepv1.Difference {
	name, _, _ := strings.Cut(c.from, "@")
	name = strings.TrimSuffix(name, ":"+tagOf(c.from))
	item := &nodekeepv1.Difference{Label: name, Before: tagOf(c.from), After: tagOf(c.to)}
	switch {
	case len(c.pin.Packages) > 0:
		item.After += ", with the newest " + strings.Join(c.pin.Packages, ", ")
	case c.from == c.to:
		item.After += ", built again"
	}
	return item
}

// planRelease plans another image for a service of the platform.
func (s *service) planRelease(ctx context.Context, user store.User, service platform.Service, after platform.Release) (*change.Plan, error) {
	before, version, err := s.Platform.Release(ctx, service)
	if err != nil {
		return nil, err
	}
	if !platform.Follows(service.Image, after.Image) {
		return nil, fault.Newf("%s does not work with this version of %s.", "Nodekeep", service.Title)
	}
	deploy := func(release platform.Release) func(context.Context, *change.Run) error {
		return func(ctx context.Context, run *change.Run) error {
			if err := s.Platform.SaveRelease(ctx, user.Actor(), service.Name, release); err != nil {
				return err
			}
			return s.Platform.Deploy(ctx, service.Name, run.Log)
		}
	}
	return &change.Plan{
		Title: "Patch " + service.Title, Locks: []string{workloadLock(service.Name)}, Topics: []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_WORKLOADS},
		Differences: []*nodekeepv1.Difference{imageChange{from: before.Image, to: after.Image, pin: after.Pin}.difference()},
		Downtime:    service.Title + " is not reachable for a few seconds.",
		Steps: guarded([]change.Step{
			{Title: "Get the image of " + service.Title, Do: func(ctx context.Context, run *change.Run) error {
				return s.Platform.FetchImage(ctx, after.Image, after.Pin, run.Log)
			}},
			{Title: "Start " + service.Title + ", and test it", Do: deploy(after), Undo: deploy(before), Disconnects: service.Front},
		}, func(ctx context.Context) error {
			if _, now, err := s.Platform.Release(ctx, service); err != nil {
				return err
			} else if now != version {
				return fault.Newf("%s has changed in the meantime. Make the change again.", service.Title)
			}
			return nil
		}),
		Undo:    &nodekeepv1.Change{Change: &nodekeepv1.Change_RestoreRelease{RestoreRelease: &nodekeepv1.RestoreRelease{Service: service.Name, Version: int32(version)}}}, //nolint:gosec // It counts up from one.
		Summary: service.Title + " works.",
	}, nil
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
	kept := strings.ToLower(rand.Text())
	dir := filepath.Join(s.copies(), kept)
	plan := &change.Plan{
		Title: "Patch the node", Locks: []string{packagesLock}, OnFailure: "Nodekeep brings the packages from before back.",
		Undo:    &nodekeepv1.Change{Change: &nodekeepv1.Change_RestorePackages{RestorePackages: &nodekeepv1.RestorePackages{KeptId: kept}}},
		Summary: "The node has the new packages.",
	}
	engine := false
	for _, upgrade := range needed {
		before := upgrade.From
		if before == "" {
			before = "not installed"
		}
		plan.Differences = append(plan.Differences, &nodekeepv1.Difference{Label: upgrade.Package, Before: before, After: upgrade.To})
		engine = engine || upgrade.Source == "docker-ce" || upgrade.Source == "containerd.io"
		if strings.HasPrefix(upgrade.Package, "linux-image-") && len(plan.Warnings) == 0 {
			plan.Warnings = append(plan.Warnings, "The new kernel runs only after the next restart of the node.")
		}
	}
	if engine {
		plan.Downtime = "All apps and this page are not reachable for up to a minute, because Docker restarts."
	}
	plan.Steps = []change.Step{
		{Title: "Keep the packages of today", Do: func(ctx context.Context, run *change.Run) error {
			now, err := s.Packages.Needed(ctx, names)
			if err != nil {
				return err
			}
			if !slices.Equal(now, needed) {
				return fault.New("There are other versions in the meantime. Make the change again.")
			}
			return s.Packages.Keep(ctx, dir, needed, run.Log)
		}},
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

func (s *service) planRestorePackages(_ context.Context, _ store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	id := c.GetRestorePackages().GetKeptId()
	if !validKeptID.MatchString(id) {
		return nil, debian.ErrNothingKept
	}
	dir := filepath.Join(s.copies(), id)
	files, added, err := debian.Kept(dir)
	if err != nil {
		return nil, err
	}
	plan := &change.Plan{
		Title: "Bring back older packages", Locks: []string{packagesLock}, Topics: []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_SECURITY},
		Warnings:  []string{"The vulnerabilities of the older versions are back too."},
		OnFailure: "The newer packages stay.", Summary: "The node has the packages from before.",
	}
	for _, file := range files {
		// Such as openssl_3.5.1-1_arm64.deb.
		if parts := strings.Split(filepath.Base(file), "_"); len(parts) == 3 {
			plan.Differences = append(plan.Differences, &nodekeepv1.Difference{Label: parts[0], Before: "newer", After: strings.ReplaceAll(parts[1], "%3a", ":")})
		}
	}
	for _, name := range added {
		plan.Differences = append(plan.Differences, &nodekeepv1.Difference{Label: name, Before: "installed", After: "removed"})
	}
	plan.Steps = []change.Step{
		{Title: "Install the older packages", Do: func(ctx context.Context, run *change.Run) error { return s.Packages.Restore(ctx, dir, run.Log) }},
		s.restartServicesStep(), s.scanAgain(true, nil),
	}
	return plan, nil
}

func (s *service) planAccept(ctx context.Context, user store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	request := c.GetAcceptVulnerability()
	reason, until := strings.TrimSpace(request.GetReason()), request.GetUntilTime().AsTime()
	switch {
	case reason == "":
		return nil, fault.New("Say why, so that you still know it when the time is over.")
	case len(reason) > 500:
		return nil, fault.New("The reason is too long.")
	case !until.After(time.Now()) || until.After(time.Now().Add(maxAcceptance)):
		return nil, fault.New("Choose a day within the next year.")
	case len(request.GetTargets()) == 0:
		return nil, fault.New("Choose where to accept it.")
	}
	view, err := s.security(ctx)
	if err != nil {
		return nil, err
	}
	var risks []acceptedRisk
	var places []string
	var undos []*nodekeepv1.Change
	for _, id := range request.GetTargets() {
		target := view.target(id)
		severity := scan.Severity(-1)
		if target != nil {
			for _, finding := range target.report.Findings {
				if finding.ID == request.GetId() {
					severity = max(severity, finding.Severity)
				}
			}
		}
		if severity < 0 {
			return nil, fault.Newf("%s does not have %s any more.", id, request.GetId())
		}
		risks = append(risks, acceptedRisk{ID: request.GetId(), Target: id, Reason: reason, Actor: user.Actor(), Until: until, Severity: severity})
		places = append(places, target.title)
		undos = append(undos, &nodekeepv1.Change{Change: &nodekeepv1.Change_EndAcceptance{EndAcceptance: &nodekeepv1.AcceptedVulnerability{Id: request.GetId(), Target: id}}})
	}
	return &change.Plan{
		Title: "Accept " + request.GetId(), Subject: request.GetId(), Locks: []string{"accepted"}, Topics: []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_SECURITY},
		Differences: []*nodekeepv1.Difference{
			{Label: "Where", After: strings.Join(places, ", ")}, {Label: "Reason", After: reason}, {Label: "Until", After: until.Format("2 January 2006")},
		},
		Warnings: []string{"Nothing is repaired. It only leaves the list until then, or until it turns out to be worse."},
		Steps: []change.Step{{Title: "Accept " + request.GetId(), Do: func(ctx context.Context, _ *change.Run) error {
			for _, risk := range risks {
				risk.At = time.Now().UTC()
				if err := store.Save(ctx, s.Store, user.Actor(), kindAccepted, acceptedName(risk.ID, risk.Target), risk); err != nil {
					return err
				}
			}
			return nil
		}}},
		Undo:    &nodekeepv1.Change{Change: &nodekeepv1.Change_Several{Several: &nodekeepv1.Several{Changes: undos}}},
		Summary: fmt.Sprintf("%s is accepted until %s.", request.GetId(), until.Format("2 January 2006")),
	}, nil
}

func (s *service) planEndAcceptance(ctx context.Context, user store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	request := c.GetEndAcceptance()
	name := acceptedName(request.GetId(), request.GetTarget())
	risk, _, err := store.Load[acceptedRisk](ctx, s.Store, kindAccepted, name)
	if errors.Is(err, store.ErrNotFound) {
		return nil, fault.New("This risk is not accepted any more.")
	}
	if err != nil {
		return nil, err
	}
	return &change.Plan{
		Title: "Stop accepting " + risk.ID, Subject: risk.ID, Locks: []string{"accepted"}, Topics: []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_SECURITY},
		Differences: []*nodekeepv1.Difference{{Label: "Where", After: risk.Target}},
		Steps: []change.Step{{Title: "Put " + risk.ID + " back into the list", Do: func(ctx context.Context, _ *change.Run) error {
			return store.Remove(ctx, s.Store, user.Actor(), kindAccepted, name)
		}}},
		Undo: &nodekeepv1.Change{Change: &nodekeepv1.Change_AcceptVulnerability{AcceptVulnerability: &nodekeepv1.AcceptVulnerability{
			Id: risk.ID, Targets: []string{risk.Target}, Reason: risk.Reason, UntilTime: timestamppb.New(risk.Until),
		}}},
		Summary: risk.ID + " is in the list again.",
	}, nil
}
