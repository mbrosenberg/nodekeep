package daemons

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/atomicfile"
	"github.com/mbrosenberg/nodekeep/internal/agent/debian"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/system"
	"github.com/mbrosenberg/nodekeep/internal/agent/wait"
	"github.com/mbrosenberg/nodekeep/internal/text"
)

const (
	// keptFile describes what is kept, next to the packages and the archive of the settings.
	keptFile     = "service.json"
	settingsFile = "settings.tar"
	// spare is the space that stays free, because a full disk stops the apps.
	spare = 256 << 20
)

// Kept is what there is of a removed service.
type Kept struct {
	Name    string `json:"name"`
	Purpose string `json:"purpose"`
	// Services are all that have gone, and Units are those of their packages, as they were.
	Services []string             `json:"services"`
	Packages []debian.KeptPackage `json:"packages"`
	Units    []system.UnitState   `json:"units"`
	// Size is the space that the packages need.
	Size uint64 `json:"size"`
	// Settings is the SHA-256 of the archive with the settings.
	Settings string    `json:"settings"`
	At       time.Time `json:"at"`
	// Back tells that the service is there again. Only this file is left then.
	Back bool `json:"back,omitempty"`
}

// ErrNothingKept means that nobody can bring a service back any more.
var ErrNothingKept = fault.New("What was kept of this service is not there any more. Install its package again.")

// Load returns what a directory has of a removed service. It is complete, or there is nothing.
func Load(dir string) (Kept, error) {
	var kept Kept
	data, err := os.ReadFile(filepath.Join(dir, keptFile))
	if errors.Is(err, fs.ErrNotExist) {
		return kept, ErrNothingKept
	}
	if err != nil {
		return kept, err
	}
	return kept, json.Unmarshal(data, &kept)
}

func (k Kept) save(dir string) error {
	data, err := json.Marshal(k)
	if err != nil {
		return err
	}
	return atomicfile.Write(filepath.Join(dir, keptFile), string(data), 0o600)
}

// hasSpace returns an error if a folder has not enough space for something.
func (d *Daemons) hasSpace(folder string, need uint64) error {
	space, err := d.System.Measure(folder)
	if err != nil {
		return err
	}
	if space.Free() < need+spare {
		return fault.Newf("The disk of the node has not enough space for it: %s are free, and it needs %s.", text.Size(space.Free()), text.Size(need+spare))
	}
	return nil
}

// Keep stores the packages and the settings of a service in a directory, which has to be new. All of
// it is on the disk when it returns.
func (d *Daemons) Keep(ctx context.Context, dir string, daemon Daemon, log func(string)) error {
	names := daemon.Removal.Names()
	var folders []string
	if known := find(daemon.Name); known != nil {
		folders = known.settings
	}
	// The files of the packages can hardly be larger than what is in them.
	need := daemon.Removal.Size()
	for _, folder := range folders {
		need += system.SizeOf(filepath.Join(d.System.Root, folder))
	}
	if err := d.hasSpace(filepath.Dir(filepath.Dir(dir)), need); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
		return err
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		return err
	}
	units, err := d.Packages.Units(ctx, names)
	if err != nil {
		return err
	}
	kept := Kept{Name: daemon.Name, Purpose: daemon.Purpose, Services: daemon.Removal.Services, Size: daemon.Removal.Size(), At: time.Now().UTC()}
	if kept.Units, err = d.System.UnitStates(ctx, units); err != nil {
		return err
	}
	if kept.Packages, err = d.Packages.Pack(ctx, dir, daemon.Removal.Packages, log); err != nil {
		return err
	}
	log("Keep the settings")
	if kept.Settings, err = pack(filepath.Join(dir, settingsFile), d.System.Root, folders); err != nil {
		return err
	}
	return kept.save(dir) // It comes last, and brings the names of the other files to the disk.
}

// Running returns the names of the services that somebody has turned on and that run right now, but
// not of those that go away. The others can end at any time because nobody asks them.
func (d *Daemons) Running(ctx context.Context, without []string) ([]string, error) {
	services, err := d.System.Services(ctx)
	var names []string
	for _, service := range services {
		if service.State == system.Running && service.TurnedOn() && !slices.Contains(without, service.Name) {
			names = append(names, service.Name)
		}
	}
	return names, err
}

// Remove removes the packages of which a directory has all. Nothing else goes away with them.
func (d *Daemons) Remove(ctx context.Context, dir string, log func(string)) error {
	kept, err := Load(dir)
	if err != nil {
		return err
	}
	if err := d.System.StopUnits(ctx, kept.Units); err != nil {
		return err
	}
	names := make([]string, 0, len(kept.Packages))
	for _, item := range kept.Packages {
		names = append(names, item.Name)
	}
	if err := d.Packages.Drop(ctx, log, names); err != nil {
		return err
	}
	d.System.ForgetFailures(ctx, kept.Units)
	return nil
}

