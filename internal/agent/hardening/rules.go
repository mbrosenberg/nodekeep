package hardening

import (
	"cmp"
	"fmt"
	"math"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/mbrosenberg/nodekeep/internal/agent/accounts"
)

// Rules are all rules, by group.
var Rules = slices.Concat(loginRules, kernelRules, auditRules, serviceRules, fileRules, bootRules, dockerRules)

const (
	banner = "Authorized users only. All activity may be monitored and reported."
	// needsKey is why the rules for SSH have to wait.
	needsKey = "Nobody has an SSH key on this node yet, so this would lock out everybody. Add one under Nodes, System."
)

// ssh returns the check for settings of the SSH server.
func ssh(settings ...string) func(*Node, *Draft) error {
	return func(_ *Node, d *Draft) error { return d.ssh(settings...) }
}

// sudo returns the check for a setting of sudo. fits judges the value of today.
func sudo(key, line string, fits func(value string) bool) func(*Node, *Draft) error {
	return func(n *Node, d *Draft) error {
		if !n.hasPackage("sudo") {
			return nil
		}
		holds := false
		for _, file := range append([]string{"/etc/sudoers"}, n.glob("/etc/sudoers.d/*")...) {
			content, _, err := n.read(file)
			if err != nil {
				return err
			}
			for line := range strings.Lines(content) {
				rest, ok := strings.CutPrefix(strings.TrimSpace(line), "Defaults")
				if !ok {
					continue
				}
				for option := range strings.SplitSeq(rest, ",") {
					switch name, value, _ := strings.Cut(strings.TrimSpace(option), "="); strings.TrimSpace(name) {
					case key:
						holds = fits(strings.Trim(strings.TrimSpace(value), `"`))
					case "!" + key:
						holds = false
					}
				}
			}
		}
		if holds {
			return nil
		}
		return d.override("/etc/sudoers.d/nodekeep-"+d.Rule.ID, line)
	}
}

// inPAM tells the user if the profiles are there, and a file of PAM still does not have
// their module. pam-auth-update leaves such a file alone if somebody has edited it.
func (d *Draft) inPAM(file, module string) error {
	if slices.ContainsFunc(d.Changes, func(c Change) bool { return strings.HasPrefix(c.Path, pamProfiles) }) {
		return nil // The fix comes first.
	}
	content, _, err := d.node.read(file)
	if err != nil {
		return err
	}
	for line := range strings.Lines(content) {
		if !strings.HasPrefix(strings.TrimSpace(line), "#") && slices.Contains(strings.Fields(line), module) {
			return nil
		}
	}
	d.found("%s does not use %s, because somebody has edited the file. Run \"pam-auth-update --force\" under Nodes, Terminal, to replace it with that of Debian, and check again.", file, module)
	return nil
}

func exactly(want string) func(string) bool { return func(value string) bool { return value == want } }

