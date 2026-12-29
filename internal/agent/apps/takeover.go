package apps

import (
	"bytes"
	"cmp"
	"context"
	"regexp"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
)

// secretName matches the names of variables whose values do not belong into a file.
var secretName = regexp.MustCompile(`(?i)(pass|secret|token|key|credential|dsn|_url$|_uri$)`)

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

// FromContainers makes a draft that does the same as containers that somebody has started
// without Nodekeep. The app keeps their volumes. values are the secrets that it needs.
func (a *Apps) FromContainers(ctx context.Context, name string, blueprints []docker.Blueprint) (_ Draft, values map[string]string, err error) {
	file := struct {
		Services map[string]takenService `yaml:"services"`
		Volumes  map[string]takenVolume  `yaml:"volumes,omitempty"`
	}{map[string]takenService{}, map[string]takenVolume{}}
	values = map[string]string{}
	d := draft(name)
	for _, b := range blueprints {
		if strings.HasPrefix(b.Image, "sha256:") {
			return Draft{}, nil, fault.Newf("The image of %s has no name, so Nodekeep could not start it again.", b.Name)
		}
		service := strings.Trim(unfit.ReplaceAllString(strings.ToLower(cmp.Or(b.Service, b.Name)), "-"), "-")
		item := takenService{
			// It is here already, and may exist nowhere else.
			Image: escaped(b.Image), PullPolicy: "missing", Entrypoint: escapedAll(b.Entrypoint), Command: escapedAll(b.Command),
			User: escaped(b.User), WorkingDir: escaped(b.WorkingDir), Environment: map[string]string{}, Tmpfs: escapedAll(b.Tmpfs), NetworkMode: b.NetworkMode,
			Privileged: b.Privileged, ReadOnly: b.ReadOnly, CapAdd: b.CapAdd, CapDrop: b.CapDrop, Devices: b.Devices, GroupAdd: b.Groups, ExtraHosts: b.Hosts, Sysctls: b.Sysctls,
		}
		if b.RestartPolicy != "no" {
			item.Restart = b.RestartPolicy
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
		for _, variable := range b.Environment {
			if !secretName.MatchString(variable.Name) || variable.Value == "" {
				item.Environment[variable.Name] = escaped(variable.Value)
				continue
			}
			secret := variable.Name
			if other, ok := values[secret]; ok && other != variable.Value {
				secret = strings.ToUpper(strings.ReplaceAll(service, "-", "_")) + "_" + secret
			}
			values[secret] = variable.Value
			item.Environment[variable.Name] = "${" + secret + "}"
		}
		for _, mount := range b.Mounts {
			source := mount.Source
			if !strings.HasPrefix(source, "/") {
				file.Volumes[source] = takenVolume{true, source}
			}
			text := escaped(source + ":" + mount.Target)
			if mount.ReadOnly {
				text += ":ro"
			}
			item.Volumes = append(item.Volumes, text)
		}
		file.Services[service] = item
	}
	var content bytes.Buffer
	encoder := yaml.NewEncoder(&content)
	encoder.SetIndent(2)
	if err := encoder.Encode(file); err != nil {
		return Draft{}, nil, err
	}
	d.App.Compose = content.String()
	parsed, err := Parse(d.App.Compose)
	if err != nil {
		return Draft{}, nil, err
	}
	a.findPort(ctx, &d, parsed)
	return d, values, nil
}
