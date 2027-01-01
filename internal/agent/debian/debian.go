// Package debian installs the packages of the node, one source package at a time if the
// user wants that, and can go back to the versions from before.
package debian

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/command"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/wait"
)

const (
	aptTimeout = 30 * time.Minute
	// lockTimeout is how long another run of apt may take.
	lockTimeout  = 5 * time.Minute
	lockInterval = 5 * time.Second
	// upgradesFile has the upgrades of a patch, next to the packages from before.
	upgradesFile = "upgrades.json"
)

// Upgrade is another version of a package that apt would install.
type Upgrade struct {
	// Package may have an architecture, such as "libc6:armhf".
	Package string
	// Source is the package of Debian that it is built from. One patch fixes all packages
	// of a source.
	Source string
	// From is empty if the package is new.
	From, To string
	// SourceTo is the version of the source if it is not To. Some packages count for
	// themselves: libdevmapper1.02.1 2:1.02.205-2 is built from lvm2 2.03.31-2.
	SourceTo string
}

// SourceOf returns the source with which the lists of vulnerabilities know a package. The
// signed kernel of Debian has one of its own, such as "linux-signed-arm64", of which they
// know nothing.
func SourceOf(source string) string {
	if strings.HasPrefix(source, "linux-signed-") {
		return "linux"
	}
	return source
}

// Kernel reports whether the package only does something after the next start of the node.
func (u Upgrade) Kernel() bool {
	return strings.HasPrefix(u.Package, "linux-image-") || u.Source == "linux"
}

// RestartsDocker reports whether all containers stop for a moment.
func (u Upgrade) RestartsDocker() bool {
	// Those of Docker, and those of Debian.
	return slices.Contains([]string{"docker-ce", "containerd.io", "docker.io", "containerd"}, u.Package)
}

// onlyNamed keeps apt from patching other installed packages with the same source on the way.
// What gets a patch is the decision of the user.
const onlyNamed = "--option=APT::Get::Upgrade-By-Source-Package=false"

// Packages are those of the node.
type Packages struct {
	Runner command.Runner
}

// Install installs what is missing among some packages.
func (p Packages) Install(ctx context.Context, log func(string), names ...string) error {
	if err := p.apt(ctx, log, "update"); err != nil {
		return err
	}
	return p.apt(ctx, log, append([]string{"install", "--yes", "--no-install-recommends", onlyNamed}, names...)...)
}

// Clean removes the packages that apt has downloaded.
func (p Packages) Clean(ctx context.Context, log func(string)) error { return p.apt(ctx, log, "clean") }

// apt runs apt-get. Another run of apt, such as that of the system itself, has to end
// first. The option for that covers the lock of dpkg only, and not those of the package
// lists and the downloads.
func (p Packages) apt(ctx context.Context, log func(string), args ...string) error {
	return p.locked(ctx, log, command.Command{
		Args: append([]string{
			"apt-get", "--quiet", "--option", "DPkg::Lock::Timeout=300", "--option", "Dpkg::Use-Pty=0",
			// Nobody can answer questions. What was changed on this node stays.
			"--option", "Dpkg::Options::=--force-confdef", "--option", "Dpkg::Options::=--force-confold",
		}, args...),
		// needrestart must not restart this agent, because apt belongs to it.
		Env:     []string{"DEBIAN_FRONTEND=noninteractive", "APT_LISTCHANGES_FRONTEND=none", "NEEDRESTART_MODE=l"},
		Timeout: aptTimeout,
	})
}

// lockMessage matches how apt and dpkg say that another program changes the packages.
var lockMessage = regexp.MustCompile(`Unable to lock|lock was locked by`)

// locked runs a program that changes the packages, as soon as no other one does.
func (p Packages) locked(ctx context.Context, log func(string), run command.Command) error {
	for end := time.Now().Add(lockTimeout); ; {
		busy := "" // dpkg goes on with advice after this line, so the error is another one.
		err := p.Runner.Stream(ctx, run, func(line string) {
			if lockMessage.MatchString(line) {
				busy = strings.TrimSpace(line)
			}
			log(line)
		})
		if err == nil || ctx.Err() != nil {
			return err
		}
		if busy == "" {
			return err
		}
		if time.Now().After(end) {
			return fmt.Errorf("another program changes the packages: %s", busy)
		}
		if err := wait.For(ctx, lockInterval); err != nil {
			return err
		}
	}
}

