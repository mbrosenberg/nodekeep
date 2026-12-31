package apps

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"path/filepath"
	"strings"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/host"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
)

// kindPlacement is a Placement, by the name of the app.
const kindPlacement = "placement"

// Placement says where the data of an app is, for what is not where its Compose file says. It is
// no part of the app, so that it also holds for an older version of it.
type Placement struct {
	// Volumes are the folders with the files of volumes, by the name of the volume.
	Volumes map[string]string `json:"volumes,omitempty"`
	// Folders are the folders of the node that containers get, by what the Compose file names.
	Folders map[string]string `json:"folders,omitempty"`
}

// Equal reports whether two placements say the same.
func (p Placement) Equal(other Placement) bool {
	return maps.Equal(p.Volumes, other.Volumes) && maps.Equal(p.Folders, other.Folders)
}

// Now returns where a folder is that the Compose file names.
func (p Placement) Now(folder string) string { return along(folder, p.Folders) }

// Named returns what the Compose file names for a folder of the node.
func (p Placement) Named(folder string) string {
	back := map[string]string{}
	for named, now := range p.Folders {
		back[now] = named
	}
	return along(folder, back)
}

// along returns where a folder leads that is in one of others, or is one of them.
func along(folder string, others map[string]string) string {
	best := ""
	for from := range others {
		if len(from) > len(best) && host.Within(folder, from) {
			best = from
		}
	}
	if best == "" {
		return folder
	}
	return others[best] + folder[len(best):]
}

// Leads returns where the data is now that was at a path of the node. That is the path itself if
// the app had nothing there, or still has it there.
func (p Placement) Leads(path string, now Placement) string {
	named := p.Named(path)
	if p.Now(named) != path {
		return path
	}
	return now.Now(named)
}

// On reports whether something is in a folder of the node because of the placement.
func (p Placement) On(folder string) bool { return !p.Without(folder).Equal(p) }

// Without returns the placement without what is in a folder of the node.
func (p Placement) Without(folder string) Placement {
	p.Volumes, p.Folders = maps.Clone(p.Volumes), maps.Clone(p.Folders)
	inside := func(_, place string) bool { return host.Within(place, folder) }
	maps.DeleteFunc(p.Volumes, inside)
	maps.DeleteFunc(p.Folders, inside)
	return p
}

// With returns the placement after a volume or a folder has gone somewhere else. The place is empty
// for one that is where the file says.
func (p Placement) With(volume, folder, place string) Placement {
	p.Volumes, p.Folders = maps.Clone(p.Volumes), maps.Clone(p.Folders)
	places, name := &p.Volumes, volume
	if volume == "" {
		places, name = &p.Folders, folder
		place = cmp.Or(place, folder)
	}
	delete(*places, name)
	if volume == "" && p.Now(folder) == place || place == "" {
		return p // It is there without an entry, also if it is in a folder that has moved.
	}
	if *places == nil {
		*places = map[string]string{}
	}
	(*places)[name] = place
	return p
}

// Placement returns where the data of an app is.
func (a *Apps) Placement(ctx context.Context, name string) (Placement, error) {
	placement, _, err := store.Optional[Placement](ctx, a.Store, kindPlacement, name)
	return placement, err
}

// PlacementAt returns where the data of an app was at a moment.
func (a *Apps) PlacementAt(ctx context.Context, name string, at time.Time) (Placement, error) {
	document, err := a.Store.DocumentAt(ctx, kindPlacement, name, at)
	if errors.Is(err, store.ErrNotFound) {
		return Placement{}, nil
	}
	if err != nil {
		return Placement{}, err
	}
	return store.Decode[Placement](document)
}

// Placements returns those of all apps by name.
func (a *Apps) Placements(ctx context.Context) (map[string]Placement, error) {
	return store.LoadAll[Placement](ctx, a.Store, kindPlacement)
}

