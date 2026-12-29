// Package debian installs the packages of the node, one source package at a time if the
// user wants that, and can go back to the versions from before.
package debian

import (
	"cmp"
	"context"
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
)

const (
	aptTimeout = 30 * time.Minute
	// lockTimeout is how long another run of apt may take.
	lockTimeout  = 5 * time.Minute
	lockInterval = 5 * time.Second
	// addedFile lists the packages that a patch has added, next to those from before.
	addedFile = "added"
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
	// Origin says where it comes from, such as "Debian-Security:13/stable-security".
	Origin string
}

// Packages are those of the node.
type Packages struct {
	Runner command.Runner
}

// Install installs what is missing among some packages.
func (p Packages) Install(ctx context.Context, log func(string), names ...string) error {
	if err := p.apt(ctx, log, "update"); err != nil {
		return err
	}
	return p.apt(ctx, log, append([]string{"install", "--yes", "--no-install-recommends"}, names...)...)
}

// apt runs apt-get. Another run of apt, such as that of the system itself, has to end
// first. The option for that covers the lock of dpkg only, and not those of the package
// lists and the downloads.
func (p Packages) apt(ctx context.Context, log func(string), args ...string) error {
	run := command.Command{
		Args: append([]string{
			"apt-get", "--quiet", "--option", "DPkg::Lock::Timeout=300", "--option", "Dpkg::Use-Pty=0",
			// Nobody can answer questions. What was changed on this node stays.
			"--option", "Dpkg::Options::=--force-confdef", "--option", "Dpkg::Options::=--force-confold",
		}, args...),
		// needrestart must not restart this agent, because apt belongs to it.
		Env:     []string{"DEBIAN_FRONTEND=noninteractive", "APT_LISTCHANGES_FRONTEND=none", "NEEDRESTART_MODE=l"},
		Timeout: aptTimeout,
	}
	for end := time.Now().Add(lockTimeout); ; {
		err := p.Runner.Stream(ctx, run, log)
		if err == nil || !strings.Contains(err.Error(), "Unable to lock") || time.Now().After(end) {
			return err
		}
		select {
		case <-time.After(lockInterval):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// Missing returns the packages that are not installed.
func (p Packages) Missing(ctx context.Context, names []string) ([]string, error) {
	installed, err := p.installed(ctx, names...)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(slices.Clone(names), func(name string) bool { _, ok := installed[name]; return ok }), nil
}

// installed returns the sources of some packages, or of all, by name.
func (p Packages) installed(ctx context.Context, names ...string) (map[string]string, error) {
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
	sources := map[string]string{}
	for line := range strings.Lines(string(output)) {
		if fields := strings.Fields(line); len(fields) == 4 && fields[0] == "installed" {
			sources[fields[1]], sources[fields[1]+":"+fields[2]] = fields[3], fields[3]
		}
	}
	return sources, nil
}

// installLine matches a package that apt would install, for example:
//
//	Inst sudo [1.9.16p2-3] (1.9.16p2-4 Debian-Security:13/stable-security [amd64])
var installLine = regexp.MustCompile(`^Inst (\S+) (?:\[([^]]+)\] )?\((\S+)(?: ([^\[)]*))?`)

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
	return p.simulate(ctx, "dist-upgrade")
}

// Needed returns what an upgrade of some packages alone would install.
func (p Packages) Needed(ctx context.Context, names []string) ([]Upgrade, error) {
	return p.simulate(ctx, upgradeOf(names)...)
}

func upgradeOf(names []string) []string {
	// It fails instead of removing something else.
	return append([]string{"install", "--yes", "--no-remove", "--only-upgrade", "--no-install-recommends"}, names...)
}

func (p Packages) simulate(ctx context.Context, args ...string) ([]Upgrade, error) {
	output, err := p.Runner.Output(ctx, command.Command{Args: append([]string{"apt-get", "--simulate"}, args...), Timeout: 2 * time.Minute})
	if err != nil {
		return nil, err
	}
	sources, err := p.installed(ctx)
	if err != nil {
		return nil, err
	}
	var upgrades []Upgrade
	for line := range strings.Lines(string(output)) {
		if match := installLine.FindStringSubmatch(line); match != nil {
			upgrades = append(upgrades, Upgrade{
				Package: match[1], Source: cmp.Or(sources[match[1]], match[1]), From: match[2], To: match[3], Origin: strings.TrimSpace(match[4]),
			})
		}
	}
	slices.SortFunc(upgrades, func(a, b Upgrade) int { return cmp.Compare(a.Package, b.Package) })
	return upgrades, nil
}

// Keep stores the installed versions of packages in a directory, for Restore. Debian does
// not offer them any more once there is a newer one, so they are made of the files on the
// node.
func (p Packages) Keep(ctx context.Context, dir string, upgrades []Upgrade, log func(string)) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	args, added := []string{"dpkg-repack"}, ""
	for _, upgrade := range upgrades {
		if upgrade.From == "" {
			added += upgrade.Package + "\n"
		} else {
			args = append(args, upgrade.Package)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, addedFile), []byte(added), 0o600); err != nil || len(args) == 1 {
		return err
	}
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

// Kept returns the names of the packages in a directory that Keep has filled, and of those
// that Restore removes.
func Kept(dir string) (files, added []string, err error) {
	files, _ = filepath.Glob(filepath.Join(dir, "*.deb"))
	data, err := os.ReadFile(filepath.Join(dir, addedFile))
	if errors.Is(err, os.ErrNotExist) {
		err = ErrNothingKept
	}
	return files, strings.Fields(string(data)), err
}

// Restore installs the versions that Keep has stored, and removes what came along since.
func (p Packages) Restore(ctx context.Context, dir string, log func(string)) error {
	files, added, err := Kept(dir)
	if err != nil {
		return err
	}
	if len(files) > 0 {
		if err := p.apt(ctx, log, append([]string{"install", "--yes", "--no-remove", "--no-install-recommends", "--allow-downgrades", "--reinstall"}, files...)...); err != nil {
			return err
		}
	}
	if len(added) > 0 {
		return p.apt(ctx, log, append([]string{"remove", "--yes"}, added...)...)
	}
	return nil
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