var loginRules = []Rule{
	{ID: "ssh-root", Group: Logins, Title: "No SSH for root", Why: "Every sign-in has the name of a person", SignIn: true, check: func(n *Node, d *Draft) error {
		if err := d.ssh("PermitRootLogin no"); err != nil || len(d.Changes) == 0 {
			return err
		}
		holders, err := n.keyHolders()
		if err != nil {
			return err
		}
		administrators, err := n.administrators()
		if err != nil {
			return err
		}
		if !slices.ContainsFunc(holders, func(u accounts.User) bool { return slices.Contains(administrators, u.Name) }) {
			d.Blocked = "Nobody else has an SSH key and may use sudo, so this would lock out everybody. Add a key for such a user under Nodes, System."
		}
		return nil
	}},
	{ID: "ssh-keys", Group: Logins, Title: "SSH with keys only", Why: "Nobody can guess a key", SignIn: true, check: func(n *Node, d *Draft) error {
		if err := d.ssh("PasswordAuthentication no", "KbdInteractiveAuthentication no"); err != nil || len(d.Changes) == 0 {
			return err
		}
		holders, err := n.keyHolders()
		if len(holders) == 0 {
			d.Blocked = needsKey
		}
		return err
	}},
	{ID: "ssh-users", Group: Logins, Title: "SSH for named people only", Why: "An account that somebody adds later does not open a door", Warning: "Only people who have an SSH key today can still use SSH. Who gets an account later cannot at first.", SignIn: true, check: func(n *Node, d *Draft) error {
		now, err := n.ssh()
		if err != nil || now == nil || now["allowusers"]+now["allowgroups"]+now["denyusers"]+now["denygroups"] != "" {
			return err
		}
		holders, err := n.keyHolders()
		if err != nil {
			return err
		}
		if len(holders) == 0 {
			d.Blocked = needsKey
			return nil
		}
		var names []string
		for _, user := range holders {
			names = append(names, user.Name)
		}
		return d.ssh("AllowUsers " + strings.Join(names, " "))
	}},
	{ID: "ssh-empty", Group: Logins, Title: "No SSH with an empty password", Why: "A forgotten password must not open the node", SignIn: true, check: ssh("PermitEmptyPasswords no")},
	{ID: "ssh-hosts", Group: Logins, Title: "No SSH because of a computer", Why: "Only a person can sign in, not whoever sits at a trusted computer", SignIn: true, check: ssh("HostbasedAuthentication no", "IgnoreRhosts yes")},
	{ID: "ssh-environment", Group: Logins, Title: "No settings from the user over SSH", Why: "They could go around the limits of an account", SignIn: true, check: ssh("PermitUserEnvironment no")},
	{ID: "ssh-attempts", Group: Logins, Title: "4 attempts for each SSH connection", Why: "Slows down guessing", SignIn: true, check: ssh("MaxAuthTries 4")},
	{ID: "ssh-grace", Group: Logins, Title: "One minute to sign in over SSH", Why: "Open connections cannot block the server", SignIn: true, check: ssh("LoginGraceTime 60")},
	{ID: "ssh-sessions", Group: Logins, Title: "Limited SSH sessions", Why: "A flood of them cannot block the server", SignIn: true, check: ssh("MaxSessions 10", "MaxStartups 10:30:60")},
	{ID: "ssh-idle", Group: Logins, Title: "Dead SSH connections end", Why: "Nobody can take over one that was left open", SignIn: true, check: ssh("ClientAliveInterval 300", "ClientAliveCountMax 3")},
	{ID: "ssh-ciphers", Group: Logins, Title: "Only strong ciphers for SSH", Why: "Old ones can be broken", SignIn: true, check: ssh("Ciphers chacha20-poly1305@openssh.com,aes256-gcm@openssh.com,aes128-gcm@openssh.com,aes256-ctr,aes192-ctr,aes128-ctr")},
	{ID: "ssh-macs", Group: Logins, Title: "Only strong checksums for SSH", Why: "Nobody can change what goes over the wire", SignIn: true, check: ssh("MACs hmac-sha2-512-etm@openssh.com,hmac-sha2-256-etm@openssh.com,hmac-sha2-512,hmac-sha2-256")},
	{ID: "ssh-kex", Group: Logins, Title: "Only strong key exchange for SSH", Why: "Holds against quantum computers too, if the other side can do it", SignIn: true, check: ssh("KexAlgorithms mlkem768x25519-sha256,sntrup761x25519-sha512@openssh.com,curve25519-sha256,curve25519-sha256@libssh.org,ecdh-sha2-nistp256,ecdh-sha2-nistp384,ecdh-sha2-nistp521,diffie-hellman-group-exchange-sha256,diffie-hellman-group16-sha512,diffie-hellman-group18-sha512")},
	{ID: "ssh-log", Group: Logins, Title: "SSH writes down who signs in", Why: "You see who was here, and with which key", SignIn: true, check: ssh("LogLevel INFO")},
	{ID: "ssh-pam", Group: Logins, Title: "SSH follows the rules for accounts", Why: "A locked account is locked for SSH too", SignIn: true, check: ssh("UsePAM yes")},
	{ID: "ssh-windows", Group: Logins, Title: "No windows over SSH", Why: "A server has none, and they give access to the computer of the user", SignIn: true, check: ssh("X11Forwarding no")},
	{ID: "ssh-banner", Group: Logins, Title: "A warning before the sign-in over SSH", Why: "Nobody can say that they did not know", SignIn: true, check: ssh("Banner /etc/issue.net")},
	{ID: "banner", Group: Logins, Title: "A warning on the console", Why: "It does not tell strangers which system this is", check: func(_ *Node, d *Draft) error {
		for _, file := range []string{"/etc/issue", "/etc/issue.net", "/etc/motd"} {
			if err := d.write(file, banner+"\n", 0o644); err != nil {
				return err
			}
			if err := d.atMost(file, 0o644, root); err != nil {
				return err
			}
		}
		return nil
	}},
	{ID: "lock", Group: Logins, Title: "Lock a user after 4 wrong passwords", Why: "Stops guessing on the console and with sudo, for 15 minutes", SignIn: true, check: func(_ *Node, d *Draft) error {
		return cmp.Or(
			d.write(pamProfiles+"nodekeep-lock", "Name: Nodekeep locks a user after wrong passwords\nDefault: yes\nPriority: 0\nAuth-Type: Primary\nAuth:\n\t[default=die]\tpam_faillock.so authfail\n", 0o644),
			d.write(pamProfiles+"nodekeep-lock-check", "Name: Nodekeep refuses users that are locked\nDefault: yes\nPriority: 1024\nAuth-Type: Primary\nAuth:\n\trequisite\tpam_faillock.so preauth\nAccount-Type: Primary\nAccount:\n\trequired\tpam_faillock.so\n", 0o644),
			d.atLeast("/etc/security/faillock.conf", "deny", " = ", "4", between(1, 4)),
			d.atLeast("/etc/security/faillock.conf", "unlock_time", " = ", "900", func(value string) bool { return value == "0" || value == "never" || between(900, math.MaxInt)(value) }),
			d.inPAM("/etc/pam.d/common-auth", "pam_faillock.so"),
		)
	}},
	{ID: "password-quality", Group: Logins, Title: "Passwords of 14 characters or more", Why: "Short ones are guessed in minutes", check: func(_ *Node, d *Draft) error {
		return cmp.Or(
			d.installed("libpam-pwquality", "cracklib-runtime"),
			d.own("/etc/security/pwquality.conf.d/50-nodekeep.conf", "minlen = 14", "minclass = 4", "dcredit = -1", "ucredit = -1", "lcredit = -1", "ocredit = -1", "difok = 2", "maxrepeat = 3", "maxsequence = 3", "dictcheck = 1", "enforcing = 1", "enforce_for_root"),
		)
	}},
	{ID: "password-history", Group: Logins, Title: "No old password again", Why: "A stolen one stays worthless", SignIn: true, check: func(_ *Node, d *Draft) error {
		return cmp.Or(d.write(pamProfiles+"nodekeep-history", "Name: Nodekeep refuses old passwords\nDefault: yes\nPriority: 1024\nPassword-Type: Primary\nPassword:\n\trequisite\tpam_pwhistory.so remember=24 enforce_for_root try_first_pass use_authtok\nPassword-Initial:\n\trequisite\tpam_pwhistory.so remember=24 enforce_for_root\n", 0o644), d.inPAM("/etc/pam.d/common-password", "pam_pwhistory.so"))
	}},
	{ID: "password-hash", Group: Logins, Title: "Passwords are stored with yescrypt", Why: "A stolen list of them is hard to break", check: func(_ *Node, d *Draft) error {
		content, _, err := d.node.read("/etc/login.defs")
		if err != nil {
			return err
		}
		for line := range strings.Lines(content) {
			if key, value, ok := cutSetting(line); ok && key == "ENCRYPT_METHOD" && (value == "YESCRYPT" || value == "SHA512") {
				return nil
			}
		}
		return d.setting("/etc/login.defs", "ENCRYPT_METHOD", " ", "YESCRYPT")
	}},
	{ID: "password-empty", Group: Logins, Title: "No account without a password", Why: "Anybody could use it", SignIn: true, check: func(n *Node, d *Draft) error {
		for _, file := range n.glob("/etc/pam.d/common-*") {
			content, _, err := n.read(file)
			if err != nil {
				return err
			}
			for line := range strings.Lines(content) {
				if fields := strings.Fields(line); !strings.HasPrefix(line, "#") && slices.Contains(fields, "pam_unix.so") && slices.Contains(fields, "nullok") {
					d.add(Change{Kind: kindWord, Path: file, Key: "pam_unix.so", Before: "nullok"})
				}
			}
		}
		accounts, err := n.records("/etc/shadow", 9)
		for _, fields := range accounts {
			if fields[1] == "" {
				d.do("lock the account "+fields[0], []string{"passwd", "--lock", fields[0]}, []string{"passwd", "--delete", fields[0]})
			}
		}
		return err
	}},
	{
		ID: "password-age", Group: Logins, Title: "A new password each year", Why: "A stolen one becomes worthless some day",
		Except:  "Forced changes lead to weaker passwords, and one that has run out can lock you out.",
		Warning: "Who has an older password has to change it at the next sign-in.", SignIn: true,
		check: func(n *Node, d *Draft) error {
			if err := d.atLeast("/etc/login.defs", "PASS_MAX_DAYS", " ", "365", between(1, 365)); err != nil {
				return err
			}
			accounts, err := n.records("/etc/shadow", 9)
			if err != nil {
				return err
			}
			for _, fields := range accounts {
				if !strings.HasPrefix(fields[1], "$") {
					continue
				}
				days, err := strconv.Atoi(fields[4])
				if err != nil {
					days = -1
				}
				inactive, err := strconv.Atoi(fields[6])
				if err != nil {
					inactive = -1
				}
				if days < 1 || days > 365 || inactive < 0 || inactive > 45 {
					d.do("limit the password of "+fields[0], []string{"chage", "--maxdays", "365", "--inactive", "45", fields[0]},
						[]string{"chage", "--maxdays", strconv.Itoa(days), "--inactive", strconv.Itoa(inactive), fields[0]})
				}
			}
			return nil
		},
	},
	{ID: "sudo-terminal", Group: Logins, Title: "sudo needs a terminal of its own", Why: "A program cannot go on as root after the command has ended", SignIn: true, check: sudo("use_pty", "Defaults use_pty", exactly(""))},
	{ID: "sudo-log", Group: Logins, Title: "sudo writes down each command", Why: "You see what was done as root", SignIn: true, check: sudo("logfile", `Defaults logfile="/var/log/sudo.log"`, func(value string) bool { return value != "" })},
	{ID: "sudo-time", Group: Logins, Title: "sudo asks again after 15 minutes", Why: "A session that was left open is not a way to root", SignIn: true, check: sudo("timestamp_timeout", "Defaults timestamp_timeout=15", func(value string) bool {
		minutes, err := strconv.ParseFloat(value, 64)
		return err == nil && minutes >= 0 && minutes <= 15
	})},
	{ID: "sudo-password", Group: Logins, Title: "sudo asks who it is", Why: "A stolen session is not enough to become root", check: func(n *Node, d *Draft) error {
		for _, file := range append([]string{"/etc/sudoers"}, n.glob("/etc/sudoers.d/*")...) {
			content, _, err := n.read(file)
			if err != nil {
				return err
			}
			for line := range strings.Lines(content) {
				if line = strings.TrimSpace(line); strings.HasPrefix(line, "#") {
					continue
				}
				for _, word := range []string{"!authenticate", "NOPASSWD:"} {
					if strings.Contains(line, word) {
						d.found("%s turns it off. Give the user a password, and then take %s out of this line: %s", file, word, line)
					}
				}
			}
		}
		return nil
	}},
	{ID: "su", Group: Logins, Title: "Nobody uses su", Why: "sudo writes down who it was, and su does not", SignIn: true, check: func(n *Node, d *Draft) error {
		const file, module = "/etc/pam.d/su", "pam_wheel.so"
		content, exists, err := n.read(file)
		if err != nil || !exists {
			return err
		}
		if g, ok := n.group("sugroup"); !ok {
			d.do("add the group sugroup, which stays empty", []string{"groupadd", "--system", "sugroup"}, []string{"groupdel", "sugroup"})
		} else {
			for _, name := range g.Members {
				d.do("take "+name+" out of the group sugroup", []string{"gpasswd", "--delete", name, "sugroup"}, []string{"gpasswd", "--add", name, "sugroup"})
			}
		}
		const line = "auth       required   pam_wheel.so use_uid group=sugroup"
		var comment, active string // Debian has the line there as a comment.
		for old := range strings.Lines(content) {
			old = strings.TrimRight(old, "\n")
			fields := strings.Fields(strings.TrimLeft(old, "# "))
			switch {
			case len(fields) < 3 || fields[0] != "auth" || fields[1] != "required" || fields[2] != module:
			case !strings.HasPrefix(old, "#"):
				active = cmp.Or(active, old)
			default:
				comment = cmp.Or(comment, old)
			}
		}
		switch old := cmp.Or(active, comment); {
		case strings.Contains(active, "group=sugroup") && strings.Contains(active, "use_uid"):
		case old != "":
			d.add(Change{Kind: kindLine, Path: file, Before: old, After: line})
		default:
			d.Blocked = file + " is not that of Debian, so Nodekeep does not touch it. Add this line there: " + line
		}
		// Whoever follows that without sudo cannot become root any more.
		administrators, err := n.administrators()
		if len(administrators) == 0 && (len(d.Changes) > 0 || d.Blocked != "") {
			d.Blocked = "Nobody may use sudo yet, so su is the only way to root. Add somebody to the group sudo first."
		}
		return err
	}},
	{ID: "timeout", Group: Logins, Title: "An unused shell ends after 15 minutes", Why: "Nobody can go on where you have left", check: func(_ *Node, d *Draft) error {
		return d.own("/etc/profile.d/nodekeep-timeout.sh", `if [ -n "$BASH_VERSION" ]; then`, "typeset -xr TMOUT=900", "fi")
	}},
	{ID: "umask", Group: Logins, Title: "New files are private", Why: "Other accounts cannot read them", check: func(_ *Node, d *Draft) error {
		profile, _, err := d.node.read("/etc/profile")
		if err != nil {
			return err
		}
		mask := "027" // The file of Nodekeep comes after /etc/profile.
		if values := valuesOf(profile, "umask"); len(values) > 0 && privateMask(values[len(values)-1]) {
			mask = values[len(values)-1]
		}
		return cmp.Or(
			d.atLeast("/etc/login.defs", "UMASK", " ", "027", privateMask),
			d.own("/etc/profile.d/nodekeep-umask.sh", "umask "+mask),
			d.atLeast("/etc/bash.bashrc", "umask", " ", "027", privateMask),
			d.atLeast("/etc/profile", "umask", " ", "027", privateMask),
		)
	}},
	{ID: "system-accounts", Group: Logins, Title: "Nobody signs in as a service", Why: "A service that was broken into gets no shell", check: func(n *Node, d *Draft) error {
		users, err := n.users()
		if err != nil {
			return err
		}
		for _, user := range users {
			if user.Service() && user.Name != "root" && user.Name != "sync" && user.CanSignIn() {
				d.do("take the shell away from "+user.Name, []string{"usermod", "--shell", "/usr/sbin/nologin", user.Name}, []string{"usermod", "--shell", user.Shell, user.Name})
			}
		}
		return nil
	}},
	{ID: "accounts", Group: Logins, Title: "Each account is there once", Why: "Two with one number are the same for Linux, and another one with the number 0 is root", check: func(n *Node, d *Draft) error {
		users, err := n.users()
		if err != nil {
			return err
		}
		names, ids := map[string]bool{}, map[string]string{}
		once := func(kind, name string, id int) {
			key := fmt.Sprintf("%s %d", kind, id)
			if names[kind+" "+name] {
				d.found("There are two %s named %s. Remove one of them.", kind, name)
			} else if other := ids[key]; other != "" {
				d.found("The %s %s and %s have the number %d. Give one of them another number, or remove it.", kind, other, name, id)
			} else {
				ids[key] = name
			}
			names[kind+" "+name] = true
		}
		for _, user := range users {
			once("accounts", user.Name, user.UID)
			if user.Name == "root" && user.GID != 0 {
				d.found("root is not in the group root. Run \"usermod --gid 0 root\" under Nodes, Terminal.")
			}
		}
		groups, err := n.groups()
		if err != nil {
			return err
		}
		for _, group := range groups {
			once("groups", group.Name, group.ID)
			if group.Name == "shadow" && len(group.Members) > 0 {
				d.found("%s can read the stored passwords, because the group shadow has members. Take them out of it.", strings.Join(group.Members, ", "))
			}
		}
		return nil
	}},
}

