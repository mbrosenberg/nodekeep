package demo

import (
	"context"
	"crypto/sha1" //nolint:gosec // the format of a commit hash, and no protection
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/runs"
	"github.com/mbrosenberg/nodekeep/internal/server/telemetry"
)

const (
	repository = "nodekeep-config"
	branch     = "main"

	// headSHA is the commit that updates Docs, and previousSHA the one before it.
	headSHA     = "c4e8a17f0b9d52634e7a8c1f3d6b50927ae4f18d"
	previousSHA = "7b21d9e4a6f03c8815d47be2905fa6c3be08d174"
)

// commit is a commit of the configuration repository.
type commit struct {
	sha, message string
	at           time.Time
}

// next returns the commit that a change with the given message makes on top of
// this one. Its hash depends on nothing else, as it does in reality.
func (c commit) next(message string) commit {
	sum := sha1.Sum([]byte("nodekeep-demo/" + c.sha + "/" + message)) //nolint:gosec // the format of a commit hash, and no protection
	return commit{sha: hex.EncodeToString(sum[:]), message: message, at: time.Now().UTC().Truncate(time.Second)}
}

// current returns the latest commit.
func (s *Source) current() commit {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.head
}

// stackNames returns the stacks in the repository, sorted by name.
func stackNames() []string {
	var names []string
	for _, c := range containers {
		if !slices.Contains(names, c.stack) {
			names = append(names, c.stack)
		}
	}
	slices.Sort(names)
	return names
}

