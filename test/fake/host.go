package fake

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/mbrosenberg/nodekeep/internal/agent/command"
	"github.com/mbrosenberg/nodekeep/internal/agent/host"
)

// Host runs programs like the node does, but Docker Compose starts its containers in the
// fake engine, and nothing else happens. Only the check of a Compose file and the backups are
// real.
type Host struct {
	Engine    *Engine
	Tailscale *Tailscale
	// Root has the files of the node.
	Root string
	// Ansible tells that playbooks really run, on this computer. Otherwise, each of their
	// tasks only says that it has changed something.
	Ansible bool
	// BrokenBackups tells that nothing can be restored from a backup.
	BrokenBackups bool
	// Copying is called before backups are copied to another place, and can hold that up. It may
	// be nil.
	Copying func(ctx context.Context)
	// Space is that of file systems, by their path. Without one for "/", the others have that of this
	// computer.
	Space map[string]host.Filesystem
	// PurgeFails tells that no package can be removed right now.
	PurgeFails bool

	mu sync.Mutex
	// disks are those that somebody has ever connected.
	disks []*Disk
	// inputs are what programs in containers have got, by the name of the container.
	inputs map[string][]string
	// packages are the versions of those that a newer one exists for, by name.
	packages map[string]string
	// units are the states of the services that a test has changed, by name.
	units map[string]unit
	// smart is what smartctl says about disks, by their path. A disk without an entry is well,
	// and one with an empty text sleeps.
	smart map[string]string
	// kernel are the lines of the kernel in the log.
	kernel []kernelLine
	// shortened tells that the old lines of the log are gone.
	shortened bool
	// addresses are those of the node, with the length of the network.
	addresses []string
	// rules are what nftables has loaded.
	rules string
	// connections are what nftables has noticed of the containers.
	connections []Connection
	// attackers are why nftables keeps somebody out, by address.
	attackers map[string]string
	// packets is what each counter of nftables says.
	packets int
	// held are the packages that apt leaves alone, broken those that are only half there, and left the
	// versions of those of which only the settings are left.
	held, broken []string
	left         map[string]string
	// needs are what packages need that somebody has added, and asked those that somebody wants.
	needs map[string][]string
	asked map[string]bool
	// offline keeps apt from getting packages, and busy is how often dpkg still finds its lock taken.
	offline bool
	busy    int
	// answers are what some programs say about the services of the node, by their name.
	answers map[string]string
	// shells are the terminals of those of root, by their service.
	shells map[string]*os.File
}

// Inputs returns what programs in a container have read from their standard input.
func (h *Host) Inputs(container string) []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.inputs[container])
}

