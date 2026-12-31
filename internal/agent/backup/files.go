package backup

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/mbrosenberg/nodekeep/internal/agent/apps"
	"github.com/mbrosenberg/nodekeep/internal/agent/command"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
)

const (
	// maxFiles bounds the list of a folder.
	maxFiles = 1000
	// maxNodes bounds what is read of it, to find the folders first.
	maxNodes = 50_000
	// maxDownload bounds what a browser has to keep in its memory.
	maxDownload = 2 << 30
)

var (
	errNoFile = fault.Missing("The backup does not have this.")
	errLarge  = fault.New("This is larger than 2 GB, which is too much for a browser. Restore it instead.")
	// restic has this character for those that it cannot show, and then does not find the file.
	errName     = fault.New("The name of this file has characters that Nodekeep cannot read. Choose its folder instead.")
	errFilePath = fault.New("This is not the path of a file in the backup.")
)

// What a part of a backup is.
const (
	KindVolume = "Volume"
	KindFolder = "Folder of the node"
	// KindOwn is the folder of the app itself, without what Nodekeep writes there.
	KindOwn  = "Folder of the app"
	KindDump = "Database as SQL"
)

// File is a file or a folder in a backup, or a part of the backup.
type File struct {
	Name    string
	Folder  bool
	Size    uint64
	Changed time.Time
	// Kind is empty within a part.
	Kind string
}

// Place is a part of a backup.
type Place struct {
	Kind string
	// Name is what the user calls it, and Key what the compose.yaml calls a volume.
	Name, Key string
	// Path is where its files were on the node.
	Path string
	// Named is what the compose.yaml calls a folder of the node, which can be somewhere else since.
	Named string
}

// Places returns the parts of a backup.
func (r Record) Places() []Place {
	var places []Place
	for _, volume := range r.Volumes {
		places = append(places, Place{Kind: KindVolume, Name: volume.Name, Key: volume.Key, Path: volume.Folder})
	}
	for _, folder := range r.Folders {
		places = append(places, Place{Kind: KindFolder, Name: folder, Path: folder, Named: r.Placement.Named(folder)})
	}
	if r.Dir != "" {
		places = append(places, Place{Kind: KindOwn, Name: r.Dir, Path: r.Dir})
	}
	for _, dump := range r.Dumps {
		places = append(places, Place{Kind: KindDump, Name: filepath.Base(dump), Path: dump})
	}
	return places
}

// Place returns the part with a name.
func (r Record) Place(name string) (Place, error) {
	places := r.Places()
	i := slices.IndexFunc(places, func(p Place) bool { return p.Name == name })
	if i < 0 {
		return Place{}, errNoFile
	}
	return places[i], nil
}

// CleanPath returns a path within a part without a slash at its ends. It is empty for the part
// itself.
func CleanPath(name string) (string, error) {
	name = strings.Trim(path.Clean("/"+name), "/")
	if strings.ContainsRune(name, utf8.RuneError) {
		return "", errName
	}
	if name != "" && !fs.ValidPath(name) || strings.ContainsRune(name, 0) {
		return "", errFilePath
	}
	return name, nil
}

// FirstNew returns the first folder on the way to a path in a folder that is not there yet, or
// the path itself. Whoever wants to take the path back has to remove that. Something else than a
// folder on the way is an error: a container could lead Nodekeep out of the folder with a link.
func FirstNew(folder, name string) (string, error) {
	root, err := os.OpenRoot(folder)
	if err != nil {
		return "", fault.Newf("%s is not a folder any more. Restore all of it.", folder)
	}
	defer root.Close()
	for i, char := range name {
		if char != '/' {
			continue
		}
		switch info, err := root.Lstat(name[:i]); {
		case errors.Is(err, fs.ErrNotExist):
			return name[:i], nil
		case err != nil:
			return "", err
		case !info.IsDir():
			return "", fault.Newf("%s is not a folder any more. Restore all of it.", name[:i])
		}
	}
	return name, nil
}

// CheckRemoval looks for backups of Nodekeep on this node below a path. No other backup has
// them, so whoever deletes or replaces the path would lose them.
func CheckRemoval(ctx context.Context, name string) error {
	return filepath.WalkDir(name, func(file string, entry fs.DirEntry, err error) error {
		switch {
		case ctx.Err() != nil:
			return ctx.Err()
		case errors.Is(err, fs.ErrNotExist): // The app still runs.
			return nil
		case err == nil && entry.Name() == markName:
			return fault.Newf("%s has backups of Nodekeep, which would be deleted. Move them, or restore only what is next to them.", filepath.Dir(file))
		}
		return err
	})
}

