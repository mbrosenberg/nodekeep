package agent

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/change"
	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/messages"
	"github.com/mbrosenberg/nodekeep/internal/agent/platform"
	"github.com/mbrosenberg/nodekeep/internal/agent/scan"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/internal/text"
)

const (
	// factTold is what the user has got messages about already.
	factTold = "told"
	// retryPause is how long Nodekeep waits if nobody takes its messages.
	retryPause = 10 * time.Minute
	// A disk is nearly full from the first part on. After a message, it stays so until less than
	// the second one is used again. The web interface warns from the first one on too, also of the
	// memory and the processor.
	nearlyFull = 0.90
	diskEnough = 0.85
	// maxNamed is how many things of the same kind a message names.
	maxNamed = 10
)

// messageKind is something that messages can be about.
type messageKind struct{ name, title, text string }

const (
	aboutHardware = "hardware"
	aboutJobs     = "jobs"
	aboutPatches  = "patches"
	aboutProblems = "problems"
	aboutDisk     = "disk"
	aboutRelease  = "release"
	aboutSecurity = "security"
	aboutUpdates  = "updates"
)

var messageKinds = []messageKind{
	{aboutHardware, "Hardware", "A disk is about to fail, or wears out. The node stays above 80 °C for 10 minutes, or has no memory left. Its power supply is too weak. A system service has failed."},
	{aboutSecurity, "Security", "Somebody signs in from a new device, or becomes an administrator. A passkey is added. Somebody turns on the terminal of the node, or uses it on another device. An attacker is blocked. A tunnel leads to an address that is meant for home only. A device at home shows another certificate. An app sends too many emails."},
	{aboutDisk, "Storage", "A disk is 90 % full. One that apps need is missing, or is there again."},
	{aboutProblems, "Problems", "An app or a container does not work for some minutes, or works again. Nodekeep cannot repair an app after an interruption. Docker does not answer. The backups are too old. A certificate or the sign-in of the VPN ends soon. Somebody has altered the history."},
	{aboutJobs, "Failed jobs", "A backup, a scan, or a playbook has failed, or could not start."},
	{aboutPatches, "Vulnerabilities", "A new one is critical or high and has a patch. Attacks on one of yours are known, also without a patch."},
	{aboutUpdates, "Updates", "There is a new version of an app. Nodekeep could not look for new versions for a day."},
	{aboutRelease, "New versions of Nodekeep", "You can update it."},
}

// told is what the user knows already.
type told struct {
	// Problems are those that last, by their key.
	Problems map[string]lasting `json:"problems"`
	// Jobs are the last runs that have failed, or why there was none.
	Jobs map[string]string `json:"jobs"`
	// Vulnerabilities are those of the scan at Scan.
	Vulnerabilities []string  `json:"vulnerabilities,omitempty"`
	Scan            time.Time `json:"scan,omitzero"`
	// Attacked are those that have no patch although attacks on them are known.
	Attacked []string `json:"attacked,omitempty"`
	Release  string   `json:"release,omitempty"`
	Kills    *kills   `json:"kills,omitempty"`
	// Security is empty until the agent has looked for the first time.
	Security *toldSecurity `json:"security,omitempty"`
	// Versions are those of the images of apps that were in a message, and Looked is when Nodekeep
	// had looked for them.
	Versions map[string][]string `json:"versions,omitempty"`
	Looked   time.Time           `json:"looked,omitzero"`
}

// lasting is what the user hears after a problem.
type lasting struct {
	Kind string `json:"kind"`
	// Over is the title of the message. Empty for none.
	Over string `json:"over,omitempty"`
	// Was says how it was, such as "It was above 80 °C", and Since is when that began. Both are
	// empty if nobody needs to know how long it was so.
	Was   string    `json:"was,omitempty"`
	Since time.Time `json:"since,omitzero"`
	// Of are the things that a problem is about if several can have the same one, and how old
	// each of them is.
	Of map[string]time.Time `json:"of,omitempty"`
}

// renewed reports whether nothing of a problem is still as old as it was. now is how old
// each thing is at present.
func (l lasting) renewed(now map[string]time.Time) bool {
	some := false
	for name, before := range l.Of {
		if at, still := now[name]; still && !at.After(before) {
			return false
		} else if still {
			some = true
		}
	}
	return some
}