// Output implements [command.Runner].
func (h *Host) Output(ctx context.Context, c command.Command) ([]byte, error) {
	if slices.Contains(c.Args, "config") {
		return command.Host{}.Output(ctx, c)
	}
	if isRestic(c) {
		if h.Copying != nil && slices.Contains(c.Args, "copy") {
			h.Copying(ctx)
		}
		return command.Host{}.Output(ctx, c)
	}
	switch c.Args[0] {
	case "nice":
		if slices.Contains(c.Args, "du") {
			folder := c.Args[len(c.Args)-1]
			size := int64(340000000000)
			if strings.Contains(folder, "/.removed/") { // What tests have removed is much smaller.
				size = 4096
				_ = filepath.WalkDir(folder, func(_ string, entry fs.DirEntry, err error) error {
					if err == nil && entry.Type().IsRegular() {
						if info, err := entry.Info(); err == nil {
							size += info.Size()
						}
					}
					return nil
				})
			}
			return fmt.Appendf(nil, "%d\t%s\n", size, folder), nil
		}
		if i := slices.Index(c.Args, "apt-get"); i > 0 {
			return h.describePackages(c.Args[i:])
		}
		return h.scan(c.Args)
	case "umount":
		if c.Args[1] == "--lazy" {
			h.mu.Lock()
			defer h.mu.Unlock()
			return nil, h.remount(func(_, folder string) bool { return folder == c.Args[2] }, "")
		}
		return nil, unmount(c.Args[1])
	case "ssh-keyscan":
		return []byte("# " + c.Args[len(c.Args)-1] + "\n" + c.Args[len(c.Args)-1] + " ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIEV4YW1wbGVFeGFtcGxlRXhhbXBsZUV4YW1wbGVFeGFt\n"), nil
	case "apt-get", "dpkg-query", "needrestart":
		return h.describePackages(c.Args)
	case "sshd":
		return h.sshSettings()
	case "gpasswd", "groupadd", "groupdel", "mount":
		return nil, h.administer(c.Args)
	case "pam-auth-update":
		return nil, h.updatePAM(c.Args)
	case "nft":
		return h.nft(c.Args, c.Stdin)
	case "ss":
		return h.listeners(), nil
	case "apt-mark":
		return []byte(h.mark(c.Args[1:])), nil
	case "testparm", "rpcinfo":
		return h.answer(c.Args[0]), nil
	case "systemd-detect-virt":
		return []byte("none\n"), nil
	case "systemd-run":
		return nil, h.openShell(c.Args)
	case "systemctl":
		if c.Args[1] == "stop" && isShell(c.Args[2]) {
			return nil, h.stopShells(c.Args[2])
		}
		return h.systemctl(c.Args[1:])
	case "journalctl":
		return h.logSize(c.Args), nil
	case "lsblk":
		return h.listDisks()
	case "sfdisk", "mkfs.ext4", "mkfs.btrfs", "mkfs.xfs":
		return nil, h.format(c.Args)
	case "e2fsck", "xfs_repair", "fsck.exfat":
		return nil, h.repair(c.Args)
	case "smartctl":
		return h.askDisk(c.Args[len(c.Args)-1])
	case "ip", "ping", "hostnamectl", "timedatectl":
		return h.configure(c.Args)
	}
	if c.Args[1] == "version" {
		return []byte("28.5.0\n"), nil
	}
	if strings.Join(c.Args[1:], " ") == "compose version --short" {
		return []byte("2.40.0\n"), nil
	}
	if len(c.Args) > 3 && c.Args[1] == "exec" {
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.inputs == nil {
			h.inputs = map[string][]string{}
		}
		h.inputs[c.Args[3]] = append(h.inputs[c.Args[3]], c.Stdin)
	}
	return nil, nil
}

// Pipe implements [command.Runner].
func (h *Host) Pipe(ctx context.Context, c command.Command, to io.Writer) error {
	return command.Host{}.Pipe(ctx, c, to)
}

// Stream implements [command.Runner].
func (h *Host) Stream(ctx context.Context, c command.Command, yield func(string)) error {
	switch {
	case h.BrokenBackups && isRestic(c) && slices.Contains(c.Args, "restore"):
		return errors.New("the backup is damaged")
	case isRestic(c) || isAnsible(c) && h.Ansible:
		return command.Host{}.Stream(ctx, c, yield)
	case isAnsible(c):
		return play(c, yield)
	case slices.Contains(c.Args, "_TRANSPORT=kernel"):
		return h.kernelLog(c.Args, yield)
	case c.Args[0] == "journalctl":
		return journal(ctx, c.Args, yield)
	case c.Args[0] == "apt-get":
		return h.install(c.Args, yield)
	case c.Args[0] == "dpkg-repack":
		return h.repack(c.Dir, slices.DeleteFunc(slices.Clone(c.Args[1:]), func(arg string) bool { return strings.HasPrefix(arg, "-") }))
	case c.Args[0] == "dpkg" && c.Args[1] == "--remove":
		return h.drop(c.Args[2:], yield)
	case c.Args[0] == "apt-mark":
		h.mark(c.Args[1:])
	case len(c.Args) < 4:
		return nil
	case c.Args[1] == "pull":
		h.Engine.add(c.Args[len(c.Args)-1])
	case c.Args[1] == "build":
		h.Engine.add(c.Args[slices.Index(c.Args, "--tag")+1])
	}
	if c.Args[1] != "compose" {
		return nil
	}
	project := c.Args[3]
	switch {
	case slices.Contains(c.Args, "down"):
		h.Engine.down(project, slices.Contains(c.Args, "--volumes"), yield)
	case slices.Contains(c.Args, "pull"):
		yield("Image Pulled")
	case slices.Contains(c.Args, "up") || slices.Contains(c.Args, "create"):
		containers, inactive, err := h.resolve(ctx, c, project)
		if err != nil {
			return err
		}
		var only []string
		if i := slices.Index(c.Args, "--no-deps"); i >= 0 {
			only = c.Args[i+1:]
		}
		return h.Engine.up(project, containers, inactive, only, slices.Contains(c.Args, "up"), yield)
	}
	return nil
}