// kernel returns the check for values of the kernel.
func kernel(settings ...string) func(*Node, *Draft) error {
	return func(_ *Node, d *Draft) error { return d.kernel(settings...) }
}

// interfaces returns a setting for all interfaces, those of today and later ones.
func interfaces(family, name, value string) []string {
	var settings []string
	for _, which := range []string{"all", "default", "*"} {
		settings = append(settings, "net."+family+".conf."+which+"."+name+"="+value)
	}
	return settings
}

// modules returns the check that the kernel never loads some modules.
func modules(names ...string) func(*Node, *Draft) error {
	return func(n *Node, d *Draft) error {
		loaded, _, err := n.read("/proc/modules")
		if err != nil {
			return err
		}
		var lines []string
		for _, name := range names {
			lines = append(lines, "install "+name+" /bin/false", "blacklist "+name)
			d.Restart = d.Restart || strings.Contains("\n"+loaded, "\n"+strings.ReplaceAll(name, "-", "_")+" ")
		}
		return d.own("/etc/modprobe.d/nodekeep-"+d.Rule.ID+".conf", lines...)
	}
}

var kernelRules = []Rule{
	{ID: "redirects", Group: Kernel, Title: "Ignore ICMP redirects", Why: "Nobody at home can reroute your traffic", check: kernel(slices.Concat(
		interfaces("ipv4", "accept_redirects", "0"), interfaces("ipv4", "secure_redirects", "0"), interfaces("ipv6", "accept_redirects", "0"),
	)...)},
	{ID: "send-redirects", Group: Kernel, Title: "Send no ICMP redirects", Why: "The node is not a router", check: kernel(interfaces("ipv4", "send_redirects", "0")...)},
	{ID: "source-route", Group: Kernel, Title: "Ignore routes from the sender", Why: "Nobody can choose a way around your firewall", check: kernel(slices.Concat(
		interfaces("ipv4", "accept_source_route", "0"), interfaces("ipv6", "accept_source_route", "0"),
	)...)},
	{ID: "reverse-path", Group: Kernel, Title: "Refuse false senders", Why: "A packet has to come from where it says", Warning: "If the node is in the same network twice, for example with a cable and over Wi-Fi, it answers on one of them only.", check: kernel(interfaces("ipv4", "rp_filter", "1")...)},
	{ID: "martians", Group: Kernel, Title: "Write down impossible senders", Why: "You see it if somebody tries", check: kernel(interfaces("ipv4", "log_martians", "1")...)},
	{ID: "broadcast", Group: Kernel, Title: "No answer to pings to everybody", Why: "The node cannot be used to flood others", check: kernel("net.ipv4.icmp_echo_ignore_broadcasts=1", "net.ipv4.icmp_ignore_bogus_error_responses=1")},
	{ID: "syn-cookies", Group: Kernel, Title: "Hold against a flood of connections", Why: "Half-open ones cannot block the node", check: kernel("net.ipv4.tcp_syncookies=1")},
	{
		ID: "forwarding", Group: Kernel, Title: "No IP forwarding", Why: "The node does not pass on traffic between networks",
		Except:  "Docker needs it, so IP forwarding stays on. The firewall decides what passes.",
		Warning: "Without it, no container has a network.",
		check:   kernel(slices.Concat(interfaces("ipv4", "forwarding", "0"), interfaces("ipv6", "forwarding", "0"))...),
	},
	{
		ID: "router-advertisements", Group: Kernel, Title: "Ignore IPv6 routers", Why: "Nobody at home can pose as your router",
		Except:  "The node gets its IPv6 address from your router this way.",
		Warning: "The node may lose its IPv6 address.",
		check:   kernel(interfaces("ipv6", "accept_ra", "0")...),
	},
	{ID: "random-memory", Group: Kernel, Title: "Memory in random places", Why: "An attack cannot know where something is", check: kernel("kernel.randomize_va_space=2")},
	{ID: "ptrace", Group: Kernel, Title: "Programs cannot read each other", Why: "A bad one does not get the secrets of the others", check: kernel("kernel.yama.ptrace_scope=1")},
	{ID: "kernel-log", Group: Kernel, Title: "Only root reads the log of the kernel", Why: "It tells where to attack", check: kernel("kernel.dmesg_restrict=1", "kernel.kptr_restrict=1")},
	{ID: "links", Group: Kernel, Title: "Links cannot trick programs", Why: "A bad link does not make root write to the wrong file", check: kernel("fs.protected_hardlinks=1", "fs.protected_symlinks=1")},
	{ID: "unconfined", Group: Kernel, Title: "No way around AppArmor", Why: "A program cannot leave its limits", check: kernel("kernel.apparmor_restrict_unprivileged_unconfined=1")},
	{ID: "core-dumps", Group: Kernel, Title: "No copies of crashed programs", Why: "They can contain secrets", check: func(_ *Node, d *Draft) error {
		return cmp.Or(
			d.kernel("fs.suid_dumpable=0"),
			d.own("/etc/security/limits.d/nodekeep-core-dumps.conf", "* hard core 0", "root hard core 0"),
			d.own("/etc/systemd/coredump.conf.d/nodekeep.conf", "[Coredump]", "Storage=none", "ProcessSizeMax=0"),
		)
	}},
	{ID: "protocols", Group: Kernel, Title: "No rare network protocols", Why: "Each one is more to attack", Warning: "Add-on boards for a CAN bus do not work without the module can.", check: modules("atm", "can", "dccp", "rds", "sctp", "tipc")},
	{ID: "wifi", Group: Kernel, Title: "Wi-Fi is off", Why: "Nobody can try from the street", Except: "It is the way back in if the cable fails.", check: func(n *Node, d *Draft) error {
		if !slices.ContainsFunc(n.glob("/sys/class/rfkill/*/type"), func(file string) bool {
			kind, _, _ := n.read(file)
			blocked, _, _ := n.read(strings.TrimSuffix(file, "type") + "soft")
			return strings.TrimSpace(kind) == "wlan" && strings.TrimSpace(blocked) == "0"
		}) {
			return nil // There is no Wi-Fi, or it is off.
		}
		routes, _, err := n.read("/proc/net/route")
		if err != nil {
			return err
		}
		for _, file := range n.glob("/sys/class/net/*/wireless") {
			if strings.Contains(routes, strings.Split(file, "/")[4]+"\t00000000\t") {
				d.Blocked = "The node itself uses Wi-Fi. Connect it with a cable first."
			}
		}
		d.do("turn off Wi-Fi", []string{"rfkill", "block", "wlan"}, []string{"rfkill", "unblock", "wlan"})
		return d.installed("rfkill")
	}},
}

