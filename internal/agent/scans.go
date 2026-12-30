package agent

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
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
	all := len(request.GetTargets()) == 0
	if all {
		chosen = targets
	}
	plan := &change.Plan{Title: "Scan everything", ReadOnly: true, Locks: []string{scanLock}, Topics: []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_SECURITY}}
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
		plan.Steps = append(plan.Steps, change.Step{Title: "Get the list of vulnerabilities", Do: func(ctx context.Context, run *change.Run) error {
			return s.Scanner.Prepare(ctx, run.Log)
		}})
		for _, target := range chosen {
			plan.Steps = append(plan.Steps, s.scanStep(target))
		}
	}
	var unknown []string // what Nodekeep could not ask about
	step := func(title string, targets []*target, find func(context.Context, *target, *change.Run) error) {
		if len(targets) == 0 {
			return
		}
		plan.Steps = append(plan.Steps, change.Step{Title: title, Do: func(ctx context.Context, run *change.Run) error {
			for _, target := range targets {
				if err := find(ctx, target, run); err != nil {
					if ctx.Err() != nil {
						return err
					}
					run.Warn(target.title + ": " + err.Error())
					unknown = append(unknown, target.title)
				}
			}
			return nil
		}})
	}
	var node, images []*target
	for _, target := range chosen {
		if target.kind == nodekeepv1.TargetKind_TARGET_KIND_NODE {
			node = append(node, target)
		} else if target.canUpdate() {
			images = append(images, target)
		}
	}
	step("Look for new packages", node, func(ctx context.Context, _ *target, run *change.Run) error {
		return s.findUpgrades(ctx, run.Log)
	})
	// They come before the images, whose release notes matter less if GitHub answers only a few
	// requests.
	if sources := appsOf(images); len(sources) > 0 {
		plan.Topics = append(plan.Topics, nodekeepv1.Topic_TOPIC_WORKLOADS)
		plan.Steps = append(plan.Steps, change.Step{Title: "Look for new Compose files", Do: func(ctx context.Context, run *change.Run) error {
			for _, name := range sources {
				if err := s.findUpstream(ctx, name, run); ctx.Err() != nil {
					return ctx.Err()
				} else if err != nil {
					run.Warn(titleOf(name) + ": " + err.Error())
				}
			}
			return nil
		}})
	}
	step("Look for new images", images, func(ctx context.Context, target *target, run *change.Run) error {
		return s.findImage(ctx, target, !request.GetVersionsOnly(), run)
	})
	if request.GetVersionsOnly() {
		plan.Steps = append(plan.Steps, change.Step{Title: "Compare them with what runs", Do: func(ctx context.Context, run *change.Run) error {
			return s.summarizeVersions(ctx, chosen, unknown, run)
		}})
		return plan, nil
	}
	plan.Steps = append(plan.Steps, change.Step{Title: "Look for known attacks", Do: func(ctx context.Context, run *change.Run) error {
		if err := s.findThreats(ctx); err != nil {
			run.Warn(err.Error())
		}
		if all {
			if err := s.endScan(ctx); err != nil {
				return err
			}
		}
		return s.summarizeScan(ctx, run)
	}})
	return plan, nil
}

