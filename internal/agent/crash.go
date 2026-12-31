package agent

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/url"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/apps"
	"github.com/mbrosenberg/nodekeep/internal/agent/command"
	"github.com/mbrosenberg/nodekeep/internal/agent/compose"
	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/platform"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	"github.com/mbrosenberg/nodekeep/internal/agent/vault"
	"github.com/mbrosenberg/nodekeep/internal/agent/wait"
	"github.com/mbrosenberg/nodekeep/internal/text"
)

const (
	// maxCrashes, maxCrashLines, and maxCrashBytes bound what a run keeps of the containers that
	// did not start.
	maxCrashes    = 10
	maxCrashLines = 200
	maxCrashBytes = 64 << 10
	// secretsPause is how long the agent waits before it asks OpenBao once more.
	secretsPause = time.Second
)

// crashed is a container that did not start, with all that it has said.
type crashed struct {
	docker.Ending
	lines []docker.LogLine
	// architecture is for which processors its image is made, if that may be the reason.
	architecture string
}

// badFormat is the error of Linux for a program that is made for other processors.
const badFormat = "exec format error"

// examine finds out which containers are the reason of an error in a run which began at since, and
// why. The run must not have gone back yet.
func (s *service) examine(ctx context.Context, since time.Time, cause error) []store.Crash {
	found := s.crashed(ctx, cause)
	if len(found) == 0 {
		return nil
	}
	// Without the secrets, there are no lines, so they come first.
	secrets, err := s.secretsOf(ctx, found)
	if err != nil && wait.For(ctx, secretsPause) == nil {
		secrets, err = s.secretsOf(ctx, found)
	}
	if err != nil {
		slog.Warn("cannot find out what is secret in the last lines of containers", "error", err)
	}
	for i := range found {
		s.listen(ctx, &found[i], since)
	}
	redactor := command.NewRedactor(secrets.values)
	var crashes []store.Crash
	for _, item := range found {
		crash := item.describe(ctx, redactor)
		if crash.Missing != "" {
			crash.Missing, crash.Hint = item.canGet(crash.Missing, secrets.names[item.Stack])
		}
		if err != nil {
			crash.Lines, crash.Missing, crash.Hint = nil, "", "Its last lines may contain secrets, and OpenBao does not answer. So Nodekeep did not keep them."
		}
		crashes = append(crashes, crash)
	}
	return crashes
}

// listen reads the last lines of a container, and what else Docker knows about them.
func (s *service) listen(ctx context.Context, item *crashed, since time.Time) {
	wrong := strings.Contains(item.Error, badFormat)
	_, err := s.Docker.Logs(ctx, item.ID, docker.LogQuery{Tail: maxCrashLines, Since: since}, func(line docker.LogLine) error {
		item.lines = append(item.lines, line)
		wrong = wrong || strings.Contains(line.Message, badFormat)
		return nil
	})
	if err != nil {
		slog.Warn("cannot read the last lines of a container", "container", item.Name, "error", err)
	}
	if !wrong {
		return
	}
	image, err := s.Docker.Image(ctx, item.ImageID)
	if err != nil {
		slog.Warn("cannot find out for which processors an image is made", "container", item.Name, "error", err)
	}
	// The image can say anything, and this becomes a part of a sentence of Nodekeep.
	if architecture.MatchString(image.Architecture) {
		item.architecture = image.Architecture
	}
}

// canGet returns the variable that a container has asked for if its app can get a value for it, or
// else what to do. secrets are the names of those that the app has.
func (c crashed) canGet(variable string, secrets map[string]bool) (missing, hint string) {
	_, isService := platform.Find(c.Stack)
	switch {
	case isService, c.Stack == "", !compose.ValidVariable(variable), platform.ForSignOn(variable), variable == platform.EmailPassword, variable == apps.HostVariable:
		// Nodekeep itself decides about it.
		return "", lookAtLines
	case secrets[variable]:
		// It may be there for another service only, and an image could ask for it to get it.
		return "", fmt.Sprintf("The app has a secret with this name, but %s does not get it. If it should, write %s: ${%s} in the Compose file.", c.Service, variable, variable)
	}
	return variable, ""
}

// crashed returns the containers that an error is about.
func (s *service) crashed(ctx context.Context, cause error) []crashed {
	var found []crashed
	add := func(id string, failed func(docker.Ending) bool) {
		if len(found) == maxCrashes || slices.ContainsFunc(found, func(item crashed) bool { return item.ID == id }) {
			return
		}
		ending, err := s.Docker.Ending(ctx, id)
		if err != nil {
			slog.Warn("cannot find out how a container has ended", "error", err)
		} else if failed == nil || failed(ending) {
			found = append(found, crashed{Ending: ending})
		}
	}
	eachCause(cause, func(err error) {
		switch err := err.(type) { //nolint:errorlint // It looks at each error in the chain.
		case docker.StartError:
			add(err.ID, nil)
		case compose.StartError:
			// Compose does not say which containers have failed.
			containers, problem := s.containersOf(ctx, err.Stack)
			if problem != nil {
				slog.Warn("cannot find out which containers have failed", "error", problem)
			}
			for _, container := range containers {
				add(container.ID, func(ending docker.Ending) bool { return failedSince(ending, err.Since, err.Error()) })
			}
		}
	})
	return found
}

