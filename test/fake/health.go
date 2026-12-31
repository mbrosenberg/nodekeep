package fake

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/mbrosenberg/nodekeep/internal/agent/command"
	"github.com/mbrosenberg/nodekeep/internal/agent/host"
)

// Media is a disk with the label Media, which only some nodes have. It is mounted at /srv/media.
const Media = "/dev/sdb"

const mediaDisk = `,
	{"name":"sdb","path":"/dev/sdb","type":"disk","size":4000787030016,"model":"Example Red","serial":"EX4711","tran":"usb","rota":true,"mountpoints":[null],"children":[
		{"name":"sdb1","path":"/dev/sdb1","type":"part","size":4000785104896,"mountpoints":["/srv/media"],"fstype":"ext4","label":"Media"}]}]}`

// AddMedia connects the disk Media.
func (h *Host) AddMedia() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.media = true
	h.Space["/srv/media"] = host.Filesystem{Total: 3700 << 30, Available: 1500 << 30}
}

func (h *Host) listDisks() []byte {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.media {
		return []byte(strings.TrimSuffix(disks, "]}") + mediaDisk)
	}
	return []byte(disks)
}

// askDisk answers like smartctl for one disk.
func (h *Host) askDisk(disk string) ([]byte, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	answer, ok := h.smart[disk]
	switch {
	case !ok:
		return []byte(`{"smart_status":{"passed":true},"temperature":{"current":41},"nvme_smart_health_information_log":{"percentage_used":3}}`), nil
	case answer == "":
		return nil, &command.ExitError{Code: 2, Output: []byte(`{"smartctl":{"messages":[{"string":"Device is in STANDBY mode, exit(2)","severity":"information"}],"exit_status":2}}`)}
	}
	return []byte(answer), nil
}

// SetSmart sets what smartctl says about a disk. It sleeps if that is empty.
func (h *Host) SetSmart(disk, answer string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.smart == nil {
		h.smart = map[string]string{}
	}
	h.smart[disk] = answer
}

// Statfs measures the file system of a path of the node.
func (h *Host) Statfs(path string) (host.Filesystem, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if space, ok := h.Space[path]; ok {
		return space, nil
	}
	return host.Statfs(filepath.Join(h.Root, path))
}

// SetSpace sets how much space a file system has, and how much of it is free.
func (h *Host) SetSpace(path string, total, free uint64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.Space[path] = host.Filesystem{Total: total, Available: free}
}

// Write replaces a file of the node.
func (h *Host) Write(name, content string) error {
	return os.WriteFile(filepath.Join(h.Root, name), []byte(content), 0o600)
}

// FailService lets a service fail, or work again.
func (h *Host) FailService(name string, failed bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	unit := h.unit(name)
	unit.active = "active"
	if failed {
		unit.active = "failed"
	}
	h.setUnit(name, unit)
}

// Kill lets the kernel stop a program in a container, because it has reached its limit.
func (h *Host) Kill(container, program string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	scope := "docker-" + h.Engine.Find(container).ID() + ".scope"
	h.killed = append(h.killed, fmt.Sprintf("oom-kill:constraint=CONSTRAINT_MEMCG,nodemask=(null),cpuset=%s,mems_allowed=0,oom_memcg=/system.slice/%s,task_memcg=/system.slice/%s,task=%s,pid=4711,uid=0", scope, scope, scope, program))
	return h.Write("proc/vmstat", "oom_kill "+strconv.Itoa(len(h.killed))+"\n")
}

func (h *Host) kernelLog(yield func(string)) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, line := range h.killed {
		yield(line)
	}
	return nil
}