// SavePlacement stores where the data of an app is.
func (a *Apps) SavePlacement(ctx context.Context, actor, name string, placement Placement) error {
	if len(placement.Volumes)+len(placement.Folders) > 0 {
		return store.Save(ctx, a.Store, actor, kindPlacement, name, placement)
	}
	if _, version, err := store.Optional[Placement](ctx, a.Store, kindPlacement, name); err != nil || version == 0 {
		return err
	}
	return store.Remove(ctx, a.Store, actor, kindPlacement, name)
}

// apply changes what Compose has made of a file, so that it says where the data really is. moved are
// the entries of the services that lead somewhere else now. interim are folders that take the place
// of volumes, by the name of the volume, so that no container needs these any more.
func (p Placement) apply(data []byte, interim map[string]string) (changed []byte, moved map[string][]object, err error) {
	if len(p.Volumes)+len(p.Folders)+len(interim) == 0 {
		return data, nil, nil
	}
	plain := strings.NewReplacer("$$", "$") // Compose escapes the dollar signs of its answer.
	var file object
	if err := json.Unmarshal(data, &file); err != nil {
		return nil, nil, fault.New("Docker Compose did not answer properly")
	}
	volumes, _ := file["volumes"].(object)
	names := map[string]string{} // of volumes by their key
	for key, value := range volumes {
		volume, _ := value.(object)
		name, _ := volume["name"].(string)
		names[key] = plain.Replace(name)
		if folder := p.Volumes[names[key]]; folder != "" {
			maps.Copy(volume, showing(folder))
		}
	}
	services, _ := file["services"].(object)
	moved = map[string][]object{}
	for name, value := range services {
		service, _ := value.(object)
		mounts, _ := service["volumes"].([]any)
		for i, value := range mounts {
			mount, _ := value.(object)
			kind, _ := mount["type"].(string)
			source, _ := mount["source"].(string)
			folder := ""
			switch {
			case kind == "bind":
				if now := p.Now(filepath.Clean(plain.Replace(source))); now != filepath.Clean(plain.Replace(source)) {
					folder = now
				}
			case kind == "volume" && interim[names[source]] != "":
				options, _ := mount["volume"].(object)
				part, _ := options["subpath"].(string)
				folder = filepath.Join(interim[names[source]], plain.Replace(part))
				mount = maps.Clone(mount)
				delete(mount, "volume")
				mount["type"] = "bind"
			}
			if folder != "" {
				mount["source"] = escaped(folder)
				mounts[i], moved[name] = mount, append(moved[name], mount)
			}
		}
	}
	for key, name := range names {
		if interim[name] != "" {
			delete(volumes, key)
		}
	}
	changed, err = json.Marshal(file)
	return changed, moved, err
}

// showing is what a Compose file says about a volume that shows a folder of the node.
func showing(folder string) object {
	options := object{}
	for name, value := range docker.FolderOptions(folder) {
		options[name] = escaped(value)
	}
	return object{"driver": "local", "driver_opts": options}
}

// options returns what the Compose file has to say in addition about the volumes that are somewhere
// else.
func (p Placement) options(volumes []Volume) object {
	added := object{}
	for _, volume := range volumes {
		if folder := p.Volumes[volume.Name]; folder != "" && !volume.External {
			added[volume.Key] = showing(folder)
		}
	}
	return added
}

// Recreate creates the containers of an app again, but does not start them. Folders take the place
// of the volumes in interim, by the name of the volume. Then no container needs these any more, and
// they can go. A container keeps what it has in volumes without a name.
func (a *Apps) Recreate(ctx context.Context, name string, app App, interim map[string]string, log func(string)) error {
	stack, definition, check, err := a.stackWith(ctx, name, app, interim)
	if err != nil {
		return err
	}
	if err := a.prepare(ctx, name, app, definition, log); err != nil {
		return err
	}
	return a.Compose.Create(ctx, stack, check, log)
}
