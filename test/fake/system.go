package fake

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// router is the address that the router of the node has at home.
const router = "192.168.1.1"

// disks is what lsblk says.
const disks = `{"blockdevices":[
	{"name":"nvme0n1","path":"/dev/nvme0n1","type":"disk","size":256060514304,"model":"Example NVMe 256","tran":"nvme","rota":false,"mountpoints":[null],"children":[
		{"name":"nvme0n1p1","path":"/dev/nvme0n1p1","type":"part","size":255000000000,"mountpoints":["/"]}]},
	{"name":"mmcblk0","path":"/dev/mmcblk0","type":"disk","size":31914983424,"mountpoints":[null]},
	{"name":"sda","path":"/dev/sda","type":"disk","size":1000204886016,"model":"Example Portable","tran":"usb","rota":true,"mountpoints":[null],"children":[
		{"name":"sda1","path":"/dev/sda1","type":"part","size":1000203837440,"mountpoints":[null],"fstype":"ext4","label":"backup","uuid":"5a1e0f6c-0000-4000-8000-0000000000aa"}]},
	{"name":"zram0","path":"/dev/zram0","type":"disk","size":2147483648,"mountpoints":["[SWAP]"]}]}`

// unit is a service of the node.
type unit struct {
	description, load, file, active string
	memory                          int
}

var units = map[string]unit{
	"ssh.service":               {"OpenBSD Secure Shell server", "loaded", "enabled", "active", 6 << 20},
	"docker.service":            {"Docker Application Container Engine", "loaded", "enabled", "active", 94 << 20},
	"containerd.service":        {"containerd container runtime", "loaded", "enabled", "active", 41 << 20},
	"cron.service":              {"Regular background program processing daemon", "loaded", "enabled", "active", 1 << 20},
	"nodekeep-agent.service":    {"Nodekeep agent", "loaded", "enabled", "active", 38 << 20},
	"rpcbind.service":           {"RPC bind portmap service", "loaded", "enabled", "active", 1 << 20},
	"systemd-timesyncd.service": {"Network Time Synchronization", "loaded", "enabled", "active", 1 << 20},
	"bluetooth.service":         {"Bluetooth service", "loaded", "disabled", "inactive", 0},
	"smbd.service":              {"Samba SMB Daemon", "loaded", "enabled", "failed", 0},
	"fancontrol.service":        {"Fan speed regulator", "loaded", "enabled", "failed", 0},
}

func (h *Host) unit(name string) unit {
	if changed, ok := h.units[name]; ok {
		return changed
	}
	if known, ok := units[name]; ok {
		return known
	}
	return unit{load: "not-found", active: "inactive"}
}

// setUnit changes a service. The caller holds h.mu.
func (h *Host) setUnit(name string, changed unit) {
	if h.units == nil {
		h.units = map[string]unit{}
	}
	h.units[name] = changed
}

// systemctl does what the program of the same name does with a few services.
func (h *Host) systemctl(args []string) ([]byte, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if args[0] == "list-unit-files" {
		var files []map[string]string
		for name := range units {
			files = append(files, map[string]string{"unit_file": name})
		}
		return json.Marshal(files)
	}
	if args[0] == "list-units" { // Only those that have failed.
		failed := []map[string]string{}
		for name := range units {
			if h.unit(name).active == "failed" {
				failed = append(failed, map[string]string{"unit": name})
			}
		}
		return json.Marshal(failed)
	}
	if args[0] == "show" {
		var blocks []string
		for _, name := range args[1:] {
			if !strings.Contains(name, ".") || strings.Contains(name, "*") {
				continue
			}
			unit := h.unit(name)
			blocks = append(blocks, fmt.Sprintf("Id=%s\nType=notify\nDescription=%s\nLoadState=%s\nUnitFileState=%s\nActiveState=%s\nMemoryCurrent=%d\nStateChangeTimestamp=@1789000000", name, unit.description, unit.load, unit.file, unit.active, unit.memory))
		}
		return []byte(strings.Join(blocks, "\n\n") + "\n"), nil
	}
	for _, name := range args[1:] {
		if !strings.Contains(name, ".") {
			continue
		}
		unit := h.unit(name)
		if known, ok := units[name]; ok {
			unit.load = known.load
		}
		switch args[0] {
		case "mask":
			unit.load, unit.file, unit.active = "masked", "masked", "inactive"
		case "enable", "unmask":
			unit.file, unit.active = "enabled", "active"
		case "disable":
			unit.file, unit.active = "disabled", "inactive"
		case "restart", "start":
			unit.active = "active"
		case "stop":
			unit.active = "inactive"
		}
		h.setUnit(name, unit)
		if name == tailscaleService {
			h.Tailscale.service(unit.active == "active")
		}
	}
	return nil, nil
}

