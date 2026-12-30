package agent

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/change"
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
	var chosen []*target
	for _, id := range request.GetTargets() {
		found := false
		for _, target := range targets {
			// The name of an image can stand for several.
			if target.id != id && target.name() != id {
				continue
			}
			found = true
			if !slices.Contains(chosen, target) {
				chosen = append(chosen, target)
			}
		}
		if !found {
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
		plan.Title = "Scan " + chosen[0].title
		if n := len(chosen); n > 1 {
			plan.Title = "Scan " + text.Count(n, "target", "targets")
		}
	}
	if !request.GetVersionsOnly() {
		for _, target := range targets {
			if all || slices.Contains(chosen, target) {
				plan.Steps = append(plan.Steps, s.scanStep(target))
			}
		}
	}
	if all {
		plan.Steps = append(plan.Steps,
			change.Step{Title: "Look for new packages", Do: s.findUpgrades},
			change.Step{Title: "Look for new images", Do: func(ctx context.Context, run *change.Run) error {
				for _, target := range targets {
					if len(target.workloads) == 0 || s.isServer(target) {
						continue
					}
					if err := s.findImage(ctx, target, !request.GetVersionsOnly(), run); err != nil {
						if ctx.Err() != nil {
							return err
						}
						run.Warn(target.image + ": " + err.Error())
					}
				}
				return nil
			}},
			change.Step{Title: "Look for a new version of Nodekeep", Do: s.findRelease},
		)
	}
	plan.Steps = append(plan.Steps, change.Step{Title: "Look for known attacks", Do: func(ctx context.Context, run *change.Run) error {
		if !request.GetVersionsOnly() {
			if err := s.findThreats(ctx); err != nil {
				run.Warn(err.Error())
			}
			if all {
				if err := s.endScan(ctx); err != nil {
					return err
				}
			}
		}
		return s.summarizeScan(ctx, run)
	}})
	return plan, nil
}

// endScan stores that everything was scanned, and forgets images that are gone for long.
func (s *service) endScan(ctx context.Context) error {
	now := time.Now().UTC()
	for _, kind := range []string{factReport, factDetails, factNewer, factNews, factSeen} {
		if err := s.Store.ForgetFacts(ctx, kind, now.Add(-copyLifetime)); err != nil {
			return err
		}
	}
	return s.Store.SaveFact(ctx, factScan, "all", now)
}

// isServer reports whether an image is that of the web interface, which comes with Nodekeep.
func (s *service) isServer(t *target) bool {
	return slices.ContainsFunc(t.workloads, func(w workload) bool { return w.name == platform.Nodekeep })
}

func (s *service) scanStep(target *target) change.Step {
	return change.Step{Title: "Scan " + cmp.Or(target.image, target.title), Do: func(ctx context.Context, run *change.Run) error {
		err := s.scanTarget(ctx, target)
		if ctx.Err() != nil {
			return err
		}
		if err != nil { // The others are worth it.
			run.Warn(err.Error())
		}
		return nil
	}}
}

func (s *service) scanTarget(ctx context.Context, target *target) error {
	var report scan.Report
	var err error
	if target.kind == nodekeepv1.TargetKind_TARGET_KIND_NODE {
		var kernel string
		if kernel, err = s.Host.Kernel(); err == nil {
			report, err = s.Scanner.Node(ctx, kernel)
		}
	} else {
		report, err = s.Scanner.Image(ctx, target.imageID)
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		before, loadErr := store.OptionalFact[scan.Report](ctx, s.Store, factReport, target.fact())
		if loadErr != nil {
			return errors.Join(err, loadErr)
		}
		before.Problem = err.Error()
		return errors.Join(err, s.Store.SaveFact(ctx, factReport, target.fact(), before))
	}
	before, err := store.OptionalFact[map[string]time.Time](ctx, s.Store, factSeen, target.name())
	if err != nil {
		return err
	}
	seen := map[string]time.Time{}
	for _, finding := range report.Findings {
		seen[finding.Key()] = report.At
		if at, ok := before[finding.Key()]; ok {
			seen[finding.Key()] = at
		}
	}
	return errors.Join(
		s.Store.SaveFact(ctx, factReport, target.fact(), report),
		s.Store.SaveFact(ctx, factDetails, target.fact(), report.Details),
		s.Store.SaveFact(ctx, factSeen, target.name(), seen),
	)
}

