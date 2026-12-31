package fake

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// nodeFiles are the files of a Debian that nobody has hardened yet.
var nodeFiles = map[string]string{
	"etc/hostname":                                  "nodekeep\n",
	"etc/os-release":                                "ID=debian\nVERSION_CODENAME=trixie\n",
	"etc/hosts":                                     "127.0.0.1\tlocalhost\n127.0.1.1\tnodekeep\n",
	"etc/network/interfaces":                        "auto lo\niface lo inet loopback\n\nallow-hotplug end0\niface end0 inet dhcp\n",
	"proc/device-tree/model":                        "Raspberry Pi 4 Model B Rev 1.5\x00",
	"proc/sys/kernel/random/boot_id":                "0a1b2c3d\n",
	"proc/1/stat":                                   "1 (systemd) S 0 1 1 0 -1 4194560 1 1 1 1 1 1 1 1 20 0 1 0 5 1\n",
	"proc/vmstat":                                   "nr_free_pages 1000\noom_kill 0\n",
	"proc/stat":                                     "btime 1789000000\n",
	"etc/fstab":                                     "PARTUUID=0a1b2c3d-02 / ext4 defaults,noatime 0 1\n",
	"etc/profile":                                   "PS1='$ '\n",
	"etc/bash.bashrc":                               "shopt -s checkwinsize\n",
	"etc/security/faillock.conf":                    "# deny = 3\n",
	"etc/ssh/sshd_config":                           "Include /etc/ssh/sshd_config.d/*.conf\nUsePAM yes\nPermitRootLogin yes\nPort 22\n",
	"usr/sbin/sshd":                                 "",
	"etc/passwd":                                    "root:x:0:0:root:/root:/bin/bash\nalex:x:1000:1000::/home/alex:/bin/bash\n",
	"etc/group":                                     "root:x:0:\nsudo:x:27:alex\nshadow:x:42:\ndocker:x:990:alex\nalex:x:1000:\n",
	"etc/shadow":                                    "root:*:20000:0:99999:7:::\nalex:$y$fake:20000:0:99999:7:::\n",
	"etc/login.defs":                                "ENCRYPT_METHOD YESCRYPT\nPASS_MAX_DAYS\t99999\n",
	"etc/pam.d/su":                                  "auth       sufficient pam_rootok.so\n# auth       required   pam_wheel.so\n",
	"etc/pam.d/common-auth":                         "auth\t[success=1 default=ignore]\tpam_unix.so nullok\n",
	"etc/pam.d/common-password":                     "password\t[success=1 default=ignore]\tpam_unix.so yescrypt\n",
	"etc/sudoers":                                   "Defaults\tenv_reset\nDefaults\tuse_pty\n",
	"etc/docker/daemon.json":                        "{\n  \"dns\": [\n    \"192.168.1.1\"\n  ]\n}\n",
	"root/.profile":                                 "umask 022\n",
	"home/alex/.ssh/authorized_keys":                "ssh-ed25519 " + exampleKey + " alex@laptop\n",
	"proc/self/mounts":                              "/dev/mmcblk0p2 / ext4 rw,relatime 0 0\ntmpfs /tmp tmpfs rw,nosuid,nodev 0 0\ntmpfs /dev/shm tmpfs rw,nosuid,nodev 0 0\n",
	"sys/class/thermal/thermal_zone0/type":          "cpu-thermal\n",
	"sys/class/thermal/thermal_zone0/temp":          "48312\n",
	"sys/class/hwmon/hwmon1/name":                   "rpi_volt\n",
	"sys/class/hwmon/hwmon1/in0_lcrit_alarm":        "0\n",
	"proc/sys/net/ipv4/conf/all/send_redirects":     "1",
	"proc/sys/net/ipv4/conf/default/send_redirects": "1",
	"proc/sys/net/ipv4/conf/end0/send_redirects":    "1",
	"proc/sys/net/ipv4/conf/all/forwarding":         "1",
	"proc/sys/kernel/randomize_va_space":            "2",
	"sys/module/apparmor/parameters/enabled":        "N\n",
	"boot/firmware/cmdline.txt":                     "console=tty1 root=PARTUUID=0a1b2c3d-02 rootwait\n",
	"usr/share/pam-configs/unix":                    "Name: Unix authentication\n",
	"var/log/dpkg.log":                              "installed\n",
	"proc/412/cgroup":                               "0::/system.slice/avahi-daemon.service\n",
	"proc/530/cgroup":                               "0::/system.slice/smbd.service\n",
	"proc/611/cgroup":                               "0::/system.slice/ssh.service\n",
	"proc/901/cgroup":                               "0::/system.slice/docker.service\n",
	"etc/samba/smb.conf":                            "[homes]\n",
	"etc/cron.daily/apt-compat":                     "#!/bin/sh\n",
	"etc/cron.daily/dpkg":                           "#!/bin/sh\n",
	"etc/cron.daily/logrotate":                      "#!/bin/sh\n",
}

