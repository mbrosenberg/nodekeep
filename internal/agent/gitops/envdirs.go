package gitops

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/mbrosenberg/nodekeep/internal/agent/command"
)

const (
	// maxPathParts bounds the parts of paths that are looked up to compare the
	// settings of a stack with the directories for env_file, because each of them
	// takes system calls.
	maxPathParts = 50_000
	// maxSystemLinks is how many symbolic links Linux follows to open a file.
	maxSystemLinks = 40
)

var (
	// errOutsideEnvDirs replaces errOutside for absolute paths if there are
	// directories for env_file.
	errOutsideEnvDirs = fmt.Errorf("%w, and is not in a directory that --env-file-dir permits", errOutside)
	errOnlyEnvFile    = errors.New("a path that leads into a directory of --env-file-dir or --secrets-dir, or contains one of --env-file-dir, and only env_file may name its files")
	errProcessPath    = errors.New("a path of a process below /proc, which can stand for any file of the host")
	errPathParts      = errors.New("the paths of the stack are too many or too long to compare them with --env-file-dir")
)

// envDir is a directory outside the repository whose files a stack may name in
// env_file, by their absolute path. The administrator of the host chooses it, and
// nothing in the repository can.
type envDir struct {
	// tree is the directory without symbolic links. A file in it is found by the
	// same rules as one in the repository.
	tree
	// configured is the path as the administrator wrote it.
	configured string
	// inner tells that only paths into the directory count as leading to it. For
	// the others, a path that contains the directory does as well.
	inner bool
}

// envDirs are all directories for env_file.
type envDirs []envDir

// openEnvDirs checks the directories for env_file. None of them may overlap with
// the repository: its files take effect only once they are committed, and an
// absolute path must not be a way around that.
func openEnvDirs(repository string, directories []string) (envDirs, error) {
	if len(directories) == 0 {
		return nil, nil
	}
	if real, err := filepath.EvalSymlinks(repository); err == nil {
		repository = real
	}
	dirs := make(envDirs, 0, len(directories))
	for _, directory := range directories {
		if !filepath.IsAbs(directory) {
			return nil, fmt.Errorf("--env-file-dir %q is not an absolute path", directory)
		}
		configured := filepath.Clean(directory)
		real, err := filepath.EvalSymlinks(configured)
		if err != nil {
			return nil, fmt.Errorf("--env-file-dir %q cannot be opened: %w", directory, withoutPath(err))
		}
		info, err := os.Stat(real)
		if err != nil {
			return nil, fmt.Errorf("--env-file-dir %q cannot be opened: %w", directory, withoutPath(err))
		}
		if !info.IsDir() {
			return nil, fmt.Errorf("--env-file-dir %q is not a directory", directory)
		}
		if within(real, repository) || within(repository, real) {
			return nil, fmt.Errorf("--env-file-dir %q overlaps with the configuration repository", directory)
		}
		dirs = append(dirs, envDir{tree: tree{root: real}, configured: configured})
	}
	return dirs, nil
}

// within reports whether path is directory or below it. Both are absolute.
func within(directory, path string) bool {
	relative, err := filepath.Rel(directory, path)
	return err == nil && filepath.IsLocal(relative)
}

// hasParent reports whether a part of path is "..". Behind a symbolic link, that is
// another directory for the system than for a reader of the path.
func hasParent(path string) bool {
	return slices.Contains(strings.Split(path, string(filepath.Separator)), "..")
}

// locate returns the path below the real directory that name stands for.
func (d envDir) locate(name string) (string, bool) {
	if within(d.root, name) {
		return name, true
	}
	relative, err := filepath.Rel(d.configured, name)
	if err != nil || !filepath.IsLocal(relative) {
		return "", false
	}
	// Compose follows the path as it is written. If a link on the way to the
	// directory has changed since the start, that is no longer what was checked.
	if real, err := filepath.EvalSymlinks(d.configured); err != nil || real != d.root {
		return "", false
	}
	return filepath.Join(d.root, relative), true
}

// readEnvFile is like read, and also permits an absolute path in one of the
// directories for env_file. host tells that the file is there, and so in no commit.
func (t tree) readEnvFile(directory, name string) (content []byte, path string, host bool, err error) {
	outside := errOutside
	if len(t.envDirs) > 0 {
		outside = errOutsideEnvDirs
	}
	// Compose cleans relative paths, and opens absolute ones as they are written.
	if filepath.IsAbs(name) && hasParent(name) {
		return nil, "", false, outside
	}
	if !filepath.IsAbs(name) || t.contains(name) {
		content, path, err = t.read(directory, name)
		return content, path, false, err
	}
	for _, dir := range t.envDirs {
		located, ok := dir.locate(name)
		if !ok {
			continue
		}
		content, path, err = dir.read(dir.root, located)
		if errors.Is(err, errOutside) || (err == nil && within(t.root, path)) {
			return nil, "", false, outside
		}
		return content, path, true, err
	}
	return nil, "", false, outside
}