// NeededFor returns what comes along with packages that are not installed yet.
func (p Packages) NeededFor(ctx context.Context, names []string) ([]Upgrade, error) {
	output, err := p.simulate(ctx, installOf(names)...)
	return readUpgrades(output), err
}

// Add installs packages, and nothing that NeededFor does not know.
func (p Packages) Add(ctx context.Context, log func(string), names []string) error {
	return p.apt(ctx, log, installOf(names)...)
}

func installOf(names []string) []string {
	// It fails instead of removing something else.
	return append([]string{"install", "--yes", "--no-remove", "--no-install-recommends", onlyNamed}, names...)
}

// removeLine matches a package that apt would remove:
//
//	Remv telnet [0.17+2.6-3]
var removeLine = regexp.MustCompile(`^Remv (\S+) \[([^]]+)\]`)

// RemovedWith returns packages with all others that need them.
func (p Packages) RemovedWith(ctx context.Context, names []string) ([]Upgrade, error) {
	return p.removed(ctx, append([]string{"remove"}, names...)...)
}

// removed returns the packages that apt would remove.
func (p Packages) removed(ctx context.Context, args ...string) ([]Upgrade, error) {
	output, err := p.simulate(ctx, args...)
	if err != nil {
		return nil, err
	}
	var gone []Upgrade
	for line := range strings.Lines(output) {
		if match := removeLine.FindStringSubmatch(line); match != nil {
			gone = append(gone, Upgrade{Package: match[1], From: match[2]})
		}
	}
	return gone, nil
}

// Remove removes packages, and keeps their settings.
func (p Packages) Remove(ctx context.Context, log func(string), names []string) error {
	return p.apt(ctx, log, append([]string{"remove", "--yes"}, names...)...)
}

// Purge removes a package with all that it has stored. Its installation may have been
// interrupted, or may not have begun.
func (p Packages) Purge(ctx context.Context, log func(string), name string) error {
	states, err := p.states(ctx, name)
	if err != nil || len(states) == 0 { // apt fails for a package of which it has never heard.
		return err
	}
	p.configure(ctx, log)
	return p.apt(ctx, log, "purge", "--yes", name)
}

// Installed returns the names of all packages that are installed.
func (p Packages) Installed(ctx context.Context) (map[string]bool, error) {
	sources, err := p.installed(ctx)
	if err != nil {
		return nil, err
	}
	names := make(map[string]bool, len(sources))
	for name := range sources {
		names[name] = true
	}
	return names, nil
}

// Missing returns the packages that are not installed.
func (p Packages) Missing(ctx context.Context, names []string) ([]string, error) {
	installed, err := p.installed(ctx, names...)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(slices.Clone(names), func(name string) bool { _, ok := installed[name]; return ok }), nil
}

// Gone reports whether somebody has removed a package, or never installed it. One that apt
// installs right now is not gone.
func (p Packages) Gone(ctx context.Context, name string) (bool, error) {
	states, err := p.states(ctx, name)
	return err == nil && !slices.ContainsFunc(states, func(state packageState) bool { return state.status != "config-files" }), err
}

// packageState is what dpkg says about a package.
type packageState struct{ status, name, architecture, source string }

// states returns those of some packages, or of all, as far as dpkg knows them.
func (p Packages) states(ctx context.Context, names ...string) ([]packageState, error) {
	// dpkg-query fails if it does not know one of them, and still lists the others.
	output, err := p.Runner.Output(ctx, command.Command{Args: append([]string{
		"dpkg-query", "--show", "--showformat", "${db:Status-Status} ${Package} ${Architecture} ${source:Package}\n",
	}, names...)})
	var exit *command.ExitError
	if errors.As(err, &exit) && len(names) > 0 {
		output, err = exit.Output, nil
	}
	if err != nil {
		return nil, err
	}
	var states []packageState
	for line := range strings.Lines(string(output)) {
		if fields := strings.Fields(line); len(fields) == 4 && fields[0] != "not-installed" {
			states = append(states, packageState{fields[0], fields[1], fields[2], fields[3]})
		}
	}
	return states, nil
}

