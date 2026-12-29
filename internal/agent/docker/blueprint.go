package docker

import (
	"cmp"
	"context"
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
	Environment            []Variable
	Mounts                 []Mount
	Tmpfs                  []string
	Published              []PublishedPort
	RestartPolicy          string
	Memory                 uint64
	NetworkMode            string // "host", "none", or empty
	Privileged, ReadOnly   bool
	NoNewPrivileges        bool
	CapAdd, CapDrop        []string
	Devices, Hosts, Groups []string
	Sysctls                map[string]string
}

// Variable is one variable of a container.
type Variable struct{ Name, Value string }

type imageConfig struct {
	Env, Cmd, Entrypoint []string
	User, WorkingDir     string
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
			Image string
		}
		HostConfig struct {
			Memory                      int64
			RestartPolicy               struct{ Name string }
			PortBindings                map[string][]binding
			Privileged, ReadonlyRootfs  bool
			CapAdd, CapDrop, ExtraHosts []string
			GroupAdd                    []string
			SecurityOpt                 []privilegeOption
			NetworkMode                 string
			Tmpfs, Sysctls              map[string]string
			Devices                     []struct{ PathOnHost, PathInContainer, CgroupPermissions string }
		}
		Mounts []struct {
			Type, Name, Source, Destination string
			RW                              bool
		}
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
		RestartPolicy: cmp.Or(host.RestartPolicy.Name, "no"), Memory: uint64(max(0, host.Memory)), Published: published(host.PortBindings),
		Privileged: host.Privileged, ReadOnly: host.ReadonlyRootfs, NoNewPrivileges: slices.Contains(host.SecurityOpt, 1),
		CapAdd: host.CapAdd, CapDrop: host.CapDrop, Hosts: host.ExtraHosts, Groups: host.GroupAdd, Sysctls: host.Sysctls,
	}
	if !slices.Equal(config.Entrypoint, image.Config.Entrypoint) {
		b.Entrypoint, b.Command = config.Entrypoint, config.Cmd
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
			b.Environment = append(b.Environment, Variable{name, value})
		}
	}
	for _, mount := range detail.Mounts {
		switch item := (Mount{Target: mount.Destination, Source: mount.Source, ReadOnly: !mount.RW}); mount.Type {
		case "volume":
			item.Source = mount.Name
			b.Mounts = append(b.Mounts, item)
		case "bind":
			b.Mounts = append(b.Mounts, item)
		case "tmpfs":
			b.Tmpfs = append(b.Tmpfs, mount.Destination)
		}
	}
	for target, options := range host.Tmpfs {
		b.Tmpfs = append(b.Tmpfs, strings.TrimSuffix(target+":"+options, ":"))
	}
	slices.Sort(b.Tmpfs)
	slices.SortFunc(b.Mounts, func(a, b Mount) int { return cmp.Compare(a.Target, b.Target) })
	for _, device := range host.Devices {
		b.Devices = append(b.Devices, device.PathOnHost+":"+device.PathInContainer+":"+cmp.Or(device.CgroupPermissions, "rwm"))
	}
	return b, nil
}

// String returns the port like a Compose file has it.
func (p PublishedPort) String() string {
	text := strconv.Itoa(int(p.Port))
	if p.HostPort > 0 {
		text = strconv.Itoa(int(p.HostPort)) + ":" + text
	}
	if p.HostIP != "" {
		text = p.HostIP + ":" + text
		if strings.Contains(p.HostIP, ":") {
			text = "[" + p.HostIP + "]" + strings.TrimPrefix(text, p.HostIP)
		}
	}
	if p.Protocol != "tcp" {
		text += "/" + p.Protocol
	}
	return text
}