// solved is the message that a problem is over since a time.
func (l lasting) solved(at time.Time) messages.Message {
	message := messages.Message{Title: l.Over}
	if l.Was != "" && !l.Since.IsZero() {
		message.Text = l.Was + " for " + text.Duration(at.Sub(l.Since)) + "."
	}
	return message
}

// news is something that the user does not know yet.
type news struct {
	kind    string
	message messages.Message
	// silent tells that it is not worth a message.
	silent bool
	// learn notes that the user knows it now.
	learn func()
}

// problem is something that lasts until somebody solves it.
type problem struct {
	lasting
	message messages.Message
}

// broken is the problem that something does not work.
func broken(title, reason, link string) problem {
	return problem{lasting{Kind: aboutProblems, Over: title + " works again"}, messages.Message{Title: title + " does not work", Text: reason, Link: link}}
}

// watch is what the agent remembers between two looks at the node. It is locked during a look, so
// that nobody hears of something twice.
type watch struct {
	sync.Mutex
	// since tells when a problem began, and over when one that the user knows was gone.
	since, over map[string]time.Time
	// pause is until when no message is sent.
	pause time.Time
}

// WatchNode looks at how the node does, and tells the user what has happened since the last
// time.
func (s *service) WatchNode(ctx context.Context) error {
	answers := s.checkAnswers(ctx)
	changed, health := s.checkHealth(ctx)
	if changed {
		// The overview keeps what it knows until it hears of a change.
		s.Events.Publish(nodekeepv1.Topic_TOPIC_NODE)
	}
	return errors.Join(answers, health, s.tellNews(ctx, s.news))
}

// tellNews tells the user what a look has found.
func (s *service) tellNews(ctx context.Context, look func(context.Context, *told) ([]news, error)) error {
	s.watch.Lock()
	defer s.watch.Unlock()
	settings, err := s.Messages.Settings(ctx)
	if err != nil || !settings.Anywhere() {
		return err
	}
	known, err := store.OptionalFact[*told](ctx, s.Store, factTold, nodeTarget)
	if err != nil {
		return err
	}
	first := known == nil
	if first {
		known = &told{Problems: map[string]lasting{}, Jobs: map[string]string{}}
	}
	counted, problem := s.countKills(ctx, known)
	if counted && !first {
		if err := s.Store.SaveFact(ctx, factTold, nodeTarget, known); err != nil {
			return err
		}
	}
	if time.Now().Before(s.watch.pause) {
		return problem
	}
	if err := s.Messages.Prepare(ctx); err != nil {
		slog.Debug("cannot read the secrets for messages", "error", err) // What that means is a message of its own.
	}
	found, failure := look(ctx, known)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	problem = errors.Join(problem, failure)
	if len(found) == 0 {
		return problem
	}
	node, err := s.Platform.Settings(ctx)
	if err != nil {
		return errors.Join(problem, err)
	}
	for _, item := range found {
		// A job that has failed before somebody wanted messages is no news.
		if !item.silent && !slices.Contains(settings.Muted, item.kind) && (!first || item.kind != aboutJobs) {
			item.message.Link = node.URL() + item.message.Link
			sent, err := s.send(ctx, item.message)
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err != nil {
				slog.Warn("a message has not arrived everywhere", "title", item.message.Title, "error", err)
			}
			if sent == 0 {
				s.watch.pause = time.Now().Add(retryPause)
				return problem
			}
		}
		item.learn()
		if err := s.Store.SaveFact(ctx, factTold, nodeTarget, known); err != nil {
			return errors.Join(problem, err)
		}
	}
	return problem
}

// news returns what is different from what the user knows. Next to an error, there can be
// some as well: without Docker, nobody knows the vulnerabilities, but that itself is news.
func (s *service) news(ctx context.Context, known *told) ([]news, error) {
	found, err := s.changedProblems(ctx, known)
	if err != nil {
		return nil, err
	}
	var problems []error
	for _, look := range []func(context.Context, *told) ([]news, error){s.failedJobs, s.newKills, s.newVulnerabilities, s.newVersions, s.newRelease, s.securityNews} {
		more, err := look(ctx, known)
		found, problems = append(found, more...), append(problems, err)
	}
	return found, errors.Join(problems...)
}

