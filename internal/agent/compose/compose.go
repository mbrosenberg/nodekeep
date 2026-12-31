// Package compose runs stacks of containers with Docker Compose. A stack is a directory
// with a compose.yaml. Its values, which include secrets, are never written to a disk.
package compose

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/command"
	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/registry"
)

const (
	// FileName is the name of the file that describes a stack.
	FileName = "compose.yaml"
	// OverrideName is that of the file with what Nodekeep adds.
	OverrideName = "compose.override.yaml"
	// upTimeout includes the time to download images on a slow connection.
	upTimeout = 30 * time.Minute
)

// ValidName matches the name of a stack.
var ValidName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)

// validVariable matches the name of a variable.
var validVariable = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,99}$`)

// ValidVariable reports whether a value can have a name. Compose takes orders from those
// that start with COMPOSE_, such as which files to read, so they would get past all checks.
func ValidVariable(name string) bool {
	return validVariable.MatchString(name) && !strings.HasPrefix(name, "COMPOSE_")
}

// Stack is a group of containers that belong together.
type Stack struct {
	Name string
	// Files are its files by their path in the directory of the stack.
	Files map[string]string
	// Values replace the variables in compose.yaml.
	Values map[string]string
}

// Compose keeps the stacks below a directory.
type Compose struct {
	// Dir has a directory for each stack.
	Dir string
	// RuntimeDir is in memory, and accessible to root alone.
	RuntimeDir string
	Runner     command.Runner
	// Access returns the names and passwords for registries by their address, or is nil.
	Access func(ctx context.Context) (map[string]registry.Login, error)
}

// Path returns the directory of a stack.
func (c *Compose) Path(name string) string { return filepath.Join(c.Dir, name) }

// Write writes the files of a stack. It leaves others alone, which may be the data of a
// container. Files that a container has open are written in place, because a container
// that mounts a single file would not see a new one.
func (c *Compose) Write(stack Stack) error {
	if !ValidName.MatchString(stack.Name) {
		return fmt.Errorf("%q is not a valid name", stack.Name)
	}
	root := c.Path(stack.Name)
	for name, content := range stack.Files {
		if !filepath.IsLocal(name) {
			return fmt.Errorf("%q is not a path within a stack", name)
		}
		path := filepath.Join(root, name)
		if current, err := os.ReadFile(path); err == nil && string(current) == content {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			return err
		}
	}
	return nil
}

// Up writes a stack, and starts its containers. It creates those again that have
// changed. If the caller names services, the others stay as they are. The error is one of
// [docker.CannotStart] if all containers are there as the stack says, but do not all start.
func (c *Compose) Up(ctx context.Context, stack Stack, log func(string), services ...string) error {
	args := []string{"up", "--detach", "--remove-orphans", "--quiet-pull", "--no-build"}
	if len(services) > 0 {
		args = append(append(args, "--no-deps"), services...)
	}
	err := c.withFiles(ctx, stack, func(env []string) error { return c.stream(ctx, stack, env, log, args...) })
	if err == nil || ctx.Err() != nil || len(services) > 0 {
		return err
	}
	// Compose does not say what has failed. It creates all containers before it starts the first
	// one, so there is nothing left to create if only a start did not work.
	if c.withFiles(ctx, stack, func(env []string) error {
		return c.stream(ctx, stack, env, func(string) {}, "create", "--no-build", "--pull", "never")
	}) != nil {
		return err
	}
	return docker.CannotStart(err)
}

// Pull downloads the images of a stack, while its containers still run.
func (c *Compose) Pull(ctx context.Context, stack Stack, log func(string)) error {
	return c.withFiles(ctx, stack, func(env []string) error {
		return c.stream(ctx, stack, env, log, "pull", "--quiet", "--ignore-buildable", "--policy", "missing")
	})
}

// Down removes the containers and networks of a stack, and its volumes if the caller
// wants that.
func (c *Compose) Down(ctx context.Context, name string, volumes bool, log func(string)) error {
	args := []string{"down", "--remove-orphans"}
	if volumes {
		args = append(args, "--volumes")
	}
	// Without a file, Compose finds the containers by their labels.
	return c.Runner.Stream(ctx, command.Command{Args: append([]string{"docker", "compose", "--project-name", name}, args...), Dir: "/", Timeout: upTimeout}, log)
}

// Delete removes the files of a stack.
func (c *Compose) Delete(name string) error {
	if !ValidName.MatchString(name) {
		return fmt.Errorf("%q is not a valid name", name)
	}
	return os.RemoveAll(c.Path(name))
}

func (c *Compose) withFiles(ctx context.Context, stack Stack, do func(env []string) error) error {
	if err := c.Write(stack); err != nil {
		return err
	}
	cleanup, err := c.provideValues(c.Path(stack.Name), stack)
	if err != nil {
		return err
	}
	env, remove, err := c.ProvideLogins(ctx, stack.Name)
	if err != nil {
		return errors.Join(err, cleanup())
	}
	return errors.Join(do(env), remove(), cleanup())
}

// ProvideLogins gives a program the accounts for registries like Docker expects them: env
// tells it where they are, until cleanup is called. Each call has a directory of its own,
// because several programs can run at once.
func (c *Compose) ProvideLogins(ctx context.Context, name string) (env []string, cleanup func() error, err error) {
	none := func() error { return nil }
	if c.Access == nil {
		return nil, none, nil
	}
	logins, err := c.Access(ctx)
	if err != nil || len(logins) == 0 {
		return nil, none, err
	}
	auths := map[string]any{}
	for registry, login := range logins {
		auths[registry] = map[string]string{"auth": base64.StdEncoding.EncodeToString([]byte(login.Username + ":" + login.Password))}
	}
	data, err := json.Marshal(map[string]any{"auths": auths})
	if err != nil {
		return nil, none, err
	}
	if err := os.MkdirAll(c.RuntimeDir, 0o700); err != nil {
		return nil, none, err
	}
	dir, err := os.MkdirTemp(c.RuntimeDir, name+".docker-")
	if err != nil {
		return nil, none, err
	}
	if err := os.WriteFile(filepath.Join(dir, "config.json"), data, 0o600); err != nil {
		return nil, none, errors.Join(err, os.RemoveAll(dir))
	}
	return []string{"DOCKER_CONFIG=" + dir}, func() error { return os.RemoveAll(dir) }, nil
}

func (c *Compose) command(dir string, stack Stack, args ...string) command.Command {
	return command.Command{
		Args:    append([]string{"docker", "compose", "--project-name", stack.Name, "--project-directory", dir, "--progress", "plain", "--ansi", "never"}, args...),
		Dir:     dir,
		Timeout: upTimeout,
		Secrets: slices.Collect(maps.Values(stack.Values)),
	}
}

func (c *Compose) stream(ctx context.Context, stack Stack, env []string, log func(string), args ...string) error {
	run := c.command(c.Path(stack.Name), stack, args...)
	run.Env = env
	return c.Runner.Stream(ctx, run, log)
}

// Resolve returns a stack as Compose understands it, with all values filled in, in
// JSON. It fails if the stack is not valid. The result contains secrets.
func (c *Compose) Resolve(ctx context.Context, stack Stack) ([]byte, error) {
	// A directory of its own, because the stack may not exist yet, or differ.
	if err := os.MkdirAll(c.RuntimeDir, 0o700); err != nil {
		return nil, err
	}
	root, err := os.MkdirTemp(c.RuntimeDir, "resolve-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(root)
	temporary := &Compose{Dir: root, RuntimeDir: root, Runner: c.Runner}
	if err := temporary.Write(stack); err != nil {
		return nil, err
	}
	dir := temporary.Path(stack.Name)
	if _, err := temporary.provideValues(dir, stack); err != nil {
		return nil, err
	}
	run := temporary.command(dir, stack, "config", "--format", "json", "--no-path-resolution")
	run.Timeout = time.Minute
	data, err := c.Runner.Output(ctx, run)
	if err != nil {
		return nil, fault.New(strings.ReplaceAll(err.Error(), dir+"/", ""))
	}
	if !json.Valid(data) {
		return nil, fault.New("Docker Compose did not answer properly")
	}
	return bytes.ReplaceAll(data, []byte(dir), []byte(c.Path(stack.Name))), nil
}

// provideValues lets Compose read the values of a stack from .env, which is a link to a
// file in memory.
func (c *Compose) provideValues(dir string, stack Stack) (cleanup func() error, err error) {
	if err := os.MkdirAll(c.RuntimeDir, 0o700); err != nil {
		return nil, err
	}
	file, link := filepath.Join(c.RuntimeDir, stack.Name+".env"), filepath.Join(dir, ".env")
	if err := os.WriteFile(file, []byte(dotenv(stack.Values)), 0o600); err != nil {
		return nil, err
	}
	if err := errors.Join(remove(link), os.Symlink(file, link)); err != nil {
		return nil, errors.Join(err, os.Remove(file))
	}
	return func() error { return errors.Join(remove(link), remove(file)) }, nil
}

func remove(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

var escapes = strings.NewReplacer(`\`, `\\`, `"`, `\"`, `$`, `\$`, "\n", `\n`, "\r", `\r`)

// dotenv writes values in the format that Compose reads. It leaves out those without a
// valid name, which an app may have written to OpenBao itself.
func dotenv(values map[string]string) string {
	var text strings.Builder
	for _, name := range slices.Sorted(maps.Keys(values)) {
		if ValidVariable(name) {
			fmt.Fprintf(&text, "%s=\"%s\"\n", name, escapes.Replace(values[name]))
		}
	}
	return text.String()
}
