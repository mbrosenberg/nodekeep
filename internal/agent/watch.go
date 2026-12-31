package agent

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/change"
	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/messages"
	"github.com/mbrosenberg/nodekeep/internal/agent/platform"
	"github.com/mbrosenberg/nodekeep/internal/agent/scan"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	"github.com/mbrosenberg/nodekeep/internal/agent/system"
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
	// maxNamed is how many vulnerabilities a message names.
	maxNamed = 10
)

// messageKind is something that messages can be about.
type messageKind struct{ name, title, text string }

const (
	aboutJobs     = "jobs"
	aboutPatches  = "patches"
	aboutProblems = "problems"
	aboutDisk     = "disk"
	aboutRelease  = "release"
)

var messageKinds = []messageKind{
	{aboutProblems, "Problems", "An app or a container does not work for some minutes, or works again. Nodekeep cannot repair an app after an interruption. Docker does not answer. The backups are too old. A certificate or the sign-in of the VPN ends soon. Somebody has altered the history."},
	{aboutJobs, "Failed jobs", "A backup, a scan, or a playbook has failed, or could not start."},
	{aboutPatches, "Vulnerabilities", "The daily scan has found a new one that is critical or high, and there is a patch."},
	{aboutDisk, "Storage", "The disk is nearly full. A disk is missing, or is there again."},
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
	Release         string    `json:"release,omitempty"`
}

