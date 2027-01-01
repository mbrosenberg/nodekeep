package debian

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/mbrosenberg/nodekeep/internal/agent/checksum"
	"github.com/mbrosenberg/nodekeep/internal/agent/command"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
)

// Package is one that is installed, or of which something is left.
type Package struct {
	Name, Version, Source string
	// Size is what its files need, in bytes.
	Size uint64
	// Whole tells that it is installed, and set up.
	Whole bool
	// Held tells that somebody has told apt to leave it alone.
	Held bool
	// Basic tells that Debian counts it to what each node needs.
	Basic bool
	// Manual tells that somebody has asked for it. The others have come along with a package that
	// needs them.
	Manual bool
}

// Known returns all packages of which dpkg knows something, by name. One of another architecture
// also has that in its name, such as "libc6:armhf".
func (p Packages) Known(ctx context.Context) (map[string]Package, error) {
	const format = "${db:Status-Status}\t${db:Status-Want}\t${binary:Package}\t${Version}\t${source:Package}\t${Installed-Size}\t${Essential}\t${Protected}\t${Priority}\n"
	output, err := p.Runner.Output(ctx, command.Command{Args: []string{"dpkg-query", "--show", "--showformat", format}})
	if err != nil {
		return nil, err
	}
	manual, err := p.Runner.Output(ctx, command.Command{Args: []string{"apt-mark", "showmanual"}})
	if err != nil {
		return nil, err
	}
	known := map[string]Package{}
	for line := range strings.Lines(string(output)) {
		fields := strings.Split(strings.TrimSuffix(line, "\n"), "\t")
		if len(fields) != 9 || fields[0] == "not-installed" {
			continue
		}
		kilobytes, _ := strconv.ParseUint(fields[5], 10, 54)
		name := nameOf(fields[2])
		known[name] = Package{
			Name: name, Version: fields[3], Source: SourceOf(fields[4]), Size: kilobytes << 10, Whole: fields[0] == "installed", Held: fields[1] == "hold",
			Basic: fields[6] == "yes" || fields[7] == "yes" || fields[8] == "required" || fields[8] == "important",
		}
	}
	for name := range strings.FieldsSeq(string(manual)) {
		if item, ok := known[name]; ok {
			item.Manual = true
			known[name] = item
		}
	}
	return known, nil
}

// Unneeded returns the packages that apt would remove by itself, because they have come along with
// something that is gone.
func (p Packages) Unneeded(ctx context.Context) ([]string, error) {
	gone, err := p.removed(ctx, "autoremove")
	return names(gone), err
}

// LeftWithout returns a package with all others that need it, and with those that nothing needs any
// more then. stay are packages that stay in any case, together with what they need.
func (p Packages) LeftWithout(ctx context.Context, name string, stay []string) ([]string, error) {
	args := []string{"--auto-remove", "remove", name}
	for _, other := range stay {
		args = append(args, other+"+")
	}
	gone, err := p.removed(ctx, args...)
	return names(gone), err
}

func names(upgrades []Upgrade) []string {
	list := make([]string, 0, len(upgrades))
	for _, upgrade := range upgrades {
		list = append(list, upgrade.Package)
	}
	return list
}

// Needing returns a package with all others that need it.
func (p Packages) Needing(ctx context.Context, name string) ([]string, error) {
	gone, err := p.RemovedWith(ctx, []string{name})
	return names(gone), err
}

// NeededBy returns the installed packages that some others do not work without, also by way of
// further ones. Where one of several is enough, it returns all that are there.
func (p Packages) NeededBy(ctx context.Context, packages []string) ([]string, error) {
	const format = "${db:Status-Status}\t${binary:Package}\t${Pre-Depends}, ${Depends}\t${Provides}\n"
	output, err := p.Runner.Output(ctx, command.Command{Args: []string{"dpkg-query", "--show", "--showformat", format}})
	if err != nil {
		return nil, err
	}
	needs, providers := map[string][]string{}, map[string][]string{}
	for line := range strings.Lines(string(output)) {
		fields := strings.Split(strings.TrimSuffix(line, "\n"), "\t")
		if len(fields) != 4 || fields[0] != "installed" {
			continue
		}
		name := nameOf(fields[1])
		needs[name] = relations(fields[2])
		short, _, _ := strings.Cut(name, ":")
		for _, other := range append(relations(fields[3]), short) {
			providers[other] = append(providers[other], name)
		}
	}
	all := slices.Clone(packages)
	for i := 0; i < len(all); i++ { // It grows meanwhile.
		for _, other := range needs[all[i]] {
			for _, name := range providers[other] {
				if !slices.Contains(all, name) {
					all = append(all, name)
				}
			}
		}
	}
	return all[len(packages):], nil
}

