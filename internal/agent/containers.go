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

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mbrosenberg/nodekeep/internal/agent/apps"
	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/metrics"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/internal/text"
)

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
	hosted, services, _, err := s.group(ctx, containers)
	if err != nil {
		return nil, err
	}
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
	// A run has looked at its last lines too, so it knows more than Docker.
	if reason, ok := s.crashesOf(ctx, containers[i:i+1])[name]; ok && response.GetProblem() != nil {
		response.Problem.Title = strings.TrimSuffix(reason, ".")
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
	if blockedByDisk(container) { // Whatever Docker says about it comes from that.
		solution, after := configuration, ""
		if waitsForDisk(container) {
			solution, after = nodekeepv1.ProblemSolution_PROBLEM_SOLUTION_STORAGE, " Nodekeep then starts "+container.Name+"."
		}
		return problem(solution, title, "%s", container.Block.Advice+after)
	}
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
	case container.Failed:
		return problem(logs, title, "It ended with code %d. Its last lines tell why.", detail.ExitCode)
	case title != "":
		return problem(logs, title, "It runs, but its last checks have failed.")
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

// maxSamples is about how many samples a chart can show.
const maxSamples = 300

func (s *service) ListSamples(ctx context.Context, req *connect.Request[nodekeepv1.ListSamplesRequest]) (*connect.Response[nodekeepv1.ListSamplesResponse], error) {
	last := time.Duration(min(max(1, req.Msg.GetDays()), 30)) * metrics.Day
	samples := s.Metrics.Of(last, req.Msg.GetContainers()...)
	if len(req.Msg.GetContainers()) == 0 {
		// Measuring the node alone costs nothing, so whoever looks at it sees how it is at this moment.
		now := time.Now()
		if status, err := s.Host.Collect(ctx); err != nil {
			slog.Warn("cannot measure the node", "error", err)
		} else {
			samples = append(slices.Clone(samples), metrics.SampleOf(now, status, s.System.Temperature()))
		}
	}
	if len(samples) > maxSamples {
		samples = metrics.Merge(samples, last/maxSamples)
	}
	response := &nodekeepv1.ListSamplesResponse{}
	for _, sample := range samples {
		item := &nodekeepv1.Sample{Time: timestamppb.New(sample.Time), CpuPercent: sample.CPU, MemoryBytes: sample.Memory}
		if sample.Temperature > 0 {
			item.TemperatureCelsius = &sample.Temperature
		}
		response.Samples = append(response.Samples, item)
	}
	return connect.NewResponse(response), nil
}
