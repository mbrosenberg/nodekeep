package agent

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mbrosenberg/nodekeep/internal/agent/apps"
	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/metrics"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	"github.com/mbrosenberg/nodekeep/internal/agent/system"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/internal/text"
)

// maxTail bounds how many old lines a stream of logs begins with.
const maxTail = 5000

func (s *service) GetContainer(ctx context.Context, req *connect.Request[nodekeepv1.GetContainerRequest]) (*connect.Response[nodekeepv1.GetContainerResponse], error) {
	name := req.Msg.GetName()
	containers, err := s.Docker.List(ctx)
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(containers, func(c docker.Container) bool { return c.Name == name })
	if i < 0 {
		return nil, docker.ErrNotFound
	}
	s.Docker.AddUsage(ctx, containers[i:i+1])
	container := containers[i]
	detail, err := s.Docker.Inspect(ctx, container.ID)
	if err != nil {
		return nil, err
	}
	response := &nodekeepv1.GetContainerResponse{
		Container: containersToProto(containers[i : i+1])[0], CanStop: true, ImageDigest: imageDigest(detail),
		Restarts: int32(detail.Restarts), RestartPolicy: detail.RestartPolicy, //nolint:gosec // Docker counts up from zero.
		Problem: problemOf(container, detail), Isolation: isolation(detail.Confinement),
	}
	hosted, services, _, err := s.group(ctx, containers)
	if err != nil {
		return nil, err
	}
	for _, w := range append(hosted, services...) {
		if w.name == container.Stack {
			response.Workload, response.WorkloadTitle, response.Service = w.name, w.title, container.Service
			response.Platform, response.CanStop = w.service != nil, w.canStop()
		}
	}
	if !detail.StartedAt.IsZero() {
		response.StartTime = timestamppb.New(detail.StartedAt)
	}
	for _, mount := range detail.Mounts {
		response.Mounts = append(response.Mounts, &nodekeepv1.Mount{Target: mount.Target, Path: mount.Path, Volume: mount.Volume, ReadOnly: mount.ReadOnly})
	}
	for _, address := range detail.Addresses {
		response.Networks = append(response.Networks, &nodekeepv1.ContainerNetwork{Name: address.Network, Address: address.IP})
	}
	secrets, err := s.secretVariables(ctx, container)
	if err != nil {
		return nil, err
	}
	for _, key := range detail.EnvKeys {
		origin := nodekeepv1.EnvironmentOrigin_ENVIRONMENT_ORIGIN_COMPOSE
		if slices.Contains(secrets, key) {
			origin = nodekeepv1.EnvironmentOrigin_ENVIRONMENT_ORIGIN_SECRET
		} else if slices.Contains(detail.ImageEnvKeys, key) {
			origin = nodekeepv1.EnvironmentOrigin_ENVIRONMENT_ORIGIN_IMAGE
		}
		response.Environment = append(response.Environment, &nodekeepv1.Environment{Name: key, Origin: origin})
	}
	return connect.NewResponse(response), nil
}

// secretVariables returns the names of the variables of a container whose values come from
// OpenBao.
func (s *service) secretVariables(ctx context.Context, container docker.Container) ([]string, error) {
	if len(container.Secrets) == 0 {
		return nil, nil
	}
	app, _, err := s.Apps.Load(ctx, container.Stack)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	file, err := apps.Parse(app.Compose)
	if err != nil {
		return nil, err
	}
	names := file.SecretVariables(container.Service)
	if _, all := file.Uses(container.Service); all {
		names = slices.AppendSeq(names, maps.Keys(container.Secrets))
	}
	return names, nil
}

// imageDigest returns the digest under which registries know the image, if there is one.
func imageDigest(detail docker.Detail) string {
	if len(detail.ImageDigests) > 0 {
		return detail.ImageDigests[0]
	}
	return detail.ImageID
}

// problemOf says why a container does not work, for the causes that Docker knows.
func problemOf(container docker.Container, detail docker.Detail) *nodekeepv1.Problem {
	problem := func(solution nodekeepv1.ProblemSolution, title, format string, args ...any) *nodekeepv1.Problem {
		return &nodekeepv1.Problem{Title: title, Text: fmt.Sprintf(format, args...), Solution: solution}
	}
	const configuration, logs = nodekeepv1.ProblemSolution_PROBLEM_SOLUTION_CONFIGURATION, nodekeepv1.ProblemSolution_PROBLEM_SOLUTION_LOGS
	title := strings.TrimSuffix(problemWith(container), ".")
	stopped := container.State == "exited" || container.State == "dead" || container.State == "restarting"
	switch {
	case detail.OutOfMemory && stopped || detail.OutOfMemory && detail.Restarts > 0:
		return problem(configuration, container.Name+" needed more memory than it may use", "Docker ended it. Raise its memory limit.")
	case strings.Contains(detail.Error, "port is already allocated"), strings.Contains(detail.Error, "address already in use"):
		return problem(configuration, container.Name+" wants a port of the node that is taken", "Remove the port from its Compose file. Traefik brings the traffic to the app.")
	case detail.Error != "":
		return problem(configuration, "Docker cannot start "+container.Name, "%s", text.Sentence(detail.Error))
	case container.State == "restarting":
		return problem(logs, title, "It ended with code %d, and was started %s. Its last lines tell why.", detail.ExitCode, text.Count(detail.Restarts, "time", "times"))
	case container.State == "dead":
		return problem(logs, title, "Restart Docker, and try again.")
	case title != "":
		return problem(logs, title, "It runs, but its last checks have failed.")
	case stopped && detail.ExitCode != 0 && detail.ExitCode != 143 && detail.ExitCode != 137:
		return problem(logs, container.Name+" has ended by itself", "It ended with code %d. Its last lines tell why.", detail.ExitCode)
	}
	return nil
}