// installed returns the sources of some packages, or of all, by name.
func (p Packages) installed(ctx context.Context, names ...string) (map[string]string, error) {
	states, err := p.states(ctx, names...)
	if err != nil {
		return nil, err
	}
	sources := map[string]string{}
	for _, state := range states {
		if state.status == "installed" {
			source := SourceOf(state.source)
			sources[state.name], sources[state.name+":"+state.architecture] = source, source
		}
	}
	return sources, nil
}

// installLine matches a package that apt would install, for example:
//
//	Inst sudo [1.9.16p2-3] (1.9.16p2-4 Debian-Security:13/stable-security [amd64])
var installLine = regexp.MustCompile(`^Inst (\S+) (?:\[([^]]+)\] )?\((\S+)`)

// Refresh downloads the lists of the packages.
func (p Packages) Refresh(ctx context.Context, log func(string)) error {
	return p.apt(ctx, func(line string) {
		// The rest would be the same each day.
		if strings.HasPrefix(line, "W: ") || strings.HasPrefix(line, "E: ") {
			log(line)
		}
	}, "update")
}

// Upgrades returns all packages for which the lists have a newer version.
func (p Packages) Upgrades(ctx context.Context) ([]Upgrade, error) {
	return p.upgrades(ctx, "dist-upgrade")
}

// Needed returns what an upgrade of some packages alone would install.
func (p Packages) Needed(ctx context.Context, names []string) ([]Upgrade, error) {
	return p.upgrades(ctx, upgradeOf(names)...)
}

func upgradeOf(names []string) []string {
	return installOf(append([]string{"--only-upgrade"}, names...))
}

// simulate returns what apt would do.
func (p Packages) simulate(ctx context.Context, args ...string) (string, error) {
	output, err := p.Runner.Output(ctx, command.Command{Args: append([]string{"apt-get", "--simulate"}, args...), Timeout: 2 * time.Minute})
	return string(output), err
}

func readUpgrades(simulation string) []Upgrade {
	var upgrades []Upgrade
	for line := range strings.Lines(simulation) {
		if match := installLine.FindStringSubmatch(line); match != nil {
			upgrades = append(upgrades, Upgrade{Package: match[1], From: match[2], To: match[3]})
		}
	}
	slices.SortFunc(upgrades, func(a, b Upgrade) int { return cmp.Compare(a.Package, b.Package) })
	return upgrades
}

// upgrades returns what apt would install, with the sources of the packages.
func (p Packages) upgrades(ctx context.Context, args ...string) ([]Upgrade, error) {
	output, err := p.simulate(ctx, args...)
	if err != nil {
		return nil, err
	}
	sources, err := p.installed(ctx)
	if err != nil {
		return nil, err
	}
	upgrades := readUpgrades(output)
	for i, upgrade := range upgrades {
		upgrades[i].Source = cmp.Or(sources[upgrade.Package], upgrade.Package)
	}
	return upgrades, p.addSourceVersions(ctx, upgrades)
}

// sourceField matches the source of a package if its version is another one.
var sourceField = regexp.MustCompile(`^\S+ \((\S+)\)$`)

func (p Packages) addSourceVersions(ctx context.Context, upgrades []Upgrade) error {
	if len(upgrades) == 0 {
		return nil
	}
	args := []string{"apt-cache", "show"}
	for _, upgrade := range upgrades {
		args = append(args, upgrade.Package+"="+upgrade.To)
	}
	output, err := p.Runner.Output(ctx, command.Command{Args: args})
	var exit *command.ExitError
	if errors.As(err, &exit) { // It does not know one of them, and still shows the others.
		output, err = exit.Output, nil
	}
	if err != nil {
		return err
	}
	versions := map[string]string{}
	for record := range strings.SplitSeq(string(output), "\n\n") {
		fields := map[string]string{}
		for line := range strings.Lines(record) {
			if name, value, ok := strings.Cut(line, ": "); ok {
				fields[name] = strings.TrimSpace(value)
			}
		}
		if match := sourceField.FindStringSubmatch(fields["Source"]); match != nil {
			versions[fields["Package"]+"="+fields["Version"]] = match[1]
		}
	}
	for i, upgrade := range upgrades {
		name, _, _ := strings.Cut(upgrade.Package, ":")
		upgrades[i].SourceTo = versions[name+"="+upgrade.To]
	}
	return nil
}

