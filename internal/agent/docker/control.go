package docker

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"slices"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/wait"
)

// healthInterval is how often WaitHealthy looks.
const healthInterval = 500 * time.Millisecond

// startTimeout is how long a container may take until it works after a start, unless its health
// check gives it more time.
const startTimeout = 3 * time.Minute

// Restart stops a container, killing it if it does not stop in time, and starts it
// again. How long it may take to stop is part of its configuration, and a database may
// need minutes.
func (c *Client) Restart(ctx context.Context, id string) error {
	return notStarted(id, c.act(ctx, id, "restart", nil))
}

// Stop stops a container like Restart. Stopping one that does not run is no error.
func (c *Client) Stop(ctx context.Context, id string) error { return c.act(ctx, id, "stop", nil) }

// Start starts a container. Starting one that runs is no error.
func (c *Client) Start(ctx context.Context, id string) error {
	return notStarted(id, c.act(ctx, id, "start", nil))
}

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
	return problemOf(resp)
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

// StartError is the error of a container that did not start, or that does not work after its start.
type StartError struct {
	// ID is that of the container.
	ID string
	error
}

func (e StartError) Unwrap() error { return e.error }

func notStarted(id string, err error) error {
	if err == nil {
		return nil
	}
	return StartError{id, err}
}

// unhealthy is the error of a container that runs, or has run, but does not work.
type unhealthy string

func (u unhealthy) Error() string { return string(u) }

// startError is the error of containers that are there, but of which some could not start.
type startError struct{ error }

func (e startError) Unwrap() error { return e.error }

// CannotStart marks an error that has kept containers from starting, although Docker has created
// all of them, such as a port that something else uses.
func CannotStart(err error) error { return startError{err} }

// IsUnhealthy reports whether an error says of containers that they do not work, and nothing
// else. Docker has done all that it was asked for then.
func IsUnhealthy(err error) bool {
	switch err := err.(type) { //nolint:errorlint // It looks at each error in the chain.
	case unhealthy, startError:
		return true
	case interface{ Unwrap() []error }:
		return !slices.ContainsFunc(err.Unwrap(), func(err error) bool { return !IsUnhealthy(err) })
	case interface{ Unwrap() error }:
		return IsUnhealthy(err.Unwrap())
	}
	return false
}

// WaitHealthy waits until a container runs, and until its health check succeeds if it
// has one. A container without one may also end without an error.
func (c *Client) WaitHealthy(ctx context.Context, id string) error {
	if !validID.MatchString(id) {
		return ErrInvalidID
	}
	return notStarted(id, c.waitHealthy(ctx, id))
}

func (c *Client) waitHealthy(ctx context.Context, id string) error {
	// A container without a health check has to run for a moment, because one with a
	// wrong configuration ends at once.
	var since time.Time
	for begin := time.Now(); ; {
		var container struct {
			Config struct {
				Healthcheck struct{ StartPeriod time.Duration }
			}
			State struct {
				Status   string
				ExitCode int
				Health   *struct {
					Status        string
					FailingStreak int
				}
			}
		}
		if err := c.getJSON(ctx, "/containers/"+id+"/json", nil, &container); err != nil {
			return err
		}
		switch state := container.State; {
		case state.Status == "exited" && state.ExitCode == 0 && state.Health == nil:
			// It has done its job, such as a migration that runs once.
			return nil
		case state.Status == "exited", state.Status == "dead":
			return unhealthy(fmt.Sprintf("the container has ended with code %d", state.ExitCode))
		case state.Status != "running":
			since = time.Time{}
		case state.Health != nil && state.Health.Status != "none" && state.Health.Status != "":
			// Docker calls a container unhealthy only after several failed checks. After its own
			// restart, it does so without any, until the next check.
			switch {
			case state.Health.Status == "healthy":
				return nil
			case state.Health.Status == "unhealthy" && state.Health.FailingStreak > 0:
				return unhealthy("the health check of the container fails")
			}
		case since.IsZero():
			since = time.Now()
		case time.Since(since) > 3*time.Second:
			return nil
		}
		if wait.For(ctx, healthInterval) != nil || time.Since(begin) > max(startTimeout, container.Config.Healthcheck.StartPeriod) {
			return unhealthy("the container does not work after its start")
		}
	}
}

// DialContext connects to a container by its name, which works without DNS and without
// a published port. Only a process on the host can do that.
func (c *Client) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	return c.dial(ctx, "", network, address)
}

// DialIn is DialContext for the address that a container has in one network of Docker.
func (c *Client) DialIn(within string) func(ctx context.Context, network, address string) (net.Conn, error) {
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		return c.dial(ctx, within, network, address)
	}
}

func (c *Client) dial(ctx context.Context, within, network, address string) (net.Conn, error) {
	name, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	if !validName.MatchString(name) {
		return nil, fmt.Errorf("%s is not the name of a container", name)
	}
	var detail struct {
		NetworkSettings struct {
			Networks map[string]struct{ IPAddress string }
		}
	}
	if err := c.getJSON(ctx, "/containers/"+name+"/json", nil, &detail); err != nil {
		return nil, fmt.Errorf("find the container %s: %w", name, err)
	}
	for title, item := range detail.NetworkSettings.Networks {
		if item.IPAddress != "" && (within == "" || within == title) {
			return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, network, net.JoinHostPort(item.IPAddress, port))
		}
	}
	return nil, fmt.Errorf("the container %s has no address", name)
}