func (s *service) findUpgrades(ctx context.Context, run *change.Run) error {
	if err := s.Packages.Refresh(ctx, run.Log); err != nil {
		if ctx.Err() != nil {
			return err
		}
		run.Warn(err.Error())
	}
	if err := s.saveUpgrades(ctx); err != nil {
		if ctx.Err() != nil {
			return err
		}
		run.Warn(err.Error()) // The images are worth it.
	}
	return nil
}

// saveUpgrades stores what apt would install, and what still uses older packages.
func (s *service) saveUpgrades(ctx context.Context) error {
	upgrades, err := s.Packages.Upgrades(ctx)
	if err == nil {
		err = s.Store.SaveFact(ctx, factUpgrades, nodeTarget, upgrades)
	}
	return errors.Join(err, s.savePending(ctx))
}

// savePending stores what still uses older packages.
func (s *service) savePending(ctx context.Context) error {
	pending, err := s.Packages.Pending(ctx)
	if err != nil {
		return err
	}
	return s.Store.SaveFact(ctx, factPending, nodeTarget, pending)
}

// findImage looks for an image that can replace that of a target, and scans it in its
// registry. again tells that the list of vulnerabilities may have changed.
func (s *service) findImage(ctx context.Context, target *target, again bool, run *change.Run) error {
	newer, err := s.newerImage(ctx, target)
	if err != nil {
		return err
	}
	if newer.Image == "" {
		return s.Store.RemoveFact(ctx, factNewer, target.fact())
	}
	before, err := store.OptionalFact[newerImage](ctx, s.Store, factNewer, target.fact())
	if err != nil {
		return err
	}
	if before.Digest != newer.Digest || before.Image != newer.Image {
		// A job may wait for it.
		for _, w := range target.workloads {
			if w.service == nil {
				if err := s.Store.SaveFact(ctx, factNews, w.name, time.Now()); err != nil {
					return err
				}
			}
		}
	}
	if before.Digest == newer.Digest && before.Remaining != nil && !again {
		return s.Store.SaveFact(ctx, factNewer, target.fact(), before)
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
	return s.Store.SaveFact(ctx, factNewer, target.fact(), newer)
}

// newerImage returns the image that can replace that of a target, or none.
func (s *service) newerImage(ctx context.Context, target *target) (newerImage, error) {
	reference, err := registry.Parse(target.image)
	if err != nil {
		return newerImage{}, err
	}
	if reference.Tag == "" { // Somebody wants exactly this one.
		return newerImage{}, nil
	}
	image, err := s.Docker.Image(ctx, target.imageID)
	if err != nil {
		return newerImage{}, err
	}
	digests := image.Digests
	if pin := s.pinOf(ctx, target); pin.Digest != "" {
		digests = append(digests, pin.Digest)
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
	if next == "" && target.kind == nodekeepv1.TargetKind_TARGET_KIND_APP && !hasDatabase(target.image) {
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
	if err != nil || slices.Contains(digests, digest) {
		return newerImage{}, err
	}
	return newerImage{Image: target.image, Digest: digest}, nil
}

func (s *service) findThreats(ctx context.Context) error {
	view, err := s.scanned(ctx)
	if err != nil {
		return err
	}
	ids := map[string]bool{}
	for _, target := range view.targets {
		for _, finding := range target.report.Findings {
			ids[finding.ID] = true
		}
	}
	threats, err := s.Scanner.Threats(ctx, ids)
	if len(threats) == 0 {
		return err
	}
	return errors.Join(err, s.Store.SaveFact(ctx, factThreats, "all", threats))
}

// summarizeScan says in a sentence what is known now.
func (s *service) summarizeScan(ctx context.Context, run *change.Run) error {
	view, err := s.security(ctx)
	if err != nil {
		return err
	}
	open, closed := 0, 0
	for _, target := range view.targets {
		for _, finding := range target.report.Findings {
			if view.acceptance(target, finding) == nil {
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
