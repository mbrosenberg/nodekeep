package gitops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/mbrosenberg/nodekeep/internal/agent/privatefile"
	"github.com/mbrosenberg/nodekeep/internal/runs"
	"github.com/mbrosenberg/nodekeep/internal/secrets"
	"github.com/mbrosenberg/nodekeep/internal/stackclass"
	"github.com/mbrosenberg/nodekeep/internal/yamlfile"
)

// A stack can have a secrets.yaml next to its Compose file. It tells which
// secrets of the store the stack needs, and under which names its containers
// see them. It never contains a value:
//
//	version: 1
//	secrets:
//	  - env: POSTGRES_PASSWORD        # name of the environment variable
//	    path: secret/apps/notes/db    # secret in the store
//	    key: POSTGRES_PASSWORD        # key of the secret; by default, the name
//
// A stack reads the secrets below its own name only: secret/apps/<stack>/ for an
// application, and secret/platform/<stack>/ for a part of the platform.
//
// When the agent applies the stack, it reads the values from the store and
// writes them to <directory>/<stack>/secrets.env, which the services name in
// env_file. The directory is in memory, and only root can read it. The values
// take no other way: they are in no commit, in no message of the agent, and in
// nothing that the agent sends to the server.
const (
	// secretsFile declares the secrets of a stack.
	secretsFile = "secrets.yaml"
	// renderedFile holds their values, and renderStateFile what was written.
	renderedFile    = "secrets.env"
	renderStateFile = "state.json"
	// secretsVersion is the supported version of secrets.yaml.
	secretsVersion = 1
	// maxRenderEntries bounds the variables of a stack. A secret has at most
	// secrets.MaxKeys keys, and a stack rarely needs more than a few secrets.
	maxRenderEntries = 4 * secrets.MaxKeys
	// maxRenderStateBytes bounds the file that describes what was written.
	maxRenderStateBytes = 64 << 10
)

// validEnvName matches the names that every program accepts for an environment
// variable.
var validEnvName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)

// SecretReader reads the values of a secret from the store. Only the agent uses
// it, and only to write the values for Compose.
type SecretReader interface {
	Read(ctx context.Context, path secrets.Path) (values map[string]string, version uint32, err error)
}

// renderEntry is one variable that a stack gets from the store.
type renderEntry struct {
	env  string
	path secrets.Path
	key  string
}

// renderSpec is the content of a secrets.yaml, sorted by variable.
type renderSpec struct{ entries []renderEntry }

// names returns the names of the variables, sorted.
func (s *renderSpec) names() []string {
	names := make([]string, len(s.entries))
	for i, entry := range s.entries {
		names[i] = entry.env
	}
	return names
}

// paths returns the secrets that the variables come from, sorted.
func (s *renderSpec) paths() []secrets.Path {
	var paths []secrets.Path
	for _, entry := range s.entries {
		paths = append(paths, entry.path)
	}
	slices.SortFunc(paths, func(a, b secrets.Path) int { return strings.Compare(a.String(), b.String()) })
	return slices.Compact(paths)
}

// secretScope returns the part of the store that a stack of the class reads.
func secretScope(class stackclass.Class) string {
	if class.Scope == stackclass.Platform {
		return secrets.ScopePlatform
	}
	return secrets.ScopeApps
}