// eachCause calls visit for an error and for all that are behind it.
func eachCause(err error, visit func(error)) {
	if err == nil {
		return
	}
	visit(err)
	switch err := err.(type) { //nolint:errorlint // It looks at each error in the chain.
	case interface{ Unwrap() []error }:
		for _, err := range err.Unwrap() {
			eachCause(err, visit)
		}
	case interface{ Unwrap() error }:
		eachCause(err.Unwrap(), visit)
	}
}

// failedSince reports whether a container is a reason why Compose, which has begun at since, has
// ended with an error. Another container of the app may have been broken before, and one that waits
// for a broken one has done nothing wrong.
func failedSince(ending docker.Ending, since time.Time, problem string) bool {
	// Docker and Nodekeep can round the same moment in another way.
	since = since.Add(-time.Second)
	switch named := mentions(problem, ending.Name); {
	case ending.Error != "":
		return named || strings.Contains(problem, ending.Error)
	case ending.Unhealthy, ending.State == "restarting":
		return named || ending.StartedAt.After(since)
	case ending.State == "exited", ending.State == "dead":
		return ending.ExitCode != 0 && (named || ending.FinishedAt.After(since))
	}
	// It runs. Docker counts for ever how often it has started it again.
	return ending.Restarts > 0 && ending.StartedAt.After(since)
}

// mentions reports whether a text has the name of a container, and not only as a part of another one.
func mentions(problem, container string) bool {
	found, err := regexp.MatchString(`(?:^|[^A-Za-z0-9_.-])`+regexp.QuoteMeta(container)+`(?:$|[^A-Za-z0-9_.-]|\.(?:$|[^A-Za-z0-9_.-]))`, problem)
	return err == nil && found
}

// knownSecrets are the values that nobody may see in the last lines of containers, and the names of
// those that each app has.
type knownSecrets struct {
	values []string
	names  map[string]map[string]bool
}

// secretsOf returns what is secret for containers: all of Nodekeep itself, of their apps, and in
// their environments. They are for all containers, because one can write what belongs to another.
func (s *service) secretsOf(ctx context.Context, found []crashed) (knownSecrets, error) {
	all := knownSecrets{names: map[string]map[string]bool{}}
	var problem error
	all.values, problem = s.platformValues(ctx)
	for _, item := range found {
		all.values = append(all.values, secretsIn(item.Environment)...)
		if _, isService := platform.Find(item.Stack); isService || item.Stack == "" || all.names[item.Stack] != nil {
			continue
		}
		names := map[string]bool{}
		all.names[item.Stack] = names
		for _, path := range []string{vault.App(item.Stack), vault.Access(item.Stack)} {
			values, err := s.Platform.Vault.Values(ctx, path)
			problem = errors.Join(problem, err)
			for name, value := range values {
				names[name], all.values = true, append(all.values, value)
			}
		}
	}
	return all, problem
}

// crashesOf says why containers do not work whose last start was in a run that has found the
// reason. The key is the name of the container.
func (s *service) crashesOf(ctx context.Context, containers []docker.Container) map[string]string {
	reasons := map[string]string{}
	for _, container := range containers {
		if problemWith(container) == "" {
			continue
		}
		crash, err := s.Store.LastCrash(ctx, container.ID)
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		var ending docker.Ending
		if err == nil {
			ending, err = s.Docker.Ending(ctx, container.ID)
		}
		if err != nil {
			slog.Warn("cannot find out why a container did not start", "container", container.Name, "error", err)
			continue
		}
		// Docker counts from zero after each start that somebody has asked for.
		if ending.StartedAt.Truncate(time.Microsecond).Equal(crash.StartedAt) || crash.Restarts > 0 && ending.Restarts >= crash.Restarts {
			reasons[container.Name] = crash.Reason + "."
		}
	}
	return reasons
}

// platformValues returns all secrets of Nodekeep itself.
func (s *service) platformValues(ctx context.Context) ([]string, error) {
	paths, err := s.Platform.Vault.List(ctx)
	if errors.Is(err, vault.ErrNotReady) {
		return nil, nil // Nothing is in OpenBao before it is set up.
	}
	if err != nil {
		return nil, err
	}
	var list []string
	for _, path := range paths {
		if !strings.HasPrefix(path, vault.ScopePlatform+"/") {
			continue
		}
		values, err := s.Platform.Vault.Values(ctx, path)
		if err != nil {
			return nil, err
		}
		list = slices.AppendSeq(list, maps.Values(values))
	}
	return list, nil
}

