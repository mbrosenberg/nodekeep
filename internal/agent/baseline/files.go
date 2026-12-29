package baseline

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/mbrosenberg/nodekeep/internal/agent/privatefile"
)

const (
	// controlsFile lists the controls, in the directory of the baseline.
	controlsFile     = "controls.yml"
	configFile       = "ansible.cfg"
	maxControls      = 100
	maxControlsBytes = 64 << 10
	// maxFiles bounds the directory of the baseline. A larger one is probably not
	// what was meant to be configured.
	maxFiles = 2000

	writableByOthers = 0o022
)

// maxLinks bounds the symbolic links that are followed on the way to one file, as
// the kernel does.
const maxLinks = 40

// parts returns the components of a path.
func parts(path string) []string {
	return strings.FieldsFunc(path, func(r rune) bool { return r == filepath.Separator })
}

// resolve returns the real path of a file in the directory root, which is a real
// path itself. It refuses names and links that lead out of root.
//
// It follows symbolic links one by one, and every one of them must end inside of
// root. A link that leaves the directory and comes back through another link is
// refused as well: Ansible opens files by their names, and whoever owns the part
// on the outside could send it somewhere else after this check.
func resolve(root, name string) (string, error) {
	if !filepath.IsLocal(name) {
		return "", fmt.Errorf("%q is not a path inside the baseline directory", name)
	}
	outside := fmt.Errorf("%q leads out of the baseline directory", name)
	// current is a real path in root, and remaining what is left to resolve below it.
	current, remaining := root, parts(name)
	for links := 0; len(remaining) > 0; {
		part := remaining[0]
		remaining = remaining[1:]
		switch part {
		case ".":
			continue
		case "..":
			if current == root {
				return "", outside
			}
			current = filepath.Dir(current)
			continue
		}
		next := filepath.Join(current, part)
		info, err := os.Lstat(next)
		if err != nil {
			return "", fmt.Errorf("cannot find %q in the baseline directory", name)
		}
		if info.Mode()&fs.ModeSymlink == 0 {
			current = next
			continue
		}
		if links++; links > maxLinks {
			return "", fmt.Errorf("%q passes through too many symbolic links", name)
		}
		target, err := os.Readlink(next)
		if err != nil {
			return "", fmt.Errorf("cannot find %q in the baseline directory", name)
		}
		if filepath.IsAbs(target) {
			// Only a target that names root as it really is can be followed from there.
			below, inside := strings.CutPrefix(target, root)
			if !inside || (below != "" && below[0] != filepath.Separator) {
				return "", outside
			}
			current, target = root, below
		}
		remaining = append(parts(target), remaining...)
	}
	return current, nil
}

// trusted returns an error if someone other than root, or the user of this
// process, can change what info describes.
func trusted(info fs.FileInfo, path string) error {
	if !privatefile.Owned(info) {
		return fmt.Errorf("%s must belong to root", path)
	}
	// Nobody can replace the entries of others in a sticky directory.
	if info.Mode().Perm()&writableByOthers != 0 && (!info.IsDir() || info.Mode()&fs.ModeSticky == 0) {
		return fmt.Errorf("%s must not be writable by its group or by others", path)
	}
	return nil
}

// realDirectory returns the real path of the directory dir, like
// filepath.EvalSymlinks. On the way there it checks every directory that it passes
// through, and every symbolic link: whoever can change one of them decides where
// dir leads. That includes the directories that contain a link, which are not
// among the parents of the result.
func realDirectory(dir string) (string, error) {
	missing := fmt.Errorf("the baseline directory %s does not exist", dir)
	current, remaining := string(filepath.Separator), parts(dir)
	for links := 0; ; {
		info, err := os.Lstat(current)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return "", missing
			}
			return "", fmt.Errorf("cannot read %s", current)
		}
		switch {
		case info.Mode()&fs.ModeSymlink != 0:
			if links++; links > maxLinks {
				return "", fmt.Errorf("the baseline directory %s passes through too many symbolic links", dir)
			}
			// In a sticky directory, such as /tmp, anyone can create a link.
			if !privatefile.Owned(info) {
				return "", fmt.Errorf("%s must belong to root", current)
			}
			target, err := os.Readlink(current)
			if err != nil {
				return "", fmt.Errorf("cannot read %s", current)
			}
			// The directory of the link was checked on the way to it.
			current = filepath.Dir(current)
			if filepath.IsAbs(target) {
				current = string(filepath.Separator)
			}
			remaining = append(parts(target), remaining...)
			continue
		case !info.IsDir():
			return "", fmt.Errorf("the baseline directory %s is not a directory", dir)
		}
		if err := trusted(info, current); err != nil {
			return "", err
		}
		if len(remaining) == 0 {
			return current, nil
		}
		// The parent of a real path was checked on the way to it. The parent of the
		// file system root is the root itself.
		if part := remaining[0]; part == ".." {
			current = filepath.Dir(current)
		} else if part != "." {
			current = filepath.Join(current, part)
		}
		remaining = remaining[1:]
	}
}

