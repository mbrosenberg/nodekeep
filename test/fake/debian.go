package fake

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
)

// servicePackage is a package with services of the node, or what has come along with one.
type servicePackage struct {
	version, source, priority string
	kilobytes                 int
	units, needs              []string
	// auto tells that nobody has asked for it.
	auto bool
}

var servicePackages = map[string]servicePackage{
	"samba":             {version: "2:4.22.4+dfsg-1", kilobytes: 5613, units: []string{"smbd.service"}, needs: []string{"samba-common-bin", "samba-libs"}},
	"samba-common-bin":  {version: "2:4.22.4+dfsg-1", source: "samba", kilobytes: 4210, needs: []string{"samba-libs", "libpopt0"}, auto: true},
	"samba-libs":        {version: "2:4.22.4+dfsg-1", source: "samba", kilobytes: 26900, needs: []string{"libldb2", "libtirpc3t64"}, auto: true},
	"libldb2":           {version: "2:2.11.0+samba4.22.4", source: "samba", kilobytes: 480, auto: true},
	"libpopt0":          {version: "1.19+dfsg-2", source: "popt", kilobytes: 310, auto: true},
	"logrotate":         {version: "3.22.0-1", priority: "important", kilobytes: 160, needs: []string{"libpopt0"}},
	"libtirpc3t64":      {version: "1.3.6+ds-1", source: "libtirpc", kilobytes: 210, auto: true},
	"rpcbind":           {version: "1.2.7-1", kilobytes: 154, units: []string{"rpcbind.service", "rpcbind.socket"}, needs: []string{"libtirpc3t64"}, auto: true},
	"nfs-common":        {version: "1:2.8.3-1", source: "nfs-utils", kilobytes: 1640, needs: []string{"rpcbind", "keyutils"}},
	"keyutils":          {version: "1.6.3-6", kilobytes: 180, auto: true},
	"bluez":             {version: "5.82-1.1", kilobytes: 4823, units: []string{"bluetooth.service"}},
	"modemmanager":      {version: "1.24.0-1", kilobytes: 5900, units: []string{"ModemManager.service"}},
	"cron":              {version: "3.0pl1-197", priority: "important", kilobytes: 249, units: []string{"cron.service"}},
	"openssh-server":    {version: "1:10.0p1-7", source: "openssh", kilobytes: 2005, units: []string{"ssh.service"}},
	"docker-ce":         {version: "5:29.1.3-1~debian.13~trixie", kilobytes: 98000, units: []string{"docker.service"}, needs: []string{"containerd.io"}},
	"containerd.io":     {version: "2.2.1-1~debian.13~trixie", kilobytes: 121000, units: []string{"containerd.service"}},
	"dbus":              {version: "1.16.2-2", kilobytes: 150, units: []string{"dbus.service"}},
	"systemd-timesyncd": {version: "257.9-1", source: "systemd", kilobytes: 180, units: []string{"systemd-timesyncd.service"}},
	"fancontrol":        {version: "1:3.6.2-2", source: "lm-sensors", kilobytes: 90, units: []string{"fancontrol.service"}},
}

// packageOf returns the package that a unit comes from, or nothing.
func packageOf(unit string) string {
	for name, item := range servicePackages {
		if slices.Contains(item.units, unit) {
			return name
		}
	}
	return ""
}

const unitFolder = "/usr/lib/systemd/system/"

// SetAnswer sets what "testparm" says about Samba, or "rpcinfo" about rpcbind.
func (h *Host) SetAnswer(program, text string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.answers == nil {
		h.answers = map[string]string{}
	}
	h.answers[program] = text
}

func (h *Host) answer(program string) []byte {
	h.mu.Lock()
	defer h.mu.Unlock()
	return []byte(h.answers[program])
}

// Hold tells apt to leave a package alone.
func (h *Host) Hold(name string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.held = append(h.held, name)
}

// AddPackage installs a package that needs others, as somebody can do it next to Nodekeep.
func (h *Host) AddPackage(name string, needs ...string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.installed()[name] = "1.0-1"
	if h.needs == nil {
		h.needs = map[string][]string{}
	}
	h.needs[name] = needs
	h.manual()[name] = true
}