// changedProblems compares the problems of now with those that the user knows.
func (s *service) changedProblems(ctx context.Context, known *told) ([]news, error) {
	now, unknown, ended, err := s.problems(ctx, known)
	if err != nil {
		return nil, err
	}
	if s.watch.since == nil {
		s.watch.since, s.watch.over = map[string]time.Time{}, map[string]time.Time{}
	}
	maps.DeleteFunc(s.watch.since, func(key string, _ time.Time) bool { _, still := now[key]; return !still })
	var found []news
	for _, key := range slices.Sorted(maps.Keys(now)) {
		if s.watch.since[key].IsZero() {
			s.watch.since[key] = time.Now()
		}
		item := now[key]
		before, ok := known.Problems[key]
		more := slices.ContainsFunc(slices.Collect(maps.Keys(item.Of)), func(name string) bool { _, ok := before.Of[name]; return !ok })
		if ok && !more {
			if len(item.Of) < len(before.Of) {
				found = append(found, news{silent: true, learn: func() { known.Problems[key] = item.lasting }})
			}
			continue
		}
		// What is wrong with the hardware has lasted for long enough already.
		if item.Kind != aboutHardware && time.Since(s.watch.since[key]) < s.HoldTime {
			continue
		}
		item.message.Urgent = true
		found = append(found, news{kind: item.Kind, message: item.message, learn: func() { known.Problems[key] = item.lasting }})
	}
	for _, key := range slices.Sorted(maps.Keys(known.Problems)) {
		if _, still := now[key]; still || unknown(key) {
			delete(s.watch.over, key)
			continue
		}
		// A container that ends again and again runs for a moment in between.
		if s.watch.over[key].IsZero() {
			s.watch.over[key] = time.Now()
		}
		if time.Since(s.watch.over[key]) < s.HoldTime {
			continue
		}
		before := known.Problems[key]
		found = append(found, news{before.Kind, before.solved(s.watch.over[key]), before.Over == "" || ended(key), func() {
			delete(known.Problems, key)
			delete(s.watch.over, key)
		}})
	}
	return found, nil
}

// problems returns the problems of now. unknown tells which others there may be as well, and
// ended which ones are over only because what they are about is not there any more.
func (s *service) problems(ctx context.Context, known *told) (found map[string]problem, unknown, ended func(key string) bool, err error) {
	const engine, history, backups, tunnel, certificate, container, versions, device = "docker", "history", "backups", "vpn/", "certificate", "container/", "versions/", "device/"
	found = map[string]problem{}
	unsure, working := map[string]bool{}, map[string]bool{}
	good := s.healthProblems(found, unsure)
	maps.Copy(working, good)
	unknown = func(key string) bool {
		return !good[key] && isUnsure(unsure, key)
	}
	ended = func(key string) bool { return !working[key] }

	if checked, altered := s.Store.LastAuditCheck(); !checked {
		unsure[history] = true
	} else if altered != nil {
		found[history] = problem{lasting{Kind: aboutProblems}, messages.Message{Title: "Somebody has altered the history", Text: "Do not trust this node until you know why. " + text.Sentence(altered.Error()), Link: "/history"}}
	}
	if problems, err := s.vpnProblems(ctx); err != nil || s.Changes.Locked(vpnLock) { // Somebody may be renewing it.
		unsure[tunnel] = true
	} else {
		for key, message := range problems {
			message.Link = "/network/vpn"
			found[tunnel+key] = problem{lasting{Kind: aboutProblems}, message}
		}
	}
	if problems, err := s.deviceProblems(ctx); err != nil {
		unsure[device] = true
	} else {
		for key, message := range problems {
			found[device+key] = problem{lasting{Kind: aboutSecurity}, message}
		}
	}
	for key, look := range map[string]func(context.Context, lasting) (*problem, map[string]time.Time, error){backups: s.backupProblem, certificate: s.certificateProblem} {
		if key == backups && s.Changes.Locked(backupLock) { // There may be new ones soon.
			unsure[key] = true
			continue
		}
		old, now, err := look(ctx, known.Problems[key])
		if old != nil {
			found[key] = *old
		}
		working[key], unsure[key] = known.Problems[key].renewed(now), err != nil
	}

	containers, err := s.Docker.List(ctx)
	if ctx.Err() != nil {
		return nil, nil, nil, ctx.Err()
	}
	if err != nil {
		unsure[container], unsure[versions] = true, true
		found[engine] = problem{lasting{Kind: aboutProblems, Over: "Docker answers again"}, messages.Message{Title: "Docker does not answer", Text: "The apps may not work. Restart Docker, or the node.", Link: "/nodes/services"}}
		return found, unknown, ended, nil
	}
	working[engine] = true
	apps, services, others, err := s.group(ctx, containers)
	if err != nil {
		return nil, nil, nil, err
	}
	crashes := s.crashesOf(ctx, containers)
	for _, w := range slices.Concat(services, apps) {
		if s.Changes.Locked(workloadLock(w.name)) {
			unsure[container+w.name] = true
			continue
		}
		if slices.ContainsFunc(w.containers, waitsForDisk) {
			unsure[container+w.name] = true // The user hears about the disk.
			continue
		}
		if reason := w.problem(crashes); reason != "" {
			link := "/apps/" + w.name
			if w.service != nil {
				link = "/nodes/platform"
			}
			found[container+w.name] = broken(w.title, reason, link)
		}
		working[container+w.name] = running(w.containers)
	}
	if problems, answers, err := s.versionProblems(ctx, versions, slices.Concat(services, apps), known.Problems); err != nil {
		unsure[versions] = true
	} else {
		maps.Copy(found, problems)
		maps.Copy(working, answers)
	}
	for _, item := range others {
		if waitsForDisk(item) {
			unsure[container+"/"+item.Name] = true
			continue
		}
		if reason := problemWith(item); reason != "" {
			found[container+"/"+item.Name] = broken(item.Name, reason, "/apps#not-managed")
		}
		working[container+"/"+item.Name] = running([]docker.Container{item})
	}
	for _, owed := range s.Changes.Owed() {
		if owed.Problem == "" {
			continue
		}
		names := owed.Change.GetMoveData().GetApps()
		if name := owed.Change.GetRepairWorkload().GetWorkload(); name != "" {
			names = []string{name}
		}
		for _, name := range names {
			if s.Changes.Locked(workloadLock(name)) {
				unsure[container+name] = true
				continue
			}
			// An app that a run should have added is not in the list.
			title, link := titleOf(name), "/runs/"+owed.Run
			if i := slices.IndexFunc(apps, func(w workload) bool { return w.name == name }); i >= 0 {
				title, link = apps[i].title, "/apps/"+name
			} else if service, ok := platform.Find(name); ok {
				title, link = service.Title, "/nodes/platform"
			}
			found[container+name] = notRepaired(title, link, owed)
		}
	}
	return found, unknown, ended, nil
}

