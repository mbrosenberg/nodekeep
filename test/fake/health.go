package fake

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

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

// kernelLine is something that the kernel has said since the start of the node with an ID.
type kernelLine struct {
	boot, text string
	at         time.Time
}

const (
	bootFile    = "proc/sys/kernel/random/boot_id"
	countedFile = "proc/vmstat"
	killedStart = "oom-kill:"
)

func (h *Host) boot() string {
	data, _ := os.ReadFile(filepath.Join(h.Root, bootFile))
	return strings.ReplaceAll(strings.TrimSpace(string(data)), "-", "")
}

// Say lets the kernel write something into the log.
func (h *Host) Say(text string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.kernel = append(h.kernel, kernelLine{h.boot(), text, time.Now()})
}

// ForgetKernelLog removes the lines of the kernel from the log.
func (h *Host) ForgetKernelLog() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.kernel = nil
}

// Kill lets the kernel stop a program in a container, because it has reached its limit.
func (h *Host) Kill(container, program string) error {
	scope := "docker-" + h.Engine.Find(container).ID() + ".scope"
	h.Say(fmt.Sprintf("%sconstraint=CONSTRAINT_MEMCG,nodemask=(null),cpuset=%s,mems_allowed=0,oom_memcg=/system.slice/%s,task_memcg=/system.slice/%s,task=%s,pid=4711,uid=0", killedStart, scope, scope, scope, program))
	h.mu.Lock()
	defer h.mu.Unlock()
	number := 0
	for _, line := range h.kernel {
		if line.boot == h.boot() && strings.HasPrefix(line.text, killedStart) {
			number++
		}
	}
	return h.Write(countedFile, "oom_kill "+strconv.Itoa(number)+"\n")
}

// Boot starts the kernel again, which counts from the beginning then.
func (h *Host) Boot(id string) error {
	return errors.Join(h.Write(bootFile, id+"\n"), h.Write(countedFile, "oom_kill 0\n"))
}

// kernelLog answers like journalctl for the lines of the kernel.
func (h *Host) kernelLog(args []string, yield func(string)) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	pattern, boot, since := regexp.MustCompile("."), "all", int64(0)
	lines := len(h.kernel)
	for _, arg := range args {
		switch option, value, _ := strings.Cut(arg, "="); option {
		case "--grep":
			pattern = regexp.MustCompile(value)
		case "--boot":
			boot = value
		case "--lines":
			lines, _ = strconv.Atoi(value)
		case "--since":
			since, _ = strconv.ParseInt(strings.TrimPrefix(value, "@"), 10, 64)
		}
	}
	var found []string
	for _, line := range h.kernel {
		if (boot == "all" || boot == line.boot) && line.at.Unix() >= since && pattern.MatchString(line.text) {
			found = append(found, fmt.Sprintf("%.6f nodekeep kernel: %s", float64(line.at.UnixMicro())/1e6, line.text))
		}
	}
	if len(found) == 0 {
		return &command.ExitError{Code: 1}
	}
	for _, line := range found[max(0, len(found)-lines):] {
		yield(line)
	}
	return nil
}
