package agent

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/change"
	"github.com/mbrosenberg/nodekeep/internal/agent/debian"
	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/platform"
	"github.com/mbrosenberg/nodekeep/internal/agent/registry"
	"github.com/mbrosenberg/nodekeep/internal/agent/scan"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/internal/text"
)

// scanLock keeps two runs from looking for the same.
const scanLock = "scan"

func (s *service) planScan(ctx context.Context, _ store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	request := c.GetScan()
	targets, err := s.scanTargets(ctx)
	if err != nil {
		return nil, err
	}
	for _, id := range request.GetTargets() {
		if !slices.ContainsFunc(targets, func(t *target) bool { return t.id == id }) {
			return nil, fault.Newf("%s does not run here.", id)
		}
	}
	plan := &change.Plan{Title: "Scan everything", ReadOnly: true, Locks: []string{scanLock}, Topics: []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_SECURITY}}
	plan.Steps = []change.Step{{Title: "Get the list of vulnerabilities", Do: func(ctx context.Context, run *change.Run) error {
		return s.Scanner.Prepare(ctx, run.Log)
	}}}
	all := len(request.GetTargets()) == 0
	switch {
	case request.GetVersionsOnly():
		plan.Title = "Look for new versions"
	case !all:
		plan.Title = "Scan " + request.GetTargets()[0]
		if n := len(request.GetTargets()); n > 1 {
			plan.Title = "Scan " + text.Count(n, "target", "targets")
		}
	}
	if !request.GetVersionsOnly() {
		for _, target := range targets {
			if all || slices.Contains(request.GetTargets(), target.id) {
				plan.Steps = append(plan.Steps, s.scanStep(target))
			}
		}
	}
	if all {
		plan.Steps = append(plan.Steps,
			change.Step{Title: "Look for new packages", Do: s.findUpgrades},
			change.Step{Title: "Look for new images", Do: func(ctx context.Context, run *change.Run) error {
				for _, target := range targets {
					if target.id == nodeTarget || len(target.workloads) == 0 || s.isServer(target) {
						continue
					}
					if err := s.findImage(ctx, target, !request.GetVersionsOnly(), run); err != nil {
						if ctx.Err() != nil {
							return err
						}
						run.Warn(target.id + ": " + err.Error())
					}
				}
				return nil
			}},
		)
	}
	plan.Steps = append(plan.Steps, change.Step{Title: "Look for known attacks", Do: func(ctx context.Context, run *change.Run) error {
		if err := s.findThreats(ctx); err != nil {
			run.Warn(err.Error())
		}
		if all && !request.GetVersionsOnly() {
			if err := s.Store.SaveFact(ctx, factScan, "all", time.Now().UTC()); err != nil {
				return err
			}
		}
		return s.summarizeScan(ctx, run)
	}})
	return plan, nil
}

// isServer reports whether an image is that of the web interface, which comes with Nodekeep.
func (s *service) isServer(t *target) bool {
	return slices.ContainsFunc(t.workloads, func(w workload) bool { return w.name == platform.Nodekeep })
}

func (s *service) scanStep(target *target) change.Step {
	return change.Step{Title: "Scan " + target.id, Do: func(ctx context.Context, run *change.Run) error {
		err := s.scanTarget(ctx, target.id, target.containers)
		if ctx.Err() != nil {
			return err
		}
		if err != nil { // The others are worth it.
			run.Warn(err.Error())
		}
		return nil
	}}
}

// scanTarget scans the node, or each image that has a name.
func (s *service) scanTarget(ctx context.Context, id string, containers []docker.Container) error {
	before, err := store.Fact[scan.Report](ctx, s.Store, factReport, id)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	var report scan.Report
	if id == nodeTarget {
		var kernel string
		if kernel, err = s.Host.Kernel(); err == nil {
			report, err = s.Scanner.Node(ctx, kernel)
		}
	} else if len(containers) == 0 {
		return nil
	} else {
		report, err = s.Scanner.Image(ctx, containers[0].ImageID)
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		before.Problem = err.Error()
		return errors.Join(err, s.Store.SaveFact(ctx, factReport, id, before))
	}
	return s.Store.SaveFact(ctx, factReport, id, report.Merge(before))
}

func (s *service) findUpgrades(ctx context.Context, run *change.Run) error {
	if err := s.Packages.Refresh(ctx, run.Log); err != nil {
		if ctx.Err() != nil {
			return err
		}
		run.Warn(err.Error())
	}
	return s.saveUpgrades(ctx)
}