// PartsOf returns what a backup of an app has.
func (b *Backups) PartsOf(ctx context.Context, id string) (record Record, files []File, err error) {
	err = b.with(ctx, func(r repository) error {
		if record, err = b.record(ctx, r, id); err != nil {
			return err
		}
		places := record.Places()
		var paths []string
		for _, place := range places {
			if place.Kind != KindVolume { // That is a folder in any case.
				paths = append(paths, place.Path)
			}
		}
		var found []node
		if len(paths) > 0 {
			wanted := func(n node) bool { return slices.Contains(paths, n.Path) || path.Dir(n.Path) == record.Dir }
			if found, err = r.nodes(ctx, id, wanted, paths...); err != nil {
				return err
			}
		}
		for _, place := range places {
			file := File{Name: place.Name, Folder: true, Kind: place.Kind}
			if i := slices.IndexFunc(found, func(n node) bool { return n.Path == place.Path }); i >= 0 {
				file.Folder, file.Size, file.Changed = found[i].Type == "dir", found[i].Size, found[i].Changed
			} else if place.Kind == KindFolder {
				continue // It was not there.
			}
			if place.Kind == KindOwn && !slices.ContainsFunc(found, func(n node) bool {
				return path.Dir(n.Path) == place.Path && !apps.Written(path.Base(n.Path))
			}) {
				continue
			}
			files = append(files, file)
		}
		return nil
	})
	return record, files, err
}

// Find returns a part of a backup, and whether the backup has a path in it. If it does not, the
// folder of the path is there at least.
func (b *Backups) Find(ctx context.Context, id, part, name string) (record Record, place Place, exists bool, err error) {
	err = b.with(ctx, func(r repository) error {
		if record, err = b.record(ctx, r, id); err != nil {
			return err
		}
		if place, err = record.Place(part); err != nil {
			return err
		}
		wanted, listed := path.Join(place.Path, name), place.Path
		if name != "" {
			listed = path.Dir(wanted)
		}
		known := false
		_, err = r.nodes(ctx, id, func(n node) bool {
			exists, known = exists || n.Path == wanted, known || n.Path == listed && n.Type == "dir"
			return false
		}, listed)
		if err == nil && name != "" && !known {
			err = errNoFile
		}
		return err
	})
	return record, place, exists, err
}

// List returns what is in a folder of a part, the folders first. more tells that something is
// left out.
func (b *Backups) List(ctx context.Context, id, part, name string) (record Record, files []File, more bool, err error) {
	if name, err = CleanPath(name); err != nil {
		return record, nil, false, err
	}
	err = b.with(ctx, func(r repository) error {
		if record, err = b.record(ctx, r, id); err != nil {
			return err
		}
		place, err := record.Place(part)
		if err != nil {
			return err
		}
		folder, exists := path.Join(place.Path, name), false
		nodes, err := r.nodes(ctx, id, func(n node) bool {
			exists = exists || n.Path == folder && n.Type == "dir"
			return path.Dir(n.Path) == folder && !(place.Kind == KindOwn && name == "" && apps.Written(n.Name))
		}, folder)
		if err == nil && !exists {
			err = errNoFile
		}
		more = len(nodes) > maxFiles
		for _, n := range nodes[:min(len(nodes), maxFiles)] {
			files = append(files, File{Name: n.Name, Folder: n.Type == "dir", Size: n.Size, Changed: n.Changed})
		}
		return err
	})
	return record, files, more, err
}

// Download writes a file of a backup, or a folder as a ZIP file. begin is called before that
// with what it writes, and can refuse it.
func (b *Backups) Download(ctx context.Context, id, part, name string, begin func(what string) error, to io.Writer) error {
	name, err := CleanPath(name)
	if err != nil {
		return err
	}
	return b.with(ctx, func(r repository) error {
		record, err := b.record(ctx, r, id)
		if err != nil {
			return err
		}
		place, err := record.Place(part)
		if err != nil {
			return err
		}
		if err := begin(path.Join(place.Name, name)); err != nil {
			return err
		}
		limited := &limitedWriter{to: to, left: maxDownload}
		// Without a file at that path, restic says so.
		err = r.runner.Pipe(ctx, r.command(Timeout, "--no-lock", "dump", "--archive", "zip", id, path.Join(place.Path, name)), limited)
		return cmp.Or(limited.failed, explain(err))
	})
}

type limitedWriter struct {
	to     io.Writer
	left   int
	failed error
}

func (w *limitedWriter) Write(data []byte) (n int, err error) {
	if w.left -= len(data); w.left < 0 {
		err = errLarge
	} else {
		n, err = w.to.Write(data)
	}
	w.failed = err
	return n, err
}

// node is a file or a folder, as restic describes it.
type node struct {
	Name    string    `json:"name"`
	Type    string    `json:"type"`
	Path    string    `json:"path"`
	Size    uint64    `json:"size"`
	Changed time.Time `json:"mtime"`
}

// nodes returns some of the paths of a backup, and what is directly in those that are folders.
// The folders come first.
func (r repository) nodes(ctx context.Context, id string, wanted func(node) bool, paths ...string) (nodes []node, err error) {
	unknown := false
	// Stream would mix in what restic says about its connection, and hide a secret also in the
	// name of a file.
	err = r.runner.Pipe(ctx, r.command(queryTimeout, append([]string{"--no-lock", "ls", id}, paths...)...), &command.LineWriter{Max: maxLine, Yield: func(line string) {
		var n node
		if json.Unmarshal([]byte(line), &n) != nil {
			unknown = true
		} else if n.Path != "" && len(nodes) < maxNodes && wanted(n) { // The first line describes the backup.
			nodes = append(nodes, n)
		}
	}})
	if err = explain(err); err != nil {
		return nil, err
	}
	if unknown {
		return nil, errAnswer
	}
	slices.SortFunc(nodes, func(a, b node) int {
		if (a.Type == "dir") != (b.Type == "dir") {
			if a.Type == "dir" {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Path, b.Path)
	})
	return nodes, nil
}
