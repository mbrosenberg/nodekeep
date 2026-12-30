package agent

import (
	"context"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/messages"
	"github.com/mbrosenberg/nodekeep/internal/agent/scan"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	"github.com/mbrosenberg/nodekeep/internal/text"
)

const (
	// factTold is what the user has got messages about already.
	factTold = "told"
	// retryPause is how long Nodekeep waits if nobody takes its messages.
	retryPause = 10 * time.Minute
	// A disk counts as nearly full from the first part on, until less than the second one is
	// used again.
	diskFull   = 0.90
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
	{aboutProblems, "Problems", "A container does not work for some minutes, or works again. Docker does not answer. Somebody has altered the history."},
	{aboutJobs, "Failed jobs", "A backup, a scan, or a playbook has failed, or could not start."},
	{aboutPatches, "Vulnerabilities", "The daily scan has found a new one that is critical or high, and there is a patch."},
	{aboutDisk, "Storage", "The disk is nearly full."},
	{aboutRelease, "New versions of Nodekeep", "You can update it."},
}

// told is what the user knows already.
type told struct {
	// Problems are those that last, and what to say when they are over.
	Problems map[string]string `json:"problems,omitempty"`
	// Jobs are the last runs that have failed, or why there was none.
	Jobs map[string]string `json:"jobs,omitempty"`
	// Vulnerabilities are those of the scan at Scan.
	Vulnerabilities []string  `json:"vulnerabilities,omitempty"`
	Scan            time.Time `json:"scan,omitzero"`
	Release         string    `json:"release,omitempty"`
}

// news is something that the user does not know yet.
type news struct {
	kind    string
	message messages.Message
	learn   func(*told)
}

// problem is something that lasts until somebody solves it.
type problem struct {
	kind    string
	message messages.Message
	// over is the title of the message after it. Empty for none.
	over string
}

// watch is what the agent remembers between two looks at the node.
type watch struct {
	mu sync.Mutex
	// since tells when a problem began.
	since map[string]time.Time
	// pause is until when no message is sent.
	pause time.Time
}

// WatchNode tells the user what has happened since the last time.
func (s *service) WatchNode(ctx context.Context) error {
	s.watch.mu.Lock()
	defer s.watch.mu.Unlock()
	settings, err := s.Messages.Settings(ctx)
	if err != nil || !settings.Anywhere() || time.Now().Before(s.watch.pause) {
		return err
	}
	known, err := store.OptionalFact[*told](ctx, s.Store, factTold, nodeTarget)
	if err != nil {
		return err
	}
	first := known == nil
	if first {
		known = &told{}
	}
	found, err := s.news(ctx, known)
	if err != nil {
		return err
	}
	for _, item := range found {
		// What has failed before somebody wanted messages is no news.
		if !slices.Contains(settings.Muted, item.kind) && (!first || item.kind != aboutJobs) && item.message.Title != "" {
			sent, err := s.send(ctx, item.message)
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err != nil {
				slog.Warn("a message has not arrived everywhere", "title", item.message.Title, "error", err)
			}
			if sent == 0 {
				s.watch.pause = time.Now().Add(retryPause)
				return nil
			}
		}
		item.learn(known)
		if err := s.Store.SaveFact(ctx, factTold, nodeTarget, known); err != nil {
			return err
		}
	}
	if first && len(found) == 0 {
		return s.Store.SaveFact(ctx, factTold, nodeTarget, known)
	}
	return nil
}

// news returns what is different from what the user knows.
func (s *service) news(ctx context.Context, known *told) ([]news, error) {
	settings, err := s.Platform.Settings(ctx)
	if err != nil {
		return nil, err
	}
	found, err := s.changedProblems(ctx, known)
	if err != nil {
		return nil, err
	}
	for _, look := range []func(context.Context, *told) ([]news, error){s.failedJobs, s.newVulnerabilities, s.newRelease} {
		more, err := look(ctx, known)
		if err != nil {
			return nil, err
		}
		found = append(found, more...)
	}
	for i := range found {
		found[i].message.Link = settings.URL() + found[i].message.Link
	}
	return found, nil
}

// changedProblems compares the problems of now with those that the user knows.
func (s *service) changedProblems(ctx context.Context, known *told) ([]news, error) {
	now, unknown, err := s.problems(ctx, known)
	if err != nil {
		return nil, err
	}
	if s.watch.since == nil {
		s.watch.since = map[string]time.Time{}
	}
	maps.DeleteFunc(s.watch.since, func(key string, _ time.Time) bool { _, still := now[key]; return !still })
	var found []news
	for _, key := range slices.Sorted(maps.Keys(now)) {
		if s.watch.since[key].IsZero() {
			s.watch.since[key] = time.Now()
		}
		if _, ok := known.Problems[key]; ok || time.Since(s.watch.since[key]) < s.HoldTime {
			continue
		}
		item := now[key]
		item.message.Urgent = true
		found = append(found, news{item.kind, item.message, func(t *told) {
			if t.Problems == nil {
				t.Problems = map[string]string{}
			}
			t.Problems[key] = item.over
		}})
	}
	for _, key := range slices.Sorted(maps.Keys(known.Problems)) {
		if _, still := now[key]; !still && !unknown(key) {
			found = append(found, news{aboutProblems, messages.Message{Title: known.Problems[key]}, func(t *told) { delete(t.Problems, key) }})
		}
	}
	return found, nil
}

