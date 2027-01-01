// Package docker is a client for the Docker Engine API. It offers fixed operations, and no
// way to pass a request through to the engine.
package docker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"

	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
)

// SecretsLabel tells which values a container has got: hashes by name, in JSON.
const SecretsLabel = "dev.nodekeep.secrets"

// NamesLabel tells which address of the node a container asks for names, if its app may only
// connect to some.
const NamesLabel = "dev.nodekeep.names"

// ImageLabel tells how the user names the image of a container, if that is not the name with
// which the container has started.
const ImageLabel = "dev.nodekeep.image"

// PatchedPrefix is in front of the names of the images that this node has made.
const PatchedPrefix = "nodekeep-patched/"

// imageName returns how the user names the image of a container. An image can have the label
// itself, and must not pass for another one, so it counts only for the names that Nodekeep
// gives.
func imageName(image, label string) string {
	if label != "" && (strings.HasPrefix(image, PatchedPrefix) || strings.HasPrefix(image, label+"@")) {
		return label
	}
	return image
}

const (
	// headerTimeout is how long the engine may take to start a response. Together
	// with statsTimeout it stays below the 10 seconds nodekeep-server waits for the
	// agent, so that a hanging engine is reported as such, not as a failed agent.
	headerTimeout = 4 * time.Second
	// statsTimeout bounds the collection of resource usage. Containers that do
	// not answer in time are listed without it.
	statsTimeout = 3 * time.Second
	// statsWorkers limits concurrent stats requests.
	statsWorkers = 8
	// maxSampleAge is the longest period over which CPU usage is measured. An
	// average over hours says nothing about the present.
	maxSampleAge = time.Minute
	// maxResponseBytes bounds a JSON response of the engine.
	maxResponseBytes = 16 << 20

	// The codes with which a container ends after a signal, such as when somebody stops it.
	endedByInterrupt = 130
	endedByKill      = 137
	endedByTerm      = 143
)

// Errors returned by Client.
var (
	ErrUnavailable = fault.Of(connect.CodeUnavailable, "Docker does not answer")
	ErrNotFound    = fault.Of(connect.CodeNotFound, "there is no such container")
	ErrInvalidID   = fault.New("this is not the ID of a container")
)

var validID = regexp.MustCompile(`^[0-9a-f]{12,64}$`)

// Container is the observed state of a container. Usage fields are nil if they
// are unknown.
type Container struct {
	ID      string
	Name    string
	Image   string
	ImageID string
	Volumes []string // by name
	// Folders are the paths of the node that the container can write to.
	Folders []string
	// ReadFolders are those that it can only read.
	ReadFolders []string
	// HostNetwork tells that its programs wait for connections like those of the node.
	HostNetwork bool
	// NetworkOf is the ID of the container whose network it uses, or empty if it has its own.
	NetworkOf string
	// Networks are those that it is in, also while it does not run.
	Networks []Attachment
	// Ports are those that other devices reach on an address of the node.
	Ports  []Port
	Status string // for example "Up 2 days (healthy)"
	State  string // for example "running"
	// Created is when it was made, and Nodekeep has handed its secrets over.
	Created time.Time
	Health  string // "none", "starting", "healthy", or "unhealthy"
	// ExitCode is zero if it has ended without an error, or has not ended.
	ExitCode int
	// Failed tells that it has ended by itself with an error, or cannot start, and that Docker
	// does not try it again. Only AddFailures sets it.
	Failed bool
	// Stopped is when somebody has stopped it, or zero. Only AddFailures sets it.
	Stopped time.Time
	// Block is why it cannot work right now because of a disk, or nil. Only the agent sets it.
	Block       *Block
	Stack       string // Compose project
	Service     string // Compose service
	MemoryBytes *uint64
	MemoryLimit *uint64
	CPUPercent  *float64 // of one CPU
	// Secrets are hashes of the values that the container got from OpenBao, by name.
	Secrets map[string]string
	// Names is the address that it asks for names, or empty if Docker decides.
	Names string
}