func isolation(confinement docker.Confinement) []*nodekeepv1.IsolationCheck {
	var checks []*nodekeepv1.IsolationCheck
	for _, check := range confinement.Checks() {
		title := check.Good
		if !check.Passed {
			title = check.Bad
		}
		checks = append(checks, &nodekeepv1.IsolationCheck{Title: title, Passed: check.Passed})
	}
	return checks
}

// maxSamples is how many samples a chart can show.
const maxSamples = 300

// thinned returns every nth sample, and always the newest one.
func thinned(samples []metrics.Sample) []metrics.Sample {
	step := (len(samples) + maxSamples - 1) / maxSamples
	if step <= 1 {
		return samples
	}
	var kept []metrics.Sample
	for i := (len(samples) - 1) % step; i < len(samples); i += step {
		kept = append(kept, samples[i])
	}
	return kept
}

func (s *service) ListSamples(_ context.Context, req *connect.Request[nodekeepv1.ListSamplesRequest]) (*connect.Response[nodekeepv1.ListSamplesResponse], error) {
	response := &nodekeepv1.ListSamplesResponse{}
	for _, sample := range thinned(s.Metrics.Of(req.Msg.GetContainer(), time.Duration(max(1, req.Msg.GetDays()))*metrics.Day)) {
		response.Samples = append(response.Samples, &nodekeepv1.Sample{Time: timestamppb.New(sample.Time), CpuPercent: sample.CPU, MemoryBytes: sample.Memory})
	}
	return connect.NewResponse(response), nil
}

// problemLine matches a line of a log that tells of a problem.
var problemLine = regexp.MustCompile(`(?i)\b(error|err|fatal|panic|critical|crit|warn|warning|exception|traceback|failed|failure|denied|refused)\b`)

func (s *service) StreamLogs(ctx context.Context, req *connect.Request[nodekeepv1.StreamLogsRequest], stream *connect.ServerStream[nodekeepv1.StreamLogsResponse]) error {
	type end struct {
		err error
		ran bool // whether the container ran at the beginning
	}
	tail := min(max(int(req.Msg.GetTail()), 0), maxTail)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	entries, failed := make(chan *nodekeepv1.LogEntry, 1024), make(chan end, len(req.Msg.GetContainers())+1)
	add := func(source, message string, at time.Time, problem bool) error {
		entry := &nodekeepv1.LogEntry{Source: source, Text: message, Problem: problem}
		if !at.IsZero() {
			entry.Time = timestamppb.New(at)
		}
		select {
		case entries <- entry:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	following := 0
	if req.Msg.GetNode() {
		following++
		go func() {
			err := s.System.Log(ctx, req.Msg.GetService(), tail, func(entry system.Entry) {
				_ = add(entry.Program, text.Clean(entry.Text), entry.Time, entry.Problem) // It ends with ctx.
			})
			failed <- end{err: err}
		}()
	} else {
		containers, err := s.Docker.List(ctx)
		if err != nil {
			return err
		}
		for _, name := range req.Msg.GetContainers() {
			i := slices.IndexFunc(containers, func(c docker.Container) bool { return c.Name == name })
			if i < 0 {
				return docker.ErrNotFound
			}
			following++
			go func() {
				err := s.Docker.Logs(ctx, containers[i].ID, tail, true, func(line docker.LogLine) error {
					message := text.Clean(line.Message)
					return add(name, message, line.Time, problemLine.MatchString(message))
				})
				failed <- end{err, containers[i].State == "running"}
			}()
		}
	}
	for following > 0 || len(entries) > 0 {
		var batch []*nodekeepv1.LogEntry
		select {
		case entry := <-entries:
			batch = append(batch, entry)
		case ended := <-failed:
			// The container has ended. Its log stays.
			if following--; ended.err != nil && !errors.Is(ended.err, context.Canceled) {
				return ended.err
			}
			if ended.ran {
				// A new container may take its place, which only another request finds.
				following = 0
			}
			continue
		case <-ctx.Done():
			return ctx.Err()
		}
		// Programs write many lines at once. One message for all of them is enough.
		time.Sleep(streamInterval)
		for len(entries) > 0 {
			batch = append(batch, <-entries)
		}
		slices.SortStableFunc(batch, func(a, b *nodekeepv1.LogEntry) int { return a.GetTime().AsTime().Compare(b.GetTime().AsTime()) })
		if err := stream.Send(&nodekeepv1.StreamLogsResponse{Entries: batch}); err != nil {
			return err
		}
	}
	return nil
}