// Keep stores the installed versions of packages in a directory, for Restore. Debian does
// not offer them any more once there is a newer one, so they are made of the files on the
// node.
func (p Packages) Keep(ctx context.Context, dir string, upgrades []Upgrade, log func(string)) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	data, err := json.Marshal(upgrades)
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, upgradesFile), data, 0o600); err != nil {
		return err
	}
	var replaced []string
	for _, upgrade := range upgrades {
		if upgrade.From != "" {
			replaced = append(replaced, upgrade.Package)
		}
	}
	if len(replaced) == 0 {
		return nil
	}
	return p.repack(ctx, dir, replaced, log)
}

// repack makes files of installed packages in a directory.
func (p Packages) repack(ctx context.Context, dir string, names []string, log func(string)) error {
	// The files stay for a month only, so the usual compression is not worth its time.
	args := append([]string{"dpkg-repack", "--deb-option=-Zgzip", "--deb-option=-z1"}, names...)
	return p.Runner.Stream(ctx, command.Command{Args: args, Dir: dir, Timeout: aptTimeout}, log)
}

// Upgrade installs the versions of the upgrades, and nothing else.
func (p Packages) Upgrade(ctx context.Context, upgrades []Upgrade, log func(string)) error {
	names := make([]string, 0, len(upgrades))
	for _, upgrade := range upgrades {
		if upgrade.From != "" { // The others come along.
			names = append(names, upgrade.Package+"="+upgrade.To)
		}
	}
	return p.apt(ctx, log, upgradeOf(names)...)
}

// ErrNothingKept means that nobody can go back any more.
var ErrNothingKept = fault.New("the packages from before are not kept any more")