// notRepaired is the problem that something waits for its repair after an interruption.
func notRepaired(title, link string, owed change.Owed) problem {
	text := "“" + owed.Title + "” did not finish. " + owed.Problem + " Nodekeep tries again."
	if owed.Unsafe {
		text += " " + title + " stays stopped until then, because its data may be incomplete."
	}
	return problem{lasting{Kind: aboutProblems, Over: title + " works again"}, messages.Message{Title: title + " is not repaired yet", Text: text, Link: link}}
}

// running reports whether containers run, and none of them has ended with an error. One
// without an error may have done its job.
func running(containers []docker.Container) bool {
	return slices.ContainsFunc(containers, runs) && !slices.ContainsFunc(containers, func(c docker.Container) bool {
		return c.State == "exited" && c.ExitCode != 0
	})
}

// failedJobs returns the jobs whose last start did not work.
func (s *service) failedJobs(ctx context.Context, known *told) ([]news, error) {
	list, err := s.jobs(ctx)
	if err != nil {
		return nil, err
	}
	last, err := s.Store.LastJobs(ctx)
	if err != nil {
		return nil, err
	}
	var found []news
	for _, item := range list {
		state, err := store.OptionalFact[jobState](ctx, s.Store, factJob, item.name)
		if err != nil {
			return nil, err
		}
		run := last[item.name]
		problem := state.Problem // Before its time, nobody needs a message that it will not start.
		if problem != "" {
			if problem, _, err = s.problemOf(ctx, item, state, run); err != nil {
				return nil, err
			}
		}
		id, message := "", messages.Message{}
		if problem != "" {
			id, message = problem, messages.Message{Title: "The job " + item.Title + " did not start", Text: problem, Link: "/automation/job?" + url.Values{"name": {item.name}}.Encode()}
		} else if run.Status == store.RunFailed {
			id, message = run.ID, messages.Message{Title: "The job " + item.Title + " has failed", Text: run.Summary, Link: "/runs/" + run.ID}
		} else if run.Status == store.RunRunning {
			continue
		}
		if id != known.Jobs[item.name] {
			found = append(found, news{aboutJobs, message, id == "", func() { known.Jobs[item.name] = id }})
		}
	}
	return found, nil
}