// problems returns the problems of now. unknown tells which others there may be as well.
func (s *service) problems(ctx context.Context, known *told) (found map[string]problem, unknown func(key string) bool, err error) {
	const engine, history, disk, container = "docker", "history", "disk", "container/"
	found = map[string]problem{}
	unsure := map[string]bool{}
	unknown = func(key string) bool { return unsure[key] || unsure[container] && strings.HasPrefix(key, container) }

	if check, ok := s.Store.LastAuditCheck(); !ok {
		unsure[history] = true
	} else if check.Err != nil {
		found[history] = problem{kind: aboutProblems, message: messages.Message{Title: "Somebody has altered the history", Text: "Do not trust this node until you know why. " + text.Sentence(check.Err.Error()), Link: "/history"}}
	}
	if status, err := s.Host.Collect(ctx); err != nil {
		unsure[disk] = true
	} else if root := status.Root; root.Total > 0 {
		used := 1 - float64(root.Available)/float64(root.Total)
		if _, told := known.Problems[disk]; used >= diskFull || told && used >= diskEnough {
			found[disk] = problem{aboutDisk, messages.Message{
				Title: "The disk is nearly full", Text: fmt.Sprintf("%s of %s are free. Clean up, or remove what nobody needs.", text.Size(root.Available), text.Size(root.Total)), Link: "/nodes/storage",
			}, ""}
		}
	}

	containers, err := s.Docker.List(ctx)
	if ctx.Err() != nil {
		return nil, nil, ctx.Err()
	}
	if err != nil {
		unsure[container] = true
		found[engine] = problem{aboutProblems, messages.Message{Title: "Docker does not answer", Text: "The apps may not work. Restart Docker, or the node.", Link: "/nodes/services"}, "Docker answers again"}
		return found, unknown, nil
	}
	apps, services, others, err := s.group(ctx, containers)
	if err != nil {
		return nil, nil, err
	}
	for _, w := range slices.Concat(services, apps) {
		if s.Changes.Locked(workloadLock(w.name)) {
			unsure[container+w.name] = true
			continue
		}
		reason := ""
		if !w.canStop() && len(w.containers) == 0 {
			reason = "It has no container."
		}
		for _, item := range w.containers {
			if fails(item) || !w.canStop() && !item.Works() {
				reason = whyNot(item)
			}
		}
		if reason != "" {
			link := "/apps/" + w.name
			if w.service != nil {
				link = "/platform"
			}
			found[container+w.name] = problem{aboutProblems, messages.Message{Title: w.title + " does not work", Text: reason, Link: link}, w.title + " works again"}
		}
	}
	for _, item := range others {
		if fails(item) {
			found[container+"/"+item.Name] = problem{aboutProblems, messages.Message{Title: item.Name + " does not work", Text: whyNot(item), Link: "/docker/unmanaged"}, item.Name + " works again"}
		}
	}
	return found, unknown, nil
}

// fails reports whether a container should work, and does not. One that has ended may have
// been stopped on purpose.
func fails(c docker.Container) bool {
	return c.State == "restarting" || c.State == "dead" || runs(c) && c.Health == "unhealthy"
}

func whyNot(c docker.Container) string {
	switch {
	case c.State == "restarting":
		return "The container " + c.Name + " ends again and again."
	case runs(c):
		return "The health check of the container " + c.Name + " fails."
	}
	return "The container " + c.Name + " does not run."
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
			found = append(found, news{aboutJobs, message, func(t *told) {
				if t.Jobs == nil {
					t.Jobs = map[string]string{}
				}
				if t.Jobs[item.name] = id; id == "" {
					delete(t.Jobs, item.name)
				}
			}})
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
	return []news{{aboutPatches, message, func(t *told) { t.Vulnerabilities, t.Scan = all, at }}}, nil
}

func (s *service) newRelease(ctx context.Context, known *told) ([]news, error) {
	release, err := s.newerRelease(ctx)
	if err != nil || release.Version == "" || release.Version == known.Release {
		return nil, err
	}
	return []news{{aboutRelease, messages.Message{Title: "Nodekeep " + release.Version + " is there", Text: "You can update it under Settings.", Link: "/settings"}, func(t *told) { t.Release = release.Version }}}, nil
}
