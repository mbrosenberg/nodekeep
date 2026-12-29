// Package gitops brings the containers of this host to the state that a Git
// repository describes, and reports where the two differ.
//
// The repository has one directory for each stack, stacks/<name>/compose.yaml.
// Callers choose a stack by its name and have no influence on its content.
package gitops

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/runs"
	"github.com/mbrosenberg/nodekeep/internal/stackclass"
)

const (
	// syncTimeout and applyTimeout bound whole runs, including the time they wait
	// for each other.
	syncTimeout  = 10 * time.Minute
	applyTimeout = 20 * time.Minute
	// composeTimeout bounds Compose, which may have to download images.
	composeTimeout = 15 * time.Minute
	// inspectWorkers limits concurrent requests to the engine.
	inspectWorkers = 4
	// settleTime is how long containers are observed after an apply. Many errors
	// in a configuration end a program only after it was started.
	settleTime = 5 * time.Second
	// healthTimeout bounds the wait for health checks after an apply.
	healthTimeout = 2 * time.Minute
	// settleInterval is the time between two observations.
	settleInterval = time.Second
)

// Errors returned by Engine.
var (
	ErrInvalidName = errors.New("a stack name consists of up to 64 lowercase letters, digits, hyphens, and underscores")
	ErrNotFound    = errors.New("no such stack")
)

// BlockedError explains why the state of the repository does not permit an
// operation. The text is fit for users.
type BlockedError struct{ Reason string }

func (e *BlockedError) Error() string { return e.Reason }

// Docker reads the state of the container engine.
type Docker interface {
	List(ctx context.Context) ([]docker.Container, error)
	Inspect(ctx context.Context, id string) (docker.Detail, error)
}

// Config tells where the repository is.
type Config struct {
	// Directory is the absolute path of the local copy.
	Directory string
	// Branch is the branch that defines the desired state.
	Branch string
	// EnvFileDirs are absolute paths of directories outside the repository. A stack
	// may name files in them in env_file, by their absolute path, and nowhere else.
	// Without any, a stack uses files of the repository only.
	EnvFileDirs []string
	// SecretsDir is the absolute path of the directory to which the agent writes
	// the secrets of the stacks that have a secrets.yaml. It should be in memory.
	// Without it, such a stack is invalid.
	SecretsDir string
	// Secrets reads the values for those stacks. It is nil if the agent has no
	// access to a secret store.
	Secrets SecretReader
	// DockerSocket is the socket that Compose connects to.
	DockerSocket string
	// GitCommand and DockerCommand are the programs to run, by default "git" and
	// "docker".
	GitCommand, DockerCommand string
}

// Engine is safe for concurrent use.
type Engine struct {
	config  Config
	envDirs envDirs
	render  renderDir
	docker  Docker
	tracker *runs.Tracker

	// slot is held by the run that works with the repository. It keeps a sync
	// from changing files that Compose is reading, and memory use low.
	slot chan struct{}
	// settleTime is variable for tests.
	settleTime time.Duration
	// files protects the files of the repository against changes while they are
	// read.
	files sync.RWMutex

	mu       sync.Mutex
	syncedAt time.Time
	syncErr  error
}

// New returns an engine that records its runs with tracker.
func New(config Config, docker Docker, tracker *runs.Tracker) (*Engine, error) {
	if !filepath.IsAbs(config.Directory) {
		return nil, errors.New("the path of the configuration repository must be absolute")
	}
	if !validBranch.MatchString(config.Branch) || strings.Contains(config.Branch, "..") {
		return nil, fmt.Errorf("%q is not a valid branch name", config.Branch)
	}
	config.Directory = filepath.Clean(config.Directory)
	envDirs, err := openEnvDirs(config.Directory, config.EnvFileDirs)
	if err != nil {
		return nil, err
	}
	render, err := openRenderDir(config.Directory, config.SecretsDir)
	if err != nil {
		return nil, err
	}
	if render.configured != "" && envDirs.overlap(render.root) {
		return nil, fmt.Errorf("--secrets-dir %q overlaps with a directory of --env-file-dir", config.SecretsDir)
	}
	if config.GitCommand == "" {
		config.GitCommand = "git"
	}
	if config.DockerCommand == "" {
		config.DockerCommand = "docker"
	}
	return &Engine{config: config, envDirs: envDirs, render: render, docker: docker, tracker: tracker, slot: make(chan struct{}, 1), settleTime: settleTime}, nil
}

// name returns the name of the local copy, which is the target of a sync.
func (e *Engine) name() string { return filepath.Base(e.config.Directory) }

// SyncState relates the local copy to its remote.
type SyncState int