// relations returns the names in a field such as "libc6 (>= 2.38), default-mta | mail-transport-agent".
func relations(field string) []string {
	var names []string
	for part := range strings.FieldsFuncSeq(field, func(r rune) bool { return r == ',' || r == '|' }) {
		name, _, _ := strings.Cut(strings.TrimSpace(part), " ")
		if name, _, _ = strings.Cut(name, ":"); name != "" {
			names = append(names, name)
		}
	}
	return names
}

// nameOf returns the name that apt uses for a package. Only one of another architecture has that in
// its name.
func nameOf(name string) string { return strings.TrimSuffix(name, ":"+runtime.GOARCH) }

// unitFolder is where packages have the services that systemd reads. /lib is another name of /usr/lib,
// but dpkg only knows the one that the package uses.
const unitFolder = "/lib/systemd/system/"

// Owners returns the packages that some units come from, by the path of the unit. One that is
// missing belongs to none.
func (p Packages) Owners(ctx context.Context, paths []string) (map[string]string, error) {
	if len(paths) == 0 {
		return nil, nil
	}
	args := []string{"dpkg-query", "--search"}
	for _, path := range paths {
		args = append(args, path)
		if short := strings.TrimPrefix(path, "/usr"); strings.HasPrefix(short, unitFolder) {
			args = append(args, short)
		}
	}
	// dpkg-query fails if it does not know one of them, and still lists the others.
	output, err := p.Runner.Output(ctx, command.Command{Args: args})
	var exit *command.ExitError
	if errors.As(err, &exit) {
		output, err = exit.Output, nil
	}
	if err != nil {
		return nil, err
	}
	found := map[string]string{}
	for line := range strings.Lines(string(output)) {
		name, file, ok := strings.Cut(strings.TrimSpace(line), ": ")
		if ok && !strings.ContainsAny(name, " ,") { // Several packages can share a folder, but not a unit.
			found[strings.TrimPrefix(file, "/usr")] = nameOf(name)
		}
	}
	owners := map[string]string{}
	for _, path := range paths {
		if name := found[strings.TrimPrefix(path, "/usr")]; name != "" {
			owners[path] = name
		}
	}
	return owners, nil
}

// Units returns the names of the units that some packages bring along, but not those that stand for
// several ones.
func (p Packages) Units(ctx context.Context, names []string) ([]string, error) {
	output, err := p.Runner.Output(ctx, command.Command{Args: append([]string{"dpkg-query", "--listfiles"}, names...)})
	if err != nil {
		return nil, err
	}
	var found []string
	for line := range strings.Lines(string(output)) {
		name, ok := strings.CutPrefix(strings.TrimPrefix(strings.TrimSpace(line), "/usr"), unitFolder)
		if ok && !strings.ContainsAny(name, "/@") && slices.Contains([]string{".service", ".socket", ".timer", ".path"}, path.Ext(name)) {
			found = append(found, name)
		}
	}
	slices.Sort(found)
	return slices.Compact(found), nil
}

// Drop removes exactly these packages, and keeps their settings. It fails if another package needs
// one of them, which apt would remove too.
func (p Packages) Drop(ctx context.Context, log func(string), names []string) error {
	return p.locked(ctx, log, command.Command{
		Args: append([]string{"dpkg", "--remove"}, names...), Env: []string{"DEBIAN_FRONTEND=noninteractive", "NEEDRESTART_MODE=l"}, Timeout: aptTimeout,
	})
}

// KeptPackage is a package that Pack has made a file of.
type KeptPackage struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	Manual  bool   `json:"manual,omitempty"`
	// File is its name in the directory.
	File string `json:"file"`
	// Checksum is the SHA-256 of the file.
	Checksum string `json:"checksum"`
}

// Pack stores installed packages in a directory, for Unpack. The files are on the disk when it
// returns.
func (p Packages) Pack(ctx context.Context, dir string, packages []Package, log func(string)) ([]KeptPackage, error) {
	if len(packages) == 0 {
		return nil, nil
	}
	names := make([]string, 0, len(packages))
	for _, item := range packages {
		names = append(names, item.Name)
	}
	if err := p.repack(ctx, dir, names, log); err != nil {
		return nil, err
	}
	var kept []KeptPackage
	for _, item := range packages {
		short, _, _ := strings.Cut(item.Name, ":")
		found, _ := filepath.Glob(filepath.Join(dir, short+"_*.deb"))
		if len(found) != 1 {
			return nil, fmt.Errorf("there is no single file for the package %s", item.Name)
		}
		sum, err := checksum.Of(found[0])
		if err != nil {
			return nil, err
		}
		if err := syncFile(found[0]); err != nil {
			return nil, err
		}
		kept = append(kept, KeptPackage{Name: item.Name, Version: item.Version, Manual: item.Manual, File: filepath.Base(found[0]), Checksum: sum})
	}
	return kept, nil
}