// exampleKey is a public key whose private one nobody has.
const exampleKey = "AAAAC3NzaC1lZDI1NTE5AAAAIAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8g"

// MakeNode writes the files of the node into the directory [Host.Root].
func (h *Host) MakeNode() error {
	var failed error
	for name, content := range nodeFiles {
		file := filepath.Join(h.Root, name)
		failed = errors.Join(failed, os.MkdirAll(filepath.Dir(file), 0o750), os.WriteFile(file, []byte(content), 0o600))
	}
	h.mu.Lock()
	h.disks = disks()
	if h.Engine != nil {
		h.Engine.lost = h.lost
	}
	for _, disk := range h.disks {
		failed = errors.Join(failed, h.appear(disk))
	}
	h.mu.Unlock()
	// What Docker and Nodekeep keep is beside the files of the node, and on the disk of the system.
	failed = errors.Join(failed, appendTo(filepath.Join(h.Root, "proc/self/mounts"), "/dev/mmcblk0p2 "+filepath.Dir(h.Root)+" ext4 rw,relatime 0 0\n"))
	// The files belong to whoever runs the tests, who needs an account like everybody else.
	if id := os.Getuid(); id != 0 && id != 1000 {
		failed = errors.Join(failed, appendTo(filepath.Join(h.Root, "etc/passwd"), fmt.Sprintf("tester:x:%d:%d::/nonexistent:/usr/sbin/nologin\n", id, os.Getgid())))
	}
	if id := os.Getgid(); id != 0 && id != 1000 {
		failed = errors.Join(failed, appendTo(filepath.Join(h.Root, "etc/group"), fmt.Sprintf("tester:x:%d:\n", id)))
	}
	zone := filepath.Join(h.Root, "etc/localtime")
	if _, err := os.Lstat(zone); err != nil {
		failed = errors.Join(failed, os.Symlink("/usr/share/zoneinfo/Europe/Zurich", zone))
	}
	// Everybody can read it, which one of the rules does not like.
	return errors.Join(failed, os.Chmod(filepath.Join(h.Root, "var/log/dpkg.log"), 0o644)) //nolint:gosec // The same.
}

func appendTo(name, text string) error {
	content, err := os.ReadFile(name)
	if err != nil {
		return err
	}
	return os.WriteFile(name, append(content, text...), 0o600)
}

