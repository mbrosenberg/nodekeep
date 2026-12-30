package apps

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/host"
	"github.com/mbrosenberg/nodekeep/internal/agent/platform"
	"github.com/mbrosenberg/nodekeep/internal/agent/registry"
)

// Service is one container of an app, as Compose understands it.
type Service struct {
	Name, Container, Image string
	MemoryLimit            uint64
	// Ports are those on which it may answer inside its network.
	Ports []int
	// Published are the ports of the node that lead to it, such as "8443/tcp".
	Published []string

	networks    []string
	joins       bool // whether it can be in a network of its own
	restart     bool
	environment map[string]string
}

// Joins reports whether the container can be in a network of its own. One that uses the
// network of the node cannot.
func (s Service) Joins() bool { return s.joins }

// Definition is what a Compose file describes, with all variables filled in.
type Definition struct {
	Services []Service // by name
	Warnings []string
	// Volumes and Folders have the data of the app. Folders of its own directory are not
	// among them.
	Volumes []Volume // by key
	Folders []Folder // by path
	// Shared are networks that other containers use too.
	Shared []string
}

// Volume is a volume that a service uses.
type Volume struct {
	// Key is what the file calls it, and Name its real name.
	Key, Name string
	// External tells that Compose does not make it.
	External bool
	// Placed tells that the file says where its data is, such as in a folder or on a server.
	// Another volume with the same options has the same data.
	Placed bool
}

// Folder is a folder or a file of the node that a service sees.
type Folder struct {
	Path string
	// ReadOnly tells that no service can change it.
	ReadOnly bool
	// System tells that it is a part of the operating system.
	System bool
}

func (d *Definition) addVolume(volume Volume) {
	if !slices.Contains(d.Volumes, volume) {
		d.Volumes = append(d.Volumes, volume)
	}
}

func (d *Definition) addFolder(folder Folder) {
	i := slices.IndexFunc(d.Folders, func(f Folder) bool { return f.Path == folder.Path })
	if i < 0 {
		d.Folders = append(d.Folders, folder)
		return
	}
	d.Folders[i].ReadOnly = d.Folders[i].ReadOnly && folder.ReadOnly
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

// Database returns the kind of database that runs in the container, or nil.
func (s Service) Database() *Database { return databaseOf(s.Image) }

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
		PostStart   []hook            `json:"post_start"`
		PreStop     []hook            `json:"pre_stop"`
		DependsOn   map[string]struct {
			Condition string `json:"condition"`
		} `json:"depends_on"`
	} `json:"services"`
	Networks map[string]struct {
		Name     string `json:"name"`
		External bool   `json:"external"`
	} `json:"networks"`
	Volumes map[string]struct {
		Name       string            `json:"name"`
		External   bool              `json:"external"`
		DriverOpts map[string]string `json:"driver_opts"`
	} `json:"volumes"`
}