// endScan stores that everything was scanned, and forgets images that are gone for long.
func (s *service) endScan(ctx context.Context) error {
	now := time.Now().UTC()
	for _, kind := range []string{factReport, factDetails, factNewer, factNews, factAnnounced, factSeen, factSigners, factUpstream} {
		if err := s.Store.ForgetFacts(ctx, kind, now.Add(-copyLifetime)); err != nil {
			return err
		}
	}
	return s.Store.SaveFact(ctx, factScan, "all", now)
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

// findUpgrades downloads the lists of the packages, and stores what is newer.
func (s *service) findUpgrades(ctx context.Context, log func(string)) error {
	return errors.Join(s.Packages.Refresh(ctx, log), s.saveUpgrades(ctx))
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

// compareImage returns the image that can replace that of a target, and the one that was known
// before. It forgets one that is gone.
func (s *service) compareImage(ctx context.Context, target *target) (newer, before newerImage, err error) {
	newer, err = s.newerImage(ctx, target)
	if err != nil {
		return newer, before, err
	}
	if newer.Doubt, err = s.doubt(ctx, target, newer); err != nil {
		return newer, before, err
	}
	if newer.Image == "" {
		return newer, before, s.Store.RemoveFact(ctx, factNewer, target.version())
	}
	before, err = store.OptionalFact[newerImage](ctx, s.Store, factNewer, target.version())
	return newer, before, err
}

// findImage looks for an image that can replace that of a target, and scans it in its
// registry. again tells that the list of vulnerabilities is new.
func (s *service) findImage(ctx context.Context, target *target, again bool, run *change.Run) error {
	newer, before, err := s.compareImage(ctx, target)
	if err != nil || newer.Image == "" {
		return err
	}
	if newer.Doubt != "" {
		run.Warn(newer.Image + ": " + newer.Doubt)
	}
	for _, w := range target.workloads {
		// No job installs what is in doubt.
		if w.service == nil && newer.Doubt == "" {
			if err := s.announce(ctx, w.name, newer); err != nil {
				return err
			}
		}
	}
	if before.Digest == newer.Digest {
		newer.Notes = before.Notes
		if before.Findings != nil && !again {
			newer.Findings = before.Findings
			return s.Store.SaveFact(ctx, factNewer, target.version(), newer)
		}
	}
	if newer.Notes == "" {
		notes, err := s.Apps.Notes(ctx, newer.Image)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil { // The version matters more. The next scan for vulnerabilities asks again.
			run.Log("Nodekeep cannot find out what is new in " + newer.Image + ": " + err.Error())
		}
		newer.Notes = notes
	}
	run.Log("Scan " + newer.Image)
	var report scan.Report
	if !again {
		err = s.Scanner.Prepare(ctx, run.Log)
	}
	if err == nil {
		report, err = s.Scanner.Remote(ctx, platform.Pin{Digest: newer.Digest}.Reference(newer.Image))
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		run.Warn("Nodekeep cannot say what " + newer.Image + " closes: " + err.Error())
	} else {
		// Nil would say that it was not scanned.
		newer.Findings = append([]scan.Finding{}, report.Findings...)
	}
	return s.Store.SaveFact(ctx, factNewer, target.version(), newer)
}

// signers returns who has signed one of the images with some digests. What is known once stays,
// because somebody who breaks into a registry can remove signatures there.
func (s *service) signers(ctx context.Context, target *target, again bool) ([]string, error) {
	known, err := store.Fact[[]string](ctx, s.Store, factSigners, target.fact())
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	if len(known) == 0 && (again || err != nil) {
		reference, digests, err := s.digestsOf(ctx, target)
		if err != nil {
			return nil, err
		}
		for _, digest := range digests {
			found, err := s.Signed.Signers(ctx, reference, digest)
			if err != nil {
				return nil, err
			}
			known = append(known, found...)
		}
		slices.Sort(known)
		known = slices.Compact(known)
	}
	return known, s.Store.SaveFact(ctx, factSigners, target.fact(), known)
}

// doubt says why a newer image may be from somebody else than the one that runs: nobody who has
// signed that one has signed the newer one too. It says nothing if nobody has signed the one
// that runs, or if there is no newer one.
func (s *service) doubt(ctx context.Context, target *target, newer newerImage) (string, error) {
	known, err := s.signers(ctx, target, newer.Image != "")
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if err != nil || len(known) == 0 || newer.Image == "" {
		return "", nil //nolint:nilerr // Most images have no signature, so a newer one matters more than this.
	}
	signed, err := s.Signed.Signers(ctx, readImage(newer.Image), newer.Digest)
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	who := strings.Join(known, " and ")
	switch {
	case err != nil:
		return who + " has signed the version that runs. Nodekeep cannot find out now who has signed this one.", nil
	case slices.ContainsFunc(signed, func(signer string) bool { return slices.Contains(known, signer) }):
		return "", nil
	case len(signed) > 0:
		return who + " has signed the version that runs, but " + strings.Join(signed, " and ") + " this one.", nil
	default:
		return who + " has signed the version that runs, but nobody this one.", nil
	}
}

// digestsOf returns the name of the image of a target, and the digests with which its registry
// knows it. There are none if it was built here.
func (s *service) digestsOf(ctx context.Context, target *target) (registry.Reference, []string, error) {
	reference, err := registry.Parse(target.image)
	if err != nil {
		return reference, nil, err
	}
	image, err := s.Docker.Image(ctx, target.imageID)
	if err != nil {
		return reference, nil, err
	}
	digests := image.Digests
	if pin := s.pinOf(ctx, target); pin.Digest != "" {
		digests = append(digests, pin.Digest)
	}
	slices.Sort(digests)
	return reference, slices.Compact(digests), nil
}

// appsOf returns the names of the apps that use some images.
func appsOf(images []*target) []string {
	var names []string
	for _, image := range images {
		for _, w := range image.workloads {
			if w.service == nil {
				names = append(names, w.name)
			}
		}
	}
	slices.Sort(names)
	return slices.Compact(names)
}

// announce lets the jobs start that wait for a new version of an app. They do not start again
// for the same one, for example after somebody has gone back to an older version.
func (s *service) announce(ctx context.Context, app string, newer newerImage) error {
	name := app + " " + readImage(newer.Image).Name()
	known, err := store.OptionalFact[string](ctx, s.Store, factAnnounced, name)
	if err != nil {
		return err
	}
	if known != newer.Digest {
		if err := s.Store.SaveFact(ctx, factNews, app, time.Now()); err != nil {
			return err
		}
	}
	return s.Store.SaveFact(ctx, factAnnounced, name, newer.Digest)
}

// lookForVersions looks for new packages and images without a run, and reports whether there
// is an image that nobody knows yet, or that looks different now.
func (s *service) lookForVersions(ctx context.Context) (bool, error) {
	targets, err := s.scanTargets(ctx)
	if err != nil {
		return false, err
	}
	problems := []error{s.findUpgrades(ctx, func(string) {})}
	found := false
	for _, target := range targets {
		if !target.canUpdate() {
			continue
		}
		newer, before, err := s.compareImage(ctx, target)
		if err != nil {
			problems = append(problems, fmt.Errorf("%s: %w", target.image, err))
			continue
		}
		found = found || newer.Image != before.Image || newer.Digest != before.Digest || newer.Doubt != before.Doubt
	}
	s.Events.Publish(nodekeepv1.Topic_TOPIC_SECURITY)
	return found, errors.Join(problems...)
}

// newerImage returns the image that can replace that of a target, or none.
func (s *service) newerImage(ctx context.Context, target *target) (newerImage, error) {
	reference, digests, err := s.digestsOf(ctx, target)
	if err != nil {
		return newerImage{}, err
	}
	// Somebody wants exactly this one, or has built it here.
	if reference.Tag == "" || len(digests) == 0 {
		return newerImage{}, nil
	}
	var tags []string
	if registry.IsVersion(reference.Tag) {
		if tags, err = s.Apps.Registry.Tags(ctx, reference); err != nil {
			return newerImage{}, err
		}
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

// findThreats stores what is known about attacks on everything that was found. That is more
// than what runs here now: an older image can come back, and a newer one can replace it.
func (s *service) findThreats(ctx context.Context) error {
	reports, err := store.Facts[scan.Report](ctx, s.Store, factReport)
	if err != nil {
		return err
	}
	images, err := store.Facts[newerImage](ctx, s.Store, factNewer)
	if err != nil {
		return err
	}
	ids := map[string]bool{}
	add := func(findings []scan.Finding) {
		for _, finding := range findings {
			ids[finding.ID] = true
		}
	}
	for _, report := range reports {
		add(report.Findings)
	}
	for _, image := range images {
		add(image.Findings)
	}
	threats, err := s.Scanner.Threats(ctx, ids)
	if len(threats) == 0 {
		return err
	}
	return errors.Join(err, s.Store.SaveFact(ctx, factThreats, "all", threats))
}

// summarizeVersions says which newer versions there are for some targets. Nodekeep could not
// ask about the unknown ones.
func (s *service) summarizeVersions(ctx context.Context, targets []*target, unknown []string, run *change.Run) error {
	view, err := s.security(ctx)
	if err != nil {
		return err
	}
	var found []string
	for _, wanted := range targets {
		target := view.target(wanted.id)
		switch {
		case target == nil: // It is gone since.
		case target.kind == nodekeepv1.TargetKind_TARGET_KIND_NODE:
			packages := 0
			for _, patch := range view.patches {
				if patch.target == target {
					packages++
				}
			}
			if packages > 0 {
				found = append(found, text.Count(packages, "patch", "patches")+" for the node")
			}
		case target.update != nil:
			found = append(found, target.title+" "+cmp.Or(target.update.to, "built again"))
		}
	}
	var sentences []string
	if len(found) > 0 {
		sentences = append(sentences, "There is something newer: "+strings.Join(found, ", ")+".")
	}
	if len(unknown) > 0 {
		sentences = append(sentences, "Nodekeep could not check "+strings.Join(unknown, ", ")+". The log says why.")
	}
	run.SetSummary(cmp.Or(strings.Join(sentences, " "), "There is nothing newer."))
	return nil
}

// summarizeScan says in a sentence what is known now.
func (s *service) summarizeScan(ctx context.Context, run *change.Run) error {
	view, err := s.security(ctx)
	if err != nil {
		return err
	}
	totals := view.totals()
	summary := text.Count(int(totals.GetVulnerabilities()), "vulnerability", "vulnerabilities") + ", and patches close " + text.Count(int(totals.GetFixable()), "of them.", "of them.")
	if totals.GetVulnerabilities() == 0 {
		summary = "No vulnerabilities."
	}
	run.SetSummary(summary)
	return s.saveDay(ctx, view)
}