// Gone returns an error if something of a service is still there, or if one of the services that ran
// before does not run any more.
func (d *Daemons) Gone(ctx context.Context, dir string, before []string) error {
	kept, err := Load(dir)
	if err != nil {
		return err
	}
	installed, err := d.installed(ctx, kept)
	if err != nil {
		return err
	}
	if len(installed) > 0 {
		return fmt.Errorf("the package %s is still there", installed[0])
	}
	for tries := 1; ; tries++ {
		now, err := d.Running(ctx, nil)
		if err != nil {
			return err
		}
		i := slices.IndexFunc(before, func(name string) bool { return !slices.Contains(now, name) })
		if i < 0 {
			return nil
		}
		if tries == 5 { // It may just have been about to restart.
			return fault.Newf("The service %s does not run any more without it.", before[i])
		}
		if err := wait.For(ctx, 2*time.Second); err != nil {
			return err
		}
	}
}

// installed returns which of the kept packages are on the node.
func (d *Daemons) installed(ctx context.Context, kept Kept) ([]string, error) {
	known, err := d.Packages.Known(ctx)
	var names []string
	for _, item := range kept.Packages {
		if known[item.Name].Whole {
			names = append(names, item.Name)
		}
	}
	return names, err
}

// Restore installs the packages of a directory again, also if Remove or Restore was interrupted. The
// settings on the node stay. Only what is missing comes from the directory.
func (d *Daemons) Restore(ctx context.Context, dir string, log, warn func(string)) error {
	kept, err := Load(dir)
	if err != nil || kept.Back {
		return err
	}
	installed, err := d.installed(ctx, kept)
	if err != nil {
		return err
	}
	if len(installed) < len(kept.Packages) {
		if err := d.hasSpace("/", kept.Size); err != nil {
			return err
		}
	}
	added, err := unpack(filepath.Join(dir, settingsFile), kept.Settings, d.System.Root)
	if err != nil { // The packages bring settings of their own.
		warn("The settings from before are not complete: " + err.Error())
	}
	if err := d.Packages.Unpack(ctx, dir, kept.Packages, log); err != nil {
		return err
	}
	if err := added.give(d.System.Root); err != nil {
		warn("Some settings belong to somebody else now: " + err.Error())
	}
	err = d.System.SetUnits(ctx, kept.Units)
	if err == nil {
		err = d.asBefore(ctx, kept.Units)
	}
	if err != nil {
		if ctx.Err() != nil {
			return err
		}
		warn(kept.Name + " is installed again, but not everything is as before: " + text.Sentence(err.Error()))
	}
	return nil
}

// asBefore returns an error about the units that do not start as they did.
func (d *Daemons) asBefore(ctx context.Context, units []system.UnitState) error {
	names := make([]string, 0, len(units))
	for _, unit := range units {
		names = append(names, unit.Name)
	}
	now, err := d.System.UnitStates(ctx, names)
	if err != nil {
		return err
	}
	for _, unit := range units {
		if !slices.ContainsFunc(now, func(other system.UnitState) bool { return other.Name == unit.Name && other.File == unit.File }) {
			err = errors.Join(err, fmt.Errorf("%s was %s before", unit.Name, unit.File))
		}
	}
	return err
}

// Forget deletes what a directory has of a service that is there again. It only remembers that.
func Forget(dir string) error {
	kept, err := Load(dir)
	if err != nil {
		return err
	}
	kept.Back = true
	if err := kept.save(dir); err != nil { // From now on, nobody needs the rest.
		return err
	}
	entries, err := os.ReadDir(dir)
	for _, entry := range entries {
		if entry.Name() != keptFile {
			err = errors.Join(err, os.Remove(filepath.Join(dir, entry.Name())))
		}
	}
	return err
}

// Discard deletes a directory whose service was not removed after all. It stays if something of the
// service is missing.
func (d *Daemons) Discard(ctx context.Context, dir string) error {
	kept, err := Load(dir)
	if err == nil {
		installed, err := d.installed(ctx, kept)
		if err != nil || len(installed) < len(kept.Packages) {
			return err
		}
	}
	return os.RemoveAll(dir)
}

// Removed is a service that can come back.
type Removed struct {
	ID string
	Kept
}

// Removed returns the services that can still come back, the latest first. parent has a directory for
// each of them, and others for other things.
func (d *Daemons) Removed(ctx context.Context, parent string) ([]Removed, error) {
	entries, err := os.ReadDir(parent)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	known, err := d.Packages.Known(ctx)
	if err != nil {
		return nil, err
	}
	var removed []Removed
	for _, entry := range entries {
		kept, err := Load(filepath.Join(parent, entry.Name()))
		if errors.Is(err, ErrNothingKept) {
			continue
		}
		if err != nil {
			slog.Warn("cannot read what was kept of a service", "directory", entry.Name(), "error", err)
			continue
		}
		// Somebody can have installed it again, and a removal may not have begun.
		if !kept.Back && len(kept.Packages) > 0 && !known[kept.Packages[0].Name].Whole {
			removed = append(removed, Removed{entry.Name(), kept})
		}
	}
	slices.SortFunc(removed, func(a, b Removed) int { return b.At.Compare(a.At) })
	return removed, nil
}