// SetOffline takes the node off the internet, or brings it back.
func (h *Host) SetOffline(offline bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.offline = offline
}

// SetBusy lets another program change the packages until dpkg has tried to some times.
func (h *Host) SetBusy(times int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.busy = times
}

// SetPackage installs another version of a package, or removes it if there is no version.
func (h *Host) SetPackage(name, version string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.installed()[name] = version; version == "" {
		delete(h.installed(), name)
	}
}

// BreakPackage leaves a package as dpkg does when the power fails while it removes the package.
func (h *Host) BreakPackage(name string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.broken = append(h.broken, name)
	h.stopUnits(name)
}

// Manual reports whether somebody has asked for a package.
func (h *Host) Manual(name string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.manual()[name]
}

// manual returns the packages that somebody has asked for. The caller holds h.mu.
func (h *Host) manual() map[string]bool {
	if h.asked == nil {
		h.asked = map[string]bool{}
		for name := range h.installed() {
			h.asked[name] = !servicePackages[name].auto
		}
	}
	return h.asked
}

func (h *Host) needsOf(name string) []string {
	return slices.Concat(servicePackages[name].needs, h.needs[name])
}

// gone returns the packages that go away with others. unused adds those that nothing needs then, but
// not those that stay. The caller holds h.mu.
func (h *Host) gone(names []string, unused bool, stay []string) []string {
	gone := slices.Clone(names)
	for changed := true; changed; {
		changed = false
		for _, name := range slices.Sorted(maps.Keys(h.installed())) {
			if slices.Contains(gone, name) {
				continue
			}
			needsGone := slices.ContainsFunc(h.needsOf(name), func(other string) bool { return slices.Contains(gone, other) })
			neededBefore, neededNow := false, false
			for other := range h.installed() {
				if slices.Contains(h.needsOf(other), name) {
					neededBefore = true
					neededNow = neededNow || !slices.Contains(gone, other)
				}
			}
			if needsGone || unused && !h.manual()[name] && !slices.Contains(stay, name) && neededBefore && !neededNow {
				gone, changed = append(gone, name), true
			}
		}
	}
	return gone
}

// simulateRemoval answers like "apt-get --simulate remove". The caller holds h.mu.
func (h *Host) simulateRemoval(args []string) string {
	var text strings.Builder
	var names, stay []string
	for _, name := range args[slices.Index(args, "remove")+1:] {
		if other, ok := strings.CutSuffix(name, "+"); ok {
			stay = append(stay, other)
		} else {
			names = append(names, name)
		}
	}
	for _, name := range h.gone(names, slices.Contains(args, "--auto-remove"), stay) {
		fmt.Fprintf(&text, "Remv %s [%s]\n", name, h.installed()[name])
	}
	return text.String()
}

// describeAll answers like dpkg-query, with what is needed to remove a package. The caller holds
// h.mu.
func (h *Host) describeAll() string {
	var text strings.Builder
	line := func(status, name, version string) {
		want := "install"
		if slices.Contains(h.held, name) {
			want = "hold"
		}
		item := servicePackages[name]
		fmt.Fprintf(&text, "%s\t%s\t%s\t%s\t%s\t%d\tno\tno\t%s\n", status, want, name, version, cmp.Or(item.source, newestPackages[name][0], name), item.kilobytes, cmp.Or(item.priority, "optional"))
	}
	for _, name := range slices.Sorted(maps.Keys(h.installed())) {
		status := "installed"
		if slices.Contains(h.broken, name) {
			status = "half-installed"
		}
		line(status, name, h.installed()[name])
	}
	for _, name := range slices.Sorted(maps.Keys(h.left)) {
		line("config-files", name, h.left[name])
	}
	return text.String()
}

