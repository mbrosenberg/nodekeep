package docker

import (
	"cmp"
	"context"
	"errors"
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
	// maxPublished bounds the published ports of a container.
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
	// validImageDigest matches a repository with the digest of one of its images.
	validImageDigest = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/:-]{0,255}@sha256:[0-9a-f]{64}$`)
)

// engineSockets are the usual paths of the socket of the engine. Who can open it
// controls the host.
var engineSockets = []string{"/var/run/docker.sock", "/run/docker.sock"}

// Detail describes how a container was configured. It has the names of
// environment variables only: their values are dropped while the response of the
// engine is decoded.
type Detail struct {
	EnvKeys []string
	// ImageEnvKeys are the variables that the image defines.
	ImageEnvKeys []string

	State         string // for example "running"
	ExitCode      int
	OutOfMemory   bool
	Error         string    // why the engine could not start it
	StartedAt     time.Time // zero if it never ran
	Restarts      int
	RestartPolicy string // "no" if there is none
	Mounts        []Mount
	Addresses     []Address

	// Confinement tells what limits the programs of the container.
	Confinement Confinement
	// ImageDigests are those with which registries know the image, sorted. A registry
	// reports the same digest for a tag as long as the tag stands for this image. Empty
	// if the image no longer exists, or was never pulled.
	ImageDigests []string
	// ImageID is the digest of the image on this node, and Image the name that it had when
	// the container was created.
	ImageID, Image string
}

// Mount is a volume or a folder of the node in a container.
type Mount struct {
	Target string
	// Volume is its name. Otherwise Path is on the node, and empty if it is in memory.
	Volume, Path string
	ReadOnly     bool
}

// mount is what the engine says about a mount.
type mount struct {
	Type, Name, Source, Destination string
	RW                              bool
}

// readMounts returns the mounts by target.
func readMounts(mounts []mount) []Mount {
	list := make([]Mount, 0, len(mounts))
	for _, item := range mounts {
		result := Mount{Target: item.Destination, ReadOnly: !item.RW}
		if item.Type == "volume" {
			result.Volume = item.Name
		} else {
			result.Path = item.Source
		}
		list = append(list, result)
	}
	slices.SortFunc(list, func(a, b Mount) int { return cmp.Compare(a.Target, b.Target) })
	return list
}

// hostConfig is what somebody has set for a container, as the engine says it.
type hostConfig struct {
	Memory                     int64
	RestartPolicy              struct{ Name string }
	PortBindings               map[string][]binding
	Privileged, ReadonlyRootfs bool
	CapDrop, CapAdd            []string
	SecurityOpt                []privilegeOption
	// MaskedPaths are the files of the kernel that the container does not see. An empty
	// list, other than none at all, tells that somebody has switched this off.
	MaskedPaths                               []string
	DeviceCgroupRules                         []string
	NetworkMode, PidMode, IpcMode, UsernsMode string
	CgroupnsMode                              string
	// Each entry has the form SOURCE:TARGET[:OPTIONS].
	Binds                []string
	Devices              []struct{ PathOnHost, PathInContainer, CgroupPermissions string }
	ExtraHosts, GroupAdd []string
	Tmpfs, Sysctls       map[string]string
	// AutoRemove tells that the engine removes the container when it stops.
	AutoRemove              bool
	Runtime, CpusetCpus     string
	ShmSize                 int64
	NanoCpus, CPUQuota      int64
	Init                    *bool
	DNS                     []string
	Ulimits, DeviceRequests []struct{}
}

// noNewPrivileges returns the option that counts: like in the engine, the last. It is
// zero if there is none.
func (h hostConfig) noNewPrivileges() privilegeOption {
	var decided privilegeOption
	for _, option := range h.SecurityOpt {
		if option == 1 || option == -1 {
			decided = option
		}
	}
	return decided
}

// hostProcesses reports whether the container shares something of the node with its programs.
func (h hostConfig) hostProcesses() bool {
	return slices.Contains([]string{h.PidMode, h.IpcMode, h.UsernsMode, h.CgroupnsMode}, "host")
}

// unconfined reports whether a protection is switched off or replaced that each container has.
func (h hostConfig) unconfined() bool {
	// The engine itself takes the label of SELinux from these.
	unlabeled := h.Privileged || h.PidMode == "host" || h.IpcMode == "host"
	return h.MaskedPaths != nil && len(h.MaskedPaths) == 0 || slices.Contains(h.SecurityOpt, unconfined) ||
		!unlabeled && slices.Contains(h.SecurityOpt, labelOff)
}

// SecurityOption returns the parts of an option of security_opt, such as "seccomp=unconfined".
func SecurityOption(option string) (name, value string) {
	name, value, ok := strings.Cut(option, "=")
	if !ok {
		name, value, _ = strings.Cut(option, ":")
	}
	return name, value
}

// Unconfined reports whether an option of security_opt switches a protection off that Docker gives
// to each container, or replaces it. Only what is known to do neither counts as harmless.
func Unconfined(option string) bool {
	name, value := SecurityOption(option)
	switch name {
	case "no-new-privileges":
		return false // It is off by default.
	case "apparmor":
		return value != "docker-default"
	case "seccomp":
		return value != "builtin"
	case "writable-cgroups":
		writable, err := strconv.ParseBool(value)
		return writable || err != nil
	}
	return true
}

// Address is the place of a container in a network.
type Address struct{ Network, IP string }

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
	// HostProcesses tells that the container sees the processes, the memory, the users, or the
	// control groups of the host.
	HostProcesses bool
	// Devices tells that the container uses devices of the host.
	Devices bool
	// Unconfined tells that a protection is switched off or replaced, such as AppArmor or seccomp.
	Unconfined bool
	// MemoryLimited tells that the container cannot use all memory of the host.
	MemoryLimited bool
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
// labelOff if it takes the label of SELinux, unconfined if it changes another protection,
// and 0 for every other entry. A profile for seccomp, which can be long, is dropped while
// the response of the engine is decoded.
type privilegeOption int8

const (
	unconfined privilegeOption = 2
	labelOff   privilegeOption = 3
)

// UnmarshalText implements encoding.TextUnmarshaler. It reads an entry like the
// engine does.
func (o *privilegeOption) UnmarshalText(text []byte) error {
	*o = 0
	option := string(text)
	name, value := SecurityOption(option)
	switch {
	case name == "label" && value == "disable":
		*o = labelOff
		return nil
	case Unconfined(option):
		*o = unconfined
		return nil
	case option == "no-new-privileges":
		*o = 1
		return nil
	case name != "no-new-privileges":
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

// Capabilities returns the names in list in one spelling, sorted.
func Capabilities(list []string) []string {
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
			Status    string
			ExitCode  int
			OOMKilled bool
			Error     string
			StartedAt time.Time
		}
		RestartCount int
		Config       struct {
			User, Image string
			Env         []envKey
		}
		HostConfig      hostConfig
		Mounts          []mount
		NetworkSettings struct {
			Networks map[string]struct{ IPAddress string }
			// What the engine has published in fact, also without a setting for it.
			Ports map[string][]binding
		}
	}
	if err := c.getJSON(ctx, "/containers/"+id+"/json", nil, &container); err != nil {
		return Detail{}, err
	}
	state := container.State
	detail := Detail{
		ImageID: container.Image, Image: container.Config.Image, EnvKeys: names(container.Config.Env),
		State: state.Status, ExitCode: state.ExitCode, OutOfMemory: state.OOMKilled, Error: state.Error, StartedAt: state.StartedAt,
		Restarts: container.RestartCount, RestartPolicy: cmp.Or(container.HostConfig.RestartPolicy.Name, "no"),
	}
	if detail.StartedAt.Year() < 2000 { // The engine has a date for "never" too.
		detail.StartedAt = time.Time{}
	}
	detail.Mounts = readMounts(container.Mounts)
	for name, network := range container.NetworkSettings.Networks {
		detail.Addresses = append(detail.Addresses, Address{name, network.IPAddress})
	}
	slices.SortFunc(detail.Addresses, func(a, b Address) int { return cmp.Compare(a.Network, b.Network) })

	host := container.HostConfig
	confinement := Confinement{
		User:           setting(container.Config.User),
		Privileged:     host.Privileged,
		ReadonlyRootfs: host.ReadonlyRootfs,
		CapDrop:        Capabilities(host.CapDrop),
		CapAdd:         Capabilities(host.CapAdd),
		NetworkMode:    setting(host.NetworkMode),
		Published:      published(host.PortBindings),
		HostProcesses:  host.hostProcesses(),
		Devices:        len(host.Devices)+len(host.DeviceCgroupRules)+len(host.DeviceRequests) > 0,
		Unconfined:     host.unconfined(),
		MemoryLimited:  host.Memory > 0,
	}
	option := host.noNewPrivileges()
	confinement.NoNewPrivileges = option > 0 || option == 0 && c.daemonNoNewPrivileges(ctx)
	sockets := append([]string{c.socket}, engineSockets...)
	for _, bind := range host.Binds {
		source, _, _ := strings.Cut(bind, ":")
		confinement.DockerSocket = confinement.DockerSocket || exposesSocket(source, sockets)
	}
	for _, mount := range container.Mounts {
		confinement.DockerSocket = confinement.DockerSocket || exposesSocket(mount.Source, sockets)
	}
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
	detail.ImageEnvKeys = names(image.Config.Env)
	detail.ImageDigests = digestsOf(image.RepoDigests)
	return detail, nil
}

// digestsOf returns the digests of an image from its names in repositories.
func digestsOf(names []string) []string {
	var digests []string
	for _, name := range names {
		if validImageDigest.MatchString(name) {
			_, digest, _ := strings.Cut(name, "@")
			digests = append(digests, digest)
		}
	}
	return bounded(digests, maxImageDigests)
}