// saveUpgrades stores what apt would install, and what still uses older packages.
func (s *service) saveUpgrades(ctx context.Context) error {
	upgrades, err := s.Packages.Upgrades(ctx)
	if err != nil {
		return err
	}
	if upgrades == nil {
		upgrades = []debian.Upgrade{}
	}
	pending, err := s.Packages.Pending(ctx)
	return errors.Join(err, s.Store.SaveFact(ctx, factUpgrades, nodeTarget, upgrades), s.Store.SaveFact(ctx, factPending, nodeTarget, pending))
}

// findImage looks for an image that can replace that of a target, and scans it in its
// registry. again tells that the list of vulnerabilities may have changed.
func (s *service) findImage(ctx context.Context, target *target, again bool, run *change.Run) error {
	newer, err := s.newerImage(ctx, target)
	if err != nil {
		return err
	}
	if newer.Image == "" {
		return s.Store.RemoveFact(ctx, factNewer, target.id)
	}
	before, err := store.Fact[newerImage](ctx, s.Store, factNewer, target.id)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	if before.Digest == newer.Digest && before.Remaining != nil && !again {
		return nil
	}
	run.Log("Scan " + newer.Image)
	report, err := s.Scanner.Remote(ctx, platform.Pin{Digest: newer.Digest}.Reference(newer.Image))
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		run.Warn("Nodekeep cannot say what " + newer.Image + " closes: " + err.Error())
	} else {
		newer.Remaining = []string{}
		for _, finding := range report.Findings {
			newer.Remaining = append(newer.Remaining, finding.ID)
		}
	}
	return s.Store.SaveFact(ctx, factNewer, target.id, newer)
}

// newerImage returns the image that can replace that of a target, or none.
func (s *service) newerImage(ctx context.Context, target *target) (newerImage, error) {
	reference, err := registry.Parse(target.id)
	if err != nil {
		return newerImage{}, err
	}
	if reference.Tag == "" { // Somebody wants exactly this one.
		return newerImage{}, nil
	}
	image, err := s.Docker.Image(ctx, target.containers[0].ImageID)
	if err != nil {
		return newerImage{}, err
	}
	digests := image.Digests
	if pin := s.pinOf(ctx, target); pin.Digest != "" {
		digests = append(digests, "@"+pin.Digest)
	}
	if len(digests) == 0 { // It was built here.
		return newerImage{}, nil
	}
	tags, err := s.Apps.Registry.Tags(ctx, reference)
	if err != nil {
		return newerImage{}, err
	}
	after := registry.After(reference.Tag, tags)
	next := after.Same
	if next == "" && !target.platform() && !hasDatabase(target.id) {
		next = after.Major
	}
	if next != "" {
		newer, err := registry.Parse(reference.With(next))
		if err != nil {
			return newerImage{}, err
		}
		digest, err := s.Apps.Registry.Digest(ctx, newer)
		return newerImage{Image: reference.With(next), Digest: digest}, err
	}
	if reference.Digest != "" {
		return newerImage{}, nil
	}
	digest, err := s.Apps.Registry.Digest(ctx, reference)
	if err != nil || slices.ContainsFunc(digests, func(known string) bool { return known[len(known)-len(digest):] == digest }) {
		return newerImage{}, err
	}
	return newerImage{Image: target.id, Digest: digest}, nil
}

func (s *service) findThreats(ctx context.Context) error {
	reports, err := store.Facts[scan.Report](ctx, s.Store, factReport)
	if err != nil {
		return err
	}
	ids := map[string]bool{}
	for _, report := range reports {
		for _, finding := range report.Findings {
			ids[finding.ID] = true
		}
	}
	threats, err := s.Scanner.Threats(ctx, ids)
	if len(threats) == 0 {
		return err
	}
	return errors.Join(err, s.Store.SaveFact(ctx, factThreats, "all", threats))
}

// summarizeScan says in a sentence what is known now, and forgets what does not run any
// more.
func (s *service) summarizeScan(ctx context.Context, run *change.Run) error {
	view, err := s.security(ctx)
	if err != nil {
		return err
	}
	for _, kind := range []string{factReport, factNewer} {
		names, err := store.Facts[any](ctx, s.Store, kind)
		if err != nil {
			return err
		}
		for name := range names {
			if view.target(name) == nil {
				if err := s.Store.RemoveFact(ctx, kind, name); err != nil {
					return err
				}
			}
		}
	}
	open, closed := 0, 0
	for _, target := range view.targets {
		for _, finding := range target.report.Findings {
			if view.acceptance(target.id, finding) == nil {
				open++
				if view.patchOf(target, finding) != nil {
					closed++
				}
			}
		}
	}
	summary := text.Count(open, "vulnerability", "vulnerabilities") + ", and patches close " + text.Count(closed, "of them.", "of them.")
	if open == 0 {
		summary = "No vulnerabilities."
	}
	run.SetSummary(summary)
	return nil
}
