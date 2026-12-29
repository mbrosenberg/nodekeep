package apps

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/mbrosenberg/nodekeep/internal/agent/platform"
)

// Service is one container of an app, as Compose understands it.
type Service struct {
	Name, Container, Image string
	MemoryLimit            uint64
	// Ports are those on which it may answer inside its network.
	Ports []int
	// Published are the ports of the node that lead to it, such as "8443/tcp".
	Published []string
	// Volumes are the names of its volumes, as Docker knows them.
	Volumes []string
	// Folders are the paths of the node that it sees.
	Folders []string

	networks    []string
	joins       bool // whether it can be in a network of its own
	restart     bool
	environment map[string]string
}

// Definition is what a Compose file describes, with all variables filled in.
type Definition struct {
	Services []Service // by name
	Warnings []string
}

// Service returns the service with a name, or nil.
func (d Definition) Service(name string) *Service {
	i := slices.IndexFunc(d.Services, func(s Service) bool { return s.Name == name })
	if i < 0 {
		return nil
	}
	return &d.Services[i]
}

// Variable returns the value of a variable of its container.
func (s Service) Variable(name string) string { return s.environment[name] }

// resolved is the part of the output of "docker compose config" that matters here.
type resolved struct {
	Services map[string]struct {
		Image         string            `json:"image"`
		Build         json.RawMessage   `json:"build"`
		ContainerName string            `json:"container_name"`
		Environment   map[string]string `json:"environment"`
		Expose        []string          `json:"expose"`
		Ports         []struct {
			Target    int    `json:"target"`
			Published string `json:"published"`
			Protocol  string `json:"protocol"`
			HostIP    string `json:"host_ip"`
		} `json:"ports"`
		MemoryLimit json.Number `json:"mem_limit"`
		Deploy      struct {
			Replicas  *int `json:"replicas"`
			Resources struct {
				Limits struct {
					Memory json.Number `json:"memory"`
				} `json:"limits"`
			} `json:"resources"`
		} `json:"deploy"`
		Scale       *int                       `json:"scale"`
		Restart     string                     `json:"restart"`
		NetworkMode string                     `json:"network_mode"`
		Networks    map[string]json.RawMessage `json:"networks"`
		Volumes     []struct {
			Type     string `json:"type"`
			Source   string `json:"source"`
			ReadOnly bool   `json:"read_only"`
		} `json:"volumes"`
		Privileged  bool              `json:"privileged"`
		CapAdd      []string          `json:"cap_add"`
		Devices     []json.RawMessage `json:"devices"`
		PID         string            `json:"pid"`
		IPC         string            `json:"ipc"`
		UserNS      string            `json:"userns_mode"`
		VolumesFrom []string          `json:"volumes_from"`
	} `json:"services"`
	Networks map[string]struct {
		Name     string `json:"name"`
		External bool   `json:"external"`
	} `json:"networks"`
	Volumes map[string]struct {
		Name       string            `json:"name"`
		DriverOpts map[string]string `json:"driver_opts"`
	} `json:"volumes"`
}

