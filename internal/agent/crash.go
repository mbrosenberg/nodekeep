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
	"github.com/mbrosenberg/nodekeep/internal/agent/change"
	"github.com/mbrosenberg/nodekeep/internal/agent/command"
	"github.com/mbrosenberg/nodekeep/internal/agent/compose"
	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/platform"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	"github.com/mbrosenberg/nodekeep/internal/agent/vault"
	"github.com/mbrosenberg/nodekeep/internal/text"
)

const (
	// maxCrashes, maxCrashLines, and maxCrashBytes bound what a run keeps of the containers that
	// did not start.
	maxCrashes    = 10
	maxCrashLines = 200
	maxCrashBytes = 64 << 10
)

// crashed is a container that did not start, with all that it has said.
type crashed struct {
	docker.Ending
	lines []docker.LogLine
	// architecture is for which processors its image is made, if that may be the reason.
	architecture string
}

// examine finds the containers that are the reason of an error in a run which began at since, and
// keeps their last lines. It is nil if there are none.
func (s *service) examine(ctx context.Context, since time.Time, cause error) change.Describe {
	found := s.crashed(ctx, cause)
	if len(found) == 0 {
		return nil
	}
	for i := range found {
		item := &found[i]
		if strings.Contains(item.Error, "exec format error") {
			item.architecture = s.architecture(ctx, item.ImageID)
		}
		_, err := s.Docker.Logs(ctx, item.ID, docker.LogQuery{Tail: maxCrashLines, Since: since}, func(line docker.LogLine) error {
			item.lines = append(item.lines, line)
			if item.architecture == "" && strings.Contains(line.Message, "exec format error") {
				item.architecture = s.architecture(ctx, item.ImageID)
			}
			return nil
		})
		if err != nil {
			slog.Warn("cannot read the last lines of a container", "container", item.Name, "error", err)
		}
	}
	return func(ctx context.Context) ([]store.Crash, error) { return s.describeCrashes(ctx, found) }
}

func (s *service) architecture(ctx context.Context, image string) string {
	name, err := s.Docker.Architecture(ctx, image)
	if err != nil {
		slog.Warn("cannot find out for which processors an image is made", "error", err)
	}
	return name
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
	switch named := strings.Contains(problem, ending.Name); {
	case ending.Error != "":
		return named || strings.Contains(problem, ending.Error)
	case ending.Unhealthy, ending.State == "restarting", ending.Restarts > 0:
		return named || ending.StartedAt.After(since)
	case ending.State == "exited", ending.State == "dead":
		return ending.ExitCode != 0 && (named || ending.FinishedAt.After(since))
	}
	return false
}