// configure changes the name, the time zone, and the network of the node, or describes them.
func (h *Host) configure(args []string) ([]byte, error) {
	last := args[len(args)-1]
	switch args[0] {
	case "hostnamectl":
		return nil, os.WriteFile(filepath.Join(h.Root, "etc/hostname"), []byte(last+"\n"), 0o600)
	case "timedatectl":
		zone := filepath.Join(h.Root, "etc/localtime")
		if err := os.Remove(zone); err != nil {
			return nil, err
		}
		return nil, os.Symlink("/usr/share/zoneinfo/"+last, zone)
	case "ping":
		if last != router {
			return nil, fmt.Errorf("%s does not answer", last)
		}
		return nil, nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.addresses == nil {
		h.addresses = []string{"192.168.1.20/24"}
	}
	switch text := strings.Join(args[1:], " "); {
	case strings.Contains(text, "route show"):
		return []byte(`[{"dst":"default","gateway":"` + router + `","dev":"end0","prefsrc":"192.168.1.20","metric":100}]`), nil
	case strings.Contains(text, "address show"):
		var all []string
		for i, address := range h.addresses {
			ip, length, _ := strings.Cut(address, "/")
			all = append(all, fmt.Sprintf(`{"family":"inet","local":%q,"prefixlen":%s,"scope":"global","dynamic":%t}`, ip, length, i == 0))
		}
		return []byte(`[{"ifname":"end0","addr_info":[` + strings.Join(all, ",") + `]}]`), nil
	case strings.HasPrefix(text, "address add"):
		h.addresses = append(h.addresses, args[3])
	case strings.HasPrefix(text, "address del"):
		h.addresses = slices.DeleteFunc(h.addresses, func(address string) bool { return address == args[3] })
	case strings.Contains(text, "neighbour show"):
		return []byte("[]"), nil
	}
	return nil, nil
}

func (h *Host) logSize(args []string) []byte {
	h.mu.Lock()
	defer h.mu.Unlock()
	if slices.Contains(args, "--rotate") {
		h.shortened = true
	}
	size := "164M"
	if h.shortened {
		size = "96M"
	}
	return []byte("Archived and active journals take up " + size + " in the file system.\n")
}

// journal writes the lines of the log of the node that the arguments choose. If they say so, it
// waits for more, but there are none.
func journal(ctx context.Context, args []string, yield func(string)) error {
	value := func(option string) string {
		for _, arg := range args {
			if value, ok := strings.CutPrefix(arg, option+"="); ok {
				return value
			}
		}
		return ""
	}
	var chosen []string
	since, _ := strconv.ParseInt(strings.TrimPrefix(value("--since"), "@"), 10, 64)
	for i, line := range []struct{ program, unit, priority, text string }{
		{"kernel", "", "6", "EXT4-fs (nvme0n1p1): mounted filesystem"},
		{"sshd", "ssh", "6", "Server listening on 0.0.0.0 port 22."},
		{"smbd", "smbd", "3", "Failed to open the configuration."},
		{"fancontrol", "fancontrol", "3", "There is no fan."},
		{"sshd", "ssh", "6", "Accepted publickey for alex from 192.168.1.40"},
	} {
		at, cursor := time.Now().Add(time.Duration(i-60)*time.Second), strconv.Itoa(i)
		if unit := value("--unit"); unit != "" && unit != line.unit+".service" ||
			value("--priority") != "" && line.priority > value("--priority") || at.Unix() < since || cursor <= value("--after-cursor") {
			continue
		}
		data, err := json.Marshal(map[string]string{
			"__REALTIME_TIMESTAMP": strconv.FormatInt(at.UnixMicro(), 10), "__CURSOR": cursor,
			"MESSAGE": line.text, "PRIORITY": line.priority, "SYSLOG_IDENTIFIER": line.program,
		})
		if err != nil {
			return err
		}
		chosen = append(chosen, string(data))
	}
	if slices.Contains(args, "--reverse") {
		slices.Reverse(chosen)
	}
	for _, line := range chosen {
		yield(line)
	}
	if !slices.Contains(args, "--follow") {
		return nil
	}
	<-ctx.Done()
	return ctx.Err()
}
