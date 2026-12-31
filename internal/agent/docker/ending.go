package docker

import (
	"context"
	"strings"
	"time"
)

// Ending is how a container has ended, or why it does not work.
type Ending struct {
	ID, Name, Stack, Service string

	State       string // for example "exited"
	ExitCode    int
	OutOfMemory bool
	// Error is why the engine could not start it.
	Error string
	// StartedAt and FinishedAt are zero if it never ran.
	StartedAt, FinishedAt time.Time
	Restarts              int
	// MemoryLimit is in bytes, or zero if there is none.
	MemoryLimit uint64
	// Unhealthy tells that its health check has failed several times. Check is what the check has
	// said last, and CheckedAt when.
	Unhealthy bool
	Check     string
	CheckedAt time.Time
	// ImageID is the digest of its image.
	ImageID string
	// Environment has the values that it was started with, by name. They can be secrets.
	Environment map[string]string
}

// Ending returns how a container has ended, or why it does not work.
func (c *Client) Ending(ctx context.Context, id string) (Ending, error) {
	if !validID.MatchString(id) {
		return Ending{}, ErrInvalidID
	}
	var container struct {
		Name, Image  string
		RestartCount int
		State        struct {
			Status                string
			ExitCode              int
			OOMKilled             bool
			Error                 string
			StartedAt, FinishedAt time.Time
			Health                *struct {
				Status        string
				FailingStreak int
				Log           []struct {
					End    time.Time
					Output string
				}
			}
		}
		Config struct {
			Labels map[string]string
			Env    []string
		}
		HostConfig struct{ Memory uint64 }
	}
	if err := c.getJSON(ctx, "/containers/"+id+"/json", nil, &container); err != nil {
		return Ending{}, err
	}
	state := container.State
	ending := Ending{
		ID: id, Name: strings.TrimPrefix(container.Name, "/"), Stack: container.Config.Labels["com.docker.compose.project"], Service: container.Config.Labels["com.docker.compose.service"],
		State: state.Status, ExitCode: state.ExitCode, OutOfMemory: state.OOMKilled, Error: state.Error, StartedAt: known(state.StartedAt), FinishedAt: known(state.FinishedAt),
		Restarts: container.RestartCount, MemoryLimit: container.HostConfig.Memory, ImageID: container.Image, Environment: map[string]string{},
	}
	if health := state.Health; health != nil {
		ending.Unhealthy = health.Status == "unhealthy" && health.FailingStreak > 0
		if len(health.Log) > 0 {
			last := health.Log[len(health.Log)-1]
			ending.Check, ending.CheckedAt = last.Output, last.End
		}
	}
	for _, entry := range container.Config.Env {
		if name, value, ok := strings.Cut(entry, "="); ok {
			ending.Environment[name] = value
		}
	}
	return ending, nil
}

// known returns zero for the date with which the engine means "never".
func known(at time.Time) time.Time {
	if at.Year() < 2000 {
		return time.Time{}
	}
	return at.UTC()
}

// Architecture returns for which processors an image is made, such as "arm64".
func (c *Client) Architecture(ctx context.Context, imageID string) (string, error) {
	if !validImageID.MatchString(imageID) {
		return "", ErrInvalidID
	}
	var image struct{ Architecture string }
	err := c.getJSON(ctx, "/images/"+imageID+"/json", nil, &image)
	return image.Architecture, err
}