// States of the local copy.
const (
	SyncNever SyncState = iota
	SyncRunning
	SyncDone
	SyncDirty
	SyncFailed
)

// Status describes the repository.
type Status struct {
	// Repository is the address of the remote without credentials, or the name of
	// the directory.
	Repository string
	Branch     string
	Head       *Commit // nil if it cannot be read
	State      SyncState
	Message    string    // explains the state if it needs attention
	SyncedAt   time.Time // zero if there was no sync yet
	Stacks     int
	Drifted    *int // stacks that are not in sync; nil if unknown
}

// Status returns the current state of the repository. Problems of the repository
// are part of the result.
func (e *Engine) Status(ctx context.Context) (Status, error) {
	status := Status{Branch: e.config.Branch, Repository: e.name()}
	if address := e.remote(ctx); address != "" {
		status.Repository = remoteLabel(address)
	}
	// First, so that the result of a sync that ends right now is not missed.
	syncing := e.tracker.Running(runs.KindGitSync, e.name())
	e.mu.Lock()
	syncErr := e.syncErr
	status.SyncedAt = e.syncedAt
	e.mu.Unlock()

	head, err := e.head(ctx)
	if err == nil {
		status.Head = &head
		err = e.check(ctx)
	}
	switch {
	case ctx.Err() != nil:
		return Status{}, ctx.Err()
	case syncing:
		status.State = SyncRunning
	case errors.Is(err, errDirty):
		status.State, status.Message = SyncDirty, runs.Sentence(err.Error())
	case err != nil:
		status.State, status.Message = SyncFailed, runs.Sentence(err.Error())
	case syncErr != nil:
		status.State, status.Message = SyncFailed, runs.Sentence(syncErr.Error())
	case !status.SyncedAt.IsZero():
		status.State = SyncDone
	}
	if status.Head == nil {
		return status, nil
	}

	list, err := e.Stacks(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return Status{}, ctx.Err()
		}
		status.State, status.Message = SyncFailed, runs.Sentence(err.Error())
		return status, nil
	}
	status.Stacks = len(list.Stacks)
	if list.DockerAvailable {
		drifted := 0
		for _, stack := range list.Stacks {
			if stack.Drift != DriftInSync {
				drifted++
			}
		}
		status.Drifted = &drifted
	}
	return status, nil
}

// StackList is the state of all stacks.
type StackList struct {
	Stacks          []Stack
	DockerAvailable bool
	Revision        string
}

// Stacks compares all stacks with their containers.
func (e *Engine) Stacks(ctx context.Context) (StackList, error) {
	definitions, revision, err := e.definitions(ctx)
	if err != nil {
		return StackList{}, err
	}
	containers, err := e.containers(ctx, func(stack string) bool {
		definition, ok := definitions[stack]
		return ok && definition.invalid == nil
	})
	if ctx.Err() != nil {
		return StackList{}, ctx.Err()
	}
	list := StackList{Revision: revision, DockerAvailable: err == nil}
	for _, name := range slices.Sorted(maps.Keys(definitions)) {
		definition := definitions[name]
		stack := definition.summary()
		if definition.invalid == nil && list.DockerAvailable {
			stack, _ = definition.compare(containers[name])
		}
		list.Stacks = append(list.Stacks, stack)
	}
	return list, nil
}

// open returns the current commit, and the files and names of its stacks. The
// caller holds e.files for as long as it reads files.
func (e *Engine) open(ctx context.Context) (revision string, files tree, names []string, err error) {
	head, err := e.head(ctx)
	if err != nil {
		return "", tree{}, nil, err
	}
	if files, err = openTree(e.config.Directory); err != nil {
		return "", tree{}, nil, err
	}
	files.envDirs, files.render = e.envDirs, e.render
	names, files.classes, err = files.stackNames()
	return head.SHA, files, names, err
}

// Classes tells what the stacks are for, as far as nodekeep.yaml says so. For
// every other stack, and for one that is not in the repository, the name
// decides: see stackclass.Default.
func (e *Engine) Classes() (stackclass.Classes, error) {
	e.files.RLock()
	defer e.files.RUnlock()
	files, err := openTree(e.config.Directory)
	if err != nil {
		return nil, err
	}
	_, classes, err := files.listed()
	return classes, err
}