// Block is why a container cannot work because of a disk. One of the first two is not empty.
type Block struct {
	// Disk is what it waits for, such as "the disk films, which is missing".
	Disk string
	// Link says that a folder leads away from its disk, such as "/srv/films/a leads to /etc".
	Link string
	// Advice is what helps.
	Advice string
}

// Attachment is the place of a container in a network. It has no addresses while the container
// does not run.
type Attachment struct {
	NetworkID string
	MAC       string
	Addresses []netip.Addr
}

// Works reports whether the container runs, and has no problem that its check has found.
func (c Container) Works() bool {
	return c.State == "running" && (c.Health == "none" || c.Health == "healthy")
}

// Port is one of the node that leads to a container.
type Port struct {
	Number uint16
	// Protocol is "tcp", "udp", or "sctp".
	Protocol string
}

type cpuSample struct {
	at    time.Time
	usage uint64 // nanoseconds
}

// Client talks to the engine over its Unix socket. It is safe for concurrent
// use.
type Client struct {
	http *http.Client
	// slow is for requests that the engine answers only when it is done.
	slow       *http.Client
	hostMemory uint64
	// socket is the path of the socket of the engine.
	socket string
	// Root is in front of the folders of the node. It is empty except in tests.
	Root string

	mu      sync.Mutex
	samples map[string]cpuSample // by container ID

	// defaults protects what the daemon says about its settings for all
	// containers, and is held while it is asked.
	defaults sync.Mutex
	// noNewPrivileges tells that the daemon turns the setting on for every
	// container that does not turn it off, and defaultsAt when that was read.
	noNewPrivileges bool
	defaultsAt      time.Time
}

// NewClient returns a client for the engine listening on socket. hostMemory is
// the physical memory in bytes, which the engine reports as the limit of
// containers that have none.
func NewClient(socket string, hostMemory uint64) *Client {
	dial := func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{Timeout: 2 * time.Second}).DialContext(ctx, "unix", socket)
	}
	return &Client{
		socket:     socket,
		hostMemory: hostMemory,
		samples:    map[string]cpuSample{},
		http: &http.Client{Transport: &http.Transport{
			DialContext:           dial,
			ResponseHeaderTimeout: headerTimeout,
			MaxIdleConnsPerHost:   statsWorkers,
			IdleConnTimeout:       time.Minute,
		}},
		slow: &http.Client{Transport: &http.Transport{DialContext: dial, DisableKeepAlives: true}},
	}
}

// apiVersion is that of Docker 25. Without it, the form of the answers would change with
// the engine.
const apiVersion = "/v1.44"

// originVersion is the first one in which an image says where it comes from.
const originVersion = "/v1.54"

// send returns the response of the engine, whatever its status is.
func send(ctx context.Context, client *http.Client, method, path string, query url.Values, body any) (*http.Response, error) {
	if !strings.HasPrefix(path, originVersion+"/") {
		path = apiVersion + path
	}
	target := url.URL{Scheme: "http", Host: "docker", Path: path, RawQuery: query.Encode()}
	var content io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		content = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, target.String(), content)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	return resp, nil
}

func (c *Client) get(ctx context.Context, path string, query url.Values) (*http.Response, error) {
	return accepted(send(ctx, c.http, http.MethodGet, path, query, nil))
}

// accepted passes on the response to a request that the engine has accepted.
func accepted(resp *http.Response, err error) (*http.Response, error) {
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusOK {
		return resp, nil
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, ErrNotFound
	}
	return nil, fmt.Errorf("%w: engine answered %s", ErrUnavailable, resp.Status)
}

func (c *Client) getJSON(ctx context.Context, path string, query url.Values, target any) error {
	resp, err := c.get(ctx, path, query)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return decode(resp, target)
}