// Kept returns the upgrades of which a directory has the packages from before.
func Kept(dir string) ([]Upgrade, error) {
	data, err := os.ReadFile(filepath.Join(dir, upgradesFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrNothingKept
	}
	if err != nil {
		return nil, err
	}
	var upgrades []Upgrade
	return upgrades, json.Unmarshal(data, &upgrades)
}

// StillThere returns the upgrades that somebody can take back, and the names of the packages that
// somebody has removed since. Those stay away, because they may have gone for their vulnerabilities.
// An upgrade without a version has removed its package itself.
func (p Packages) StillThere(ctx context.Context, upgrades []Upgrade) (there []Upgrade, gone []string, err error) {
	states, err := p.states(ctx)
	if err != nil {
		return nil, nil, err
	}
	known := map[string]bool{}
	for _, state := range states { // Of the others, only the settings are left.
		known[state.name] = known[state.name] || state.status != "config-files"
		known[state.name+":"+state.architecture] = state.status != "config-files"
	}
	for _, upgrade := range upgrades {
		if upgrade.From != "" && upgrade.To != "" && !known[upgrade.Package] {
			gone = append(gone, upgrade.Package)
		} else {
			there = append(there, upgrade)
		}
	}
	return there, gone, nil
}

// Restore installs the versions that Keep has stored, and removes what came along since,
// unless something else needs it by now.
func (p Packages) Restore(ctx context.Context, dir string, log func(string)) error {
	upgrades, err := Kept(dir)
	if err != nil {
		return err
	}
	files, err := filepath.Glob(filepath.Join(dir, "*.deb"))
	if err != nil {
		return err
	}
	_, gone, err := p.StillThere(ctx, upgrades)
	if err != nil {
		return err
	}
	for _, name := range gone {
		log(name + " stays away, because somebody has removed it since.")
		short, _, _ := strings.Cut(name, ":")
		files = slices.DeleteFunc(files, func(file string) bool { return strings.HasPrefix(filepath.Base(file), short+"_") })
	}
	var added []string
	for _, upgrade := range upgrades {
		if upgrade.From == "" {
			added = append(added, upgrade.Package)
		}
	}
	p.configure(ctx, log) // If this fails, the older packages may still repair it.
	if len(files) > 0 {
		if err := p.installFiles(ctx, files, log); err != nil {
			return err
		}
	}
	if added, err = p.unneeded(ctx, added, log); err != nil || len(added) == 0 {
		return err
	}
	return p.Remove(ctx, log, added)
}

// installFiles installs packages from their files. It needs the internet only if one of them needs a
// package that has gone since.
func (p Packages) installFiles(ctx context.Context, files []string, log func(string)) error {
	return p.apt(ctx, log, append([]string{"install", "--yes", "--no-remove", "--no-install-recommends", onlyNamed, "--allow-downgrades", "--reinstall"}, files...)...)
}

// configure completes an installation that was interrupted. Until then, apt refuses everything.
func (p Packages) configure(ctx context.Context, log func(string)) {
	if err := p.Runner.Stream(ctx, command.Command{
		Args: []string{"dpkg", "--force-confdef", "--force-confold", "--configure", "--pending"},
		Env:  []string{"DEBIAN_FRONTEND=noninteractive", "NEEDRESTART_MODE=l"}, Timeout: aptTimeout,
	}, log); err != nil {
		log("Some packages are not set up: " + err.Error())
	}
}

// unneeded returns those of some packages that no other package needs by now. Otherwise,
// apt would remove the others too.
func (p Packages) unneeded(ctx context.Context, names []string, log func(string)) ([]string, error) {
	// others returns what goes with some packages, and is not one of them.
	others := func(remove ...string) ([]string, error) {
		gone, err := p.RemovedWith(ctx, remove)
		var others []string
		for _, item := range gone {
			if !slices.Contains(names, item.Package) {
				others = append(others, item.Package)
			}
		}
		return others, err
	}
	if len(names) == 0 {
		return nil, nil
	}
	if needing, err := others(names...); err != nil || len(needing) == 0 {
		return names, err
	}
	var unneeded []string
	for _, name := range names {
		needing, err := others(name)
		if err != nil {
			return nil, err
		}
		if len(needing) == 0 {
			unneeded = append(unneeded, name)
		} else {
			log(name + " stays, because it is needed by now: " + strings.Join(needing, ", "))
		}
	}
	return unneeded, nil
}

// RestartServices restarts the services that still use a file of an older package. Those
// that would cut off the node or stop its containers stay as they are.
func (p Packages) RestartServices(ctx context.Context, log func(string)) error {
	pending, err := p.Pending(ctx)
	if err != nil {
		return err
	}
	var failed error
	for _, service := range pending.Services {
		log("Restart " + service)
		_, err := p.Runner.Output(ctx, command.Command{Args: []string{"systemctl", "restart", service}})
		failed = errors.Join(failed, err)
	}
	return failed
}

// Pending is what still uses an older version.
type Pending struct {
	// Services can restart by themselves.
	Services []string
	// Node says why the node itself should restart, for example "a new kernel".
	Node []string
}

// keptServices only restart together with the node. The others would end sessions, the
// network, or all containers.
var keptServices = regexp.MustCompile(`^(containerd|dbus|dbus-broker|docker|getty@.*|ifup@.*|init|networking|NetworkManager|nodekeep-agent|serial-getty@.*|systemd-(journald|logind|networkd|resolved|udevd)|user@.*|wpa_supplicant.*)(\.service)?$`)

// RestartsWithNode reports whether a service only restarts together with the node.
func RestartsWithNode(service string) bool { return keptServices.MatchString(service) }

// Pending returns what still uses an older version of a package.
func (p Packages) Pending(ctx context.Context) (Pending, error) {
	output, err := p.Runner.Output(ctx, command.Command{Args: []string{"needrestart", "-b", "-r", "l"}, Env: []string{"DEBIAN_FRONTEND=noninteractive"}, Timeout: 2 * time.Minute})
	if err != nil {
		return Pending{}, fmt.Errorf("find the services that need a restart: %w", err)
	}
	var pending Pending
	var kernel, wanted string
	for line := range strings.Lines(string(output)) {
		key, value, _ := strings.Cut(strings.TrimSpace(line), ": ")
		switch key {
		case "NEEDRESTART-KEXP":
			wanted = value
		case "NEEDRESTART-KSTA": // 2 is a rebuild of the same version, and 3 a newer one.
			if value == "2" || value == "3" {
				kernel = value
			}
		case "NEEDRESTART-SVC":
			if keptServices.MatchString(value) {
				pending.Node = append(pending.Node, strings.TrimSuffix(value, ".service"))
			} else {
				pending.Services = append(pending.Services, value)
			}
		}
	}
	if kernel != "" {
		pending.Node = append([]string{strings.TrimSpace("the kernel " + wanted)}, pending.Node...)
	}
	return pending, nil
}