// sshSettings answers like "sshd -G": the first value of a setting counts.
func (h *Host) sshSettings() ([]byte, error) {
	files, _ := filepath.Glob(filepath.Join(h.Root, "etc/ssh/sshd_config.d/*.conf"))
	var text strings.Builder
	var seen []string
	for _, file := range append(files, filepath.Join(h.Root, "etc/ssh/sshd_config")) {
		content, err := os.ReadFile(file)
		if err != nil {
			return nil, err
		}
		for line := range strings.Lines(string(content)) {
			key, value, ok := strings.Cut(strings.TrimSpace(line), " ")
			key = strings.ToLower(key)
			if !ok || key == "#" || key == "include" || slices.Contains(seen, key) {
				continue
			}
			seen = append(seen, key)
			fmt.Fprintf(&text, "%s %s\n", key, value)
			if key == "port" {
				fmt.Fprintf(&text, "listenaddress [::]:%s\nlistenaddress 0.0.0.0:%s\n", value, value)
			}
		}
	}
	return []byte(text.String()), nil
}

// updatePAM does what pam-auth-update does with the profiles of Nodekeep.
func (h *Host) updatePAM(args []string) error {
	var failed error
	for profile, module := range map[string][2]string{
		"nodekeep-lock":    {"etc/pam.d/common-auth", "auth\t[default=die]\tpam_faillock.so authfail\n"},
		"nodekeep-history": {"etc/pam.d/common-password", "password\trequisite\tpam_pwhistory.so\n"},
	} {
		if !slices.Contains(args, profile) {
			continue
		}
		name := filepath.Join(h.Root, module[0])
		content, err := os.ReadFile(name)
		text := strings.ReplaceAll(string(content), module[1], "")
		if slices.Contains(args, "--enable") {
			text += module[1]
		}
		if err == nil {
			err = os.WriteFile(name, []byte(text), 0o600)
		}
		failed = errors.Join(failed, err)
	}
	return failed
}

// administer changes the groups or the options of a file system, like the programs of
// Debian do.
func (h *Host) administer(args []string) error {
	last := args[len(args)-1]
	file, edit := "etc/group", func(line string) string { return line }
	added := ""
	switch args[0] {
	case "groupadd":
		added = last + ":x:989:\n"
	case "groupdel":
		edit = func(line string) string {
			if strings.HasPrefix(line, last+":") {
				return ""
			}
			return line
		}
	case "gpasswd":
		edit = func(line string) string {
			if !strings.HasPrefix(line, last+":") {
				return line
			}
			if args[1] == "--delete" {
				return strings.Replace(line, args[2], "", 1)
			}
			return strings.TrimSpace(line) + args[2] + "\n"
		}
	case "mount":
		if id, ok := strings.CutPrefix(args[len(args)-2], "UUID="); ok {
			return mount(h.Disk(id), last)
		}
		file = "proc/self/mounts"
		edit = func(line string) string {
			if fields := strings.Fields(line); len(fields) == 6 && fields[1] == last {
				options := strings.Split(fields[3], ",")
				for option := range strings.SplitSeq(strings.TrimPrefix(args[2], "remount,"), ",") {
					opposite, no := strings.CutPrefix(option, "no")
					options = slices.DeleteFunc(options, func(old string) bool { return old == "no"+option || no && old == opposite })
					if no {
						options = append(options, option)
					}
				}
				fields[3] = strings.Join(options, ",")
				return strings.Join(fields, " ") + "\n"
			}
			return line
		}
	}
	name := filepath.Join(h.Root, file)
	content, err := os.ReadFile(name)
	if err != nil {
		return err
	}
	var text strings.Builder
	for line := range strings.Lines(string(content)) {
		text.WriteString(edit(line))
	}
	return os.WriteFile(name, []byte(text.String()+added), 0o600)
}

// Disk returns where the files of a disk are that the node has not mounted.
func (h *Host) Disk(id string) string { return filepath.Join(h.Root, "disks", id) }

func mount(disk, dir string) error {
	return errors.Join(os.MkdirAll(disk, 0o700), os.Remove(dir), os.Symlink(disk, dir))
}

func unmount(dir string) error {
	if _, err := os.Readlink(dir); err != nil {
		return errors.New("umount: " + dir + ": not mounted.")
	}
	return errors.Join(os.Remove(dir), os.Mkdir(dir, 0o700))
}