// definitions reads all stacks in the local copy, including invalid ones.
func (e *Engine) definitions(ctx context.Context) (definitions map[string]definition, revision string, err error) {
	e.files.RLock()
	defer e.files.RUnlock()
	revision, files, names, err := e.open(ctx)
	if err != nil {
		return nil, "", err
	}
	definitions = make(map[string]definition, len(names))
	for _, name := range names {
		// Reading a stack is bounded, but there may be many of them.
		if err := ctx.Err(); err != nil {
			return nil, "", err
		}
		stack := files.definition(name)
		// Only an apply needs the values. Together, those of all stacks could take
		// more memory than the agent has.
		stack.secrets = nil
		definitions[name] = stack
	}
	if err := e.committed(ctx, definitions); err != nil {
		return nil, "", err
	}
	return definitions, revision, nil
}

// definition reads one stack in the local copy. It may be invalid.
func (e *Engine) definition(ctx context.Context, name string) (stack definition, revision string, err error) {
	stack, revision, _, err = e.definitionWith(ctx, name, nil)
	return stack, revision, err
}

// definitionWith is like definition, and calls read with the stack before
// anybody can change the files again, so that what read finds in them belongs to
// the same commit as the definition. It returns what read returns.
func (e *Engine) definitionWith(ctx context.Context, name string, read func(definition) ([]byte, error)) (stack definition, revision string, content []byte, err error) {
	if !ValidName(name) {
		return definition{}, "", nil, ErrInvalidName
	}
	e.files.RLock()
	defer e.files.RUnlock()
	revision, files, names, err := e.open(ctx)
	if err != nil {
		return definition{}, "", nil, err
	}
	if !slices.Contains(names, name) {
		return definition{}, "", nil, ErrNotFound
	}
	stacks := map[string]definition{name: files.definition(name)}
	if err := e.committed(ctx, stacks); err != nil {
		return definition{}, "", nil, err
	}
	if read != nil {
		if content, err = read(stacks[name]); err != nil {
			return definition{}, "", nil, err
		}
	}
	return stacks[name], revision, content, nil
}

// containers returns the containers of the wanted Compose projects by project.
func (e *Engine) containers(ctx context.Context, wanted func(stack string) bool) (map[string][]observed, error) {
	list, err := e.docker.List(ctx)
	if err != nil {
		return nil, err
	}
	result := map[string][]observed{}
	var (
		mu       sync.Mutex
		wg       sync.WaitGroup
		firstErr error
	)
	slots := make(chan struct{}, inspectWorkers)
	for _, container := range list {
		if container.Stack == "" || !wanted(container.Stack) {
			continue
		}
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			detail, err := e.docker.Inspect(ctx, container.ID)
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				result[container.Stack] = append(result[container.Stack], observed{name: container.Name, service: container.Service, Detail: detail})
			case errors.Is(err, docker.ErrNotFound):
				// Removed since it was listed.
			case firstErr == nil:
				firstErr = err
			}
		})
	}
	wg.Wait()
	return result, firstErr
}

// Diff is the detailed comparison of one stack.
type Diff struct {
	Stack    Stack
	Revision string
	Services []ServiceDiff
}

// Diff compares one stack. It returns docker.ErrUnavailable if the engine cannot
// be reached. An invalid definition is part of the result.
func (e *Engine) Diff(ctx context.Context, name string) (Diff, error) {
	definition, revision, err := e.definition(ctx, name)
	if err != nil {
		return Diff{}, err
	}
	diff := Diff{Revision: revision, Stack: definition.summary()}
	if definition.invalid != nil {
		return diff, nil
	}
	containers, err := e.containers(ctx, func(stack string) bool { return stack == name })
	if err != nil {
		return Diff{}, err
	}
	diff.Stack, diff.Services = definition.compare(containers[name])
	return diff, nil
}

// exclusive waits until no other run uses the repository and then calls job.
func (e *Engine) exclusive(ctx context.Context, log *runs.Log, job runs.Job) (runs.Result, error) {
	select {
	case e.slot <- struct{}{}:
	default:
		log.Info("Waiting for another run to finish")
		select {
		case e.slot <- struct{}{}:
		case <-ctx.Done():
			return runs.Result{}, ctx.Err()
		}
	}
	defer func() { <-e.slot }()
	return job(ctx, log)
}

// Sync starts a run that updates the local copy. It returns runs.ErrBusy if
// there is one already.
func (e *Engine) Sync(initiator string) (runs.Run, error) {
	return e.tracker.Start(runs.Run{Kind: runs.KindGitSync, Target: e.name(), Actor: initiator}, syncTimeout,
		func(ctx context.Context, log *runs.Log) (runs.Result, error) {
			result, err := e.exclusive(ctx, log, e.sync)
			e.mu.Lock()
			defer e.mu.Unlock()
			if e.syncErr = err; err == nil {
				e.syncedAt = time.Now().UTC()
			}
			return result, err
		})
}