// checkRoot returns the real path of the baseline directory. Everything in it runs
// with the privileges of the agent, so nobody else may be able to change it, or
// where its configured path leads, and links must not lead out of it.
func checkRoot(dir string) (string, error) {
	if !filepath.IsAbs(dir) {
		return "", fmt.Errorf("the baseline directory %q is not an absolute path", dir)
	}
	root, err := realDirectory(dir)
	if err != nil {
		return "", err
	}

	files := 0
	err = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return fmt.Errorf("cannot read %s", path)
		}
		if files++; files > maxFiles {
			return fmt.Errorf("the baseline directory contains more than %d files", maxFiles)
		}
		relative, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		if entry.Type()&fs.ModeSymlink != 0 {
			// The target is checked where it is, which is in this directory as well.
			_, err := resolve(root, relative)
			return err
		}
		if !entry.IsDir() && !entry.Type().IsRegular() {
			return fmt.Errorf("%s is neither a file nor a directory", path)
		}
		info, err := entry.Info()
		if err != nil {
			return fmt.Errorf("cannot read %s", path)
		}
		if info.IsDir() && info.Mode().Perm()&writableByOthers != 0 {
			// Here, even a sticky bit does not help: anyone could add files.
			return fmt.Errorf("%s must not be writable by its group or by others", path)
		}
		return trusted(info, path)
	})
	if err != nil {
		return "", err
	}
	return root, nil
}

// checkPlaybook returns the real path of the playbook.
func checkPlaybook(root, name string) (string, error) {
	path, err := resolve(root, name)
	if err != nil {
		return "", err
	}
	if extension := filepath.Ext(path); extension != ".yml" && extension != ".yaml" {
		return "", fmt.Errorf("the playbook %q is not a YAML file", name)
	}
	if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() {
		return "", fmt.Errorf("the playbook %q is not a regular file", name)
	}
	return path, nil
}

var controlID = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)

// readControls reads the list of controls. Their state is unknown.
func readControls(root string) ([]Control, error) {
	path, err := resolve(root, controlsFile)
	if err != nil {
		return nil, err
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("cannot read %s", controlsFile)
	}
	defer file.Close()
	content, err := io.ReadAll(io.LimitReader(file, maxControlsBytes+1))
	if err != nil || len(content) > maxControlsBytes {
		return nil, fmt.Errorf("%s cannot be read or is too large", controlsFile)
	}
	var list struct {
		Controls []struct {
			ID       string `yaml:"id"`
			Name     string `yaml:"name"`
			Category string `yaml:"category"`
		} `yaml:"controls"`
	}
	decoder := yaml.NewDecoder(bytes.NewReader(content))
	decoder.KnownFields(true)
	if err := decoder.Decode(&list); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%s is invalid: %w", controlsFile, err)
	}
	if len(list.Controls) == 0 || len(list.Controls) > maxControls {
		return nil, fmt.Errorf("%s must list between 1 and %d controls", controlsFile, maxControls)
	}
	controls := make([]Control, 0, len(list.Controls))
	known := map[string]bool{}
	for _, item := range list.Controls {
		control := Control{ID: item.ID, Name: strings.TrimSpace(item.Name), Category: strings.TrimSpace(item.Category)}
		switch {
		case !controlID.MatchString(control.ID):
			return nil, fmt.Errorf("%s: the ID %q must consist of lower case letters, digits, and hyphens", controlsFile, control.ID)
		case known[control.ID]:
			return nil, fmt.Errorf("%s: the ID %q is not unique", controlsFile, control.ID)
		case control.Name == "" || control.Category == "" || len(control.Name) > 200 || len(control.Category) > 50:
			return nil, fmt.Errorf("%s: %q needs a short name and category", controlsFile, control.ID)
		}
		known[control.ID] = true
		controls = append(controls, control)
	}
	return controls, nil
}