// protect returns an error if a setting of a Compose file other than env_file leads
// to a directory for env_file. A mount, for example, would show the values of all
// stacks to a container, and label_file would turn them into labels that everybody
// with access to the engine can read. Relative paths start at directory, which has
// no symbolic links. It does nothing without directories for env_file.
//
// Compose gets new settings that name files, so this does not list them. Instead,
// every value counts as a path unless its setting is known to be about the inside
// of the container.
func (dirs envDirs) protect(directory string, document *yaml.Node) error {
	if len(dirs) == 0 {
		return nil
	}
	return (&pathGuard{dirs: dirs, directory: directory, parts: maxPathParts}).walk(document, nil)
}

// protectRendered is like protect for what Compose makes of a stack.
func (dirs envDirs) protectRendered(directory string, output []byte) error {
	if len(dirs) == 0 {
		return nil
	}
	var project any
	if err := json.Unmarshal(output, &project); err != nil {
		return errors.New("the output of Compose is not in the form that Nodekeep expects")
	}
	var document yaml.Node
	if err := document.Encode(project); err != nil {
		return errors.New("the output of Compose is not in the form that Nodekeep expects")
	}
	return dirs.protect(directory, &document)
}

// processEntry matches the directories of processes in /proc.
var processEntry = regexp.MustCompile(`^([0-9]+|self|thread-self)$`)

// item stands for the position in a list, in the path of a setting.
const item = "[]"

// containerSettings are settings of a service that name nothing on the host, and
// env_file, whose files are checked when they are read.
var containerSettings = []string{
	"annotations", "command", "entrypoint", "env_file", "environment", "expose", "healthcheck", "image", "labels", "ports", "tmpfs", "working_dir",
}

// serviceSetting returns the part of setting that is relative to a service, or to a
// hook of a service, which has the same settings.
func serviceSetting(setting []string) (relative []string, hook bool) {
	if len(setting) < 3 || setting[0] != "services" {
		return nil, false
	}
	if len(setting) > 4 && slices.Contains([]string{"pre_start", "post_start", "pre_stop"}, setting[2]) && setting[3] == item {
		return setting[4:], true
	}
	return setting[2:], false
}

// namesNoHostPath reports whether nothing below setting is a path of the host.
func namesNoHostPath(setting []string) bool {
	last := setting[len(setting)-1]
	if relative, hook := serviceSetting(setting); len(relative) == 1 {
		// Nodekeep does not read the files that a hook names in env_file.
		return strings.HasPrefix(last, "x-") || (slices.Contains(containerSettings, last) && !(hook && last == "env_file"))
	} else if len(relative) > 1 {
		// Where a volume, config, or secret is in the container, and labels of Swarm.
		return (last == "target" && relative[len(relative)-2] == item) || slices.Equal(relative, []string{"deploy", "labels"})
	}
	if len(setting) == 3 && setting[0] != "services" {
		switch last {
		case "labels":
			return slices.Contains([]string{"configs", "networks", "secrets", "volumes"}, setting[0])
		case "content", "environment":
			return setting[0] == "configs" || setting[0] == "secrets"
		}
	}
	return len(setting) == 1 && strings.HasPrefix(last, "x-")
}

// pathGuard compares the settings of a stack with the directories for env_file.
type pathGuard struct {
	dirs      envDirs
	directory string
	// parts is how many more parts of paths may be looked up.
	parts int
}

// walk checks the values below node, which is the value of setting. Settings share
// their memory with the one above, so nothing may keep them.
func (g *pathGuard) walk(node *yaml.Node, setting []string) error {
	switch node.Kind {
	case yaml.AliasNode:
		return g.walk(node.Alias, setting)
	case yaml.ScalarNode:
		return g.scalar(node.Value, setting)
	case yaml.MappingNode:
		for i := 0; i+1 < len(node.Content); i += 2 {
			key, value := node.Content[i], node.Content[i+1]
			if key.Kind == yaml.AliasNode {
				key = key.Alias
			}
			below := append(setting, key.Value)
			if key.Value == "<<" {
				below = setting
				if value.Kind == yaml.SequenceNode {
					for _, merged := range value.Content {
						if err := g.walk(merged, below); err != nil {
							return err
						}
					}
					continue
				}
			} else if namesNoHostPath(below) {
				continue
			}
			if err := g.walk(value, below); err != nil {
				return err
			}
		}
	case yaml.SequenceNode:
		for _, child := range node.Content {
			if err := g.walk(child, append(setting, item)); err != nil {
				return err
			}
		}
	case yaml.DocumentNode:
		for _, child := range node.Content {
			if err := g.walk(child, setting); err != nil {
				return err
			}
		}
	}
	return nil
}