// parseRenderSpec reads a secrets.yaml of the stack. The messages name entries
// by their position and never quote the file: a value may have ended up in it.
func parseRenderSpec(content []byte, stack string, class stackclass.Class) (*renderSpec, error) {
	var file struct {
		Version int `yaml:"version"`
		Secrets []struct {
			Env  string `yaml:"env"`
			Path string `yaml:"path"`
			Key  string `yaml:"key"`
		} `yaml:"secrets"`
	}
	decoder := yaml.NewDecoder(strings.NewReader(string(content)))
	decoder.KnownFields(true)
	if err := decoder.Decode(&file); err != nil {
		// A key such as "value" is the most likely reason.
		return nil, fmt.Errorf("%w; the file names secrets and their keys, and never contains a value", yamlfile.Error(err))
	}
	if severalDocuments(content) {
		return nil, errors.New("contains several YAML documents")
	}
	if file.Version != secretsVersion {
		return nil, fmt.Errorf("version must be %d", secretsVersion)
	}
	if len(file.Secrets) == 0 {
		return nil, errors.New("declares no secrets")
	}
	if len(file.Secrets) > maxRenderEntries {
		return nil, fmt.Errorf("more than %d entries are not supported", maxRenderEntries)
	}
	own := secrets.Path{Scope: secretScope(class), Target: stack}
	spec := &renderSpec{}
	seen := map[string]bool{}
	for i, item := range file.Secrets {
		entry := fmt.Sprintf("entry %d", i+1)
		if !validEnvName.MatchString(item.Env) {
			return nil, fmt.Errorf("%s: env must be the name of an environment variable, with up to 128 letters, digits, and underscores", entry)
		}
		if seen[item.Env] {
			return nil, fmt.Errorf("%s: the variable %s is declared twice", entry, item.Env)
		}
		seen[item.Env] = true
		path, err := secrets.ParsePath(item.Path)
		if err != nil {
			return nil, fmt.Errorf("%s: path must have the form %s/%s/%s/<topic>, and is not a value", entry, secrets.Mount, own.Scope, own.Target)
		}
		// The isolation between stacks: whoever can change one stack cannot make
		// the agent hand it the secrets of another.
		if path.Scope != own.Scope || path.Target != own.Target {
			return nil, fmt.Errorf("%s: the stack %s reads secrets below %s/%s/%s/ only", entry, stack, secrets.Mount, own.Scope, own.Target)
		}
		key := item.Key
		if key == "" {
			key = item.Env
		}
		if !secrets.ValidKey(key) {
			return nil, fmt.Errorf("%s: key must be the name of a key in the secret, with up to 128 uppercase letters, digits, and underscores, and is not a value", entry)
		}
		spec.entries = append(spec.entries, renderEntry{env: item.Env, path: path, key: key})
	}
	slices.SortFunc(spec.entries, func(a, b renderEntry) int { return strings.Compare(a.env, b.env) })
	return spec, nil
}

// loadRenderSpec reads the secrets.yaml of a stack, if it has one.
func (t tree) loadRenderSpec(stack *definition) error {
	content, path, err := t.read(stack.directory, secretsFile)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	stack.declares = true
	if err != nil {
		return fmt.Errorf("%s %w", secretsFile, err)
	}
	stack.track(t, path)
	if t.render.configured == "" {
		return fmt.Errorf("%s cannot be used, because the agent has no directory for rendered secrets (--secrets-dir)", secretsFile)
	}
	if stack.render, err = parseRenderSpec(content, stack.name, stack.class); err != nil {
		return fmt.Errorf("%s: %w", secretsFile, err)
	}
	return nil
}

// renderDir is the directory to which the agent writes the secrets of stacks,
// each into a directory of its own. The administrator of the host chooses it,
// and it should be in memory, as /run is.
type renderDir struct {
	// configured is the path as the administrator wrote it, which is how the
	// Compose files name it. Empty if the agent renders no secrets.
	configured string
	// root is the directory without symbolic links.
	root string
}

// PrepareSecretsDir creates the directory for rendered secrets, unless it
// exists, and makes sure that only root, or the user of this process, has access.
func PrepareSecretsDir(directory string) error {
	if !filepath.IsAbs(directory) {
		return fmt.Errorf("--secrets-dir %q is not an absolute path", directory)
	}
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return fmt.Errorf("--secrets-dir %q cannot be created: %w", directory, withoutPath(err))
	}
	return privateDirectory(directory)
}

// SecretsDirOnDisk reports whether the directory for rendered secrets is known
// to be in a file system that outlasts a reboot. The values that the agent writes
// there would then stay on a disk, and reach its backups. A system that does not
// tell counts as in memory: this is for a warning, and decides nothing.
func SecretsDirOnDisk(directory string) bool {
	memory, known := inMemory(directory)
	return known && !memory
}

// privateDirectory returns an error unless path is a directory, and not a link
// to one, that nobody but its owner can use.
func privateDirectory(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("%s cannot be opened: %w", path, withoutPath(err))
	}
	if !info.IsDir() || !privatefile.Owned(info) || info.Mode().Perm()&0o077 != 0 {
		return fmt.Errorf("%s must be a directory that belongs to root and that nobody else can access (mode 0700)", path)
	}
	return nil
}