var validService = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,62}$`)

// containerName is what Nodekeep calls the container of a service, unless the Compose
// file has a name for it: "photos-db" for the service db of the app photos.
func containerName(app, service string) string {
	if service == app || strings.HasPrefix(service, app+"-") {
		return service
	}
	return app + "-" + service
}

// harmless are the capabilities that give no power over the node.
var harmless = []string{"CHOWN", "DAC_OVERRIDE", "FOWNER", "FSETID", "KILL", "NET_BIND_SERVICE", "SETGID", "SETUID", "SETPCAP", "SYS_CHROOT", "SETFCAP", "AUDIT_WRITE", "MKNOD"}

// define reads what Compose has made of a file. It refuses what would let the app take
// over Nodekeep, and warns of what gives it power over the node. dir is the directory of
// the app, and protected that of Nodekeep.
func define(app string, data []byte, dir, protected string) (Definition, error) {
	var file resolved
	if err := json.Unmarshal(data, &file); err != nil {
		return Definition{}, fmt.Errorf("read the answer of Docker Compose: %w", err)
	}
	if len(file.Services) == 0 {
		return Definition{}, errors.New("the file describes no services")
	}
	var d Definition
	warn := func(format string, args ...any) { d.Warnings = append(d.Warnings, fmt.Sprintf(format, args...)) }
	for _, key := range slices.Sorted(maps.Keys(file.Networks)) {
		if name := file.Networks[key].Name; reserved(name) {
			return Definition{}, fmt.Errorf("the network %s belongs to Nodekeep", name)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(file.Services)) {
		s := file.Services[name]
		service := Service{Name: name, Container: s.ContainerName, Image: s.Image, environment: s.Environment, restart: s.Restart != "", joins: s.NetworkMode == "", networks: slices.Sorted(maps.Keys(s.Networks))}
		if service.Container == "" {
			service.Container = containerName(app, name)
		}
		replicas := 1
		for _, count := range []*int{s.Scale, s.Deploy.Replicas} {
			if count != nil {
				replicas = *count
			}
		}
		switch {
		case !validService.MatchString(name):
			return Definition{}, fmt.Errorf("the service name %q may have lowercase letters, digits, and dashes only", name)
		case s.Image == "":
			return Definition{}, fmt.Errorf("%s has no image; Nodekeep runs images only, and builds none on the node", name)
		case replicas > 1:
			return Definition{}, fmt.Errorf("%s wants %d containers; one node runs one of each", name, replicas)
		case slices.ContainsFunc(platform.Services, func(p platform.Service) bool { return p.Container == service.Container }):
			return Definition{}, fmt.Errorf("the container name %s belongs to Nodekeep", service.Container)
		}
		// Another container may be one of Nodekeep.
		for _, shared := range append([]string{s.NetworkMode, s.PID, s.IPC}, s.VolumesFrom...) {
			if strings.HasPrefix(shared, "container:") {
				return Definition{}, fmt.Errorf("%s cannot share anything with a container outside of the app", name)
			}
		}
		for _, limit := range []json.Number{s.Deploy.Resources.Limits.Memory, s.MemoryLimit} {
			if bytes, err := strconv.ParseUint(limit.String(), 10, 64); err == nil && bytes > 0 {
				service.MemoryLimit = bytes
			}
		}
		for _, port := range s.Ports {
			service.Ports = append(service.Ports, port.Target)
			if port.Published != "" && !strings.HasPrefix(port.HostIP, "127.") {
				service.Published = append(service.Published, port.Published+"/"+port.Protocol)
			}
		}
		for _, port := range s.Expose {
			number, _, _ := strings.Cut(port, "/")
			if value, err := strconv.Atoi(number); err == nil {
				service.Ports = append(service.Ports, value)
			}
		}
		slices.Sort(service.Ports)
		service.Ports = slices.Compact(service.Ports)

		for _, volume := range s.Volumes {
			if volume.Type == "volume" && volume.Source != "" {
				service.Volumes = append(service.Volumes, file.Volumes[volume.Source].Name)
				if device := file.Volumes[volume.Source].DriverOpts["device"]; device != "" {
					service.Folders = append(service.Folders, device)
				}
			}
			if volume.Type == "bind" {
				folder := volume.Source
				if !filepath.IsAbs(folder) {
					folder = filepath.Join(dir, folder)
				}
				service.Folders = append(service.Folders, folder)
				if !volume.ReadOnly && sensitive(folder) && !within(folder, dir) {
					warn("%s can change %s on the node.", service.Container, folder)
				}
			}
		}
		for _, folder := range service.Folders {
			if !within(folder, dir) && slices.ContainsFunc([]string{protected, "/run/docker.sock", "/run/nodekeep", "/run/nodekeep-agent", "/var/lib/docker"}, func(path string) bool {
				return overlaps(folder, path)
			}) {
				return Definition{}, fmt.Errorf("%s must not see %s, because it could then control the node", name, folder)
			}
		}
		if len(service.Published) > 0 {
			warn("%s opens the port %s of the node, past Traefik and the sign-in.", service.Container, strings.Join(service.Published, ", "))
		}
		if s.Privileged {
			warn("%s runs privileged, so it can control the node.", service.Container)
		}
		if s.NetworkMode == "host" {
			warn("%s uses the network of the node itself.", service.Container)
		}
		for _, mode := range []string{s.PID, s.IPC, s.UserNS} {
			if mode == "host" {
				warn("%s is not separated from the programs of the node.", service.Container)
				break
			}
		}
		if len(s.Devices) > 0 {
			warn("%s uses devices of the node.", service.Container)
		}
		var powers []string
		for _, capability := range s.CapAdd {
			if name := strings.TrimPrefix(strings.ToUpper(capability), "CAP_"); !slices.Contains(harmless, name) {
				powers = append(powers, name)
			}
		}
		if len(powers) > 0 {
			warn("%s has more rights than usual: %s.", service.Container, strings.Join(powers, ", "))
		}
		if service.MemoryLimit == 0 {
			warn("%s has no memory limit, so it can take the memory of all others.", service.Container)
		}
		if tag := tagOf(s.Image); tag == "" || tag == "latest" {
			warn("%s uses whatever version is the newest. With a version, Nodekeep can tell what is new, and go back.", service.Container)
		}
		d.Services = append(d.Services, service)
	}
	return d, nil
}

// tagOf returns the tag of an image, or its digest, or "" if it has neither.
func tagOf(image string) string {
	if _, digest, ok := strings.Cut(image, "@"); ok {
		return digest
	}
	if _, tag, ok := strings.Cut(image[strings.LastIndex(image, "/")+1:], ":"); ok {
		return tag
	}
	return ""
}

func reserved(network string) bool {
	return network == platform.ControlNetwork || network == platform.SecretsNetwork
}

func within(path, dir string) bool {
	relative, err := filepath.Rel(dir, path)
	return err == nil && filepath.IsLocal(relative)
}

// overlaps reports whether one path contains the other. /var/run is a link to /run.
func overlaps(a, b string) bool {
	if rest, ok := strings.CutPrefix(filepath.Clean(a), "/var/run"); ok && (rest == "" || rest[0] == '/') {
		a = "/run" + rest
	}
	return within(a, b) || within(b, a)
}

func sensitive(folder string) bool {
	return slices.ContainsFunc([]string{"/etc", "/usr", "/boot", "/bin", "/sbin", "/lib", "/root", "/proc", "/sys", "/dev", "/run"}, func(path string) bool {
		return overlaps(folder, path)
	})
}
