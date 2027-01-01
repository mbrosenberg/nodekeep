package apps

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/homenet"
	"github.com/mbrosenberg/nodekeep/internal/agent/host"
	"github.com/mbrosenberg/nodekeep/internal/agent/platform"
	"github.com/mbrosenberg/nodekeep/internal/agent/registry"
	"github.com/mbrosenberg/nodekeep/internal/agent/vault"
	"github.com/mbrosenberg/nodekeep/internal/text"
)

// Service is one container of an app, as Compose understands it.
type Service struct {
	Name, Container, Image string
	MemoryLimit            uint64
	// Ports are those on which it may answer inside its network.
	Ports []int
	// Published are the ports of the node that lead to it, such as "8443/tcp".
	Published []string
	// NetworkMode is empty for a container with networks of its own. "host" is that of the node.
	NetworkMode string
	// Mounts are the volumes and folders that it sees.
	Mounts []Mount

	networks    []string
	restart     bool
	logging     bool
	dns         bool // whether it asks DNS servers of its own
	environment map[string]string
}

// Mount is a volume or a folder of the node in a container.
type Mount struct {
	// Target is where the container sees it.
	Target string
	// Volume is what the file calls the volume. It is empty for a folder.
	Volume string
	// Folder is the one of the node, without any links. It is empty for a volume.
	Folder string
	// Part tells that it is not all of the volume.
	Part     bool
	ReadOnly bool
}

// Mount returns the one in which a folder of the container is, or nil.
func (s Service) Mount(folder string) *Mount {
	var found *Mount
	for i, mount := range s.Mounts {
		if host.Within(folder, mount.Target) && (found == nil || len(mount.Target) > len(found.Target)) {
			found = &s.Mounts[i]
		}
	}
	return found
}

// Joins reports whether the container can be in a network of its own. One that uses the
// network of the node cannot.
func (s Service) Joins() bool { return s.NetworkMode == "" }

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

	// Paths are all folders of the node that its services and volumes name, before any links.
	Paths []string
	// Placement says what of it is somewhere else than in the Compose file. moved are the folders that
	// the services see because of that, as Compose writes them.
	Placement Placement
	moved     map[string][]object

	// refused is why the app must not start, although all of the above is known, and lost why it
	// cannot start right now.
	refused, lost error
}

// BackupFolder is a folder of the node with backups.
type BackupFolder struct {
	Path string
	// Closed tells that no app may change it. Otherwise, the user only hears about it.
	Closed bool
}

// VolumesFolder is a folder of the node in which Nodekeep keeps volumes that have moved there.
type VolumesFolder struct {
	Path string
	// Apps are the names of those that have a volume in it.
	Apps []string
	// Removed tells that it also has volumes of apps that are gone, and can come back.
	Removed bool
}

// places are the folders of the node that matter for what an app may see.
type places struct {
	protected []string // which no app may see
	backups   []BackupFolder
	volumes   []VolumesFolder
	// own is where the data of the app itself is.
	own Placement
}

func (d *Definition) refuse(reason error) {
	if d.refused == nil {
		d.refused = reason
	}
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
	// Folder is where Nodekeep has brought its data. It is empty if Docker keeps it.
	Folder string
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
				Reservations struct {
					Devices []json.RawMessage `json:"devices"`
				} `json:"reservations"`
			} `json:"resources"`
		} `json:"deploy"`
		Scale       *int            `json:"scale"`
		Restart     string          `json:"restart"`
		Logging     json.RawMessage `json:"logging"`
		NetworkMode string          `json:"network_mode"`
		Hostname    string          `json:"hostname"`
		DNS         []string        `json:"dns"`
		Networks    map[string]struct {
			Aliases []string `json:"aliases"`
		} `json:"networks"`
		Volumes []struct {
			Type     string `json:"type"`
			Source   string `json:"source"`
			Target   string `json:"target"`
			ReadOnly bool   `json:"read_only"`
			Volume   struct {
				Subpath string `json:"subpath"`
			} `json:"volume"`
		} `json:"volumes"`
		Privileged  bool              `json:"privileged"`
		CapAdd      []string          `json:"cap_add"`
		Devices     []json.RawMessage `json:"devices"`
		DeviceRules []string          `json:"device_cgroup_rules"`
		GPUs        []json.RawMessage `json:"gpus"`
		SecurityOpt []string          `json:"security_opt"`
		PID         string            `json:"pid"`
		IPC         string            `json:"ipc"`
		UserNS      string            `json:"userns_mode"`
		Cgroup      string            `json:"cgroup"`
		VolumesFrom []string          `json:"volumes_from"`
		Provider    json.RawMessage   `json:"provider"`
		APISocket   bool              `json:"use_api_socket"`
		Models      json.RawMessage   `json:"models"`
		PreStart    json.RawMessage   `json:"pre_start"`
		PostStart   []hook            `json:"post_start"`
		PreStop     []hook            `json:"pre_stop"`
		DependsOn   map[string]struct {
			Condition string `json:"condition"`
		} `json:"depends_on"`
	} `json:"services"`
	Networks map[string]network `json:"networks"`
	Volumes  map[string]struct {
		Name       string            `json:"name"`
		External   bool              `json:"external"`
		Driver     string            `json:"driver"`
		DriverOpts map[string]string `json:"driver_opts"`
	} `json:"volumes"`
	Configs map[string]origin `json:"configs"`
	Secrets map[string]origin `json:"secrets"`
}