// describeCrashes returns what a run stores of containers that did not start. If the values that
// have to stay secret are not known, there are no lines, and an error.
func (s *service) describeCrashes(ctx context.Context, found []crashed) ([]store.Crash, error) {
	own, problem := s.platformValues(ctx)
	var problems []error
	var list []store.Crash
	for _, item := range found {
		_, isService := platform.Find(item.Stack)
		secrets, err := append(slices.Clone(own), secretsIn(item.Environment)...), problem
		if err == nil && item.Stack != "" && !isService {
			for _, path := range []string{vault.App(item.Stack), vault.Access(item.Stack)} {
				values, failed := s.Platform.Vault.Values(ctx, path)
				secrets, err = slices.AppendSeq(secrets, maps.Values(values)), errors.Join(err, failed)
			}
		}
		crash := item.describe(command.NewRedactor(secrets))
		if crash.Missing != "" {
			// It comes from the secrets of an app, unless Nodekeep itself decides about it.
			if isService || item.Stack == "" || !compose.ValidVariable(crash.Missing) || platform.ForSignOn(crash.Missing) || crash.Missing == apps.HostVariable {
				crash.Missing = ""
			} else {
				crash.Hint = "Give it a value, and try again."
			}
		}
		if err != nil {
			crash.Lines, crash.Hint = nil, "Its last lines may contain secrets, and OpenBao does not answer. So Nodekeep did not keep them."
			problems = append(problems, err)
		}
		list = append(list, crash)
	}
	return list, errors.Join(problems...)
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

// secretName matches the name of a variable whose value is probably a secret.
var secretName = regexp.MustCompile(`(?i)pass|secret|token|key|credential|private|auth|salt|cookie|session|dsn|pwd`)

// secretsIn returns the values in the environment of a container that nobody may see. A Compose
// file can have some that are not in OpenBao. Other settings, such as a title, stay, because the
// lines would make no sense without them.
func secretsIn(environment map[string]string) []string {
	var secrets []string
	for name, value := range environment {
		if secretName.MatchString(name) {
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

// describe finds the reason, and returns the lines without the secrets.
func (c crashed) describe(redactor command.Redactor) store.Crash {
	crash := store.Crash{ContainerID: c.ID, StartedAt: c.StartedAt, Restarts: c.Restarts, Container: c.Name, Workload: c.Stack, Service: c.Service}
	clean := func(line string) string { return text.Clean(redactor.Clean(line)) }
	indented := func(line string) bool { return strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t") }
	follows := false
	for _, line := range c.lines {
		message := clean(line.Message)
		if message == "" {
			continue
		}
		missing := c.missing(message)
		// The lines below an error often tell where in the program it has happened.
		problem := missing != "" || problemLine.MatchString(message) || follows && indented(line.Message)
		follows = problem
		crash.Lines = append(crash.Lines, crashLine(line.Time, message, problem))
		if missing != "" {
			crash.Missing = missing
		}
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
	takenPort = regexp.MustCompile(`:(\d+)(?: failed)?: (?:port is already allocated|bind: address already in use)`)
	// aVariable matches a name that looks like the one of a variable. Other names in capitals have
	// no underscore, or are those of errors and libraries.
	aVariable  = regexp.MustCompile(`\b[A-Z][A-Z0-9]*(?:_[A-Z0-9]+)+\b`)
	noVariable = regexp.MustCompile(`^(?:ERR|E|GLIBC|GLIBCXX|CXXABI)_|_(?:ERROR|FOUND|FAILED|EXCEPTION)$`)
	// isMissing matches the words with which a program says that it needs a variable. It has to
	// follow the name soon, and comesFirst has to be right in front of it.
	isMissing  = regexp.MustCompile(`(?i)^[^A-Za-z0-9]{0,4}(?:(?:environment|env|variable|var|is|are|was|has|been|must|may|can|could|value|be|a)[^A-Za-z0-9]{1,3}){0,6}(?:missing|required|unset|undefined|empty|blank|not[ -](?:set|defined|provided|specified|given|found|empty|be (?:empty|blank))|cannot be (?:empty|blank)|cannot (?:empty|blank)|set|defined|provided|specified|unbound variable|parameter not set)\b`)
	needsValue = regexp.MustCompile(`(?i)\bmust\b`)
	comesFirst = regexp.MustCompile(`(?i)(?:\b(?:missing|required|undefined|unset|empty|set|provide|specify|define|need|needs|requires|no value for)\b[^A-Za-z0-9]{1,3}(?:(?:the|a|an|required|environment|env|variables?|vars?|value|for|of|parameter|setting)[^A-Za-z0-9]{1,4}){0,6}|KeyError: ['"]?)$`)
	// goesOn matches a line that is only a hint, because the program does without the value.
	goesOn = regexp.MustCompile(`(?i)\b(?:default|defaults|defaulting|optional|ignored|ignoring|disabled|skipping|instead)\b`)
)

// missing returns the variable without which the container does not start, if a line says so.
func (c crashed) missing(line string) string {
	if goesOn.MatchString(line) {
		return ""
	}
	for _, place := range aVariable.FindAllStringIndex(line, -1) {
		name, before, after := line[place[0]:place[1]], line[:place[0]], line[place[1]:]
		if c.Environment[name] != "" || noVariable.MatchString(name) {
			continue
		}
		if says := isMissing.FindString(after); says != "" {
			// "DEBUG_MODE is set" is no problem, and "DEBUG_MODE must be set" is one.
			last := strings.ToLower(says[strings.LastIndexAny(says, " -")+1:])
			positive := slices.Contains([]string{"set", "defined", "provided", "specified"}, last) && !strings.Contains(strings.ToLower(says), "not")
			if !positive || needsValue.MatchString(says) {
				return name
			}
			continue
		}
		if comesFirst.MatchString(before) {
			return name
		}
	}
	return ""
}

// reason says why the container did not start, and what to do about it. The rest of the sentence
// is in front of it. missing is the variable that the container has asked for, or empty.
func (c crashed) reason(missing string) (reason, hint string) {
	const look = "Its last lines tell more."
	switch port := takenPort.FindStringSubmatch(c.Error); {
	case c.OutOfMemory && c.MemoryLimit > 0:
		return "it needed more memory than its limit of " + text.Size(c.MemoryLimit), "Raise its memory limit."
	case c.OutOfMemory:
		return "the node had no memory left", "Stop something else, or give the node more memory."
	case port != nil:
		return "port " + port[1] + " of the node is in use", "Take the port out of its Compose file, or stop what uses it."
	case c.architecture != "" && c.architecture != runtime.GOARCH:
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
