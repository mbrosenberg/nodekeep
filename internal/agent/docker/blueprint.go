package docker

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"net"
	"reflect"
	"slices"
	"strconv"
	"strings"
)

// Blueprint is how somebody has started a container, without what its image says anyway.
type Blueprint struct {
	Name, Image string
	// Service is its name in a Compose project, or empty.
	Service             string
	Command, Entrypoint []string
	User, WorkingDir    string
	// Environment has the values too, which may be secrets.
	Environment   map[string]string
	Mounts        []Mount
	Tmpfs         []string
	Published     []PublishedPort
	RestartPolicy string
	// Ended tells that it has done its job, and does not run any more.
	Ended bool
	// AutoRemove tells that the engine removes it when it stops.
	AutoRemove             bool
	Memory                 uint64
	NetworkMode            string // "host", "none", or empty
	Privileged, ReadOnly   bool
	NoNewPrivileges        bool
	CapAdd, CapDrop        []string
	Devices, Hosts, Groups []string
	Sysctls                map[string]string
	// Lost are the settings of the container that a blueprint does not have.
	Lost []string
}

// defaultShmSize is what the engine gives a container that asks for nothing else.
const defaultShmSize = 64 << 20

type imageConfig struct {
	Env, Cmd, Entrypoint []string
	User, WorkingDir     string
	Healthcheck          any
}

// Blueprint returns how a container was started.
func (c *Client) Blueprint(ctx context.Context, container Container) (Blueprint, error) {
	if !validID.MatchString(container.ID) {
		return Blueprint{}, ErrInvalidID
	}
	var detail struct {
		Image  string
		Config struct {
			imageConfig
			Image, Hostname string
		}
		State struct {
			Status   string
			ExitCode int
		}
		HostConfig      hostConfig
		Mounts          []mount
		NetworkSettings struct{ Networks map[string]struct{} }
	}
	if err := c.getJSON(ctx, "/containers/"+container.ID+"/json", nil, &detail); err != nil {
		return Blueprint{}, err
	}
	var image struct{ Config imageConfig }
	if validImageID.MatchString(detail.Image) {
		// Without the image, everything counts as said by the user.
		_ = c.getJSON(ctx, "/images/"+detail.Image+"/json", nil, &image)
	}
	config, host := detail.Config, detail.HostConfig
	b := Blueprint{
		Name: container.Name, Image: config.Image, Service: container.Service,
		RestartPolicy: host.RestartPolicy.Name, Ended: detail.State.Status == "exited" && detail.State.ExitCode == 0, AutoRemove: host.AutoRemove, Memory: uint64(max(0, host.Memory)), Published: published(host.PortBindings),
		Privileged: host.Privileged, ReadOnly: host.ReadonlyRootfs, NoNewPrivileges: host.noNewPrivileges() > 0, Environment: map[string]string{},
		CapAdd: host.CapAdd, CapDrop: host.CapDrop, Hosts: host.ExtraHosts, Groups: host.GroupAdd, Sysctls: host.Sysctls,
	}
	if !slices.Equal(config.Entrypoint, image.Config.Entrypoint) {
		b.Entrypoint, b.Command = config.Entrypoint, config.Cmd
		if len(b.Entrypoint) == 0 {
			b.Entrypoint = []string{""} // This is how to ask for none.
		}
	} else if !slices.Equal(config.Cmd, image.Config.Cmd) {
		b.Command = config.Cmd
	}
	if config.User != image.Config.User {
		b.User = config.User
	}
	if config.WorkingDir != image.Config.WorkingDir {
		b.WorkingDir = config.WorkingDir
	}
	if host.NetworkMode == "host" || host.NetworkMode == "none" {
		b.NetworkMode = host.NetworkMode
	}
	for _, item := range config.Env {
		if name, value, ok := strings.Cut(item, "="); ok && !slices.Contains(image.Config.Env, item) {
			b.Environment[name] = value
		}
	}
	for _, mount := range readMounts(detail.Mounts) {
		if mount.Volume == "" && mount.Path == "" {
			b.Tmpfs = append(b.Tmpfs, mount.Target)
		} else {
			b.Mounts = append(b.Mounts, mount)
		}
	}
	for target, options := range host.Tmpfs {
		b.Tmpfs = append(b.Tmpfs, strings.TrimSuffix(target+":"+options, ":"))
	}
	slices.Sort(b.Tmpfs)
	for _, device := range host.Devices {
		b.Devices = append(b.Devices, device.PathOnHost+":"+device.PathInContainer+":"+cmp.Or(device.CgroupPermissions, "rwm"))
	}
	if config.Healthcheck != nil && !reflect.DeepEqual(config.Healthcheck, image.Config.Healthcheck) {
		b.Lost = append(b.Lost, "its health check")
	}
	if slices.Contains([]string{host.PidMode, host.IpcMode, host.UsernsMode}, "host") {
		b.Lost = append(b.Lost, "that it sees the processes of the node")
	}
	if !strings.HasPrefix(config.Image, "sha256:") {
		var named struct {
			ID string `json:"Id"`
		}
		err := c.getJSON(ctx, "/images/"+config.Image+"/json", nil, &named)
		if errors.Is(err, ErrNotFound) || err == nil && named.ID != "" && named.ID != detail.Image {
			b.Lost = append(b.Lost, "the version that runs, because "+config.Image+" is another image by now")
		}
	}
	if strings.HasPrefix(host.NetworkMode, "container:") {
		b.Lost = append(b.Lost, "that it uses the network of another container, such as a VPN")
	}
	for _, network := range slices.Sorted(maps.Keys(detail.NetworkSettings.Networks)) {
		if !slices.Contains([]string{"bridge", "host", "none", container.Stack + "_default"}, network) {
			b.Lost = append(b.Lost, "its network "+network)
		}
	}
	if config.Hostname != "" && host.NetworkMode != "host" && !strings.HasPrefix(host.NetworkMode, "container:") && !strings.HasPrefix(container.ID, config.Hostname) {
		b.Lost = append(b.Lost, "its host name")
	}
	b.Lost = append(b.Lost, host.lost()...)
	return b, nil
}

// lost names the settings that a blueprint does not have.
func (h hostConfig) lost() []string {
	var lost []string
	for _, setting := range []struct {
		set  bool
		name string
	}{
		{len(h.DeviceRequests)+len(h.DeviceCgroupRules) > 0 || h.Runtime != "" && h.Runtime != "runc", "its access to devices such as a GPU"},
		{h.unconfined(), "that it runs without a protection of Docker, such as AppArmor"},
		{h.ShmSize > 0 && h.ShmSize != defaultShmSize, "the size of its shared memory"},
		{h.NanoCpus > 0 || h.CPUQuota > 0 || h.CpusetCpus != "", "its processor limit"},
		{len(h.Ulimits) > 0, "its ulimits"},
		{len(h.DNS) > 0, "its DNS servers"},
		{h.Init != nil && *h.Init, "its init process"},
	} {
		if setting.set {
			lost = append(lost, setting.name)
		}
	}
	return lost
}

// String returns the port like a Compose file has it.
func (p PublishedPort) String() string {
	text := ":" + strconv.Itoa(int(p.Port))
	if p.HostPort > 0 {
		text = strconv.Itoa(int(p.HostPort)) + text
	}
	if p.HostIP != "" {
		text = net.JoinHostPort(p.HostIP, text)
	}
	text = strings.TrimPrefix(text, ":")
	if p.Protocol != "tcp" {
		text += "/" + p.Protocol
	}
	return text
}