// secretsIn returns the values in the environment of a container that nobody may see. A Compose
// file can have some that are not in OpenBao. Other settings, such as a title, stay, because the
// lines would make no sense without them.
func secretsIn(environment map[string]string) []string {
	var secrets []string
	for name, value := range environment {
		if apps.IsSecret(name) {
			secrets = append(secrets, value)
		}
		if address, err := url.Parse(value); err == nil && address.User != nil {
			if password, ok := address.User.Password(); ok {
				secrets = append(secrets, password)
			}
		}
	}
	return secrets
}

// describe finds the reason, and returns the lines without the secrets. Once ctx has ended, it does
// not look for a missing variable any more, because the run has to go back.
func (c crashed) describe(ctx context.Context, redactor command.Redactor) store.Crash {
	crash := store.Crash{ContainerID: c.ID, StartedAt: c.StartedAt, Restarts: c.Restarts, Container: c.Name, Workload: c.Stack, Service: c.Service}
	clean := func(line string) string { return text.Clean(redactor.Clean(line)) }
	indented := func(line string) bool { return strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t") }
	follows := false
	var asks request
	for _, line := range c.lines {
		message := clean(line.Message)
		if message == "" {
			continue
		}
		// The lines below an error often tell where in the program it has happened.
		detail := follows && indented(line.Message)
		problem := ctx.Err() == nil && asks.read(c.Environment, message, detail) || problemLine.MatchString(message) || detail
		follows = problem
		crash.Lines = append(crash.Lines, crashLine(line.Time, message, problem))
	}
	if c.endedItself() {
		crash.Missing = asks.variable
	}
	if c.Unhealthy {
		for _, line := range strings.Split(c.Check, "\n") {
			if line = clean(line); line != "" {
				crash.Lines = append(crash.Lines, crashLine(c.CheckedAt, "health check: "+line, true))
			}
		}
	}
	end := c.FinishedAt
	if c.Error != "" {
		crash.Lines = append(crash.Lines, crashLine(end, "Docker: "+clean(c.Error), true))
	} else if c.State != "running" {
		crash.Lines = append(crash.Lines, crashLine(end, fmt.Sprintf("the container ended with code %d", c.ExitCode), false))
	}
	crash.Lines = lastLines(crash.Lines)
	reason, hint := c.reason(crash.Missing)
	crash.Reason, crash.Hint = c.Name+" did not start: "+reason, hint
	return crash
}

func crashLine(at time.Time, message string, problem bool) store.Line {
	line := store.Line{Time: at, Level: store.LevelInfo, Text: message}
	if problem {
		line.Level = store.LevelError
	}
	return line
}

// lastLines returns as many of the last lines as a run may keep.
func lastLines(lines []store.Line) []store.Line {
	size := 0
	for i := len(lines) - 1; i >= 0; i-- {
		if size += len(lines[i].Text); size > maxCrashBytes || len(lines)-i > maxCrashLines {
			return lines[i+1:]
		}
	}
	return lines
}

var (
	takenPort    = regexp.MustCompile(`:(\d{1,5})(?: failed)?: (?:port is already allocated|bind: address already in use)`)
	architecture = regexp.MustCompile(`^[a-z0-9]{1,16}$`)
)

const lookAtLines = "Its last lines tell more."

// foreign reports whether the image is made for other processors.
func (c crashed) foreign() bool { return c.architecture != "" && c.architecture != runtime.GOARCH }

// endedItself reports whether the program has ended for a reason of its own, so that its last lines
// say why. One that runs did without whatever it has asked for.
func (c crashed) endedItself() bool {
	return !c.OutOfMemory && !c.Unhealthy && !c.foreign() && c.Error == "" && (c.State == "exited" || c.State == "dead" || c.State == "restarting" || c.Restarts > 0)
}

// reason says why the container did not start, and what to do about it. The rest of the sentence
// is in front of it. missing is the variable that the container has asked for, or empty.
func (c crashed) reason(missing string) (reason, hint string) {
	const look = lookAtLines
	switch port := takenPort.FindStringSubmatch(c.Error); {
	case c.OutOfMemory && c.MemoryLimit > 0:
		return "it needed more memory than its limit of " + text.Size(c.MemoryLimit), "Raise its memory limit."
	case c.OutOfMemory:
		return "the node had no memory left", "Stop something else, or give the node more memory."
	case port != nil:
		return "port " + port[1] + " of the node is in use", "Take the port out of its Compose file, or stop what uses it."
	case c.foreign():
		return "its image is made for " + c.architecture + ", and this node is " + runtime.GOARCH, "Choose an image for " + runtime.GOARCH + "."
	case missing != "":
		return missing + " is missing", look
	case c.Error != "":
		return "Docker cannot run it", look
	case c.Unhealthy:
		return "its health check fails", look
	case c.State == "running" && c.Restarts > 0, c.State == "restarting" && c.ExitCode == 0:
		return "it ends again and again", look
	case c.State == "restarting":
		return fmt.Sprintf("it ends with code %d again and again", c.ExitCode), look
	case c.State == "running", c.State == "created", c.State == "paused":
		return "it was not ready in time", look
	}
	return fmt.Sprintf("it ended with code %d", c.ExitCode), look
}