// needsAudit blocks the rule if the kernel cannot record what happens.
func (d *Draft) needsAudit() error {
	n := d.node
	options, _, err := n.read("/proc/cmdline")
	switch {
	case err != nil:
		return err
	case !n.exists("/proc/self/loginuid"):
		d.impossible("The kernel of this node has no audit log.")
	case n.isContainer():
		d.impossible("This node is a container. The audit log belongs to its host.")
	default:
		// Other options after it do not turn the audit log on again.
		for _, option := range strings.Fields(options) {
			if strings.EqualFold(option, "audit=0") || strings.EqualFold(option, "audit=off") {
				d.Blocked = fmt.Sprintf("The node starts with %q, which turns off the audit log. Take it out of %s, and restart the node.", option, n.startOptions())
				break
			}
		}
	}
	return nil
}

// audited returns the check that the audit log has rules.
func audited(rules ...string) func(*Node, *Draft) error {
	return func(n *Node, d *Draft) error {
		if err := d.needsAudit(); err != nil || d.Blocked != "" {
			return err
		}
		// One path that the kernel does not find would stop all rules after it.
		known := slices.DeleteFunc(slices.Clone(rules), func(rule string) bool {
			path, ok := strings.CutPrefix(rule, "-w ")
			path, _, _ = strings.Cut(path, " ")
			return ok && !n.exists(filepath.Dir(path))
		})
		return cmp.Or(d.installed("auditd"), d.own("/etc/audit/rules.d/50-nodekeep-"+d.Rule.ID+".rules", known...))
	}
}

