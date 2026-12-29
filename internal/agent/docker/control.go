package docker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"time"
)

// healthInterval is how often WaitHealthy looks.
const healthInterval = 500 * time.Millisecond

// startTimeout is how long a container may take until it works after a start.
const startTimeout = 3 * time.Minute

// Restart stops a container, killing it if it does not stop in time, and starts it
// again. How long it may take to stop is part of its configuration, and a database may
// need minutes.
func (c *Client) Restart(ctx context.Context, id string) error { return c.act(ctx, id, "restart", nil) }

// Stop stops a container like Restart. Stopping one that does not run is no error.
func (c *Client) Stop(ctx context.Context, id string) error { return c.act(ctx, id, "stop", nil) }

// Start starts a container. Starting one that runs is no error.
func (c *Client) Start(ctx context.Context, id string) error { return c.act(ctx, id, "start", nil) }

// Unpause lets a paused container go on.
func (c *Client) Unpause(ctx context.Context, id string) error {
	return c.act(ctx, id, "unpause", nil)
}

// Pause stops the processes of a container without ending them.
func (c *Client) Pause(ctx context.Context, id string) error { return c.act(ctx, id, "pause", nil) }

// Signal sends a signal such as SIGHUP to the first process of a container.
func (c *Client) Signal(ctx context.Context, id, signal string) error {
	return c.act(ctx, id, "kill", url.Values{"signal": {signal}})
}

func (c *Client) act(ctx context.Context, id, action string, query url.Values) error {
	if !validID.MatchString(id) {
		return ErrInvalidID
	}
	return c.do(ctx, http.MethodPost, "/containers/"+id+"/"+action, query, nil)
}

// do makes a request that changes something. The engine explains in its answer why it
// refuses one.
func (c *Client) do(ctx context.Context, method, path string, query url.Values, body any) error {
	resp, err := send(ctx, c.slow, method, path, query, body)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 300 || resp.StatusCode == http.StatusNotModified {
		return nil
	}
	var problem struct{ Message string }
	_ = json.NewDecoder(io.LimitReader(resp.Body, maxResponseBytes)).Decode(&problem)
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return fmt.Errorf("%w: %s", ErrNotFound, problem.Message)
	case problem.Message != "":
		return errors.New(problem.Message)
	}
	return fmt.Errorf("Docker answered %s", resp.Status) //nolint:staticcheck // A name.
}

// Named returns the container with a name.
func (c *Client) Named(ctx context.Context, name string) (Container, error) {
	containers, err := c.List(ctx)
	if err != nil {
		return Container{}, err
	}
	i := slices.IndexFunc(containers, func(container Container) bool { return container.Name == name })
	if i < 0 {
		return Container{}, ErrNotFound
	}
	return containers[i], nil
}

// WaitHealthy waits until a container runs, and until its health check succeeds if it
// has one. A container without one may also end without an error. It gives up after startTimeout.
func (c *Client) WaitHealthy(ctx context.Context, id string) error {
	ctx, cancel := context.WithTimeout(ctx, startTimeout)
	defer cancel()
	if !validID.MatchString(id) {
		return ErrInvalidID
	}
	// A container without a health check has to run for a moment, because one with a
	// wrong configuration ends at once.
	var since time.Time
	for {
		var container struct {
			State struct {
				Status   string
				ExitCode int
				Health   *struct{ Status string }
			}
			RestartCount int
		}
		if err := c.getJSON(ctx, "/containers/"+id+"/json", nil, &container); err != nil {
			return err
		}
		switch state := container.State; {
		case state.Status == "exited" && state.ExitCode == 0 && state.Health == nil:
			// It has done its job, such as a migration that runs once.
			return nil
		case state.Status == "exited", state.Status == "dead":
			return fmt.Errorf("the container has ended with code %d", state.ExitCode)
		case state.Status != "running":
			since = time.Time{}
		case state.Health != nil && state.Health.Status != "none" && state.Health.Status != "":
			// Docker calls a container unhealthy only after several failed checks.
			switch state.Health.Status {
			case "healthy":
				return nil
			case "unhealthy":
				return errors.New("the health check of the container fails")
			}
		case since.IsZero():
			since = time.Now()
		case time.Since(since) > 3*time.Second:
			return nil
		}
		select {
		case <-time.After(healthInterval):
		case <-ctx.Done():
			return errors.New("the container does not work after its start")
		}
	}
}

// DialContext connects to a container by its name, which works without DNS and without
// a published port. Only a process on the host can do that.
func (c *Client) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	name, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	container, err := c.Named(ctx, name)
	if err != nil {
		return nil, fmt.Errorf("find the container %s: %w", name, err)
	}
	var detail struct {
		NetworkSettings struct {
			Networks map[string]struct{ IPAddress string }
		}
	}
	if err := c.getJSON(ctx, "/containers/"+container.ID+"/json", nil, &detail); err != nil {
		return nil, err
	}
	for _, item := range detail.NetworkSettings.Networks {
		if item.IPAddress != "" {
			return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, network, net.JoinHostPort(item.IPAddress, port))
		}
	}
	return nil, fmt.Errorf("the container %s has no address", name)
}
