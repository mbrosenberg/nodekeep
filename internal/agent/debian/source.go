package debian

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"

	"github.com/mbrosenberg/nodekeep/internal/agent/atomicfile"
	"github.com/mbrosenberg/nodekeep/internal/agent/host"
)

// Source is where apt finds packages that the distribution does not have, or not in a
// current version.
type Source struct {
	Name string
	// URL is the part of the address before the name of the distribution.
	URL       string
	Component string
	// Key signs the packages.
	Key []byte
}

func (s Source) files(root string) (key, list string) {
	return filepath.Join(root, s.keyFile()), filepath.Join(root, "/etc/apt/sources.list.d", s.Name+".list")
}

func (s Source) keyFile() string { return "/etc/apt/keyrings/" + s.Name + ".asc" }

// Add lets apt install the packages of the source on the node with its files at root.
func (s Source) Add(root string) error {
	release := host.Release(os.DirFS(root))
	distribution := release["ID"]
	if distribution != "debian" && distribution != "ubuntu" {
		return errors.New("Nodekeep supports Debian and Ubuntu only")
	}
	key, list := s.files(root)
	line := "deb [arch=" + runtime.GOARCH + " signed-by=" + s.keyFile() + "] " + s.URL + "/" + distribution + " " + release["VERSION_CODENAME"] + " " + s.Component + "\n"
	return errors.Join(atomicfile.Write(key, string(s.Key), 0o644), atomicfile.Write(list, line, 0o644))
}

// Remove takes the source away again.
func (s Source) Remove(root string) error {
	key, list := s.files(root)
	return errors.Join(os.RemoveAll(list), os.RemoveAll(key))
}
