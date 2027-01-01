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
	"github.com/mbrosenberg/nodekeep/internal/agent/debian"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/platform"
	"github.com/mbrosenberg/nodekeep/internal/agent/registry"
	"github.com/mbrosenberg/nodekeep/internal/agent/scan"
	"github.com/mbrosenberg/nodekeep/internal/agent/signature"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/internal/text"
)

const (
	// scanLock keeps two runs from looking for the same.
	scanLock = "scan"
	// signedPeriod is how long Nodekeep does not ask again who has signed an image, unless
	// somebody wants to know it now.
	signedPeriod = 6 * time.Hour
)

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
		for _, target := range chosen {
			if target.kind == nodekeepv1.TargetKind_TARGET_KIND_NODE {
				plan.About = append(plan.About, change.Subject(aboutNode, ""))
			}
			for _, w := range target.workloads {
				plan.About = append(plan.About, change.Subject(aboutWorkload, w.name))
			}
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
	if all {
		steps, err := s.playbookSteps(ctx)
		if err != nil {
			return nil, err
		}
		plan.Steps = append(plan.Steps, steps...)
		if len(steps) > 0 {
			plan.Topics = append(plan.Topics, nodekeepv1.Topic_TOPIC_AUTOMATION)
		}
	}
	release := all && request.GetVersionsOnly()
	if release { // Its versions do not come from a registry.
		plan.Steps = append(plan.Steps, change.Step{Title: "Look for a new Nodekeep", Do: func(ctx context.Context, run *change.Run) error {
			if err := s.findRelease(ctx); ctx.Err() != nil {
				return ctx.Err()
			} else if err != nil {
				run.Warn("Nodekeep: " + err.Error())
				unknown = append(unknown, "Nodekeep itself")
			}
			return nil
		}})
	}
	look := s.Apps.Registry.Look()
	step("Look for new images", images, func(ctx context.Context, target *target, run *change.Run) error {
		return s.findImage(ctx, look, target, !request.GetVersionsOnly(), run)
	})
	if request.GetVersionsOnly() {
		plan.Steps = append(plan.Steps, change.Step{Title: "Compare them with what runs", Do: func(ctx context.Context, run *change.Run) error {
			if err := s.Store.SaveFact(ctx, factLooked, "all", time.Now().UTC()); err != nil {
				return err
			}
			return s.summarizeVersions(ctx, chosen, unknown, release, run)
		}})
		return plan, nil
	}
	plan.Steps = append(plan.Steps, change.Step{Title: "Look for known attacks", Do: func(ctx context.Context, run *change.Run) error {
		if err := s.findThreats(ctx); err != nil {
			run.Warn(err.Error())
		}
		if err := s.Store.SaveFact(ctx, factLooked, "all", time.Now().UTC()); err != nil {
			return err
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
	for _, kind := range []string{factReport, factDetails, factNewer, factNews, factAnnounced, factVersions, factSeen, factSigned, factSigners, factUpstream, factPlaybookNews} {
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
// before. It forgets one that is gone. now asks also for signatures that were not there a short
// time ago. asked is for all images of one look.
func (s *service) compareImage(ctx context.Context, asked *registry.Client, target *target, now bool) (newer, before newerImage, err error) {
	newer, check, err := s.newerImage(ctx, asked, target)
	if err := cmp.Or(err, s.saveCheck(ctx, target.image, check, err)); err != nil {
		return newer, before, err
	}
	newer.Doubt, newer.unchecked = s.doubt(ctx, target, newer, now)
	if ctx.Err() != nil {
		return newer, before, ctx.Err()
	}
	if newer.Image == "" {
		return newer, before, s.Store.RemoveFact(ctx, factNewer, target.version())
	}
	before, err = store.OptionalFact[newerImage](ctx, s.Store, factNewer, target.version())
	return newer, before, err
}

// findImage looks for an image that can replace that of a target, and scans it in its
// registry. again tells that the list of vulnerabilities is new.
func (s *service) findImage(ctx context.Context, asked *registry.Client, target *target, again bool, run *change.Run) error {
	newer, before, err := s.compareImage(ctx, asked, target, true)
	if err != nil {
		return err
	}
	if newer.unchecked != nil {
		run.Warn("Nodekeep cannot find out who has signed " + target.image + ": " + newer.unchecked.Error())
	}
	if newer.Image == "" {
		return nil
	}
	if newer.Doubt != "" {
		run.Warn(newer.Image + ": " + newer.Doubt)
	}
	for _, w := range target.workloads {
		// No job starts for what is in doubt.
		if w.service == nil && newer.Doubt == "" && newer.unchecked == nil {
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

// signed is what Nodekeep knows about the signatures of an image with a digest.
type signed struct {
	// Trusted are the signers who count for the versions after it. What is known once stays,
	// because somebody who breaks into a registry can remove signatures there.
	Trusted []signature.Signer `json:"trusted"`
	// Found are all signers that the registry had at a time. Somebody who breaks into it can add
	// their own signature next to the right one.
	Found []signature.Signer `json:"found"`
	At    time.Time          `json:"at"`
}

// signers returns who has signed the image of a target. Whoever has signed what runs already
// counts from then on. now asks the registry again if nobody has signed it so far.
func (s *service) signers(ctx context.Context, target *target, now bool) ([]signature.Signer, error) {
	reference, digests, err := s.digestsOf(ctx, target)
	if err != nil {
		return nil, err
	}
	var known []signature.Signer
	var problem error
	for _, digest := range digests {
		image, err := store.OptionalFact[signed](ctx, s.Store, factSigned, digest)
		if err != nil {
			return nil, err
		}
		if len(image.Trusted) == 0 {
			if now || time.Since(image.At) > signedPeriod {
				found, err := s.Signed.Signers(ctx, reference, digest)
				if err != nil { // Another digest may be known.
					problem = err
					continue
				}
				image.Found, image.At = found, time.Now()
			}
			image.Trusted = image.Found
		}
		if err := s.Store.SaveFact(ctx, factSigned, digest, image); err != nil {
			return nil, err
		}
		known = append(known, image.Trusted...)
	}
	if len(known) == 0 && problem != nil {
		return nil, problem
	}
	return known, s.Store.SaveFact(ctx, factSigners, target.fact(), namesOfSigners(known))
}

// doubt says why a newer image may be from somebody else than the one that runs: nobody who has
// signed that one has signed the newer one too. It says nothing if nobody has signed the one
// that runs, or if there is no newer one. The error says why Nodekeep does not know who has
// signed the one that runs. An update is possible anyway, because most images have no signature.
func (s *service) doubt(ctx context.Context, target *target, newer newerImage, now bool) (string, error) {
	known, err := s.signers(ctx, target, now)
	if err != nil || len(known) == 0 || newer.Image == "" {
		return "", err
	}
	image, err := store.OptionalFact[signed](ctx, s.Store, factSigned, newer.Digest)
	if err != nil {
		return "", err
	}
	both := func(signers []signature.Signer) []signature.Signer {
		return slices.DeleteFunc(slices.Clone(signers), func(signer signature.Signer) bool {
			return !slices.ContainsFunc(known, func(other signature.Signer) bool { return other.ID == signer.ID })
		})
	}
	// A signature can come some minutes after the image.
	if len(both(image.Trusted)) == 0 && (now || len(image.Found) == 0 || time.Since(image.At) > signedPeriod) {
		found, err := s.Signed.Signers(ctx, readImage(newer.Image), newer.Digest)
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if err != nil && len(both(found)) == 0 {
			return strings.Join(namesOfSigners(known), " and ") + " has signed the version that runs. Nodekeep cannot find out now who has signed this one.", nil
		}
		image.Found, image.At = found, time.Now()
	}
	trusted := both(image.Found)
	for _, signer := range trusted {
		if !slices.Contains(image.Trusted, signer) {
			image.Trusted = append(image.Trusted, signer)
		}
	}
	if err := s.Store.SaveFact(ctx, factSigned, newer.Digest, image); err != nil || len(both(image.Trusted)) > 0 {
		return "", err
	}
	names, others := namesOfSigners(known), namesOfSigners(image.Found)
	who := strings.Join(names, " and ") + " has signed the version that runs, but "
	switch {
	case len(others) == 0:
		return who + "nobody this one.", nil
	case slices.ContainsFunc(others, func(name string) bool { return slices.Contains(names, name) }):
		return who + "this one is from somebody else with the same name.", nil
	default:
		return who + strings.Join(others, " and ") + " this one.", nil
	}
}

// namesOfSigners returns the names of some signers.
func namesOfSigners(signers []signature.Signer) []string {
	names := make([]string, 0, len(signers))
	for _, signer := range signers {
		names = append(names, signer.Name)
	}
	slices.Sort(names)
	return slices.Compact(names)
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

// lookForVersions looks for everything newer without a run. It reports whether there is an image that
// nobody knows yet, or that looks different now, because a run scans that one. The error is for the log.
func (s *service) lookForVersions(ctx context.Context) (found bool, looked jobLook, err error) {
	targets, err := s.scanTargets(ctx)
	if err != nil {
		return false, jobLook{Problem: "Nodekeep could not find out what runs here. The log says why."}, err
	}
	var unknown, news []string
	packages, err := s.newUpgrades(ctx)
	problems := []error{err}
	if err != nil {
		unknown = append(unknown, "the packages of the node")
	}
	if packages > 0 {
		news = append(news, text.Count(packages, "package", "packages")+" for the node")
	}
	answers, look := 0, s.Apps.Registry.Look()
	for _, target := range targets {
		if !target.canUpdate() {
			continue
		}
		newer, before, err := s.compareImage(ctx, look, target, false)
		if err := cmp.Or(err, newer.unchecked); err != nil {
			problems = append(problems, fmt.Errorf("%s: %w", target.image, err))
		}
		if err != nil {
			unknown = append(unknown, target.title)
			continue
		}
		answers++
		found = found || newer.Image != before.Image || newer.Digest != before.Digest || newer.Doubt != before.Doubt
	}
	playbooks, err := s.findNewerPlaybooks(ctx, func(string) {})
	problems, answers = append(problems, err), answers+playbooks.answers
	if err != nil && len(playbooks.unknown) == 0 {
		unknown = append(unknown, "the playbooks")
	}
	for _, name := range playbooks.unknown {
		unknown = append(unknown, "the playbook "+name)
	}
	for _, name := range playbooks.changed {
		news = append(news, "the playbook "+name)
	}
	s.Events.Publish(nodekeepv1.Topic_TOPIC_SECURITY)
	if len(news) > 0 {
		looked.News = "There is something newer: " + text.List(news) + "."
	}
	if len(unknown) > 0 {
		sentence := "Nodekeep could not check " + text.List(unknown) + ". The log says why."
		if answers == 0 && len(news) == 0 { // Most likely, the node has no internet.
			looked.Problem = sentence
		} else {
			looked.News = strings.TrimSpace(looked.News + " " + sentence)
		}
	}
	return found, looked, errors.Join(problems...)
}

// newUpgrades is findUpgrades for a look. It returns how many packages have a newer version that nobody
// knew before.
func (s *service) newUpgrades(ctx context.Context) (int, error) {
	upgrades := func() ([]debian.Upgrade, error) {
		return store.OptionalFact[[]debian.Upgrade](ctx, s.Store, factUpgrades, nodeTarget)
	}
	known, err := upgrades()
	if err != nil {
		return 0, err
	}
	var old error
	err = s.findUpgrades(ctx, func(line string) {
		if strings.Contains(line, "index files failed to download") { // Apt goes on with the old ones.
			old = errors.New(line)
		}
	})
	if err != nil {
		return 0, err
	}
	found, err := upgrades()
	return len(slices.DeleteFunc(found, func(u debian.Upgrade) bool { return slices.Contains(known, u) })), errors.Join(err, old)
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

// summarizeVersions says which newer versions there are for some targets, and with release also for
// Nodekeep. It could not ask about the unknown ones.
func (s *service) summarizeVersions(ctx context.Context, targets []*target, unknown []string, release bool, run *change.Run) error {
	view, err := s.security(ctx)
	if err != nil {
		return err
	}
	var found, unclear []string
	if release {
		newer, err := s.newerRelease(ctx)
		if err != nil {
			return err
		}
		if newer.Version != "" {
			found = append(found, "Nodekeep "+newer.Version)
		}
	}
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
		case target.versions.Unclear != "" && target.versions.Since.IsZero():
			unclear = append(unclear, target.title)
		}
	}
	var sentences []string
	if len(found) > 0 {
		sentences = append(sentences, "There is something newer: "+strings.Join(found, ", ")+".")
	}
	if len(unclear) > 0 {
		sentences = append(sentences, "Nodekeep cannot compare the version of "+strings.Join(unclear, ", ")+".")
	}
	if len(unknown) > 0 {
		sentences = append(sentences, "Nodekeep could not check "+strings.Join(unknown, ", ")+". The log says why.")
	}
	if len(sentences) == 0 {
		run.SetNothingNew("There is nothing newer.")
	} else {
		run.SetSummary(strings.Join(sentences, " "))
	}
	return nil
}

// summarizeScan says in a sentence what is known now.
func (s *service) summarizeScan(ctx context.Context, run *change.Run) error {
	view, err := s.security(ctx)
	if err != nil {
		return err
	}
	totals := view.totals()
	if totals.GetVulnerabilities() == 0 {
		run.SetNothingNew("No vulnerabilities.")
	} else {
		run.SetSummary(text.Count(int(totals.GetVulnerabilities()), "vulnerability", "vulnerabilities") + ", and patches close " + text.Count(int(totals.GetFixable()), "of them.", "of them."))
	}
	return s.saveDay(ctx, view)
}