func syncFile(name string) error {
	file, err := os.Open(name)
	if err != nil {
		return err
	}
	return errors.Join(file.Sync(), file.Close())
}

// Stored is a kept package with the directory that has its file.
type Stored struct {
	KeptPackage
	Dir string
}

// Comeback is what Unpack brings back.
type Comeback struct {
	// Packages have gone.
	Packages []Stored
	// Missing are others that they need, and that have gone since. They are there if anything still
	// has them.
	Missing []Stored
	// Siblings have stayed, and are built together with the packages. Some packages only work with
	// siblings of exactly their version.
	Siblings []Stored
}

var errDamaged = fault.New("The kept packages are damaged, and Debian does not offer them right now. Connect the node to the internet, then try again.")

// Unpack installs packages that Pack has stored, also after somebody has interrupted dpkg. One that
// is there in a newer version stays as it is. If a file is damaged or does not fit any more, the
// packages come from Debian. If that does not answer, their siblings go back to the version of then.
func (p Packages) Unpack(ctx context.Context, back Comeback, log, warn func(string)) error {
	known, err := p.Known(ctx)
	if err != nil {
		return err
	}
	packages := slices.DeleteFunc(slices.Clone(back.Packages), func(item Stored) bool {
		now := known[item.Name]
		return now.Whole && Compare(now.Version, item.Version) > 0
	})
	used := slices.Clone(back.Packages)
	if len(packages) > 0 {
		p.configure(ctx, log) // If this fails, the packages themselves may still repair it.
		missing, _ := intact(back.Missing, log)
		install := func(items []Stored) error {
			var files []string
			for _, item := range items {
				files = append(files, filepath.Join(item.Dir, item.File))
			}
			return p.installFiles(ctx, files, log)
		}
		_, whole := intact(packages, log)
		err := error(errDamaged)
		if whole {
			if err = install(slices.Concat(packages, missing)); err == nil {
				used = append(used, missing...)
			}
		}
		if err != nil && ctx.Err() == nil {
			log("Get them from Debian instead")
			if p.apt(ctx, log, installOf(namesOf(packages))...) == nil {
				err = nil
			}
		}
		siblings := slices.DeleteFunc(slices.Clone(back.Siblings), func(item Stored) bool {
			now := known[item.Name]
			return !now.Whole || now.Version == item.Version
		})
		if err != nil && ctx.Err() == nil && len(siblings) > 0 {
			if _, whole := intact(slices.Concat(back.Packages, siblings), log); whole {
				log("Debian does not answer, so the parts that fit come back too")
				if install(slices.Concat(back.Packages, missing, siblings)) == nil {
					err, used = nil, slices.Concat(used, missing, siblings)
					warn("Older versions of some packages are back, because the service needs them: " + strings.Join(namesOf(siblings), ", ") + ". Scan the node and apply the patches.")
				}
			}
		}
		if err != nil {
			if ctx.Err() != nil || !whole {
				return err
			}
			return fault.Newf("The packages do not fit this node any more, and Debian does not offer others right now. Connect the node to the internet, then try again. What apt says: %s", err.Error())
		}
	}
	marks := []string{"apt-mark", "auto"}
	for _, item := range used {
		if !item.Manual {
			marks = append(marks, item.Name)
		}
	}
	if len(marks) == 2 {
		return nil
	}
	return p.locked(ctx, log, command.Command{Args: marks})
}

func namesOf(items []Stored) []string {
	names := make([]string, 0, len(items))
	for _, item := range items {
		names = append(names, item.Name)
	}
	return names
}

// intact returns the packages whose files are as they were, and whether these are all of them.
func intact(items []Stored, log func(string)) (good []Stored, all bool) {
	for _, item := range items {
		if sum, err := checksum.Of(filepath.Join(item.Dir, item.File)); err == nil && sum == item.Checksum {
			good = append(good, item)
		} else {
			log("The kept package " + item.Name + " is damaged.")
		}
	}
	return good, len(good) == len(items)
}