// network is a network of an app.
type network struct {
	Name       string            `json:"name"`
	Driver     string            `json:"driver"`
	DriverOpts map[string]string `json:"driver_opts"`
	IPAM       struct {
		Config []struct {
			Subnet string `json:"subnet"`
		} `json:"config"`
	} `json:"ipam"`
}

// bridged reports whether the node is between the network and all others. Docker takes this driver
// if the file names none.
func (n network) bridged() bool { return n.Driver == "" || n.Driver == "bridge" }

// Options of the driver for bridges with which a network gets another interface than its own.
const (
	bridgeName    = "com.docker.network.bridge.name"
	defaultBridge = "com.docker.network.bridge.default_bridge"
)

// check returns why an app must not have the network. local returns those of the node itself. waiting
// tells that a variable in the addresses has no value yet.
func (n network) check(local func() []netip.Prefix, waiting bool) error {
	// The firewall knows a network by its interface. Docker would take one that exists already, or
	// one with a name that the rules cannot have, and then no limit holds.
	if _, ok := n.DriverOpts[bridgeName]; ok {
		return fault.New("must have an interface of its own; leave out " + bridgeName)
	}
	if value, ok := n.DriverOpts[defaultBridge]; ok && value != "false" {
		return fault.New("must have an interface of its own; leave out " + defaultBridge)
	}
	if !n.bridged() || waiting {
		return nil
	}
	for _, config := range n.IPAM.Config {
		if config.Subnet == "" {
			continue // Docker chooses one.
		}
		// The node sends whatever is for these addresses to the app, also from its own programs.
		subnet, err := netip.ParsePrefix(config.Subnet)
		if err != nil || !homenet.Private(subnet) {
			return fault.Newf("must not have the addresses %s, which are not private; take some within 172.16.0.0/12, or leave the choice to Docker", config.Subnet)
		}
		for _, own := range local() {
			if own.Overlaps(subnet) {
				return fault.Newf("must not have the addresses %s, because the node is in the network %s; take others, or leave the choice to Docker", config.Subnet, own.Masked())
			}
		}
	}
	return nil
}

