package docker

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	// maxCapabilities bounds the capabilities that are kept of a list. Linux has
	// about forty.
	maxCapabilities = 64
	// maxNetworks bounds the networks of a container, and maxPublished its
	// published ports.
	maxNetworks  = 64
	maxPublished = 4096
	// maxImageDigests bounds the digests of an image, of which it has one for each
	// repository it was pulled from.
	maxImageDigests = 16
	// maxSettingBytes bounds a setting that is kept as text.
	maxSettingBytes = 128
	// defaultsAge is how long the settings of the daemon are used. They change
	// with its configuration file only.
	defaultsAge = time.Minute
)

var (
	validImageID = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	// validCapability matches a capability without its prefix, such as "NET_ADMIN".
	validCapability = regexp.MustCompile(`^[A-Z][A-Z_]{0,31}$`)
	// validNetwork matches the names that the engine accepts for a network.
	validNetwork = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$`)
	// validImageDigest matches a repository with the digest of one of its images.
	validImageDigest = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/:-]{0,255}@sha256:[0-9a-f]{64}$`)
)

// engineSockets are the usual paths of the socket of the engine. Who can open it
// controls the host.
var engineSockets = []string{"/var/run/docker.sock", "/run/docker.sock"}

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

	// Confinement tells what limits the programs of the container.
	Confinement Confinement
	// ImageDigests name the image in its repositories, in the form
	// "demo/photos@sha256:...", sorted. A registry reports the same digest for a
	// tag as long as the tag stands for this image. Empty if the image no longer
	// exists, or was never pulled.
	ImageDigests []string
}

// Confinement is how the engine confines a container, from "docker inspect". It
// holds settings only, and nothing that a container keeps secret.
type Confinement struct {
	// User is the user of the main process, as it was set. Empty means the default,
	// which is root.
	User string
	// Privileged tells that the container has every right on the host.
	Privileged     bool
	ReadonlyRootfs bool
	// CapDrop and CapAdd are capabilities without their prefix, such as "ALL" and
	// "NET_BIND_SERVICE", sorted.
	CapDrop, CapAdd []string
	// NoNewPrivileges tells that the processes cannot gain privileges.
	NoNewPrivileges bool
	// DockerSocket tells that the container mounts the socket of the engine, or a
	// directory that contains it.
	DockerSocket bool
	// NetworkMode is "host", "none", "bridge", "container:<id>", or the name of a
	// network.
	NetworkMode string
	// Networks are the names of the networks of the container, sorted.
	Networks []string
	// Published are the ports that the host forwards to the container, sorted.
	Published []PublishedPort
}

// PublishedPort is one address of the host that leads to a port of a container.
type PublishedPort struct {
	// HostIP is empty for every address of the host.
	HostIP string
	// HostPort is zero if the engine chooses the port.
	HostPort uint16
	// Port is the port inside the container.
	Port uint16
	// Protocol is "tcp", "udp", or "sctp".
	Protocol string
}

// privilegeOption is an entry of the security options of which only the setting
// no-new-privileges is kept: 1 if the entry turns it on, -1 if it turns it off,
// and 0 for every other entry. A profile for seccomp, which can be long, is
// dropped while the response of the engine is decoded.
type privilegeOption int8

// UnmarshalText implements encoding.TextUnmarshaler. It reads an entry like the
// engine does.
func (o *privilegeOption) UnmarshalText(text []byte) error {
	*o = 0
	option := string(text)
	if option == "no-new-privileges" {
		*o = 1
		return nil
	}
	name, value, ok := strings.Cut(option, "=")
	if !ok {
		name, value, _ = strings.Cut(option, ":")
	}
	if name != "no-new-privileges" {
		return nil
	}
	if enabled, err := strconv.ParseBool(value); err == nil && enabled {
		*o = 1
	} else if err == nil {
		*o = -1
	}
	return nil
}

// binding is an address of the host for a port of a container.
type binding struct {
	HostIP   string `json:"HostIp"`
	HostPort string
}

// capabilities returns the names in list in one spelling, sorted.
func capabilities(list []string) []string {
	var result []string
	for _, name := range list {
		name = strings.TrimPrefix(strings.ToUpper(name), "CAP_")
		if validCapability.MatchString(name) {
			result = append(result, name)
		}
	}
	return bounded(result, maxCapabilities)
}

// bounded returns list sorted, without repetitions, and with no more than limit
// entries.
func bounded(list []string, limit int) []string {
	slices.Sort(list)
	list = slices.Compact(list)
	return list[:min(len(list), limit)]
}

// ValidNetwork reports whether name can be the name of a network of the engine.
func ValidNetwork(name string) bool { return validNetwork.MatchString(name) }

// setting returns a short setting of the engine with nothing in it that could
// garble a list or a message.
func setting(text string) string {
	text = strings.Map(func(r rune) rune {
		if r <= ' ' || r > '~' {
			return '?'
		}
		return r
	}, text)
	return text[:min(len(text), maxSettingBytes)]
}

// exposesSocket reports whether a container that mounts source reaches a socket
// of the engine: source is the socket, or a directory above it.
func exposesSocket(source string, sockets []string) bool {
	if !filepath.IsAbs(source) {
		return false // a named volume
	}
	source = filepath.Clean(source)
	return slices.ContainsFunc(sockets, func(socket string) bool {
		relative, err := filepath.Rel(source, socket)
		return err == nil && filepath.IsLocal(relative)
	})
}