// scalar checks a single value. Many settings have forms such as name=path,
// type:path, and a=path,b=path, so its parts count as well.
func (g *pathGuard) scalar(value string, setting []string) error {
	if len(setting) == 0 {
		return nil
	}
	if relative, _ := serviceSetting(setting); slices.Equal(relative, []string{"volumes", item}) {
		source, _, mounted := strings.Cut(value, ":")
		if !mounted {
			return nil // a path in the container
		}
		return g.check(source, setting)
	}
	paths := []string{value}
	last := setting[len(setting)-1]
	if last != "device" { // may be an address, such as :/export
		paths = strings.FieldsFunc(value, func(r rune) bool { return strings.ContainsRune("=:,", r) })
		paths = append(paths, value)
	}
	for _, path := range paths {
		if err := g.check(path, setting); err != nil {
			return err
		}
		// Compose leaves most relative paths in the options of a volume to the
		// engine, whose working directory is the root directory.
		if setting[0] == "volumes" && (last == "device" || last == "o") && !filepath.IsAbs(path) {
			if err := g.check("/"+path, setting); err != nil {
				return err
			}
		}
	}
	return nil
}

// check returns an error if path leads into a directory for env_file, or to a
// directory that contains one.
func (g *pathGuard) check(path string, setting []string) error {
	if path == "" {
		return nil
	}
	spellings := []string{path}
	if rest, ok := strings.CutPrefix(path, "~"); ok {
		home, _ := command.PassedVariable("HOME")
		spellings = append(spellings, filepath.Join(home, rest))
	}
	for _, spelling := range spellings {
		clean := filepath.Clean(spelling)
		if !filepath.IsAbs(clean) {
			clean = filepath.Join(g.directory, clean)
		}
		// Some programs clean a path before they use it, and others do not.
		variants := []string{spelling}
		if hasParent(spelling) {
			variants = append(variants, clean)
		}
		names := []string{clean}
		for _, variant := range variants {
			name, err := g.follow(variant)
			if errors.Is(err, errProcessPath) {
				return fmt.Errorf("%s contains %w", settingName(setting), err)
			}
			if err != nil {
				return err
			}
			names = append(names, name)
		}
		if slices.ContainsFunc(names, g.dirs.overlap) {
			// The path may consist of values that are not shown.
			return fmt.Errorf("%s contains %w", settingName(setting), errOnlyEnvFile)
		}
	}
	return nil
}

// overlap reports whether path is in one of the directories, or contains one.
func (dirs envDirs) overlap(path string) bool {
	return slices.ContainsFunc(dirs, func(dir envDir) bool {
		return within(dir.root, path) || within(dir.configured, path) || (!dir.inner && within(path, dir.root))
	})
}

// settingName returns the name of a setting for messages.
func settingName(setting []string) string {
	name := setting[0]
	if relative, _ := serviceSetting(setting); len(relative) > 0 {
		name = setting[2]
	}
	if !validService.MatchString(name) {
		return "a setting"
	}
	return name
}

// follow returns where path leads the system, without symbolic links. What does not
// exist, or what the agent has no access to, is taken as it is written: no push can
// put a link there.
//
// The links below /proc are the exception. They are on every host, /proc/1/root for
// example is the root directory, and the engine can follow them where the agent
// cannot, or gets to another process.
func (g *pathGuard) follow(path string) (string, error) {
	const separator = string(filepath.Separator)
	// Long paths take time even if nothing in them exists.
	g.parts -= len(path) / 16
	current, pending := g.directory, strings.Split(path, separator)
	if filepath.IsAbs(path) {
		current = separator
	}
	for links := 0; len(pending) > 0; {
		part := pending[0]
		pending = pending[1:]
		switch part {
		case "", ".":
			continue
		case "..":
			current = filepath.Dir(current)
			continue
		}
		if g.parts--; g.parts < 0 {
			return "", errPathParts
		}
		if current == "/proc" && len(pending) > 0 && processEntry.MatchString(part) {
			return "", errProcessPath
		}
		next := filepath.Join(current, part)
		info, err := os.Lstat(next)
		if err != nil {
			return filepath.Join(next, filepath.Join(pending...)), nil
		}
		if info.Mode()&fs.ModeSymlink == 0 {
			current = next
			continue
		}
		target, err := os.Readlink(next)
		if links++; err != nil || links > maxSystemLinks {
			return filepath.Join(next, filepath.Join(pending...)), nil
		}
		if filepath.IsAbs(target) {
			current = separator
		}
		pending = append(strings.Split(target, separator), pending...)
		g.parts -= len(pending)
	}
	return current, nil
}