// hook is a program that Compose runs in a container.
type hook struct {
	Privileged bool `json:"privileged"`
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

// define reads what Compose has made of a file. It refuses what would let the app take
// over Nodekeep, and warns of what gives it power over the node. dir is the directory of
// the app, and protected are those that no app may see.
func define(app string, data []byte, dir string, protected []string) (Definition, error) {
	var file resolved
	// Compose escapes the dollar signs of its answer, so that it can read it again.
	data = bytes.ReplaceAll(data, []byte("$$"), []byte("$"))
	if err := json.Unmarshal(data, &file); err != nil {
		return Definition{}, fault.New("Docker Compose did not answer properly")
	}
	if len(file.Services) == 0 {
		return Definition{}, fault.New("the file describes no services")
	}
	var d Definition
	for _, key := range slices.Sorted(maps.Keys(file.Networks)) {
		if name := file.Networks[key].Name; platform.OwnsNetwork(name) {
			return Definition{}, fault.Newf("the network %s belongs to Nodekeep", name)
		} else if !strings.HasPrefix(name, app+"_") {
			d.Shared = append(d.Shared, name)
			d.Warnings = append(d.Warnings, "It joins the network "+name+", so other containers there can reach it.")
		}
	}
	jobs := map[string]bool{} // services that others wait for until they have ended
	for _, s := range file.Services {
		for name, other := range s.DependsOn {
			jobs[name] = jobs[name] || other.Condition == "service_completed_successfully"
		}
	}
	for _, name := range slices.Sorted(maps.Keys(file.Services)) {
		s := file.Services[name]
		service := Service{Name: name, Container: s.ContainerName, Image: s.Image, environment: s.Environment, restart: s.Restart != "" || jobs[name], joins: s.NetworkMode == "", networks: slices.Sorted(maps.Keys(s.Networks))}
		if service.Container == "" {
			service.Container = containerName(app, name)
		}
		warn := func(format string, args ...any) {
			d.Warnings = append(d.Warnings, service.Container+" "+fmt.Sprintf(format, args...)+".")
		}
		replicas := 1
		for _, count := range []*int{s.Scale, s.Deploy.Replicas} {
			if count != nil {
				replicas = *count
			}
		}
		switch {
		case !validService.MatchString(name):
			return Definition{}, fault.Newf("the service name %q may have lowercase letters, digits, and dashes only", name)
		case s.Image == "":
			return Definition{}, fault.Newf("%s has no image; Nodekeep runs images only, and builds none on the node", name)
		case replicas > 1:
			return Definition{}, fault.Newf("%s wants %d containers; one node runs one of each", name, replicas)
		case platform.OwnsContainer(service.Container):
			return Definition{}, fault.Newf("the container name %s belongs to Nodekeep", service.Container)
		}
		// Another container may be one of Nodekeep.
		for _, shared := range append([]string{s.NetworkMode, s.PID, s.IPC}, s.VolumesFrom...) {
			if strings.HasPrefix(shared, "container:") {
				return Definition{}, fault.Newf("%s cannot share anything with a container outside of the app", name)
			}
		}
		// Docker takes the name of any network here, also of one of Nodekeep.
		if s.NetworkMode != "" && !slices.Contains([]string{"none", "host", "bridge"}, s.NetworkMode) && !strings.HasPrefix(s.NetworkMode, "service:") {
			return Definition{}, fault.Newf("%s cannot join the network %s with network_mode; use networks", name, s.NetworkMode)
		}
		for _, limit := range []json.Number{s.Deploy.Resources.Limits.Memory, s.MemoryLimit} {
			if bytes, err := strconv.ParseUint(limit.String(), 10, 64); err == nil && bytes > 0 {
				service.MemoryLimit = bytes
			}
		}
		confinement := docker.Confinement{
			Privileged: s.Privileged || slices.ContainsFunc(slices.Concat(s.PostStart, s.PreStop), func(h hook) bool { return h.Privileged }), CapAdd: docker.Capabilities(s.CapAdd), NetworkMode: s.NetworkMode, Devices: len(s.Devices) > 0,
			HostProcesses: slices.Contains([]string{s.PID, s.IPC, s.UserNS}, "host"), MemoryLimited: service.MemoryLimit > 0,
		}
		for _, port := range s.Ports {
			service.Ports = append(service.Ports, port.Target)
			if port.Published != "" {
				number, _ := strconv.ParseUint(port.Published, 10, 16) // zero for a range
				confinement.Published = append(confinement.Published, docker.PublishedPort{HostIP: port.HostIP, HostPort: uint16(number), Protocol: port.Protocol})
			}
		}
		service.Published = confinement.OpenPorts()
		for _, port := range s.Expose {
			number, _, _ := strings.Cut(port, "/")
			if value, err := strconv.Atoi(number); err == nil {
				service.Ports = append(service.Ports, value)
			}
		}
		slices.Sort(service.Ports)
		service.Ports = slices.Compact(service.Ports)

		for _, volume := range s.Volumes {
			var folders []string
			if volume.Type == "bind" {
				folder := volume.Source
				if !filepath.IsAbs(folder) {
					folder = filepath.Join(dir, folder)
				}
				folders = []string{folder}
			}
			if volume.Type == "volume" && volume.Source != "" {
				source := file.Volumes[volume.Source]
				folders = mounted(source.DriverOpts)
				d.addVolume(Volume{Key: volume.Source, Name: source.Name, External: source.External, Placed: len(source.DriverOpts) > 0})
				if owner, _, ok := strings.Cut(source.Name, "_"); ok && owner != app {
					warn("uses the data of %s, in the volume %s", owner, source.Name)
				}
			}
			for _, folder := range folders {
				// A container can put links into its own folder, and Docker follows them.
				target := resolve(folder)
				if own := resolve(dir); within(target, own) {
					// Nodekeep writes there as root, and then lets Compose read it.
					if !volume.ReadOnly && (target == own || slices.Contains(written, target[len(own)+1:])) {
						return Definition{}, fault.Newf("%s must not change its own compose.yaml, because it could then control the node; mount a folder such as ./data", name)
					}
					continue
				}
				if slices.ContainsFunc(protected, func(path string) bool { return overlaps(folder, path) || overlaps(target, resolve(path)) }) {
					return Definition{}, fault.Newf("%s must not see %s, because it could then control the node", name, folder)
				}
				system := sensitive(folder) || sensitive(target)
				if !volume.ReadOnly && system {
					warn("can change %s on the node", folder)
				}
				if volume.Type == "bind" {
					d.addFolder(Folder{Path: target, ReadOnly: volume.ReadOnly, System: system})
				}
			}
		}
		for _, power := range confinement.Powers() {
			warn("%s", strings.ToLower(power[:1])+power[1:])
		}
		if r, err := registry.Parse(s.Image); err == nil && r.Digest == "" && r.Tag == "latest" {
			warn("uses whatever version is the newest. With a version, Nodekeep can tell what is new, and go back")
		}
		d.Services = append(d.Services, service)
	}
	slices.SortFunc(d.Volumes, func(a, b Volume) int { return strings.Compare(a.Key, b.Key) })
	slices.SortFunc(d.Folders, func(a, b Folder) int { return strings.Compare(a.Path, b.Path) })
	return d, nil
}

// written are the files that Nodekeep writes into the folder of an app.
var written = []string{"compose.yaml", "compose.override.yaml", ".env"}

// mounted returns the folders of the node that a volume shows because of the options of
// its driver: its device, or the layers of an overlay.
func mounted(options map[string]string) []string {
	paths := []string{options["device"]}
	for option := range strings.SplitSeq(options["o"], ",") {
		_, value, _ := strings.Cut(option, "=")
		paths = append(paths, strings.Split(value, ":")...)
	}
	return slices.DeleteFunc(paths, func(path string) bool { return !filepath.IsAbs(path) })
}

// resolve follows the links in a path, as far as it exists.
func resolve(path string) string {
	rest := ""
	for existing := filepath.Clean(path); ; existing = filepath.Dir(existing) {
		if target, err := filepath.EvalSymlinks(existing); err == nil {
			return filepath.Join(target, rest)
		}
		if existing == filepath.Dir(existing) {
			return path
		}
		rest = filepath.Join(filepath.Base(existing), rest)
	}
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
	return slices.ContainsFunc(append([]string{"/root"}, host.SystemDirs...), func(path string) bool {
		return overlaps(folder, path)
	})
}