// openRenderDir checks the directory for rendered secrets. It must not overlap
// with the repository, whose files anybody with access to the remote can read.
func openRenderDir(repository, directory string) (renderDir, error) {
	if directory == "" {
		return renderDir{}, nil
	}
	if !filepath.IsAbs(directory) {
		return renderDir{}, fmt.Errorf("--secrets-dir %q is not an absolute path", directory)
	}
	configured := filepath.Clean(directory)
	root, err := filepath.EvalSymlinks(configured)
	if err != nil {
		return renderDir{}, fmt.Errorf("--secrets-dir %q cannot be opened: %w", directory, withoutPath(err))
	}
	if err := privateDirectory(root); err != nil {
		return renderDir{}, fmt.Errorf("--secrets-dir: %w", err)
	}
	if real, err := filepath.EvalSymlinks(repository); err == nil {
		repository = real
	}
	if within(root, repository) || within(repository, root) {
		return renderDir{}, fmt.Errorf("--secrets-dir %q overlaps with the configuration repository", directory)
	}
	return renderDir{configured: configured, root: root}, nil
}

// file returns the path of the rendered file of a stack, as its Compose file
// names it.
func (d renderDir) file(stack string) string {
	return filepath.Join(d.configured, stack, renderedFile)
}

// contains reports whether a path in env_file leads into the directory.
func (d renderDir) contains(name string) bool {
	if d.configured == "" || !filepath.IsAbs(name) {
		return false
	}
	// Compose opens an absolute path as it is written, so ".." counts as well.
	return within(d.configured, filepath.Clean(name)) || within(d.root, filepath.Clean(name))
}

// guarded returns the directories that only env_file may lead to: dirs, and
// this one in the form that keeps every other setting away from it. A mount of
// the directory would show the secrets of all stacks to one container.
func (d renderDir) guarded(dirs envDirs) envDirs {
	if d.configured == "" {
		return dirs
	}
	return append(slices.Clone(dirs), envDir{tree: tree{root: d.root}, configured: d.configured, inner: true})
}

// renderState describes the secrets that the last apply of a stack has written.
// It contains no value.
type renderState struct {
	RenderedAt time.Time      `json:"rendered_at"`
	Revision   string         `json:"revision"`
	Keys       []string       `json:"keys"`
	Sources    []renderSource `json:"sources"`
}

type renderSource struct {
	Scope   string `json:"scope"`
	Target  string `json:"target"`
	Topic   string `json:"topic"`
	Version uint32 `json:"version"`
}

// stackRenderDir returns the directory of a stack below the one for rendered
// secrets, and creates it if necessary.
func (e *Engine) stackRenderDir(stack string) (string, error) {
	// Compose follows the path as it is written. If a link on the way to the
	// directory has changed since the start, it would read another file.
	if real, err := filepath.EvalSymlinks(e.render.configured); err != nil || real != e.render.root {
		return "", errors.New("the directory for rendered secrets has changed since the agent started")
	}
	directory := filepath.Join(e.render.root, stack)
	if err := os.Mkdir(directory, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return "", fmt.Errorf("the directory for the rendered secrets cannot be created: %w", withoutPath(err))
	}
	if err := privateDirectory(directory); err != nil {
		return "", errors.New("the directory for the rendered secrets of the stack is not a private directory")
	}
	return directory, nil
}