// published returns the bindings of ports in a fixed order. The key of a port
// has the form "80/tcp".
func published(ports map[string][]binding) []PublishedPort {
	var result []PublishedPort
	for key, bindings := range ports {
		number, protocol, ok := strings.Cut(key, "/")
		if !ok {
			protocol = "tcp"
		}
		port, err := strconv.ParseUint(number, 10, 16)
		if err != nil || !slices.Contains([]string{"tcp", "udp", "sctp"}, protocol) {
			continue
		}
		for _, binding := range bindings {
			item := PublishedPort{Port: uint16(port), Protocol: protocol}
			// An address that cannot be read counts as every address, which is the
			// worse case.
			if address, err := netip.ParseAddr(binding.HostIP); err == nil && !address.IsUnspecified() {
				item.HostIP = address.Unmap().String()
			}
			// The engine chooses the port if none is set, or a range is.
			if hostPort, err := strconv.ParseUint(binding.HostPort, 10, 16); err == nil {
				item.HostPort = uint16(hostPort)
			}
			result = append(result, item)
		}
	}
	order := func(a, b PublishedPort) int {
		return cmp.Or(cmp.Compare(a.Port, b.Port), cmp.Compare(a.Protocol, b.Protocol), cmp.Compare(a.HostIP, b.HostIP), cmp.Compare(a.HostPort, b.HostPort))
	}
	if len(result) > maxPublished {
		// What is left out must not be what matters most: a port on every address.
		slices.SortStableFunc(result, func(a, b PublishedPort) int { return cmp.Compare(len(a.HostIP), len(b.HostIP)) })
		result = result[:maxPublished]
	}
	slices.SortFunc(result, order)
	return slices.Compact(result)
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

// daemonNoNewPrivileges reports whether the daemon gives every container the
// setting no-new-privileges, as "no-new-privileges": true in its configuration
// file does. A container can only turn that off again, and the engine does not
// repeat the setting of the daemon in those of a container. The answer is used
// for a while. If the engine does not tell, the setting counts as off.
func (c *Client) daemonNoNewPrivileges(ctx context.Context) bool {
	c.defaults.Lock()
	defer c.defaults.Unlock()
	if !c.defaultsAt.IsZero() && time.Since(c.defaultsAt) < defaultsAge {
		return c.noNewPrivileges
	}
	var info struct{ SecurityOptions []string }
	err := c.getJSON(ctx, "/info", nil, &info)
	if ctx.Err() != nil {
		return false
	}
	c.noNewPrivileges, c.defaultsAt = err == nil && slices.Contains(info.SecurityOptions, "name=no-new-privileges"), time.Now()
	return c.noNewPrivileges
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
			User   string
			Env    []envKey
			Labels map[string]string
		}
		HostConfig struct {
			Memory         int64
			NanoCPUs       int64 `json:"NanoCpus"`
			RestartPolicy  struct{ Name string }
			PortBindings   map[string][]binding
			Privileged     bool
			ReadonlyRootfs bool
			CapDrop        []string
			CapAdd         []string
			SecurityOpt    []privilegeOption
			// Each entry has the form SOURCE:TARGET[:OPTIONS].
			Binds       []string
			NetworkMode string
		}
		Mounts          []struct{ Source string }
		NetworkSettings struct {
			Networks map[string]struct{}
			// What the engine has published in fact, also without a setting for it.
			Ports map[string][]binding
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

	host := container.HostConfig
	confinement := Confinement{
		User:           setting(container.Config.User),
		Privileged:     host.Privileged,
		ReadonlyRootfs: host.ReadonlyRootfs,
		CapDrop:        capabilities(host.CapDrop),
		CapAdd:         capabilities(host.CapAdd),
		NetworkMode:    setting(host.NetworkMode),
		Published:      published(host.PortBindings),
	}
	// Like the engine, the last entry decides, and without one the daemon does.
	decided := false
	for _, option := range host.SecurityOpt {
		if option != 0 {
			confinement.NoNewPrivileges, decided = option > 0, true
		}
	}
	if !decided {
		confinement.NoNewPrivileges = c.daemonNoNewPrivileges(ctx)
	}
	sockets := append([]string{c.socket}, engineSockets...)
	for _, bind := range host.Binds {
		source, _, _ := strings.Cut(bind, ":")
		confinement.DockerSocket = confinement.DockerSocket || exposesSocket(source, sockets)
	}
	for _, mount := range container.Mounts {
		confinement.DockerSocket = confinement.DockerSocket || exposesSocket(mount.Source, sockets)
	}
	for name := range container.NetworkSettings.Networks {
		if validNetwork.MatchString(name) {
			confinement.Networks = append(confinement.Networks, name)
		}
	}
	confinement.Networks = bounded(confinement.Networks, maxNetworks)
	// A container that publishes all ports of its image has no bindings of its own.
	if len(confinement.Published) == 0 {
		confinement.Published = published(container.NetworkSettings.Ports)
	}
	detail.Confinement = confinement

	// The ID becomes part of the request path.
	if !validImageID.MatchString(container.Image) {
		return detail, nil
	}
	var image struct {
		Config      struct{ Env []envKey }
		RepoDigests []string
	}
	err := c.getJSON(ctx, "/images/"+container.Image+"/json", nil, &image)
	if errors.Is(err, ErrNotFound) {
		return detail, nil
	}
	if err != nil {
		return Detail{}, err
	}
	detail.ImageEnvKeys, detail.ImageKnown = names(image.Config.Env), true
	for _, digest := range image.RepoDigests {
		if validImageDigest.MatchString(digest) {
			detail.ImageDigests = append(detail.ImageDigests, digest)
		}
	}
	detail.ImageDigests = bounded(detail.ImageDigests, maxImageDigests)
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