func decode(resp *http.Response, target any) error {
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxResponseBytes)).Decode(target); err != nil {
		return fmt.Errorf("%w: decode response: %w", ErrUnavailable, err)
	}
	return nil
}

// Containers lists all containers, including stopped ones, sorted by name.
func (c *Client) Containers(ctx context.Context) ([]Container, error) {
	containers, err := c.List(ctx)
	if err != nil {
		return nil, err
	}
	c.AddUsage(ctx, containers)
	c.forget(containers)
	return containers, nil
}

// List is like Containers, but leaves out the resource usage, which takes the
// engine much longer to determine.
func (c *Client) List(ctx context.Context) ([]Container, error) {
	var list []struct {
		ID      string `json:"Id"`
		Names   []string
		Image   string
		ImageID string
		Created int64
		State   string
		Status  string
		Labels  map[string]string
		Mounts  []struct {
			Type, Name, Source string
			RW                 bool
		}
		Ports []struct {
			IP         string
			PublicPort uint16
			Type       string
		}
		HostConfig      struct{ NetworkMode string }
		NetworkSettings struct {
			Networks map[string]struct{ NetworkID, MacAddress, IPAddress, GlobalIPv6Address string }
		}
	}
	err := c.getJSON(ctx, "/containers/json", url.Values{"all": {"1"}}, &list)
	if err != nil {
		return nil, err
	}
	containers := make([]Container, 0, len(list))
	for _, item := range list {
		name := item.ID[:min(12, len(item.ID))]
		if len(item.Names) > 0 {
			name = strings.TrimPrefix(item.Names[0], "/")
		}
		// Labels come from images too, so this one may have any content.
		var secrets map[string]string
		_ = json.Unmarshal([]byte(item.Labels[SecretsLabel]), &secrets)
		var volumes, folders, readFolders []string
		for _, mount := range item.Mounts {
			switch {
			case mount.Type == "volume":
				volumes = append(volumes, mount.Name)
			case mount.Type == "bind" && mount.RW:
				folders = append(folders, mount.Source)
			case mount.Type == "bind":
				readFolders = append(readFolders, mount.Source)
			}
		}
		var ports []Port
		for _, port := range item.Ports {
			if port.PublicPort != 0 && isOpen(port.IP) {
				ports = append(ports, Port{port.PublicPort, port.Type})
			}
		}
		var networks []Attachment
		for _, name := range slices.Sorted(maps.Keys(item.NetworkSettings.Networks)) {
			network := item.NetworkSettings.Networks[name]
			attachment := Attachment{NetworkID: network.NetworkID, MAC: network.MacAddress}
			for _, text := range []string{network.IPAddress, network.GlobalIPv6Address} {
				if address, err := netip.ParseAddr(text); err == nil {
					attachment.Addresses = append(attachment.Addresses, address)
				}
			}
			networks = append(networks, attachment)
		}
		other, shares := strings.CutPrefix(item.HostConfig.NetworkMode, "container:")
		if !shares {
			other = ""
		}
		containers = append(containers, Container{
			HostNetwork: item.HostConfig.NetworkMode == "host",
			NetworkOf:   other,
			Networks:    networks,
			Ports:       ports,
			ImageID:     item.ImageID,
			Volumes:     volumes,
			Folders:     folders,
			ReadFolders: readFolders,
			Secrets:     secrets,
			Names:       item.Labels[NamesLabel],
			ID:          item.ID,
			Name:        name,
			Image:       imageName(item.Image, item.Labels[ImageLabel]),
			Status:      item.Status,
			State:       item.State,
			Created:     time.Unix(item.Created, 0),
			Health:      healthFrom(item.Status),
			ExitCode:    exitCodeFrom(item.Status),
			Stack:       item.Labels["com.docker.compose.project"],
			Service:     item.Labels["com.docker.compose.service"],
		})
	}
	slices.SortFunc(containers, func(a, b Container) int { return strings.Compare(a.Name, b.Name) })
	return containers, nil
}