// isRestic reports whether a command makes or reads backups. apt has the name of the program
// among its arguments too.
func isRestic(c command.Command) bool {
	return c.Args[0] == "nice" && slices.Contains(c.Args, "restic")
}

// resolve reads the files of a project like Docker Compose does. inactive are the services that it
// does not start, because they belong to a profile.
func (h *Host) resolve(ctx context.Context, c command.Command, project string) (containers []*Container, inactive []string, err error) {
	named := map[string]any{}
	if i := slices.Index(c.Args, "--file"); i >= 0 {
		data, err := os.ReadFile(c.Args[i+1])
		if err != nil {
			return nil, nil, err
		}
		var file struct{ Services map[string]any }
		if err := json.Unmarshal(data, &file); err != nil {
			return nil, nil, err
		}
		named = file.Services
	}
	c.Args = append(slices.Clone(c.Args[:slices.IndexFunc(c.Args, func(arg string) bool { return arg == "up" || arg == "create" })]), "config", "--format", "json")
	data, err := command.Host{}.Output(ctx, c)
	if err != nil {
		return nil, nil, err
	}
	// Compose escapes the dollar signs of its answer.
	data = bytes.ReplaceAll(data, []byte("$$"), []byte("$"))
	var file struct {
		Services map[string]json.RawMessage
		Networks map[string]struct{ Name, Driver string }
		Volumes  map[string]struct {
			Name    string
			Options map[string]string `json:"driver_opts"`
		}
	}
	if err := json.Unmarshal(data, &file); err != nil {
		return nil, nil, err
	}
	for name, config := range file.Services {
		var service struct {
			Image       string
			Container   string `json:"container_name"`
			Environment map[string]string
			Labels      map[string]string
			Networks    map[string]struct {
				Priority int `json:"gw_priority"`
			}
			NetworkMode string `json:"network_mode"`
			Memory      string `json:"mem_limit"`
			Volumes     []struct {
				Type, Source, Target string
				ReadOnly             bool `json:"read_only"`
			}
			Ports []struct {
				Target    int
				Published string
			}
		}
		if err := json.Unmarshal(config, &service); err != nil {
			return nil, nil, err
		}
		if service.Container == "" {
			return nil, nil, errors.New(name + " has no name for its container")
		}
		container := &Container{
			Name: service.Container, Image: service.Image, Project: project, Service: name, Labels: service.Labels, Environment: service.Environment,
			HostNetwork: service.NetworkMode == "host", Memory: 64 << 20, Broken: strings.Contains(service.Image, "broken"), Ports: map[string]string{}, drivers: map[string]string{}, devices: map[string]string{}, targets: map[string]string{}, config: string(config),
		}
		if other, shared := strings.CutPrefix(service.NetworkMode, "service:"); shared {
			container.config += string(file.Services[other]) // Compose creates both again.
		}
		container.Limit, _ = strconv.ParseUint(service.Memory, 10, 64)
		for network, options := range service.Networks {
			container.Networks = append(container.Networks, file.Networks[network].Name)
			container.drivers[file.Networks[network].Name] = file.Networks[network].Driver
			if options.Priority > 0 {
				container.Gateway = file.Networks[network].Name
			}
		}
		for _, port := range service.Ports {
			container.Ports[port.Published] = strconv.Itoa(port.Target) + "/tcp"
		}
		for _, volume := range service.Volumes {
			if volume.Type == "bind" {
				container.folders = append(container.folders, volume.Source)
				container.targets[volume.Source] = volume.Target
				if volume.ReadOnly {
					container.reads = append(container.reads, volume.Source)
				}
			}
			if volume.Type == "volume" {
				name := file.Volumes[volume.Source].Name
				container.Volumes = append(container.Volumes, name)
				container.devices[name] = file.Volumes[volume.Source].Options["device"]
				container.targets[name] = volume.Target
			}
		}
		slices.Sort(container.Networks)
		containers = append(containers, container)
	}
	slices.SortFunc(containers, func(a, b *Container) int { return strings.Compare(a.Name, b.Name) })
	for name := range named {
		if _, ok := file.Services[name]; !ok {
			inactive = append(inactive, name)
		}
	}
	return containers, inactive, nil
}