// watch returns rules for changes to files and directories.
func watch(key string, paths ...string) []string {
	var rules []string
	for _, path := range paths {
		rules = append(rules, "-w "+path+" -p wa -k "+key)
	}
	return rules
}

// calls returns rules for calls of the kernel by people, on 64-bit systems.
func calls(key, rest string, names ...string) []string {
	return []string{fmt.Sprintf("-a always,exit -F arch=b64 -S %s %s -F key=%s", strings.Join(names, ","), rest, key)}
}

const people = "-F auid>=1000 -F auid!=unset"

var auditRules = []Rule{
	{ID: "audit-users", Group: Audit, Title: "Record changes to users", Why: "You see who has added an account, and when", check: audited(watch("identity", "/etc/group", "/etc/passwd", "/etc/gshadow", "/etc/shadow", "/etc/security/opasswd")...)},
	{ID: "audit-sudo", Group: Audit, Title: "Record changes to sudo", Why: "You see who has made somebody root", check: audited(watch("scope", "/etc/sudoers", "/etc/sudoers.d")...)},
	{ID: "audit-root", Group: Audit, Title: "Record what people do as root", Why: "You see who has become root, and when", check: audited(calls("root", "-C uid!=euid -F euid=0 "+people, "execve")...)},
	{ID: "audit-logins", Group: Audit, Title: "Record sign-ins", Why: "You see wrong passwords and locked users", check: audited(watch("logins", "/var/log/lastlog", "/var/run/faillock", "/var/log/wtmp", "/var/log/btmp")...)},
	{ID: "audit-ssh", Group: Audit, Title: "Record changes to SSH", Why: "You see it if somebody opens a door", check: audited(watch("ssh", "/etc/ssh/sshd_config", "/etc/ssh/sshd_config.d")...)},
	{ID: "audit-docker", Group: Audit, Title: "Record changes to Docker", Why: "Docker access is root access", check: audited(watch("docker", "/etc/docker", "/usr/bin/dockerd", "/usr/lib/systemd/system/docker.service", "/usr/lib/systemd/system/docker.socket")...)},
	{ID: "audit-nodekeep", Group: Audit, Title: "Record changes to Nodekeep", Why: "You see it if somebody changes its keys", check: audited(watch("nodekeep", "/var/lib/nodekeep/keys", "/usr/local/bin/nodekeep-agent")...)},
	{ID: "audit-services", Group: Audit, Title: "Record new services", Why: "Bad software likes to start with the node", check: audited(watch("services", "/etc/systemd/system", "/etc/crontab", "/etc/cron.d", "/var/spool/cron")...)},
	{ID: "audit-modules", Group: Audit, Title: "Record new modules of the kernel", Why: "One of them can hide everything else", check: audited(calls("modules", people, "init_module", "finit_module", "delete_module")...)},
	{ID: "audit-mounts", Group: Audit, Title: "Record mounted disks", Why: "You see if data could have left on a stick", check: audited(calls("mounts", people, "mount")...)},
	{ID: "audit-time", Group: Audit, Title: "Record changes to the time", Why: "A wrong time makes every log worthless", check: audited(append(calls("time", people, "adjtimex", "settimeofday", "clock_settime"), watch("time", "/etc/localtime")...)...)},
	{ID: "audit-network", Group: Audit, Title: "Record changes to the network", Why: "You see who has changed the name of the node", check: audited(append(calls("network", people, "sethostname", "setdomainname"), watch("network", "/etc/hosts", "/etc/hostname", "/etc/issue", "/etc/issue.net")...)...)},
	{ID: "audit-policy", Group: Audit, Title: "Record changes to AppArmor", Why: "You see it if a program gets more rights", check: audited(watch("policy", "/etc/apparmor", "/etc/apparmor.d")...)},
	{ID: "audit-size", Group: Audit, Title: "Keep the audit log, up to 200 MB", Why: "It goes back far enough, and does not fill the disk", check: func(_ *Node, d *Draft) error {
		if err := d.needsAudit(); err != nil || d.Blocked != "" {
			return err
		}
		return cmp.Or(
			d.installed("auditd"),
			d.setting("/etc/audit/auditd.conf", "max_log_file", " = ", "10"),
			d.setting("/etc/audit/auditd.conf", "num_logs", " = ", "20"),
			d.setting("/etc/audit/auditd.conf", "max_log_file_action", " = ", "ROTATE"),
		)
	}},
	{ID: "journal", Group: Audit, Title: "Keep the journal, up to 200 MB", Why: "The messages of all services survive a restart", check: func(_ *Node, d *Draft) error {
		return d.own("/etc/systemd/journald.conf.d/nodekeep.conf", "[Journal]", "Storage=persistent", "Compress=yes", "ForwardToSyslog=no", "SystemMaxUse=200M")
	}},
	{ID: "log-server", Group: Audit, Title: "Send the logs to another server", Why: "Whoever takes over the node cannot remove them", Except: "There is no other server that could take them.", check: func(_ *Node, d *Draft) error {
		d.Blocked = "Nodekeep does not do that yet."
		return nil
	}},
}