// Git implements telemetry.Source.
func (s *Source) Git(ctx context.Context) (telemetry.GitStatus, error) {
	list, err := s.Stacks(ctx)
	if err != nil {
		return telemetry.GitStatus{}, err
	}
	drifted := 0
	for _, stack := range list.Stacks {
		if *stack.Drift != telemetry.DriftInSync {
			drifted++
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	synced := s.syncedAt
	status := telemetry.GitStatus{
		Repository: repository, Branch: branch,
		Commit:    &telemetry.GitCommit{SHA: s.head.sha, Message: s.head.message, Author: "Alex", Timestamp: s.head.at},
		SyncState: telemetry.SyncSynced, SyncedAt: &synced,
		StackCount: len(list.Stacks), DriftCount: &drifted, ObservedAt: time.Now().UTC(),
	}
	if s.tracker.Running(runs.KindGitSync, repository) {
		status.SyncState = telemetry.SyncSyncing
	}
	return status, nil
}

// Stacks implements telemetry.Source.
func (s *Source) Stacks(ctx context.Context) (telemetry.StackList, error) {
	list := telemetry.StackList{DockerAvailable: true, CommitSHA: s.current().sha, ObservedAt: time.Now().UTC()}
	for _, name := range stackNames() {
		diff, err := s.StackDiff(ctx, name)
		if err != nil {
			return telemetry.StackList{}, err
		}
		list.Stacks = append(list.Stacks, diff.Stack)
	}
	return list, nil
}

// StackDiff implements telemetry.Source.
func (s *Source) StackDiff(_ context.Context, name string) (telemetry.StackDiff, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	drift := telemetry.DriftInSync
	stack := telemetry.Stack{Name: name, Path: composePath(name), Drift: &drift}
	stack.Scope, stack.Role = telemetry.Class(name, "")
	diff := telemetry.StackDiff{CommitSHA: s.head.sha, ObservedAt: time.Now().UTC()}
	for _, live := range s.live {
		if live.stack != name {
			continue
		}
		desired := live.desired()
		stack.Services = append(stack.Services, desired.service)
		stack.Images = append(stack.Images, desired.reference())
		stack.TotalContainers++
		if !live.broken {
			stack.RunningContainers++
		}
		service := telemetry.ServiceDiff{Service: live.service, State: telemetry.ServiceInSync, Fields: []telemetry.FieldDiff{
			field(telemetry.FieldImage, []string{desired.reference()}, []string{live.reference()}),
			field(telemetry.FieldPorts, desired.ports, live.ports),
			field(telemetry.FieldMemoryLimit, limit(desired), limit(&live)),
			field(telemetry.FieldCPULimit, nil, nil),
			field(telemetry.FieldEnvKeys, desired.env, live.env),
		}}
		for _, field := range service.Fields {
			if field.Changed {
				stack.ChangeCount++
				service.State, drift = telemetry.ServiceDrifted, telemetry.DriftDrifted
			}
		}
		diff.Services = append(diff.Services, service)
	}
	if stack.TotalContainers == 0 {
		return telemetry.StackDiff{}, telemetry.ErrNoStack
	}
	slices.Sort(stack.Services)
	slices.Sort(stack.Images)
	stack.Images = slices.Compact(stack.Images)
	slices.SortFunc(diff.Services, func(a, b telemetry.ServiceDiff) int { return strings.Compare(a.Service, b.Service) })
	diff.Stack = stack
	return diff, nil
}

// composePath returns the Compose file of a stack within the repository.
func composePath(stack string) string { return "stacks/" + stack + "/compose.yaml" }

func field(name string, desired, live []string) telemetry.FieldDiff {
	return telemetry.FieldDiff{
		Field: name, Changed: !slices.Equal(desired, live),
		// JSON encodes nil as null.
		Desired: append([]string{}, desired...), Live: append([]string{}, live...),
	}
}

func limit(c *container) []string { return []string{fmt.Sprintf("%d MiB", c.limit)} }

// start simulates a run, whose ID simulate receives. Each step waits for a moment
// first.
func (s *Source) start(run runs.Run, simulate func(id string, step func(format string, args ...any)) string) (runs.Run, error) {
	return s.startResult(run, func(id string, step func(format string, args ...any)) runs.Result {
		return runs.Result{Summary: simulate(id, step), CommitSHA: run.CommitSHA}
	})
}

// startResult is start for a run that ends at another commit than it began at.
func (s *Source) startResult(run runs.Run, simulate func(id string, step func(format string, args ...any)) runs.Result) (runs.Run, error) {
	started, err := s.tracker.Start(run, time.Minute, func(ctx context.Context, log *runs.Log) (runs.Result, error) {
		result := simulate(log.Run(), func(format string, args ...any) {
			select {
			case <-time.After(s.pause):
			case <-ctx.Done():
			}
			log.Info(format, args...)
		})
		return result, ctx.Err()
	})
	if err != nil {
		return runs.Run{}, &telemetry.ConflictError{Reason: runs.Sentence(err.Error())}
	}
	return started, nil
}

// StartSync implements operations.Executor.
func (s *Source) StartSync(_ context.Context, actor string) (runs.Run, error) {
	head := s.current()
	run := runs.Run{Kind: runs.KindGitSync, Target: repository, Actor: actor, CommitSHA: head.sha}
	return s.start(run, func(_ string, step func(string, ...any)) string {
		step("Current commit is %.7s: %s", head.sha, head.message)
		step("Fetching %s from %s", branch, repository)
		step("The remote has no new commits")
		s.mu.Lock()
		defer s.mu.Unlock()
		s.syncedAt = time.Now().UTC()
		return fmt.Sprintf("Already up to date at %.7s", head.sha)
	})
}

// moved explains that a review is about another commit than the latest one.
func moved(reviewed, head string) error {
	return &telemetry.ConflictError{Reason: fmt.Sprintf("The configuration has moved from %.7s to %.7s. Review the changes again.", reviewed, head)}
}

// StartApply implements operations.Executor.
func (s *Source) StartApply(ctx context.Context, name, commit, actor string) (runs.Run, error) {
	if _, err := s.StackDiff(ctx, name); err != nil {
		return runs.Run{}, err
	}
	head := s.current().sha
	if commit != "" && commit != head {
		return runs.Run{}, moved(commit, head)
	}
	run := runs.Run{Kind: runs.KindStackApply, Target: name, Actor: actor, CommitSHA: head}
	return s.start(run, func(_ string, step func(string, ...any)) string {
		step("Applying %s at commit %.7s", name, head)
		s.apply(name, step)
		return fmt.Sprintf("In sync with %.7s", head)
	})
}

// apply brings the containers of a stack to the state in the repository, and
// gives them the latest versions of their secrets.
func (s *Source) apply(name string, step func(string, ...any)) {
	if s.renders(name) {
		step("Rendered the secrets of %s to /run/nodekeep/secrets/%s/secrets.env", name, name)
	}
	for i := range containers {
		c := &containers[i]
		if c.stack != name {
			continue
		}
		current := s.find(func(live *container) bool { return live.name() == c.name() })
		if current.update == nil {
			step("Container %s Running", c.name())
			continue
		}
		step("Image %s Pulling", current.update.reference())
		step("Image %s Pulled", current.update.reference())
		step("Container %s Recreate", c.name())
		step("Container %s Recreated", c.name())
		s.replace(c.name(), current.update)
		step("Container %s Started", c.name())
	}
	step("All services match the configuration")
}

// replace starts another container in place of the one called name, or the same
// one again if c is nil.
func (s *Source) replace(name string, c *container) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.live {
		if s.live[i].name() == name {
			if c != nil {
				s.live[i] = *c
			}
			s.startedAt[name] = time.Now()
		}
	}
}

// StartRestart implements operations.Executor.
func (s *Source) StartRestart(_ context.Context, id, actor string) (runs.Run, error) {
	c := s.find(func(c *container) bool { return strings.HasPrefix(c.id(), id) })
	if c == nil {
		return runs.Run{}, telemetry.ErrNotFound
	}
	run := runs.Run{Kind: runs.KindContainerRestart, Target: c.name(), Actor: actor}
	return s.start(run, func(_ string, step func(string, ...any)) string {
		step("Restarting %s (%.12s)", c.name(), c.id())
		step("Container %s Stopped", c.name())
		s.replace(c.name(), nil)
		step("The engine has started %s again", c.name())
		return "Restarted " + c.name()
	})
}

// Run implements operations.Executor.
func (s *Source) Run(_ context.Context, id string) (runs.Run, error) { return s.tracker.Get(id) }

// RunLogs implements operations.Executor.
func (s *Source) RunLogs(_ context.Context, id string, after int) ([]runs.LogLine, error) {
	return s.tracker.Logs(id, after)
}
