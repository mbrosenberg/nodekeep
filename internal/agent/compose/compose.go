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

	"go.yaml.in/yaml/v3"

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
	// Values replace the variables in compose.yaml. Every service can read all of them.
	Values map[string]string
	// Environment has values that not every service may have. They replace variables too, and come
	// before Values, but Compose gets them as variables of its own process, and not in .env.
	Environment map[string]string
}

// environment returns the variables for a process of Compose.
func (s Stack) environment() []string {
	var env []string
	for _, name := range slices.Sorted(maps.Keys(s.Environment)) {
		env = append(env, name+"="+s.Environment[name])
	}
	return env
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

// Check looks at what Compose has made of a stack, in JSON, before anything of it starts. If it
// returns an error, nothing does.
type Check func(resolved []byte) error

// Up writes a stack, and starts its containers. It creates those again that have
// changed. If the caller names services, the others stay as they are. check may be nil. The error
// is one of [docker.CannotStart] if all containers are there as the stack says, but do not all start.
func (c *Compose) Up(ctx context.Context, stack Stack, check Check, log func(string), services ...string) error {
	args := []string{"up", "--detach", "--remove-orphans", "--quiet-pull", "--no-build"}
	if len(services) > 0 {
		args = append(append(args, "--no-deps"), services...)
	}
	err := c.run(ctx, stack, check, log, args...)
	if err == nil || ctx.Err() != nil || len(services) > 0 {
		return err
	}
	// Compose does not say what has failed. It creates all containers before it starts the first
	// one, so there is nothing left to create if only a start did not work.
	if c.Create(ctx, stack, check, func(string) {}) != nil {
		return err
	}
	return docker.CannotStart(err)
}

// Create writes a stack, and creates its containers without a start. Their images have to be here.
func (c *Compose) Create(ctx context.Context, stack Stack, check Check, log func(string)) error {
	return c.run(ctx, stack, check, log, "create", "--no-build", "--pull", "never")
}

// Pull downloads the images of a stack, while its containers still run. check may be nil.
func (c *Compose) Pull(ctx context.Context, stack Stack, check Check, log func(string)) error {
	return c.run(ctx, stack, check, log, "pull", "--quiet", "--ignore-buildable", "--policy", "missing")
}

// run calls Compose for a stack. After a check, Compose does not get the files of the stack, but
// only what the check has seen: a second look at them could give something else. All that comes on
// top are the names of the services that do not start. Each value of the environment is in the result
// where it belongs, so Compose does not get them a second time.
func (c *Compose) run(ctx context.Context, stack Stack, check Check, log func(string), args ...string) error {
	return c.withFiles(ctx, stack, func(env []string) error {
		if check == nil {
			return started(stack, args, func() error { return c.stream(ctx, stack, slices.Concat(env, stack.environment()), log, args...) })
		}
		data, err := c.config(ctx, c.Path(stack.Name), stack, env)
		if err != nil {
			return err
		}
		project, err := readable(data)
		if err != nil {
			return err
		}
		if data, err = encode(project); err != nil {
			return err
		}
		if err := check(data); err != nil {
			return err
		}
		if err := nameInactive(project, stack); err != nil {
			return err
		}
		if data, err = encode(project); err != nil {
			return err
		}
		// An app may have the name "backup", and backup.json belongs to the backups.
		file := filepath.Join(c.RuntimeDir, stack.Name+".compose.json")
		if err := os.WriteFile(file, data, 0o600); err != nil {
			return errors.Join(err, remove(file))
		}
		return errors.Join(started(stack, args, func() error { return c.stream(ctx, stack, env, log, append([]string{"--file", file}, args...)...) }), remove(file))
	})
}

// StartError is the error of Compose when it was starting the containers of a stack. It does not
// say which of them have failed.
type StartError struct {
	Stack string
	// Since is when Compose began.
	Since time.Time
	error
}

func (e StartError) Unwrap() error { return e.error }

// started calls Compose, and marks its error if it was to start a stack.
func started(stack Stack, args []string, call func() error) error {
	begin := time.Now()
	err := call()
	if err == nil || args[0] != "up" {
		return err
	}
	return StartError{stack.Name, begin, err}
}

// Down removes the containers and networks of a stack, and its volumes if the caller
// wants that.
func (c *Compose) Down(ctx context.Context, name string, volumes bool, log func(string)) error {
	args := []string{"down", "--remove-orphans"}
	if volumes {
		args = append(args, "--volumes")
	}
	// Without a file, Compose finds the containers by their labels.
	return c.Runner.Stream(ctx, command.Command{Args: append([]string{"docker", "compose", "--project-name", name}, args...), Dir: "/", NoProxy: true, Timeout: upTimeout}, log)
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

// command returns a call of Compose. A file could pass the proxy of the agent on to a container, and
// it is Docker itself that downloads the images.
func (c *Compose) command(dir string, stack Stack, args ...string) command.Command {
	return command.Command{
		Args:    append([]string{"docker", "compose", "--project-name", stack.Name, "--project-directory", dir, "--progress", "plain", "--ansi", "never"}, args...),
		Dir:     dir,
		NoProxy: true,
		Timeout: upTimeout,
		Secrets: slices.AppendSeq(slices.Collect(maps.Values(stack.Values)), maps.Values(stack.Environment)),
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
	// Relative paths would lead to a place next to the temporary directory.
	data, err := c.config(ctx, dir, stack, nil, "--no-path-resolution")
	return bytes.ReplaceAll(data, []byte(dir), []byte(c.Path(stack.Name))), err
}

// config returns what Compose makes of the files of a stack in a directory, in JSON.
func (c *Compose) config(ctx context.Context, dir string, stack Stack, env []string, options ...string) ([]byte, error) {
	var args []string
	for _, name := range []string{FileName, OverrideName} {
		if _, ok := stack.Files[name]; ok {
			args = append(args, "--file", filepath.Join(dir, name))
		}
	}
	run := c.command(dir, stack, append(append(args, "config", "--format", "json"), options...)...)
	run.Env, run.Timeout = slices.Concat(env, stack.environment()), time.Minute
	data, err := c.Runner.Output(ctx, run)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, fault.New(strings.ReplaceAll(err.Error(), dir+"/", ""))
	}
	if !json.Valid(data) {
		return nil, fault.New("Docker Compose did not answer properly")
	}
	return data, nil
}

// readable changes an answer of Compose so that it means the same if Compose reads it as a file.
func readable(data []byte) (map[string]any, error) {
	var file any
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if err := decoder.Decode(&file); err != nil {
		return nil, fault.New("Docker Compose did not answer properly")
	}
	project, ok := restoreKeys(file).(map[string]any)
	if !ok {
		return nil, fault.New("Docker Compose did not answer properly")
	}
	services, _ := project["services"].(map[string]any)
	for _, service := range services {
		options, _ := service.(map[string]any)
		deploy, _ := options["deploy"].(map[string]any)
		// Compose would warn of it, although the user has not written it.
		if placement, ok := deploy["placement"].(map[string]any); ok && len(placement) == 0 {
			delete(deploy, "placement")
		}
		// Compose writes "Path" for a device here, but reads "path" only.
		limits, _ := options["blkio_config"].(map[string]any)
		for _, limit := range limits {
			devices, _ := limit.([]any)
			for _, device := range devices {
				fields, _ := device.(map[string]any)
				for _, name := range slices.Collect(maps.Keys(fields)) {
					value := fields[name]
					delete(fields, name)
					fields[strings.ToLower(name)] = value
				}
			}
		}
	}
	return project, nil
}

// nameInactive adds the services to a project that Compose has left out, because they belong to a
// profile and none is active. Compose must know their names: another service may name one that it
// can do without, and their containers would be removed as leftovers. There is no image, so Compose
// refuses to start such a service even if somebody asks for it.
func nameInactive(project map[string]any, stack Stack) error {
	var file struct{ Services map[string]yaml.Node }
	if err := yaml.Unmarshal([]byte(stack.Files[FileName]), &file); err != nil {
		return err
	}
	services, ok := project["services"].(map[string]any)
	if !ok {
		services = map[string]any{}
		project["services"] = services
	}
	for name := range file.Services {
		if _, ok := services[name]; !ok {
			services[name] = map[string]any{"profiles": []string{"inactive"}}
		}
	}
	return nil
}

// special are the characters that JSON has as they are, but that YAML changes or refuses.
var special = regexp.MustCompile(`[\x{7f}-\x{9f}\x{feff}\x{fffe}\x{ffff}]`)

// encode returns a project as a file for Compose.
func encode(project map[string]any) ([]byte, error) {
	data, err := json.Marshal(project)
	return special.ReplaceAllFunc(data, func(character []byte) []byte {
		return fmt.Appendf(nil, `\u%04x`, []rune(string(character))[0])
	}), err
}

// restoreKeys returns a value whose keys have their own dollar signs again. Compose has escaped
// them, but looks for variables only in what belongs to a key.
func restoreKeys(value any) any {
	switch value := value.(type) {
	case []any:
		for i, item := range value {
			value[i] = restoreKeys(item)
		}
	case map[string]any:
		restored := make(map[string]any, len(value))
		for key, item := range value {
			restored[strings.ReplaceAll(key, "$$", "$")] = restoreKeys(item)
		}
		return restored
	}
	return value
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