// newVulnerabilities returns what the last scan of everything has found, if there is a patch
// for it, or if attacks on it are known.
func (s *service) newVulnerabilities(ctx context.Context, known *told) ([]news, error) {
	at, err := store.OptionalFact[time.Time](ctx, s.Store, factScan, "all")
	if err != nil || at.IsZero() || at.Equal(known.Scan) {
		return nil, err
	}
	view, err := s.security(ctx)
	if err != nil {
		return nil, err
	}
	patched, attacked := map[string]scan.Finding{}, map[string]scan.Finding{}
	for _, patch := range view.patches {
		for _, finding := range patch.closes { // Without those that somebody has accepted.
			if finding.Severity >= scan.High || view.threats[finding.ID].Exploited {
				patched[finding.ID] = finding
			}
		}
	}
	places := map[string][]string{}
	for _, target := range view.targets {
		for finding := range view.open(target, target.report.Findings) {
			if view.threats[finding.ID].Exploited && view.patchOf(target, finding) == nil {
				attacked[finding.ID] = finding
				places[finding.ID] = append(places[finding.ID], target.title)
			}
		}
	}
	// The other one notes that the scan is known, so it has to be the last one.
	return []news{attackedNews(attacked, places, known), patchedNews(view, patched, known, at)}, nil
}

func patchedNews(view *securityView, patched map[string]scan.Finding, known *told, at time.Time) news {
	all, fresh := unknownOf(patched, known.Vulnerabilities)
	message := messages.Message{Link: "/security/cves"}
	if len(fresh) > 0 {
		message.Title = text.Count(len(fresh), "new vulnerability with a patch", "new vulnerabilities with a patch")
		message.Text = describe(fresh, func(id string) string { return patched[id].Title })
		message.Urgent = slices.ContainsFunc(fresh, func(id string) bool { return patched[id].Severity == scan.Critical || view.threats[id].Exploited })
	}
	return news{aboutPatches, message, len(fresh) == 0, func() { known.Vulnerabilities, known.Scan = all, at }}
}

// attackedNews is about vulnerabilities that somebody uses already, and that nobody can close
// yet. places are where they are.
func attackedNews(attacked map[string]scan.Finding, places map[string][]string, known *told) news {
	all, fresh := unknownOf(attacked, known.Attacked)
	message := messages.Message{Link: "/security/cves", Urgent: true}
	if len(fresh) > 0 {
		message.Title = text.Count(len(fresh), "vulnerability is attacked, and has no patch yet", "vulnerabilities are attacked, and have no patch yet")
		message.Text = describe(fresh, func(id string) string { return attacked[id].Title + " (" + text.List(unique(places[id])) + ")" }) +
			"\nUntil there is a patch, stop what has it, or allow it only at home."
	}
	return news{aboutPatches, message, len(fresh) == 0, func() { known.Attacked = all }}
}

// unknownOf returns the IDs of some findings, and those that the user does not know, with the
// worst ones first.
func unknownOf(findings map[string]scan.Finding, known []string) (all, fresh []string) {
	all = slices.Sorted(maps.Keys(findings))
	fresh = without(all, known)
	slices.SortStableFunc(fresh, func(a, b string) int { return int(findings[b].Severity) - int(findings[a].Severity) })
	return all, fresh
}

// describe names the first vulnerabilities, each one in a line of its own.
func describe(ids []string, title func(id string) string) string {
	var lines []string
	for _, id := range ids {
		lines = append(lines, strings.TrimSpace(id+" "+title(id)))
	}
	return namedLines(lines)
}

// namedLines puts the first ones of some lines into the text of a message, and counts the others.
func namedLines(lines []string) string {
	if more := len(lines) - maxNamed; more > 0 {
		lines = append(slices.Clone(lines[:maxNamed]), "and "+text.Count(more, "other", "others"))
	}
	return strings.Join(lines, "\n")
}

func (s *service) newRelease(ctx context.Context, known *told) ([]news, error) {
	release, err := s.newerRelease(ctx)
	if err != nil || release.Version == "" || release.Version == known.Release {
		return nil, err
	}
	return []news{{aboutRelease, messages.Message{Title: "Nodekeep " + release.Version + " is there", Text: "Press Update in Nodekeep to install it.", Link: "/"}, false, func() { known.Release = release.Version }}}, nil
}