// envLine returns the line of an env file that gives name the value. Compose
// takes a value in single quotes as it is, without variables and escapes. The
// few values that this form cannot hold are refused: guessing how each version
// of Compose reads another form would hand a container a wrong password.
func envLine(name, value string) (string, error) {
	if value == "" || strings.ContainsAny(value, "'\n\r\x00") || strings.HasSuffix(value, `\`) {
		return "", errors.New("is empty, contains a single quote or a line break, or ends with a backslash, which a rendered file cannot hold")
	}
	return name + "='" + value + "'\n", nil
}

// renderSecrets reads the values that the secrets.yaml of a stack names, and
// writes them where its Compose file expects them. It returns the version of each
// secret. The values are added to those that are kept out of the log, and appear
// in no error.
func (e *Engine) renderSecrets(ctx context.Context, stack *definition) ([]renderSource, error) {
	if e.config.Secrets == nil {
		return nil, fmt.Errorf("%s cannot be used, because the agent has no access to the secret store", secretsFile)
	}
	values := map[secrets.Path]map[string]string{}
	var sources []renderSource
	for _, path := range stack.render.paths() {
		content, version, err := e.config.Secrets.Read(ctx, path)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, fmt.Errorf("the secret %s cannot be read: %w", path, err)
		}
		values[path] = content
		sources = append(sources, renderSource{Scope: path.Scope, Target: path.Target, Topic: path.Topic, Version: version})
	}

	var file strings.Builder
	rendered := make(map[string]string, len(stack.render.entries))
	for _, entry := range stack.render.entries {
		value, ok := values[entry.path][entry.key]
		if !ok {
			return nil, fmt.Errorf("the secret %s has no key %s", entry.path, entry.key)
		}
		line, err := envLine(entry.env, value)
		if err != nil {
			return nil, fmt.Errorf("the value of %s in the secret %s %w", entry.key, entry.path, err)
		}
		file.WriteString(line)
		rendered[entry.env] = value
	}
	if err := stack.keepSecret(rendered, newLimits()); err != nil {
		return nil, err
	}

	directory, err := e.stackRenderDir(stack.name)
	if err != nil {
		return nil, err
	}
	if err := writeFile(filepath.Join(directory, renderedFile), []byte(file.String()), 0o600); err != nil {
		return nil, fmt.Errorf("the rendered secrets cannot be written: %w", err)
	}
	return sources, nil
}

// recordRender notes which secrets the containers of a stack run with now.
func (e *Engine) recordRender(stack *definition, revision string, sources []renderSource) error {
	state, err := json.Marshal(renderState{RenderedAt: time.Now().UTC(), Revision: revision, Keys: stack.render.names(), Sources: sources})
	if err != nil {
		return err
	}
	directory, err := e.stackRenderDir(stack.name)
	if err != nil {
		return err
	}
	return writeFile(filepath.Join(directory, renderStateFile), state, 0o600)
}

// renderedState returns what the last apply of a stack has written, or false if
// there is no such note: the host has started since, or the stack was never
// applied.
func (e *Engine) renderedState(stack string) (renderState, bool) {
	file, err := os.Open(filepath.Join(e.render.root, stack, renderStateFile))
	if err != nil {
		return renderState{}, false
	}
	defer file.Close()
	content, err := io.ReadAll(io.LimitReader(file, maxRenderStateBytes+1))
	if err != nil || len(content) > maxRenderStateBytes {
		return renderState{}, false
	}
	var state renderState
	if json.Unmarshal(content, &state) != nil || state.RenderedAt.IsZero() {
		return renderState{}, false
	}
	return state, true
}

// RenderMode tells how the secrets of a stack reach its containers.
type RenderMode int

// Ways in which secrets reach containers.
const (
	// RenderNone means that the stack names no file with secrets.
	RenderNone RenderMode = iota
	// RenderEnvFile means that it names a file in a directory for env_file, which
	// somebody maintains by hand.
	RenderEnvFile
	// RenderTmpfs means that it has a secrets.yaml, so that the agent writes the
	// file on each apply.
	RenderTmpfs
)

// RenderSource is a secret that a stack reads, with the version that its
// containers run with. The version is zero if it is not known.
type RenderSource struct {
	Path    secrets.Path
	Version uint32
}

// Render describes how one stack gets its secrets. It contains no value.
type Render struct {
	Stack string
	Mode  RenderMode
	// Keys are the names of the variables that secrets.yaml declares, sorted.
	Keys []string
	// Sources are the secrets that secrets.yaml names, sorted by path.
	Sources []RenderSource
	// RenderedAt is zero if no apply has written the secrets since the host
	// started.
	RenderedAt time.Time
	// Message explains a secrets.yaml that cannot be used.
	Message string
}

// Renders describes how each stack gets its secrets, sorted by stack.
func (e *Engine) Renders(ctx context.Context) ([]Render, error) {
	definitions, _, err := e.definitions(ctx)
	if err != nil {
		return nil, err
	}
	renders := make([]Render, 0, len(definitions))
	for _, name := range slices.Sorted(maps.Keys(definitions)) {
		stack := definitions[name]
		render := Render{Stack: name}
		switch {
		case stack.render != nil:
			render.Mode, render.Keys = RenderTmpfs, stack.render.names()
			state, known := e.renderedState(name)
			versions := map[secrets.Path]uint32{}
			if known {
				render.RenderedAt = state.RenderedAt
				for _, source := range state.Sources {
					versions[secrets.Path{Scope: source.Scope, Target: source.Target, Topic: source.Topic}] = source.Version
				}
			}
			for _, path := range stack.render.paths() {
				render.Sources = append(render.Sources, RenderSource{Path: path, Version: versions[path]})
			}
		case stack.declares:
			render.Mode = RenderTmpfs
		case stack.hostEnv:
			render.Mode = RenderEnvFile
		}
		if stack.declares && stack.invalid != nil {
			render.Message = runs.Sentence(runs.CleanText(stack.invalid.Error()))
		}
		renders = append(renders, render)
	}
	return renders, nil
}