// lasting is what the user hears after a problem.
type lasting struct {
	Kind string `json:"kind"`
	// Over is the title of the message. Empty for none.
	Over string `json:"over,omitempty"`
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

// watch is what the agent remembers between two looks at the node. Only WatchNode uses it.
type watch struct {
	// since tells when a problem began, and over when one that the user knows was gone.
	since, over map[string]time.Time
	// pause is until when no message is sent.
	pause time.Time
}

// WatchNode looks at how the node does, and tells the user what has happened since the last
// time.
func (s *service) WatchNode(ctx context.Context) error {
	return errors.Join(s.checkAnswers(ctx), s.tellNews(ctx))
}

func (s *service) tellNews(ctx context.Context) error {
	settings, err := s.Messages.Settings(ctx)
	if err != nil || !settings.Anywhere() || time.Now().Before(s.watch.pause) {
		return err
	}
	if err := s.Messages.Prepare(ctx); err != nil {
		slog.Debug("cannot read the secrets for messages", "error", err) // What that means is a message of its own.
	}
	known, err := store.OptionalFact[*told](ctx, s.Store, factTold, nodeTarget)
	if err != nil {
		return err
	}
	first := known == nil
	if first {
		known = &told{Problems: map[string]lasting{}, Jobs: map[string]string{}}
	}
	found, problem := s.news(ctx, known)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	for _, item := range found {
		// A job that has failed before somebody wanted messages is no news.
		if !item.silent && !slices.Contains(settings.Muted, item.kind) && (!first || item.kind != aboutJobs) {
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
	if first && len(found) == 0 && problem == nil {
		return s.Store.SaveFact(ctx, factTold, nodeTarget, known)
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
	for _, look := range []func(context.Context, *told) ([]news, error){s.failedJobs, s.newVulnerabilities, s.newRelease} {
		more, err := look(ctx, known)
		found, problems = append(found, more...), append(problems, err)
	}
	if len(found) == 0 {
		return nil, errors.Join(problems...)
	}
	settings, err := s.Platform.Settings(ctx)
	if err != nil {
		return nil, errors.Join(append(problems, err)...)
	}
	for i := range found {
		found[i].message.Link = settings.URL() + found[i].message.Link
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
		if time.Since(s.watch.since[key]) < s.HoldTime {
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
		found = append(found, news{before.Kind, messages.Message{Title: before.Over}, before.Over == "" || ended(key), func() {
			delete(known.Problems, key)
			delete(s.watch.over, key)
		}})
	}
	return found, nil
}

// problems returns the problems of now. unknown tells which others there may be as well, and
// ended which ones are over only because what they are about is not there any more.
func (s *service) problems(ctx context.Context, known *told) (found map[string]problem, unknown, ended func(key string) bool, err error) {
	const engine, history, disk, missing, backups, tunnel, certificate, container = "docker", "history", "disk", "disk/", "backups", "vpn/", "certificate", "container/"
	found = map[string]problem{}
	unsure, working := map[string]bool{}, map[string]bool{}
	unknown = func(key string) bool {
		return unsure[key] || unsure[key[:strings.Index(key, "/")+1]] // The kind ends with the slash.
	}
	ended = func(key string) bool { return !working[key] }

	if checked, altered := s.Store.LastAuditCheck(); !checked {
		unsure[history] = true
	} else if altered != nil {
		found[history] = problem{lasting{Kind: aboutProblems}, messages.Message{Title: "Somebody has altered the history", Text: "Do not trust this node until you know why. " + text.Sentence(altered.Error()), Link: "/history"}}
	}
	if root, err := s.Host.Disk(); err != nil {
		unsure[disk] = true
	} else if root.Total > 0 {
		used := 1 - float64(root.Available)/float64(root.Total)
		if _, told := known.Problems[disk]; used >= nearlyFull || told && used >= diskEnough {
			found[disk] = problem{lasting{Kind: aboutDisk}, messages.Message{
				Title: "The disk is nearly full", Text: fmt.Sprintf("%s of %s are free. Clean up, or remove what nobody needs.", text.Size(root.Available), text.Size(root.Total)), Link: "/nodes/storage",
			}}
		}
	}
	if used, err := s.usedDisks(ctx); err != nil || s.Changes.Locked(disksLock) {
		unsure[missing] = true
	} else {
		for name, one := range used {
			if working[missing+name] = s.System.DiskState(one.placed(name)) == system.DiskMounted; working[missing+name] {
				continue
			}
			found[missing+name] = problem{lasting{Kind: aboutDisk, Over: "The disk " + name + " is back"}, messages.Message{
				Title: "The disk " + name + " is missing", Text: "Connect it again. What needs it stands still until then, and then starts by itself.", Link: "/nodes/storage",
			}}
		}
	}
	if problems, err := s.vpnProblems(ctx); err != nil || s.Changes.Locked(vpnLock) { // Somebody may be renewing it.
		unsure[tunnel] = true
	} else {
		for key, message := range problems {
			message.Link = "/vpn"
			found[tunnel+key] = problem{lasting{Kind: aboutProblems}, message}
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
		unsure[container] = true
		found[engine] = problem{lasting{Kind: aboutProblems, Over: "Docker answers again"}, messages.Message{Title: "Docker does not answer", Text: "The apps may not work. Restart Docker, or the node.", Link: "/nodes/services"}}
		return found, unknown, ended, nil
	}
	working[engine] = true
	apps, services, others, err := s.group(ctx, containers)
	if err != nil {
		return nil, nil, nil, err
	}
	for _, w := range slices.Concat(services, apps) {
		if s.Changes.Locked(workloadLock(w.name)) {
			unsure[container+w.name] = true
			continue
		}
		if slices.ContainsFunc(w.containers, waitsForDisk) {
			unsure[container+w.name] = true // The user hears about the disk.
			continue
		}
		if reason := w.problem(); reason != "" {
			link := "/apps/" + w.name
			if w.service != nil {
				link = "/platform"
			}
			found[container+w.name] = broken(w.title, reason, link)
		}
		working[container+w.name] = running(w.containers)
	}
	for _, item := range others {
		if waitsForDisk(item) {
			unsure[container+"/"+item.Name] = true
			continue
		}
		if reason := problemWith(item); reason != "" {
			found[container+"/"+item.Name] = broken(item.Name, reason, "/docker/unmanaged")
		}
		working[container+"/"+item.Name] = running([]docker.Container{item})
	}
	for _, owed := range s.Changes.Owed() {
		name := owed.Change.GetRepairWorkload().GetWorkload()
		if owed.Problem == "" {
			continue
		}
		if s.Changes.Locked(workloadLock(name)) {
			unsure[container+name] = true
			continue
		}
		// An app that a run should have added is not in the list.
		title, link := titleOf(name), "/runs/"+owed.Run
		if i := slices.IndexFunc(apps, func(w workload) bool { return w.name == name }); i >= 0 {
			title, link = apps[i].title, "/apps/"+name
		} else if service, ok := platform.Find(name); ok {
			title, link = service.Title, "/platform"
		}
		found[container+name] = notRepaired(title, link, owed)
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
		id, message := "", messages.Message{}
		if state.Problem != "" {
			id, message = state.Problem, messages.Message{Title: "The job " + item.Title + " did not start", Text: state.Problem, Link: "/automation"}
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
// for it.
func (s *service) newVulnerabilities(ctx context.Context, known *told) ([]news, error) {
	at, err := store.OptionalFact[time.Time](ctx, s.Store, factScan, "all")
	if err != nil || at.IsZero() || at.Equal(known.Scan) {
		return nil, err
	}
	view, err := s.security(ctx)
	if err != nil {
		return nil, err
	}
	worst := map[string]scan.Finding{}
	for _, patch := range view.patches {
		for _, finding := range patch.closes { // Without those that somebody has accepted.
			if finding.Severity >= scan.High {
				worst[finding.ID] = finding
			}
		}
	}
	all := slices.Sorted(maps.Keys(worst))
	fresh := slices.DeleteFunc(slices.Clone(all), func(id string) bool { return slices.Contains(known.Vulnerabilities, id) })
	message := messages.Message{Link: "/security/cves"}
	if len(fresh) > 0 {
		slices.SortStableFunc(fresh, func(a, b string) int { return int(worst[b].Severity) - int(worst[a].Severity) })
		message.Title = text.Count(len(fresh), "new vulnerability with a patch", "new vulnerabilities with a patch")
		var lines []string
		for _, id := range fresh[:min(len(fresh), maxNamed)] {
			lines = append(lines, strings.TrimSpace(id+" "+worst[id].Title))
			message.Urgent = message.Urgent || worst[id].Severity == scan.Critical || view.threats[id].Exploited
		}
		if more := len(fresh) - maxNamed; more > 0 {
			lines = append(lines, "and "+text.Count(more, "other", "others"))
		}
		message.Text = strings.Join(lines, "\n")
	}
	return []news{{aboutPatches, message, len(fresh) == 0, func() { known.Vulnerabilities, known.Scan = all, at }}}, nil
}

func (s *service) newRelease(ctx context.Context, known *told) ([]news, error) {
	release, err := s.newerRelease(ctx)
	if err != nil || release.Version == "" || release.Version == known.Release {
		return nil, err
	}
	return []news{{aboutRelease, messages.Message{Title: "Nodekeep " + release.Version + " is there", Text: "Press Update in Nodekeep to install it.", Link: "/"}, false, func() { known.Release = release.Version }}}, nil
}
