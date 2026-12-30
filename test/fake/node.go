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
	"etc/fstab":                      "PARTUUID=0a1b2c3d-02 / ext4 defaults,noatime 0 1\n",
	"etc/profile":                    "PS1='$ '\n",
	"etc/bash.bashrc":                "shopt -s checkwinsize\n",
	"etc/security/faillock.conf":     "# deny = 3\n",
	"etc/ssh/sshd_config":            "Include /etc/ssh/sshd_config.d/*.conf\nUsePAM yes\nPermitRootLogin yes\nPort 22\n",
	"usr/sbin/sshd":                  "",
	"etc/passwd":                     "root:x:0:0:root:/root:/bin/bash\nalex:x:1000:1000::/home/alex:/bin/bash\n",
	"etc/group":                      "root:x:0:\nsudo:x:27:alex\nshadow:x:42:\ndocker:x:990:alex\nalex:x:1000:\n",
	"etc/shadow":                     "root:*:20000:0:99999:7:::\nalex:$y$fake:20000:0:99999:7:::\n",
	"etc/login.defs":                 "ENCRYPT_METHOD YESCRYPT\nPASS_MAX_DAYS\t99999\n",
	"etc/pam.d/su":                   "auth       sufficient pam_rootok.so\n# auth       required   pam_wheel.so\n",
	"etc/pam.d/common-auth":          "auth\t[success=1 default=ignore]\tpam_unix.so nullok\n",
	"etc/pam.d/common-password":      "password\t[success=1 default=ignore]\tpam_unix.so yescrypt\n",
	"etc/sudoers":                    "Defaults\tenv_reset\nDefaults\tuse_pty\n",
	"etc/docker/daemon.json":         "{\n  \"dns\": [\n    \"192.168.1.1\"\n  ]\n}\n",
	"home/alex/.ssh/authorized_keys": "ssh-ed25519 AAAAexample alex\n",
	"proc/self/mounts":               "/dev/mmcblk0p2 / ext4 rw,relatime 0 0\ntmpfs /tmp tmpfs rw,nosuid,nodev 0 0\ntmpfs /dev/shm tmpfs rw,nosuid,nodev 0 0\n",
	"proc/sys/net/ipv4/conf/all/send_redirects":     "1",
	"proc/sys/net/ipv4/conf/default/send_redirects": "1",
	"proc/sys/net/ipv4/conf/end0/send_redirects":    "1",
	"proc/sys/net/ipv4/conf/all/forwarding":         "1",
	"proc/sys/kernel/randomize_va_space":            "2",
	"sys/module/apparmor/parameters/enabled":        "N\n",
	"boot/firmware/cmdline.txt":                     "console=tty1 root=PARTUUID=0a1b2c3d-02 rootwait\n",
	"usr/share/pam-configs/unix":                    "Name: Unix authentication\n",
	"var/log/dpkg.log":                              "installed\n",
}

// MakeNode writes the files of the node into the directory [Host.Root].
func (h *Host) MakeNode() error {
	var failed error
	for name, content := range nodeFiles {
		file := filepath.Join(h.Root, name)
		failed = errors.Join(failed, os.MkdirAll(filepath.Dir(file), 0o750), os.WriteFile(file, []byte(content), 0o600))
	}
	// Everybody can read it, which one of the rules does not like.
	return errors.Join(failed, os.Chmod(filepath.Join(h.Root, "var/log/dpkg.log"), 0o644)) //nolint:gosec // The same.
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

// services answers like "systemctl show". Only one of the services that nobody needs is
// there.
func (h *Host) services(args []string) []byte {
	h.mu.Lock()
	defer h.mu.Unlock()
	var blocks []string
	for _, unit := range args[slices.Index(args, "--property")+2:] {
		state := "LoadState=not-found\nUnitFileState=\nActiveState=inactive"
		switch unit {
		case "rpcbind.service", "systemd-timesyncd.service":
			state = "LoadState=loaded\nUnitFileState=enabled\nActiveState=active"
			if slices.Contains(h.off, unit) {
				state = "LoadState=masked\nUnitFileState=masked\nActiveState=inactive"
			}
		}
		blocks = append(blocks, state)
	}
	return []byte(strings.Join(blocks, "\n\n") + "\n")
}

// turn does what systemctl does with a service.
func (h *Host) turn(verb, unit string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.off = slices.DeleteFunc(h.off, func(name string) bool { return name == unit })
	if verb == "mask" {
		h.off = append(h.off, unit)
	}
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