// origin is where a config or a secret comes from.
type origin struct {
	File        string `json:"file"`
	Environment string `json:"environment"`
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
// the app. local returns the networks of the node.
// waiting are the networks of the file with a variable in their addresses that has no value. given are
// networks of Nodekeep, and names in them, that a service has from Nodekeep itself.
func define(app string, data []byte, dir string, places places, local func() []netip.Prefix, waiting []string, given map[string][]string) (Definition, error) {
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
	added := slices.Concat(slices.Collect(maps.Values(given))...)
	for _, key := range slices.Sorted(maps.Keys(file.Networks)) {
		name := file.Networks[key].Name
		if slices.Contains(added, name) {
			continue // Only some services may be in it.
		}
		if platform.OwnsNetwork(name) {
			return Definition{}, fault.Newf("the network %s belongs to Nodekeep", name)
		}
		if !strings.HasPrefix(name, app+"_") {
			d.Shared = append(d.Shared, name)
			d.Warnings = append(d.Warnings, "It joins the network "+name+", so other containers there can reach it.")
		}
		if err := file.Networks[key].check(local, slices.Contains(waiting, key)); err != nil {
			d.refuse(fault.Newf("the network %s %w", key, err))
		}
		if !file.Networks[key].bridged() {
			d.Warnings = append(d.Warnings, "The network "+key+" uses the driver "+file.Networks[key].Driver+". Its containers are directly in the home network, past the firewall, the limit of the app, and the sign-in.")
		}
	}
	for _, kind := range []map[string]origin{file.Configs, file.Secrets} {
		for _, name := range slices.Sorted(maps.Keys(kind)) {
			if kind[name].File != "" {
				return Definition{}, fault.Newf("%s comes from a file, but an app is one file; use content or environment", name)
			}
			// Compose reads the variable at the start only, so its value is not in data.
			if variable := kind[name].Environment; variable == vault.RoleID || variable == vault.SecretID {
				d.refuse(fault.Newf("%s must not have %s, which only the services with access to OpenBao get, as a variable", name, variable))
			}
		}
	}
	shows := map[string][]string{} // folders of the node by the volume in which they are
	for _, key := range slices.Sorted(maps.Keys(file.Volumes)) {
		volume := file.Volumes[key]
		if volume.Driver != "" && volume.Driver != "local" {
			d.Warnings = append(d.Warnings, "The volume "+key+" uses the driver "+volume.Driver+", so Nodekeep cannot check what it shows of the node.")
		}
		var err error
		if shows[key], err = mounted(volume.Driver, volume.DriverOpts); err != nil {
			d.refuse(fault.Newf("the volume %s %w", key, err))
		}
	}
	var mounts []mount
	jobs := map[string]bool{} // services that others wait for until they have ended
	for _, s := range file.Services {
		for name, other := range s.DependsOn {
			jobs[name] = jobs[name] || other.Condition == "service_completed_successfully"
		}
	}
	for _, name := range slices.Sorted(maps.Keys(file.Services)) {
		s := file.Services[name]
		if s.PreStart != nil {
			// Each of them is a container with folders and rights of its own.
			d.refuse(fault.Newf("%s starts another container with pre_start; make it a service, and let %s wait for it with depends_on", name, name))
		}
		if s.Models != nil {
			d.refuse(fault.Newf("%s uses models of Docker, which run outside of the app; run them in a container", name))
		}
		for _, option := range s.SecurityOpt {
			if kind, value := docker.SecurityOption(option); kind == "seccomp" && value != "unconfined" && value != "builtin" {
				d.refuse(fault.Newf("%s has a profile for seccomp in another file, but an app is one file", name))
			}
		}
		service := Service{Name: name, Container: s.ContainerName, Image: s.Image, environment: s.Environment, restart: s.Restart != "" || jobs[name], logging: s.Logging != nil, dns: len(s.DNS) > 0, NetworkMode: s.NetworkMode, networks: slices.Sorted(maps.Keys(s.Networks))}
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
		case s.Provider != nil:
			return Definition{}, fault.Newf("%s runs a program of the node, but apps are containers", name)
		case s.APISocket:
			return Definition{}, fault.Newf("%s must not have access to Docker, because it could then control the node", name)
		case s.Image == "":
			return Definition{}, fault.Newf("%s has no image; Nodekeep runs images only, and builds none on the node", name)
		case replicas > 1:
			return Definition{}, fault.Newf("%s wants %d containers; one node runs one of each", name, replicas)
		case platform.OwnsContainer(service.Container):
			return Definition{}, fault.Newf("the container name %s belongs to Nodekeep", service.Container)
		}
		// Others find a container under each of these names.
		names := []string{service.Container, s.Hostname}
		owned := func(name string) bool { return platform.OwnsName(name) && !slices.Contains(given[service.Name], name) }
		for network, options := range s.Networks {
			if other := file.Networks[network].Name; slices.Contains(added, other) && !slices.Contains(given[name], other) {
				return Definition{}, fault.Newf("the network %s belongs to Nodekeep", other)
			}
			names = append(names, options.Aliases...)
		}
		if i := slices.IndexFunc(names, owned); i >= 0 {
			return Definition{}, fault.Newf("the name %s belongs to Nodekeep", names[i])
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
			Privileged: s.Privileged || slices.ContainsFunc(slices.Concat(s.PostStart, s.PreStop), func(h hook) bool { return h.Privileged }), CapAdd: docker.Capabilities(s.CapAdd), NetworkMode: s.NetworkMode,
			Devices:       len(s.Devices)+len(s.DeviceRules)+len(s.GPUs)+len(s.Deploy.Resources.Reservations.Devices) > 0,
			Unconfined:    slices.ContainsFunc(s.SecurityOpt, docker.Unconfined),
			HostProcesses: slices.Contains([]string{s.PID, s.IPC, s.UserNS, s.Cgroup}, "host"), MemoryLimited: service.MemoryLimit > 0,
		}
		for _, port := range s.Ports {
			service.Ports = append(service.Ports, port.Target)
			// Docker chooses the port for a range, and also if the file names none.
			number, _ := strconv.ParseUint(port.Published, 10, 16)
			confinement.Published = append(confinement.Published, docker.PublishedPort{HostIP: port.HostIP, HostPort: uint16(number), Protocol: port.Protocol})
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
				folder := expandHome(volume.Source)
				if !filepath.IsAbs(folder) {
					folder = filepath.Join(dir, folder)
				}
				folders = []string{filepath.Clean(folder)}
			}
			seen := Mount{Target: filepath.Clean(volume.Target), Part: volume.Volume.Subpath != "", ReadOnly: volume.ReadOnly}
			switch volume.Type {
			case "volume":
				seen.Volume = volume.Source
			case "bind":
				seen.Folder = resolve(folders[0])
			}
			if volume.Source != "" {
				service.Mounts = append(service.Mounts, seen)
			}
			if volume.Type == "volume" && volume.Source != "" {
				source := file.Volumes[volume.Source]
				folders = shows[volume.Source]
				d.addVolume(Volume{Key: volume.Source, Name: source.Name, External: source.External, Placed: len(source.DriverOpts) > 0})
				owner, _, ok := strings.Cut(source.Name, "_")
				switch {
				case strings.HasPrefix(source.Name, app+"_"):
				case source.External:
					warn("uses the volume %s, which the app does not make itself, so other containers may use it too", source.Name)
				case ok:
					warn("uses the data of %s, in the volume %s", owner, source.Name)
				}
			}
			for _, folder := range folders {
				// A container can put links into its own folder, and Docker follows them.
				target := resolve(folder)
				d.Paths = append(d.Paths, folder)
				mounts = append(mounts, mount{service.Container, folder, target, volume.ReadOnly})
				if host.Lost(target) && d.lost == nil {
					d.lost = fault.Newf("%s needs the folder %s, and its disk does not work right now. Look at the page Storage.", service.Container, folder)
				}
				if own := resolve(dir); host.Within(target, own) {
					// Nodekeep writes there as root, and then lets Compose read it.
					if !volume.ReadOnly && (target == own || slices.Contains(written, target[len(own)+1:])) {
						return Definition{}, fault.Newf("%s must not change its own compose.yaml, because it could then control the node; mount a folder such as ./data", name)
					}
					continue
				}
				if slices.ContainsFunc(places.protected, func(path string) bool { return overlaps(folder, path) || overlaps(target, resolve(path)) }) {
					return Definition{}, fault.Newf("%s must not see %s, because it could then control the node", name, folder)
				}
				refusal, warning := places.volumesIn(app, folder, target, volume.ReadOnly)
				if refusal != "" {
					d.refuse(fault.Newf("%s must not %s", name, refusal))
				} else if warning != "" {
					warn("%s", warning)
				}
				for _, backup := range places.backups {
					if volume.ReadOnly || !overlaps(folder, backup.Path) && !overlaps(target, resolve(backup.Path)) {
						continue // They are encrypted.
					}
					if backup.Closed && folder != "/" {
						d.refuse(fault.Newf("%s must not change %s, because the backups are in %s; use another folder, or move the backups", name, folder, backup.Path))
					} else {
						warn("can change the backups in %s", backup.Path)
					}
				}
				system := sensitive(folder) || sensitive(target)
				switch {
				case host.Within(target, "/run"):
					// A socket works in a folder that nobody can change, too.
					warn("can talk to the programs of the node in %s, which can give it control over the node", folder)
				case !volume.ReadOnly && (system || trusted(folder) || trusted(target)):
					warn("can change %s on the node", folder)
				case confidential(folder) || confidential(target):
					warn("can read %s on the node, where passwords or keys can be", folder)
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
	d.checkNested(mounts, dir)
	slices.SortFunc(d.Volumes, func(a, b Volume) int { return strings.Compare(a.Key, b.Key) })
	slices.SortFunc(d.Folders, func(a, b Folder) int { return strings.Compare(a.Path, b.Path) })
	return d, nil
}

// volumesIn says why an app must not have a folder of the node because of the volumes that Nodekeep
// keeps in it, or what the user should know. target is where the folder is without any links. Whoever
// can change the volume of another app can also replace it by a link to any folder of the node.
func (p places) volumesIn(app, folder, target string, readOnly bool) (refusal, warning string) {
	for _, kept := range p.volumes {
		real := resolve(kept.Path)
		if host.Within(folder, kept.Path) || host.Within(target, real) {
			own := slices.Contains(slices.Collect(maps.Values(p.own.Volumes)), folder)
			if own && target == filepath.Join(real, filepath.Base(folder)) {
				continue
			}
			return "see " + folder + ", because Nodekeep keeps volumes of apps in " + kept.Path, ""
		}
		others := slices.DeleteFunc(slices.Clone(kept.Apps), func(name string) bool { return name == app })
		if kept.Removed {
			others = append(others, "an app that was removed")
		}
		if len(others) == 0 || !host.Within(kept.Path, folder) && !host.Within(real, target) {
			continue
		}
		switch data := "the data of " + text.List(others) + " in " + kept.Path; {
		case readOnly:
			warning = "can read " + data
		case folder == "/":
			warning = "can change " + data
		default:
			return "change " + folder + ", because " + data + " is there too; use another folder", ""
		}
	}
	return "", warning
}

// written are the files that Nodekeep writes into the folder of an app.
var written = []string{"compose.yaml", "compose.override.yaml", ".env"}

// Written reports whether a path in the folder of an app belongs to Nodekeep.
func Written(path string) bool { return slices.Contains(written, path) }

// expandHome replaces "~" at the beginning of a path like Docker Compose does when it starts
// the app: by the home directory of the agent. "~alex" is a folder of the app with this name.
func expandHome(path string) string {
	rest, ok := strings.CutPrefix(path, "~")
	if !ok || rest != "" && rest[0] != '/' {
		return path
	}
	home, err := os.UserHomeDir()
	if err != nil {
		home = "/root"
	}
	return filepath.Join(home, rest)
}

// mount is a folder of the node that a container sees.
type mount struct {
	container string
	// folder is what the file names, and target where it is without any links.
	folder, target string
	readOnly       bool
}

// checkNested finds folders that lie in one that another container can change. Docker looks for a
// folder again each time it starts a container, also without Nodekeep. Until then, the other one
// can have replaced it by a link to any folder of the node.
func (d *Definition) checkNested(mounts []mount, dir string) {
	for _, inner := range mounts {
		name := inner.folder
		if own, err := filepath.Rel(dir, name); err == nil && filepath.IsLocal(own) {
			name = "./" + own
		}
		for _, outer := range mounts {
			if outer.readOnly || !crosses(inner.folder, outer.target) {
				continue
			}
			if !host.Within(inner.target, outer.target) {
				d.refuse(fault.Newf("%s must not see %s, because it leads through a link to %s, and %s can change that link", inner.container, name, inner.target, outer.container))
			}
			who := outer.container
			if who == inner.container {
				who = "it"
			}
			warning := fmt.Sprintf("%s gets %s, which %s can replace by a link to another folder of the node.", inner.container, name, who)
			if !slices.Contains(d.Warnings, warning) {
				d.Warnings = append(d.Warnings, warning)
			}
		}
	}
}

// mounted returns the folders of the node that a volume shows because of the options of its
// driver. That of Docker mounts whatever they say as root, so it may only do what is known here.
func mounted(driver string, options map[string]string) ([]string, error) {
	var folders []string
	for _, name := range slices.Sorted(maps.Keys(options)) {
		if strings.Contains(options[name], `\`) {
			// The kernel leaves it out of some paths.
			return nil, fault.Newf("must not have a backslash in the option %s of its driver", name)
		}
		if driver != "" && driver != "local" {
			if filepath.IsAbs(options[name]) {
				folders = append(folders, options[name])
			}
		} else if !slices.Contains([]string{"type", "device", "o", "size"}, name) {
			return nil, fault.Newf("must not have the option %s, which Docker does not know", name)
		}
	}
	if driver != "" && driver != "local" {
		return folders, nil
	}
	// Docker looks for a relative path from its own working directory, which is that of the whole
	// node. What comes after a link must stay as it is: ".." then belongs to where the link leads.
	add := func(path string) {
		switch {
		case filepath.IsAbs(path):
			folders = append(folders, path)
		case path != "":
			folders = append(folders, "/"+path)
		}
	}
	list, kind := strings.Split(options["o"], ","), options["type"]
	switch {
	case slices.Contains(list, "bind") || slices.Contains(list, "rbind"):
		add(options["device"]) // The kernel ignores the type then.
	case kind == "overlay":
		for _, option := range list {
			name, value, _ := strings.Cut(option, "=")
			if !strings.HasSuffix(strings.TrimSuffix(name, "+"), "dir") {
				continue
			}
			// Only some of these options are lists, and the others can have a colon in the name.
			add(value)
			if strings.Contains(value, ":") {
				for path := range strings.SplitSeq(value, ":") {
					add(path)
				}
			}
		}
	case slices.Contains([]string{"tmpfs", "nfs", "nfs4", "cifs"}, kind) || kind == "" && options["device"] == "":
		// It shows nothing of the node.
	default:
		return nil, fault.Newf("must not mount a file system of the type %q, because the app could then control the node; use the disk under Storage, Disks, and name a folder of it", kind)
	}
	return folders, nil
}

// resolve returns where a path is without any links.
func resolve(path string) string { return host.Follow("", path, func(string) {}) }

// crosses reports whether whoever can change a folder decides where a path leads.
func crosses(path, folder string) bool {
	found := false
	host.Follow("", path, func(at string) { found = found || host.Within(at, folder) })
	return found
}

// overlaps reports whether one path contains the other. /var/run is a link to /run.
func overlaps(a, b string) bool {
	if rest, ok := strings.CutPrefix(filepath.Clean(a), "/var/run"); ok && (rest == "" || rest[0] == '/') {
		a = "/run" + rest
	}
	return host.Within(a, b) || host.Within(b, a)
}

func overlapsAny(folder string, paths []string) bool {
	return slices.ContainsFunc(paths, func(path string) bool { return overlaps(folder, path) })
}

// sensitive reports whether a folder is a part of the operating system.
func sensitive(folder string) bool {
	return overlapsAny(folder, append([]string{"/root"}, host.SystemDirs...))
}

// trusted reports whether whoever changes a folder can get control over the node, although it is no
// part of the operating system.
func trusted(folder string) bool {
	return personal(folder) || overlapsAny(folder, []string{"/var/spool", "/var/lib/dpkg", "/var/lib/apt", "/var/lib/systemd", "/var/lib/tailscale"})
}

// confidential reports whether there can be passwords or keys in a folder. Many apps read harmless
// files such as /etc/localtime.
func confidential(folder string) bool {
	return personal(folder) || overlapsAny(folder, []string{
		"/etc/shadow", "/etc/gshadow", "/etc/ssh", "/etc/sudoers", "/etc/sudoers.d", "/etc/ssl/private", "/root", "/var/lib/tailscale",
	})
}

// OfNode reports whether a folder has more of the node than the files of apps, such as settings of the
// system, or the keys of a person.
func OfNode(folder string) bool { return sensitive(folder) || trusted(folder) || confidential(folder) }

// personal reports whether a folder has the settings of a person on the node, such as the keys for
// SSH. They are in hidden folders. The others, such as /home/alex/media, are often for an app.
func personal(folder string) bool {
	if host.Within("/home", folder) {
		return true
	}
	path, ok := strings.CutPrefix(folder, "/home/")
	_, inside, deeper := strings.Cut(path, "/")
	return ok && (!deeper || strings.HasPrefix(inside, "."))
}
