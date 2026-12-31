package daemons

import (
	"archive/tar"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/user"
	"path/filepath"
	"strconv"

	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/owner"
)

// pack stores some folders of the node in an archive, and returns its SHA-256. The archive is on the
// disk then. root is in front of the paths of the node.
//
// What others than root can change stays out. They could lead what comes back later somewhere else.
func pack(name, root string, folders []string) (string, error) {
	file, err := os.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", err
	}
	defer file.Close()
	sum := sha256.New()
	archive := tar.NewWriter(io.MultiWriter(file, sum))
	for _, folder := range folders {
		err := filepath.WalkDir(filepath.Join(root, folder), func(path string, entry fs.DirEntry, err error) error {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			if err != nil {
				return err
			}
			return add(archive, root, path, entry)
		})
		if err != nil {
			return "", err
		}
	}
	err = errors.Join(archive.Close(), file.Sync()) // Close writes the end, which counts as well.
	return hex.EncodeToString(sum.Sum(nil)), err
}

func add(archive *tar.Writer, root, path string, entry fs.DirEntry) error {
	info, err := entry.Info()
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	uid, _ := owner.Of(info)
	if info.IsDir() && (uid != os.Geteuid() || info.Mode().Perm()&0o022 != 0) {
		return fs.SkipDir
	}
	if !info.IsDir() && !info.Mode().IsRegular() {
		return nil // Such as a socket. A link belongs to a package, or leads somewhere else.
	}
	header, err := tar.FileInfoHeader(info, "")
	if err != nil {
		return err
	}
	if header.Name, err = filepath.Rel(filepath.Join(root, "/"), path); err != nil {
		return err
	}
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	if err := archive.WriteHeader(header); err != nil || info.IsDir() {
		return err
	}
	// It may grow meanwhile. The archive then has what was there at first.
	_, err = io.Copy(archive, io.LimitReader(file, info.Size()))
	return err
}

// put are the files that unpack has written, with those to whom they belong.
type put []*tar.Header

// unpack writes the files of an archive that the node does not have any more. All others stay as
// they are.
func unpack(name, checksum, root string) (put, error) {
	file, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	sum := sha256.New()
	if _, err := io.Copy(sum, file); err != nil {
		return nil, err
	}
	if hex.EncodeToString(sum.Sum(nil)) != checksum {
		return nil, fault.New("the archive is damaged")
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	node, err := os.OpenRoot(filepath.Join(root, "/"))
	if err != nil {
		return nil, err
	}
	defer node.Close()
	var added put
	for archive := tar.NewReader(file); ; {
		header, err := archive.Next()
		if errors.Is(err, io.EOF) {
			return added, nil
		}
		if err != nil {
			return added, err
		}
		if err := write(node, header, archive); errors.Is(err, fs.ErrExist) {
			continue
		} else if err != nil {
			return added, err
		}
		added = append(added, header)
	}
}

func write(node *os.Root, header *tar.Header, content io.Reader) error {
	mode := header.FileInfo().Mode()
	if header.Typeflag == tar.TypeDir {
		if err := node.Mkdir(header.Name, 0o700); err != nil {
			return err
		}
		return node.Chmod(header.Name, mode.Perm())
	}
	// A power failure must not leave half of a file, which would then count as there.
	draft := header.Name + ".nodekeep-new"
	if err := node.Remove(draft); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	file, err := node.OpenFile(draft, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(file, content)
	err = errors.Join(err, file.Chmod(mode.Perm()), file.Sync(), file.Close())
	if err == nil {
		err = node.Link(draft, header.Name) // Unlike a new name, it never replaces a file.
	}
	return errors.Join(err, node.Remove(draft))
}

// give gives the files to those who had them. Packages can have added these users again in the
// meantime, with other numbers.
func (p put) give(root string) error {
	node, err := os.OpenRoot(filepath.Join(root, "/"))
	if err != nil {
		return err
	}
	defer node.Close()
	var problems []error
	for _, header := range p {
		uid, gid := header.Uid, header.Gid
		if known, err := user.Lookup(header.Uname); err == nil {
			uid, _ = strconv.Atoi(known.Uid)
		}
		if known, err := user.LookupGroup(header.Gname); err == nil {
			gid, _ = strconv.Atoi(known.Gid)
		}
		problems = append(problems, owner.SetIn(node, header.Name, uid, gid))
	}
	return errors.Join(problems...)
}
