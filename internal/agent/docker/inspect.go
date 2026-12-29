package docker

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"
)

var validImageID = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

// Port is a published port. An empty HostPort means that the engine chooses one.
type Port struct {
	HostIP   string
	HostPort string
	// Container is the port and protocol inside the container, such as "80/tcp".
	Container string
}

// Detail describes how a container was configured. It has the names of
// environment variables only: their values are dropped while the response of the
// engine is decoded.
type Detail struct {
	Image       string // as it was requested, for example "demo/photos:2.4.1"
	Ports       []Port
	MemoryLimit int64 // bytes, or zero
	NanoCPUs    int64 // billionths of a CPU, or zero
	EnvKeys     []string
	// ImageEnvKeys are the variables that the image defines. ImageKnown is false
	// if the image no longer exists.
	ImageEnvKeys []string
	ImageKnown   bool

	State         string
	Health        string
	ExitCode      int
	RestartPolicy string // "no" if there is none
	// OneOff tells that the container was started with "docker compose run", so it
	// is not part of the running stack.
	OneOff bool
}

// envKey is a "NAME=value" pair of which only the name is kept. It is empty for a
// name without a value: the engine lists it, but does not set the variable.
type envKey string

// UnmarshalText implements encoding.TextUnmarshaler.
func (k *envKey) UnmarshalText(text []byte) error {
	*k = ""
	if name, _, ok := strings.Cut(string(text), "="); ok {
		*k = envKey(name)
	}
	return nil
}

func names(keys []envKey) []string {
	list := make([]string, 0, len(keys))
	for _, key := range keys {
		if key != "" {
			list = append(list, string(key))
		}
	}
	slices.Sort(list)
	return slices.Compact(list)
}

// Inspect returns the configuration of a container.
func (c *Client) Inspect(ctx context.Context, id string) (Detail, error) {
	if !validID.MatchString(id) {
		return Detail{}, ErrInvalidID
	}
	var container struct {
		Image string
		State struct {
			Status   string
			ExitCode int
			Health   *struct{ Status string }
		}
		Config struct {
			Image  string
			Env    []envKey
			Labels map[string]string
		}
		HostConfig struct {
			Memory        int64
			NanoCPUs      int64 `json:"NanoCpus"`
			RestartPolicy struct{ Name string }
			PortBindings  map[string][]struct {
				HostIP   string `json:"HostIp"`
				HostPort string
			}
		}
	}
	if err := c.getJSON(ctx, "/containers/"+id+"/json", nil, &container); err != nil {
		return Detail{}, err
	}
	detail := Detail{
		Image:         container.Config.Image,
		MemoryLimit:   container.HostConfig.Memory,
		NanoCPUs:      container.HostConfig.NanoCPUs,
		EnvKeys:       names(container.Config.Env),
		State:         container.State.Status,
		Health:        "none",
		ExitCode:      container.State.ExitCode,
		RestartPolicy: cmp.Or(container.HostConfig.RestartPolicy.Name, "no"),
		OneOff:        strings.EqualFold(container.Config.Labels["com.docker.compose.oneoff"], "true"),
	}
	if container.State.Health != nil {
		detail.Health = cmp.Or(container.State.Health.Status, "none")
	}
	for port, bindings := range container.HostConfig.PortBindings {
		for _, binding := range bindings {
			detail.Ports = append(detail.Ports, Port{HostIP: binding.HostIP, HostPort: binding.HostPort, Container: port})
		}
	}

	// The ID becomes part of the request path.
	if !validImageID.MatchString(container.Image) {
		return detail, nil
	}
	var image struct{ Config struct{ Env []envKey } }
	err := c.getJSON(ctx, "/images/"+container.Image+"/json", nil, &image)
	if errors.Is(err, ErrNotFound) {
		return detail, nil
	}
	if err != nil {
		return Detail{}, err
	}
	detail.ImageEnvKeys, detail.ImageKnown = names(image.Config.Env), true
	return detail, nil
}

// Restart stops a container, killing it if it does not stop in time, and starts
// it again. It returns when the container was started. How long the container may
// take to stop is part of its configuration, and a database may need minutes.
func (c *Client) Restart(ctx context.Context, id string) error {
	if !validID.MatchString(id) {
		return ErrInvalidID
	}
	resp, err := send(ctx, c.slow, http.MethodPost, "/containers/"+id+"/restart", nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	var problem struct{ Message string }
	_ = json.NewDecoder(io.LimitReader(resp.Body, maxResponseBytes)).Decode(&problem)
	switch resp.StatusCode {
	case http.StatusNoContent, http.StatusOK:
		return nil
	case http.StatusNotFound:
		return ErrNotFound
	}
	if problem.Message != "" {
		return errors.New(problem.Message)
	}
	return fmt.Errorf("engine answered %s", resp.Status)
}