// AddFailures finds out which containers have ended by themselves with an error, or cannot
// start, and which of them somebody has stopped. stopped tells when that was the last time, by the
// name of the container.
func (c *Client) AddFailures(ctx context.Context, containers []Container, stopped map[string]time.Time) {
	c.forEach(ctx, containers, func(ctx context.Context, item *Container) {
		at, known := stopped[item.Name]
		if item.State != "exited" || item.ExitCode == 0 && !known {
			return
		}
		failed, ended, err := c.ending(ctx, item.ID, at)
		if err != nil {
			slog.Warn("cannot find out why a container has ended", "container", item.Name, "error", err)
			return
		}
		item.Failed = failed && item.ExitCode != 0
		// It may have run again since then, and have ended in another way.
		if known && !ended.After(at) {
			item.Stopped = at
		}
	})
}

// ending returns whether a container has failed, and when it has ended.
func (c *Client) ending(ctx context.Context, id string, stopped time.Time) (failed bool, ended time.Time, err error) {
	var detail struct {
		RestartCount int
		State        struct {
			ExitCode   int
			OOMKilled  bool
			Error      string
			FinishedAt time.Time
		}
		Config     struct{ Labels map[string]string }
		HostConfig struct {
			RestartPolicy struct {
				Name              string
				MaximumRetryCount int
			}
		}
	}
	if err := c.getJSON(ctx, "/containers/"+id+"/json", nil, &detail); errors.Is(err, ErrNotFound) {
		return false, time.Now(), nil // It is gone since the list was made.
	} else if err != nil {
		return false, time.Time{}, err
	}
	state, policy := detail.State, detail.HostConfig.RestartPolicy
	ended = state.FinishedAt
	switch {
	case detail.Config.Labels["com.docker.compose.oneoff"] == "True":
		return false, ended, nil // Somebody has run a command in it, and has seen how it ended.
	case state.Error != "":
		return true, ended, nil // Docker does not try a start again that has failed.
	case !state.FinishedAt.After(stopped), state.ExitCode == endedByInterrupt, state.ExitCode == endedByTerm:
		return false, ended, nil
	case policy.Name == "always", policy.Name == "unless-stopped":
		return false, ended, nil // It would run again if nobody had stopped it.
	case policy.Name == "on-failure":
		return policy.MaximumRetryCount > 0 && detail.RestartCount >= policy.MaximumRetryCount, ended, nil
	}
	// One without a project is mostly what remains of a try. Docker kills one that does not
	// stop in time.
	return detail.Config.Labels["com.docker.compose.project"] != "" && (state.ExitCode != endedByKill || state.OOMKilled), ended, nil
}

// exitCodeFrom extracts the code from a status such as "Exited (1) 3 days ago".
func exitCodeFrom(status string) (code int) {
	_, _ = fmt.Sscanf(status, "Exited (%d)", &code)
	return code
}

// healthFrom extracts the health check result from a status such as
// "Up 5 minutes (health: starting)".
func healthFrom(status string) string {
	switch {
	case strings.HasSuffix(status, "(healthy)"):
		return "healthy"
	case strings.HasSuffix(status, "(unhealthy)"):
		return "unhealthy"
	case strings.HasSuffix(status, "(health: starting)"):
		return "starting"
	}
	return "none"
}

// AddUsage fills in the resource usage of running containers.
func (c *Client) AddUsage(ctx context.Context, containers []Container) {
	c.forEach(ctx, containers, func(ctx context.Context, item *Container) {
		if item.State == "running" {
			c.addContainerUsage(ctx, item)
		}
	})
}

// forEach asks the engine about each container, for a few seconds at most.
func (c *Client) forEach(ctx context.Context, containers []Container, ask func(context.Context, *Container)) {
	ctx, cancel := context.WithTimeout(ctx, statsTimeout)
	defer cancel()

	slots := make(chan struct{}, statsWorkers)
	var wg sync.WaitGroup
	for i := range containers {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			ask(ctx, &containers[i])
		})
	}
	wg.Wait()
}