// Apply starts a run that brings a stack to its desired state. If expected is
// not empty, it must be the current commit. Problems that are known in advance
// are returned as an error, and nothing is started. That includes runs.ErrBusy.
func (e *Engine) Apply(ctx context.Context, name, expected, initiator string) (runs.Run, error) {
	stack, revision, err := e.definition(ctx, name)
	if err != nil {
		return runs.Run{}, err
	}
	if stack.invalid != nil {
		return runs.Run{}, &BlockedError{runs.Sentence(stack.invalid.Error())}
	}
	if err := e.applicable(ctx, revision, expected); err != nil {
		return runs.Run{}, err
	}
	return e.tracker.Start(runs.Run{Kind: runs.KindStackApply, Target: name, Actor: initiator, CommitSHA: revision}, applyTimeout,
		func(ctx context.Context, log *runs.Log) (runs.Result, error) {
			return e.exclusive(ctx, log, func(ctx context.Context, log *runs.Log) (runs.Result, error) {
				return e.apply(ctx, log, name, revision)
			})
		})
}

// applicable checks that the files match the commit that the user has seen.
func (e *Engine) applicable(ctx context.Context, current, expected string) error {
	if expected != "" && current != expected {
		return &BlockedError{fmt.Sprintf("The configuration has moved from %s to %s. Review the changes again.", shortSHA(expected), shortSHA(current))}
	}
	if err := e.check(ctx); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return &BlockedError{runs.Sentence(err.Error())}
	}
	return nil
}

// settled compares a stack once its containers had time to fail or to become
// healthy. It does not wait for a stack that differs from its definition.
func (e *Engine) settled(ctx context.Context, log *runs.Log, name string) (Diff, error) {
	start, waiting := time.Now(), false
	for {
		diff, err := e.Diff(ctx, name)
		if err != nil || diff.Stack.Drift == DriftDrifted || diff.Stack.Drift == DriftMissing {
			return diff, err
		}
		elapsed := time.Since(start)
		if elapsed >= e.settleTime && diff.Stack.starting == 0 {
			return diff, nil
		}
		if elapsed >= healthTimeout {
			log.Warn("Some containers have not passed their health check yet")
			return diff, nil
		}
		if diff.Stack.starting > 0 && !waiting {
			waiting = true
			log.Info("Waiting for health checks")
		}
		select {
		case <-ctx.Done():
			return Diff{}, ctx.Err()
		case <-time.After(settleInterval):
		}
	}
}

func (e *Engine) apply(ctx context.Context, log *runs.Log, name, revision string) (runs.Result, error) {
	// The run may have waited for a sync.
	stack, current, err := e.definition(ctx, name)
	if err = cmp.Or(err, stack.invalid); err != nil {
		return runs.Result{}, err
	}
	if err := e.applicable(ctx, current, revision); err != nil {
		return runs.Result{}, err
	}

	// Compose reads the file with the secrets when it is asked about the stack,
	// so the file comes first.
	var sources []renderSource
	if stack.render != nil {
		if sources, err = e.renderSecrets(ctx, &stack); err != nil {
			return runs.Result{}, err
		}
		log.Info("Wrote %s from the secret store for the containers", runs.Count(len(stack.render.entries), "secret value", "secret values"))
	}
	redactor := stack.redactor()
	if err := e.confirm(ctx, stack, redactor); err != nil {
		return runs.Result{}, err
	}
	log.Info("Applying %s at commit %s", name, shortSHA(revision))
	err = e.compose(stack, redactor, composeTimeout, "up", "--detach", "--no-build", "--remove-orphans", "--").Stream(ctx, func(line string) string {
		line = redactor.Text(line)
		log.Info("%s", line)
		return line
	})
	if err != nil {
		return runs.Result{}, err
	}
	if stack.render != nil {
		// Only now do the containers run with what was written.
		if err := e.recordRender(&stack, revision, sources); err != nil {
			slog.Warn("cannot note the rendered secrets of a stack", "stack", name, "error", err)
		}
	}

	// Compose reports success once the containers were started. Look at them too.
	diff, err := e.settled(ctx, log, name)
	if err != nil {
		slog.Warn("cannot observe a stack after applying it", "stack", name, "error", err)
		return runs.Result{}, errors.New("the stack was applied, but its state could not be checked")
	}
	switch diff.Stack.Drift {
	case DriftInSync:
		log.Info("All services match the configuration")
		return runs.Result{Summary: fmt.Sprintf("In sync with %s, %d of %d containers running", shortSHA(revision), diff.Stack.Running, diff.Stack.Total)}, nil
	case DriftFailed:
		return runs.Result{}, errors.New(diff.Stack.Message)
	default:
		return runs.Result{}, errors.New("the containers still differ from the configuration")
	}
}
