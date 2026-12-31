package debian

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"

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
		name := strings.TrimSuffix(fields[2], ":"+runtime.GOARCH) // As apt does it.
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

// units is where packages have the services that systemd reads.
const units = "/usr/lib/systemd/system/"

// Owners returns the packages that some units come from, by the path of the unit. One that is
// missing belongs to none.
func (p Packages) Owners(ctx context.Context, paths []string) (map[string]string, error) {
	owners := map[string]string{}
	if len(paths) == 0 {
		return owners, nil
	}
	// dpkg-query fails if it does not know one of them, and still lists the others.
	output, err := p.Runner.Output(ctx, command.Command{Args: append([]string{"dpkg-query", "--search"}, paths...)})
	var exit *command.ExitError
	if errors.As(err, &exit) {
		output, err = exit.Output, nil
	}
	if err != nil {
		return nil, err
	}
	for line := range strings.Lines(string(output)) {
		name, file, ok := strings.Cut(strings.TrimSpace(line), ": ")
		if ok && !strings.ContainsAny(name, " ,") { // Several packages can share a folder, but not a unit.
			owners[file], _, _ = strings.Cut(name, ":")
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
		name, ok := strings.CutPrefix(strings.TrimSpace(line), units)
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
	File    string `json:"file"`
	// Checksum is the SHA-256 of the file.
	Checksum string `json:"checksum"`
}

// Pack stores installed packages in a directory, from which Unpack installs them again. The files
// are on the disk when it returns.
func (p Packages) Pack(ctx context.Context, dir string, packages []Package, log func(string)) ([]KeptPackage, error) {
	if err := p.repack(ctx, dir, names(upgradesOf(packages)), log); err != nil {
		return nil, err
	}
	var kept []KeptPackage
	for _, item := range packages {
		short, _, _ := strings.Cut(item.Name, ":")
		found, _ := filepath.Glob(filepath.Join(dir, short+"_*.deb"))
		if len(found) != 1 { // Such as a package for two architectures.
			return nil, fmt.Errorf("there is no single file for the package %s", item.Name)
		}
		checksum, err := digest(found[0], true)
		if err != nil {
			return nil, err
		}
		kept = append(kept, KeptPackage{Name: item.Name, Version: item.Version, Manual: item.Manual, File: filepath.Base(found[0]), Checksum: checksum})
	}
	return kept, nil
}

func upgradesOf(packages []Package) []Upgrade {
	var list []Upgrade
	for _, item := range packages {
		list = append(list, Upgrade{Package: item.Name, From: item.Version})
	}
	return list
}

// digest returns the SHA-256 of a file. sync also brings the file to the disk.
func digest(name string, sync bool) (string, error) {
	file, err := os.Open(name)
	if err != nil {
		return "", err
	}
	defer file.Close()
	sum := sha256.New()
	if _, err := io.Copy(sum, file); err != nil {
		return "", err
	}
	if sync {
		err = file.Sync()
	}
	return hex.EncodeToString(sum.Sum(nil)), err
}

var errDamaged = fault.New("The kept packages are damaged, and Debian does not offer them right now.")

// Unpack installs the packages that Pack has stored, also after somebody has interrupted dpkg. One
// that is there in a newer version stays as it is. If a file is damaged or does not fit any more,
// the packages come from Debian.
func (p Packages) Unpack(ctx context.Context, dir string, kept []KeptPackage, log func(string)) error {
	known, err := p.Known(ctx)
	if err != nil {
		return err
	}
	var files, missing []string
	whole := true
	for _, item := range kept {
		if now := known[item.Name]; now.Whole && Compare(now.Version, item.Version) > 0 {
			continue
		}
		file := filepath.Join(dir, item.File)
		checksum, err := digest(file, false)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if checksum != item.Checksum {
			log("The kept package " + item.Name + " is damaged.")
			whole = false
		}
		files, missing = append(files, file), append(missing, item.Name)
	}
	if len(missing) > 0 {
		p.configure(ctx, log) // If this fails, the packages themselves may still repair it.
		err := error(errDamaged)
		if whole {
			err = p.installFiles(ctx, files, log)
		}
		if err != nil {
			if ctx.Err() != nil {
				return err
			}
			log("Get them from Debian instead")
			if p.apt(ctx, log, installOf(missing)...) != nil {
				return err // It says more about what is wrong than the way out.
			}
		}
	}
	marks := []string{"apt-mark", "auto"}
	for _, item := range kept {
		if !item.Manual {
			marks = append(marks, item.Name)
		}
	}
	if len(marks) == 2 {
		return nil
	}
	return p.locked(ctx, log, command.Command{Args: marks})
}