// forget drops the samples of containers that no longer exist.
func (c *Client) forget(containers []Container) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for id := range c.samples {
		if !slices.ContainsFunc(containers, func(container Container) bool { return container.ID == id }) {
			delete(c.samples, id)
		}
	}
}

func (c *Client) addContainerUsage(ctx context.Context, container *Container) {
	var stats struct {
		Read   time.Time `json:"read"`
		Memory struct {
			Usage uint64 `json:"usage"`
			Limit uint64 `json:"limit"`
			Stats struct {
				InactiveFile uint64 `json:"inactive_file"`
			} `json:"stats"`
		} `json:"memory_stats"`
		CPU struct {
			Usage struct {
				Total uint64 `json:"total_usage"`
			} `json:"cpu_usage"`
		} `json:"cpu_stats"`
	}
	query := url.Values{"stream": {"0"}, "one-shot": {"1"}}
	if err := c.getJSON(ctx, "/containers/"+container.ID+"/stats", query, &stats); err != nil {
		return
	}
	// Usage is zero if the memory controller is disabled, which is the default
	// on some ARM boards.
	if stats.Memory.Usage > 0 {
		// The page cache can be reclaimed, so the docker CLI does not count it either.
		used := stats.Memory.Usage - min(stats.Memory.Stats.InactiveFile, stats.Memory.Usage)
		container.MemoryBytes = &used
		if limit := stats.Memory.Limit; limit > 0 && (c.hostMemory == 0 || limit < c.hostMemory) {
			container.MemoryLimit = &limit
		}
	}

	if stats.Read.IsZero() {
		return
	}
	sample := cpuSample{at: stats.Read, usage: stats.CPU.Usage.Total}
	c.mu.Lock()
	previous, ok := c.samples[container.ID]
	c.samples[container.ID] = sample
	c.mu.Unlock()
	// The counter restarts with the container.
	if elapsed := sample.at.Sub(previous.at); ok && elapsed > 0 && elapsed <= maxSampleAge && sample.usage >= previous.usage {
		percent := 100 * float64(sample.usage-previous.usage) / float64(elapsed)
		container.CPUPercent = &percent
	}
}

// LogQuery chooses the lines of a log.
type LogQuery struct {
	// Tail is how many of the last lines to read.
	Tail int
	// Since leaves out those of the last lines that are older, unless it is zero.
	Since time.Time
	// Follow waits for new lines after them.
	Follow bool
}

// Logs calls yield for lines of a container, oldest first. It stops at the first error
// yield returns. The engine has to answer soon, unless q follows the log or ctx has a deadline.
//
// It returns how many entries it has read. The engine keeps a long line as several of them, and
// counts each for the tail, so fewer lines than q.Tail do not mean that there are no older ones.
func (c *Client) Logs(ctx context.Context, id string, q LogQuery, yield func(LogLine) error) (entries int, err error) {
	// The ID becomes part of the request path.
	if !validID.MatchString(id) {
		return 0, ErrInvalidID
	}
	query := url.Values{"stdout": {"1"}, "stderr": {"1"}, "timestamps": {"1"}, "tail": {strconv.Itoa(q.Tail)}}
	if !q.Since.IsZero() {
		query.Set("since", fmt.Sprintf("%d.%09d", q.Since.Unix(), q.Since.Nanosecond()))
	}
	if q.Follow {
		query.Set("follow", "1")
	}
	client := c.http
	if _, bounded := ctx.Deadline(); bounded || q.Follow {
		// The engine answers only once there is a line, or once it has found the last ones in a
		// large log.
		client = c.slow
	}
	resp, err := accepted(send(ctx, client, http.MethodGet, "/containers/"+id+"/logs", query, nil))
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	return readLogs(resp.Body, yield)
}
