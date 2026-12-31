package apps

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/mbrosenberg/nodekeep/internal/agent/compose"
	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
)

var (
	secretName = regexp.MustCompile(`(?i)pass|secret|token|key|credential|private|auth|salt|cookie|session|dsn|pwd`)
	// address matches the names of variables whose values can have a password in the middle.
	address = regexp.MustCompile(`(?i)_ur[li]$`)
)

// IsSecret reports whether the value of a variable is probably a secret, by its name.
func IsSecret(name string) bool { return secretName.MatchString(name) }

type takenService struct {
	Image       string            `yaml:"image"`
	PullPolicy  string            `yaml:"pull_policy"`
	Entrypoint  []string          `yaml:"entrypoint,omitempty"`
	Command     []string          `yaml:"command,omitempty"`
	User        string            `yaml:"user,omitempty"`
	WorkingDir  string            `yaml:"working_dir,omitempty"`
	Environment map[string]string `yaml:"environment,omitempty"`
	Volumes     []string          `yaml:"volumes,omitempty"`
	Tmpfs       []string          `yaml:"tmpfs,omitempty"`
	Ports       []string          `yaml:"ports,omitempty"`
	NetworkMode string            `yaml:"network_mode,omitempty"`
	Restart     string            `yaml:"restart,omitempty"`
	Memory      string            `yaml:"mem_limit,omitempty"`
	Privileged  bool              `yaml:"privileged,omitempty"`
	ReadOnly    bool              `yaml:"read_only,omitempty"`
	SecurityOpt []string          `yaml:"security_opt,omitempty"`
	CapAdd      []string          `yaml:"cap_add,omitempty"`
	CapDrop     []string          `yaml:"cap_drop,omitempty"`
	Devices     []string          `yaml:"devices,omitempty"`
	GroupAdd    []string          `yaml:"group_add,omitempty"`
	ExtraHosts  []string          `yaml:"extra_hosts,omitempty"`
	Sysctls     map[string]string `yaml:"sysctls,omitempty"`
}

type takenVolume struct {
	External bool   `yaml:"external"`
	Name     string `yaml:"name"`
}

// escaped returns a text in which Compose finds no variable.
func escaped(text string) string { return strings.ReplaceAll(text, "$", "$$") }

func escapedAll(texts []string) []string {
	var list []string
	for _, text := range texts {
		list = append(list, escaped(text))
	}
	return list
}

var unfitVariable = regexp.MustCompile(`[^A-Za-z0-9_]+`)

// variableName makes a name for a secret from that of a variable, which may have dots.
func variableName(name string) string {
	name = unfitVariable.ReplaceAllString(name, "_")
	if !compose.ValidVariable(name) {
		name = "SECRET_" + name
	}
	return name
}

// FromContainers makes a draft that does the same as containers that somebody has started
// without Nodekeep. The app keeps their volumes. values are the secrets that it needs.
func FromContainers(name string, blueprints []docker.Blueprint) (_ Draft, values map[string]string, err error) {
	file := struct {
		Services map[string]takenService `yaml:"services"`
		Volumes  map[string]takenVolume  `yaml:"volumes,omitempty"`
	}{map[string]takenService{}, map[string]takenVolume{}}
	values = map[string]string{}
	d := draft(name)
	var lost strings.Builder
	for _, b := range blueprints {
		if strings.HasPrefix(b.Image, "sha256:") {
			return Draft{}, nil, fault.Newf("The image of %s has no name, so Nodekeep could not start it again.", b.Name)
		}
		if b.AutoRemove {
			return Draft{}, nil, fault.Newf("Docker removes %s as soon as it stops, so Nodekeep could not bring it back after a failure. Start it again without --rm first.", b.Name)
		}
		// The others of its project find it by this name, so it stays if possible.
		service := b.Service
		if !validService.MatchString(service) {
			service = fitting(cmp.Or(b.Service, b.Name))
		}
		if _, ok := file.Services[service]; ok {
			return Draft{}, nil, fault.Newf("There are several containers of the service %s, but one node runs one of each. Remove the others first.", service)
		}
		item := takenService{
			// It is here already, and may exist nowhere else.
			Image: escaped(b.Image), PullPolicy: "missing", Entrypoint: escapedAll(b.Entrypoint), Command: escapedAll(b.Command),
			User: escaped(b.User), WorkingDir: escaped(b.WorkingDir), Environment: map[string]string{}, Tmpfs: escapedAll(b.Tmpfs), NetworkMode: b.NetworkMode,
			Privileged: b.Privileged, ReadOnly: b.ReadOnly, CapAdd: b.CapAdd, CapDrop: b.CapDrop, Devices: b.Devices, GroupAdd: b.Groups, ExtraHosts: b.Hosts, Sysctls: b.Sysctls,
		}
		if b.RestartPolicy != "no" {
			item.Restart = b.RestartPolicy
		}
		if item.Restart == "" && b.Ended {
			// Otherwise it would do its job, such as a migration, again and again.
			item.Restart = "no"
		}
		if len(b.Lost) > 0 {
			fmt.Fprintf(&lost, "# Nodekeep could not take this over from %s: %s.\n", b.Name, strings.Join(b.Lost, ", and "))
		}
		if b.Memory > 0 {
			item.Memory = size64(b.Memory)
		}
		if b.NoNewPrivileges {
			item.SecurityOpt = []string{"no-new-privileges:true"}
		}
		for _, port := range b.Published {
			item.Ports = append(item.Ports, port.String())
		}
		for _, name := range slices.Sorted(maps.Keys(b.Environment)) {
			value := b.Environment[name]
			if !IsSecret(name) && !address.MatchString(name) || value == "" {
				item.Environment[name] = escaped(value)
				continue
			}
			taken := func(secret string) bool { other, ok := values[secret]; return ok && other != value }
			secret := variableName(name)
			if taken(secret) {
				secret = variableName(strings.ToUpper(service) + "_" + secret)
			}
			for first, number := secret, 2; taken(secret); number++ {
				secret = fmt.Sprintf("%s_%d", first, number)
			}
			values[secret] = value
			item.Environment[name] = "${" + secret + "}"
		}
		for _, mount := range b.Mounts {
			if mount.Volume != "" {
				file.Volumes[mount.Volume] = takenVolume{true, mount.Volume}
			}
			text := escaped(mount.Volume + mount.Path + ":" + mount.Target)
			if mount.ReadOnly {
				text += ":ro"
			}
			item.Volumes = append(item.Volumes, text)
		}
		file.Services[service] = item
	}
	content, err := yaml.Marshal(file)
	if err != nil {
		return Draft{}, nil, err
	}
	parsed, err := Parse(string(content))
	if err != nil {
		return Draft{}, nil, err
	}
	d.App.Compose = lost.String() + parsed.String()
	return d, values, nil
}

// ExternalVolumes returns the names of the volumes that the app uses, but has not made. They
// stay when the app and its data are removed.
func (f *File) ExternalVolumes() []string {
	volumes := value(f.root.Content[0], "volumes")
	if volumes == nil {
		return nil
	}
	var names []string
	for i := 0; i+1 < len(volumes.Content); i += 2 {
		name, item := volumes.Content[i].Value, volumes.Content[i+1]
		if external := value(item, "external"); external == nil || external.Value != "true" {
			continue
		}
		if own := value(item, "name"); own != nil {
			name = own.Value
		}
		names = append(names, name)
	}
	return names
}

// FindPort finds out where the app of a draft answers.
func (a *Apps) FindPort(ctx context.Context, d *Draft) {
	if file, err := Parse(d.App.Compose); err == nil {
		a.findPort(ctx, d, file)
	}
}