// describeNeeds answers like dpkg-query about what the packages need. The caller holds h.mu.
func (h *Host) describeNeeds() string {
	var text strings.Builder
	for _, name := range slices.Sorted(maps.Keys(h.installed())) {
		fmt.Fprintf(&text, "installed\t%s\t, %s\t\n", name, strings.Join(h.needsOf(name), ", "))
	}
	return text.String()
}

// findUnits answers like "dpkg-query --search" and "--listfiles" about the units of packages. The
// caller holds h.mu.
func (h *Host) findUnits(verb string, names []string) string {
	var text strings.Builder
	for _, name := range names {
		if verb == "--search" {
			if owner := packageOf(filepath.Base(name)); owner != "" && h.installed()[owner] != "" {
				fmt.Fprintf(&text, "%s: %s\n", owner, name)
			}
			continue
		}
		for _, unit := range servicePackages[name].units {
			text.WriteString(unitFolder + unit + "\n")
		}
	}
	return text.String()
}

// mark answers like apt-mark, or changes who has asked for packages.
func (h *Host) mark(args []string) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	if args[0] == "auto" {
		for _, name := range args[1:] {
			h.manual()[name] = false
		}
		return ""
	}
	var names []string
	for name, manual := range h.manual() {
		if manual && h.installed()[name] != "" {
			names = append(names, name)
		}
	}
	return strings.Join(names, "\n") + "\n"
}

// drop does what "dpkg --remove" does. It refuses to leave a package without what it needs.
func (h *Host) drop(names []string, yield func(string)) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.busy > 0 {
		h.busy--
		last := "and the entire system. See <https://wiki.debian.org/Teams/Dpkg/FAQ#db-lock>."
		for _, line := range []string{"dpkg: error: dpkg frontend lock was locked by another process with pid 12", "Note: removing the lock file is always wrong, can damage the locked area", last} {
			yield(line)
		}
		return errors.New(last)
	}
	for other := range h.installed() {
		for _, name := range names {
			if !slices.Contains(names, other) && slices.Contains(h.needsOf(other), name) {
				return errors.New("dpkg: error processing package " + name + " (--remove): dependency problems - not removing")
			}
		}
	}
	for _, name := range names {
		if h.installed()[name] == "" {
			continue
		}
		yield("Removing " + name + " (" + h.installed()[name] + ") ...")
		h.stopUnits(name)
		if h.left == nil {
			h.left = map[string]string{}
		}
		h.left[name] = h.installed()[name]
		delete(h.installed(), name)
	}
	return nil
}

// stopUnits ends the services of a package. The caller holds h.mu.
func (h *Host) stopUnits(name string) {
	for _, unit := range servicePackages[name].units {
		changed := h.unit(unit)
		changed.active = "inactive"
		h.setUnit(unit, changed)
	}
}

// fits returns an error if something would miss a package after some others are installed, whose
// versions are given. Programs of the same source work only with the same version of each other. apt
// gets the rest from Debian if it can. The caller holds h.mu.
func (h *Host) fits(added map[string]string) error {
	version := func(name string) string { return cmp.Or(added[name], h.installed()[name]) }
	for name := range added {
		for _, other := range h.needsOf(name) {
			item, needed := servicePackages[name], servicePackages[other]
			together := item.version == needed.version && cmp.Or(item.source, name) == cmp.Or(needed.source, other)
			switch {
			case version(other) != "" && (!together || version(other) == version(name)):
			case h.offline || version(other) != "":
				return errors.New("E: Unable to correct problems: " + name + " depends on another version of " + other)
			default:
				added[other] = needed.version
				return h.fits(added)
			}
		}
	}
	return nil
}

// put installs a package from its file, and starts its services. The caller holds h.mu.
func (h *Host) put(name, version string) {
	was := h.installed()[name]
	h.installed()[name] = version
	delete(h.left, name)
	h.broken = slices.DeleteFunc(h.broken, func(other string) bool { return other == name })
	if was == "" {
		h.manual()[name] = true
	}
	for _, unit := range servicePackages[name].units {
		changed := h.unit(unit)
		if changed.file == "enabled" {
			changed.active = "active"
		}
		h.setUnit(unit, changed)
	}
}
