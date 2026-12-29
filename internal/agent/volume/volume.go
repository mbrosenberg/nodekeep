// Package volume reads and changes the files of a volume. It never leaves the folder of
// the volume, whatever links a container has put there.
package volume

import (
	"cmp"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
)

const (
	// maxFiles bounds the list of a folder.
	maxFiles = 1000
	// maxText bounds a file that can be shown and edited.
	maxText = 512 << 10
)

var (
	errNoFile = fault.New("There is no such file.")
	errPath   = fault.New("This is not the path of a file in the volume.")
)

// File is a file or a folder.
type File struct {
	Name    string
	Folder  bool
	Size    int64
	Changed time.Time
}

// Volume is the folder of a volume on this node.
type Volume struct{ root *os.Root }

// Open opens the folder of a volume.
func Open(folder string) (Volume, error) {
	root, err := os.OpenRoot(folder)
	if err != nil {
		return Volume{}, fault.Newf("the files of the volume cannot be read: %w", err)
	}
	return Volume{root}, nil
}

// Close ends the access to the volume.
func (v Volume) Close() error { return v.root.Close() }

// clean returns a path in the form that os.Root takes.
func clean(name string) (string, error) {
	name = cmp.Or(strings.Trim(path.Clean("/"+name), "/"), ".")
	if !fs.ValidPath(name) || strings.ContainsRune(name, 0) {
		return "", errPath
	}
	return name, nil
}

// explain turns an error of the file system into one for users.
func explain(err error) error {
	if errors.Is(err, fs.ErrNotExist) {
		return errNoFile
	}
	var problem *fs.PathError
	if errors.As(err, &problem) {
		return fault.Newf("%s: %w", problem.Path, problem.Err)
	}
	return err
}

// List returns what is in a folder, the folders first. more tells that something is left
// out.
func (v Volume) List(name string) (files []File, more bool, err error) {
	if name, err = clean(name); err != nil {
		return nil, false, err
	}
	folder, err := v.root.Open(name)
	if err != nil {
		return nil, false, explain(err)
	}
	defer folder.Close()
	entries, err := folder.ReadDir(maxFiles + 1)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, false, explain(err)
	}
	for _, entry := range entries[:min(len(entries), maxFiles)] {
		info, err := entry.Info()
		if err != nil {
			continue // It has gone meanwhile.
		}
		files = append(files, File{Name: entry.Name(), Folder: info.IsDir(), Size: info.Size(), Changed: info.ModTime()})
	}
	slices.SortFunc(files, func(a, b File) int {
		if a.Folder != b.Folder {
			if a.Folder {
				return -1
			}
			return 1
		}
		return cmp.Compare(a.Name, b.Name)
	})
	return files, len(entries) > maxFiles, nil
}

// regular returns what is known about a file, and refuses everything else, such as a
// link or a socket.
func (v Volume) regular(name string) (string, fs.FileInfo, error) {
	name, err := clean(name)
	if err != nil {
		return "", nil, err
	}
	info, err := v.root.Lstat(name)
	if err != nil {
		return name, nil, explain(err)
	}
	if !info.Mode().IsRegular() {
		return name, nil, fault.Newf("%s is not a file.", path.Base(name))
	}
	return name, info, nil
}

// Text returns the content of a text file.
func (v Volume) Text(name string) (string, error) {
	name, info, err := v.regular(name)
	if err != nil {
		return "", err
	}
	if info.Size() > maxText {
		return "", fault.Newf("%s is too large to be shown.", path.Base(name))
	}
	content, err := v.root.ReadFile(name)
	if err != nil {
		return "", explain(err)
	}
	if !utf8.Valid(content) || slices.Contains(content, 0) {
		return "", fault.Newf("%s is not a text.", path.Base(name))
	}
	return string(content), nil
}

// Size returns the size of a file. exists is false if nothing is there.
func (v Volume) Size(name string) (size int64, exists bool, err error) {
	_, info, err := v.regular(name)
	if errors.Is(err, errNoFile) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	return info.Size(), true, nil
}

// Copy writes a file of the volume to a file outside, with the same owner and rights.
func (v Volume) Copy(name, target string) error {
	name, info, err := v.regular(name)
	if err != nil {
		return err
	}
	from, err := v.root.Open(name)
	if err != nil {
		return explain(err)
	}
	defer from.Close()
	to, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(to, from)
	if err = errors.Join(err, dress(to, info, info.Mode().Perm()), to.Close()); err != nil {
		// A part of it is of no use, and the disk may be full.
		return errors.Join(err, os.Remove(target))
	}
	return nil
}

// Remove removes a file.
func (v Volume) Remove(name string) error {
	name, _, err := v.regular(name)
	if err != nil {
		return err
	}
	return explain(v.root.Remove(name))
}

// dress gives a file the owner of another one, and rights.
func dress(file *os.File, like fs.FileInfo, mode fs.FileMode) error {
	if owner, ok := like.Sys().(*syscall.Stat_t); ok && os.Geteuid() == 0 {
		if err := file.Chown(int(owner.Uid), int(owner.Gid)); err != nil {
			return err
		}
	}
	return file.Chmod(mode)
}

// Write replaces a file in one step, or creates it. It keeps the owner and the rights. A
// new one gets those of like, or the owner of its folder if like is nil.
func (v Volume) Write(name string, content io.Reader, like fs.FileInfo) error {
	name, info, err := v.regular(name)
	if err != nil && !errors.Is(err, errNoFile) {
		return err
	}
	if name == "." {
		return errPath
	}
	folder, mode := path.Dir(name), fs.FileMode(0o644)
	if info != nil {
		mode = info.Mode().Perm()
	} else if info, err = v.folder(folder); err != nil {
		return err
	} else if like != nil {
		info, mode = like, like.Mode().Perm()
	}
	draft := path.Join(folder, ".nodekeep-"+path.Base(name))
	_ = v.root.Remove(draft)
	file, err := v.root.OpenFile(draft, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return explain(err)
	}
	_, err = io.Copy(file, content)
	if err = errors.Join(err, dress(file, info, mode), file.Sync(), file.Close()); err == nil {
		err = v.root.Rename(draft, name)
	}
	if err != nil {
		_ = v.root.Remove(draft)
	}
	return explain(err)
}

// folder returns a folder, and creates it and those above it if they do not exist, with
// the owner and the rights of the one above.
func (v Volume) folder(name string) (fs.FileInfo, error) {
	info, err := v.root.Stat(name)
	if err == nil && !info.IsDir() {
		return nil, fault.Newf("%s is not a folder.", name)
	}
	if err == nil || !errors.Is(err, fs.ErrNotExist) {
		return info, explain(err)
	}
	above, err := v.folder(path.Dir(name))
	if err != nil {
		return nil, err
	}
	if err := v.root.Mkdir(name, above.Mode().Perm()); err != nil {
		return nil, explain(err)
	}
	if owner, ok := above.Sys().(*syscall.Stat_t); ok && os.Geteuid() == 0 {
		if err := v.root.Lchown(name, int(owner.Uid), int(owner.Gid)); err != nil {
			return nil, explain(err)
		}
	}
	// The mask of the process has taken away some of the rights.
	if err := v.root.Chmod(name, above.Mode()&(fs.ModePerm|fs.ModeSetgid)); err != nil {
		return nil, explain(err)
	}
	return v.root.Stat(name)
}
