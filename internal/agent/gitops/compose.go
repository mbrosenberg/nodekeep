package gitops

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"math"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"unicode"
	"unicode/utf8"

	"go.yaml.in/yaml/v3"

	"github.com/mbrosenberg/nodekeep/internal/agent/command"
	"github.com/mbrosenberg/nodekeep/internal/secrets"
	"github.com/mbrosenberg/nodekeep/internal/stackclass"
	"github.com/mbrosenberg/nodekeep/internal/yamlfile"
)

const (
	// configFile is the optional settings file at the root of the repository.
	configFile = "nodekeep.yaml"
	// stacksDirectory contains one directory for each stack.
	stacksDirectory = "stacks"
	// composeFile is the definition of a stack.
	composeFile = "compose.yaml"

	// configVersion is the supported version of the repository layout.
	configVersion = 1
	// maxFileBytes bounds each file that is read from the repository, and
	// maxComposeBytes a Compose file, of which every byte becomes a larger
	// structure in memory.
	maxFileBytes    = 1 << 20
	maxComposeBytes = 256 << 10
	// maxStacks bounds the number of stacks.
	maxStacks = 200
	// maxServices bounds the services of a stack, and maxEnvFiles the files that
	// they name in env_file together.
	maxServices = 100
	maxEnvFiles = 32
	// maxNodes bounds the values of a Compose file, where a value counts once for
	// each alias that refers to it. Few bytes can otherwise stand for a document
	// that takes minutes to read.
	maxNodes = 100_000
	// maxPortRange bounds the number of ports in a range, and maxPorts those of a
	// stack.
	maxPortRange = 1024
	maxPorts     = 4096
	// maxLinks bounds the symbolic links on the way to a file.
	maxLinks = 32
	// minSecretBytes is the length from which values are kept out of logs.
	// Shorter ones, such as "true", would make them unreadable.
	minSecretBytes = 6
)

var (
	validName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)
	// validService matches the names that Compose accepts for a service, up to a
	// length that fits a list.
	validService = regexp.MustCompile(`^[a-zA-Z0-9._-]{1,128}$`)
	// validImage matches what a reference to an image consists of. A value from
	// an .env file that is not meant for it rarely passes, and nothing passes that
	// would garble a list.
	validImage = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/:@-]{0,511}$`)
)

// ValidName reports whether name is a permitted stack name.
func ValidName(name string) bool { return validName.MatchString(name) }

// service is the desired state of a Compose service, as far as it is compared.
type service struct {
	image       string
	ports       []string // canonical and sorted
	memoryLimit int64    // bytes, or zero
	nanoCPUs    int64    // billionths of a CPU, or zero
	envKeys     []string // sorted
}

// definition is the desired state of a stack.
type definition struct {
	name string
	// path is the Compose file within the repository, for display.
	path string
	// directory and file are absolute paths without symbolic links.
	directory, file string
	services        map[string]service
	// optional are services that run only with a profile that is not active.
	optional []string
	// invalid tells what is wrong with the definition. The path is still known.
	invalid error
	// secrets are values that must not appear in logs. They stay unexported and
	// out of every message.
	secrets map[string]struct{}
	// files are the files that define the stack, relative to the repository and
	// without symbolic links. Those in a directory for env_file are not among them.
	files []string
	// mentioned are the secrets whose paths the files in a directory for env_file
	// contain.
	mentioned map[secrets.Path]struct{}
	// class tells what the stack is for.
	class stackclass.Class
	// render is what secrets.yaml declares, or nil if the stack has none.
	// declares tells that there is such a file, valid or not.
	render   *renderSpec
	declares bool
	// rendered tells that a service names the file with the rendered secrets in
	// env_file, and hostEnv that one names a file in a directory for env_file.
	rendered, hostEnv bool
}

// tree gives access to the files of the repository.
type tree struct {
	root string
	// envDirs are the other directories whose files env_file may name.
	envDirs envDirs
	// render is the directory to which the agent writes the secrets of stacks.
	render renderDir
	// classes tells what the stacks are for, as far as nodekeep.yaml says so.
	classes stackclass.Classes
}

// openTree returns the tree at directory.
func openTree(directory string) (tree, error) {
	root, err := filepath.EvalSymlinks(directory)
	if err != nil {
		return tree{}, fmt.Errorf("the configuration repository cannot be opened: %w", withoutPath(err))
	}
	return tree{root: root}, nil
}

// withoutPath reduces an error of the file system to its cause.
func withoutPath(err error) error {
	var pathError *fs.PathError
	if errors.As(err, &pathError) {
		return pathError.Err
	}
	return err
}

var errOutside = errors.New("leads out of the configuration repository")

// resolve returns the absolute path of a file without symbolic links. A relative
// name starts at directory. It returns errOutside if the file is not within the
// repository, whether through "..", an absolute path, or a symbolic link, and
// whether or not there is such a file outside: the answer must not tell which
// files the host has.
func (t tree) resolve(directory, name string) (string, error) {
	path := name
	if !filepath.IsAbs(name) {
		path = filepath.Join(directory, name)
	}
	if !t.contains(path) {
		return "", errOutside
	}
	relative, err := filepath.Rel(t.root, path)
	if err != nil {
		return "", errOutside
	}
	// current never contains a symbolic link, so ".." in the target of one means
	// what it says.
	current, pending := t.root, strings.Split(relative, string(filepath.Separator))
	for links := 0; len(pending) > 0; {
		part := pending[0]
		pending = pending[1:]
		if part == "" || part == "." {
			continue
		}
		next := filepath.Join(current, part)
		info, err := os.Lstat(next)
		if err != nil {
			return "", withoutPath(err)
		}
		if info.Mode()&fs.ModeSymlink == 0 {
			current = next
			continue
		}
		if links++; links > maxLinks {
			return "", errors.New("is behind too many symbolic links")
		}
		target, err := os.Readlink(next)
		if err != nil {
			return "", withoutPath(err)
		}
		if !filepath.IsAbs(target) {
			target = filepath.Join(current, target)
		}
		if target = filepath.Clean(target); !t.contains(target) {
			return "", errOutside
		}
		if relative, err = filepath.Rel(t.root, target); err != nil {
			return "", errOutside
		}
		current, pending = t.root, append(strings.Split(relative, string(filepath.Separator)), pending...)
	}
	return current, nil
}

// contains reports whether path is within the repository. The directory of Git
// itself is not: it holds settings and credentials of the host, not
// configuration.
func (t tree) contains(path string) bool {
	return within(t.root, path) && !within(filepath.Join(t.root, ".git"), path)
}

// open opens a resolved path. Even if somebody replaces a part of it by a symbolic
// link meanwhile, the file is within the tree, and a named pipe does not block.
func (t tree) open(path string) (*os.File, error) {
	relative, err := filepath.Rel(t.root, path)
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(t.root)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return root.OpenFile(relative, os.O_RDONLY|syscall.O_NONBLOCK, 0)
}

// read returns the content of a regular file, and its resolved path.
func (t tree) read(directory, name string) (content []byte, path string, err error) {
	if path, err = t.resolve(directory, name); err != nil {
		return nil, "", err
	}
	file, err := t.open(path)
	if err != nil {
		return nil, "", withoutPath(err)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, "", withoutPath(err)
	}
	if !info.Mode().IsRegular() {
		return nil, "", errors.New("is not a regular file")
	}
	content, err = io.ReadAll(io.LimitReader(file, maxFileBytes+1))
	if err != nil {
		return nil, "", withoutPath(err)
	}
	if len(content) > maxFileBytes {
		return nil, "", errors.New("is too large")
	}
	return content, path, nil
}

// listed returns the stacks that nodekeep.yaml lists, and what each of them is
// for. names is nil if the file lists none, or does not exist.
func (t tree) listed() (names []string, classes stackclass.Classes, err error) {
	content, _, err := t.read(t.root, configFile)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, fmt.Errorf("%s %w", configFile, err)
	}
	if names, classes, err = parseConfig(content); err != nil {
		return nil, nil, fmt.Errorf("%s: %w", configFile, err)
	}
	return names, classes, nil
}

// stackNames returns the names of the stacks in the repository: those listed in
// nodekeep.yaml, or else every directory with a Compose file. classes tells what
// the stacks are for, as far as nodekeep.yaml says so.
func (t tree) stackNames() (names []string, classes stackclass.Classes, err error) {
	if names, classes, err = t.listed(); err != nil || names != nil {
		return names, classes, err
	}

	directory, err := t.resolve(t.root, stacksDirectory)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, fmt.Errorf("%s %w", stacksDirectory, err)
	}
	entries, err := os.ReadDir(directory)
	if err != nil {
		return nil, nil, fmt.Errorf("%s cannot be read: %w", stacksDirectory, withoutPath(err))
	}
	for _, entry := range entries {
		if !ValidName(entry.Name()) {
			continue
		}
		if _, err := os.Lstat(filepath.Join(directory, entry.Name(), composeFile)); err == nil {
			names = append(names, entry.Name())
		}
	}
	names, err = checkCount(names)
	return names, nil, err
}

func checkCount(names []string) ([]string, error) {
	if len(names) > maxStacks {
		return nil, fmt.Errorf("more than %d stacks are not supported", maxStacks)
	}
	return names, nil
}

// listedStack is an entry of the list of stacks in nodekeep.yaml: the name of a
// stack, or a mapping that also tells what the stack is for.
//
//	stacks:
//	  - notes
//	  - name: caddy
//	    scope: platform
//	    role: ingress
type listedStack struct {
	Name  string `yaml:"name"`
	Scope string `yaml:"scope"`
	Role  string `yaml:"role"`
}

// parseListedStack reads one entry. Like the decoder of the file, it accepts no
// key that it does not know: a misspelled "role" would otherwise go unnoticed.
func parseListedStack(node *yaml.Node) (listedStack, error) {
	var stack listedStack
	invalid := fmt.Errorf("line %d has an unexpected key or type", node.Line)
	switch node.Kind {
	case yaml.ScalarNode:
		if node.Decode(&stack.Name) != nil {
			return listedStack{}, invalid
		}
	case yaml.MappingNode:
		for i := 0; i+1 < len(node.Content); i += 2 {
			key := node.Content[i]
			if key.Kind != yaml.ScalarNode || !slices.Contains([]string{"name", "scope", "role"}, key.Value) || node.Content[i+1].Kind != yaml.ScalarNode {
				return listedStack{}, fmt.Errorf("line %d has an unexpected key or type", key.Line)
			}
		}
		if node.Decode(&stack) != nil {
			return listedStack{}, invalid
		}
	default:
		return listedStack{}, invalid
	}
	return stack, nil
}

// parseConfig returns the stacks listed in nodekeep.yaml, or nil if it does not
// list any, and what each of them is for.
func parseConfig(content []byte) ([]string, stackclass.Classes, error) {
	var config struct {
		Version int         `yaml:"version"`
		Stacks  []yaml.Node `yaml:"stacks"`
	}
	decoder := yaml.NewDecoder(strings.NewReader(string(content)))
	decoder.KnownFields(true)
	if err := decoder.Decode(&config); err != nil {
		return nil, nil, yamlfile.Error(err)
	}
	if config.Version != configVersion {
		return nil, nil, fmt.Errorf("version must be %d", configVersion)
	}
	if config.Stacks == nil {
		return nil, nil, nil
	}
	if len(config.Stacks) > maxStacks {
		return nil, nil, fmt.Errorf("more than %d stacks are not supported", maxStacks)
	}
	names := make([]string, 0, len(config.Stacks))
	classes := make(stackclass.Classes, len(config.Stacks))
	for i := range config.Stacks {
		stack, err := parseListedStack(&config.Stacks[i])
		if err != nil {
			return nil, nil, err
		}
		if !ValidName(stack.Name) {
			return nil, nil, fmt.Errorf("%q is not a valid stack name", stack.Name)
		}
		if _, listed := classes[stack.Name]; listed {
			return nil, nil, fmt.Errorf("the stack %q is listed twice", stack.Name)
		}
		if classes[stack.Name], err = stackclass.Resolve(stack.Name, stack.Scope, stack.Role); err != nil {
			return nil, nil, err
		}
		names = append(names, stack.Name)
	}
	slices.Sort(names)
	return names, classes, nil
}

// rawService contains the settings of a service that Nodekeep reads.
type rawService struct {
	Image       string      `yaml:"image"`
	Extends     yaml.Node   `yaml:"extends"`
	Profiles    []string    `yaml:"profiles"`
	Ports       []yaml.Node `yaml:"ports"`
	MemoryLimit string      `yaml:"mem_limit"`
	CPUs        string      `yaml:"cpus"`
	Environment yaml.Node   `yaml:"environment"`
	EnvFile     yaml.Node   `yaml:"env_file"`
	Scale       string      `yaml:"scale"`
	Deploy      struct {
		Replicas  string `yaml:"replicas"`
		Resources struct {
			Limits struct {
				Memory string `yaml:"memory"`
				CPUs   string `yaml:"cpus"`
			} `yaml:"limits"`
		} `yaml:"resources"`
	} `yaml:"deploy"`
}

// active reports whether the service runs with the given profiles.
func (s rawService) active(profiles []string) bool {
	return len(s.Profiles) == 0 || slices.ContainsFunc(profiles, func(profile string) bool {
		return profile == "*" || slices.Contains(s.Profiles, profile)
	})
}

// definition reads the definition of a stack and records whether it is valid.
func (t tree) definition(name string) definition {
	stack, err := t.load(name)
	stack.invalid = err
	return stack
}

// track remembers a file that defines the stack.
func (d *definition) track(t tree, path string) {
	if relative, err := filepath.Rel(t.root, path); err == nil && !slices.Contains(d.files, relative) {
		d.files = append(d.files, relative)
	}
}

// load reads the definition of a stack. If the definition is invalid, the result
// still tells where it is.
func (t tree) load(name string) (definition, error) {
	stack := definition{name: name, path: filepath.ToSlash(filepath.Join(stacksDirectory, name, composeFile)), mentioned: map[secrets.Path]struct{}{}, class: t.classes.Stack(name)}
	if !ValidName(name) {
		return stack, ErrInvalidName
	}
	content, file, err := t.read(t.root, stack.path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return stack, fmt.Errorf("%s is missing", stack.path)
		}
		return stack, fmt.Errorf("%s %w", stack.path, err)
	}
	if len(content) > maxComposeBytes {
		return stack, fmt.Errorf("%s is too large", stack.path)
	}
	stack.file, stack.directory = file, filepath.Dir(file)
	stack.track(t, file)
	limits := newLimits()
	if err := t.loadRenderSpec(&stack); err != nil {
		return stack, err
	}

	// Compose reads .env from the project directory by itself.
	variables := map[string]string{}
	dotenv, path, err := t.read(stack.directory, ".env")
	if err == nil {
		stack.track(t, path)
		variables, err = envFileParser{get: command.PassedVariable, limits: limits}.parse(string(dotenv))
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return stack, fmt.Errorf(".env: %w", err)
	}
	if err := stack.keepSecret(variables, limits); err != nil {
		return stack, err
	}
	for _, name := range slices.Sorted(maps.Keys(variables)) {
		// Such a variable changes which files Compose reads, which engine it talks
		// to, or what it does with them. Nodekeep models the profiles only.
		if reservedVariable(name) && name != "COMPOSE_PROFILES" {
			return stack, fmt.Errorf(".env: the variable %s changes how Compose works, and a stack cannot set it", name)
		}
	}
	get := func(name string) (string, bool) {
		if value, ok := command.PassedVariable(name); ok {
			return value, true
		}
		value, ok := variables[name]
		return value, ok
	}
	var profiles []string
	for profile := range strings.SplitSeq(variables["COMPOSE_PROFILES"], ",") {
		profiles = append(profiles, strings.TrimSpace(profile))
	}

	var document yaml.Node
	if err := yaml.Unmarshal(content, &document); err != nil {
		return stack, fmt.Errorf("%s: %w", composeFile, yamlfile.Error(err))
	}
	if severalDocuments(content) {
		return stack, fmt.Errorf("%s: several YAML documents are not supported, because Compose would merge them", composeFile)
	}
	nodes := maxNodes
	if err := inspectNode(&document, &nodes); err != nil {
		return stack, fmt.Errorf("%s: %w", composeFile, err)
	}
	if err := expandNode(&document, expander{get: get, limits: limits}); err != nil {
		return stack, fmt.Errorf("%s: %w", composeFile, err)
	}
	var raw struct {
		Include  yaml.Node             `yaml:"include"`
		Services map[string]rawService `yaml:"services"`
	}
	if err := document.Decode(&raw); err != nil {
		return stack, fmt.Errorf("%s: %w", composeFile, yamlfile.Error(err))
	}
	if !raw.Include.IsZero() {
		return stack, errors.New("include is not supported, because Nodekeep compares a single file")
	}
	if len(raw.Services) > maxServices {
		return stack, fmt.Errorf("more than %d services in a stack are not supported", maxServices)
	}
	stack.services = make(map[string]service, len(raw.Services))
	envFiles := maxEnvFiles
	for _, serviceName := range slices.Sorted(maps.Keys(raw.Services)) {
		// The name is shown, and nothing in it may pass for something else.
		if !validService.MatchString(serviceName) {
			return stack, errors.New("the name of a service consists of up to 128 letters, digits, periods, hyphens, and underscores")
		}
		item := raw.Services[serviceName]
		if !item.active(profiles) {
			stack.optional = append(stack.optional, serviceName)
			continue
		}
		parsed, err := t.parseService(&stack, serviceName, item, get, limits, &envFiles)
		if err != nil {
			return stack, fmt.Errorf("service %s: %w", serviceName, err)
		}
		// Compose removes the containers of a service that is scaled to zero.
		if cmp.Or(item.Scale, item.Deploy.Replicas) != "0" {
			stack.services[serviceName] = parsed
		}
	}
	if len(stack.services) == 0 {
		return stack, fmt.Errorf("%s defines no services", composeFile)
	}
	if stack.render != nil && !stack.rendered {
		// Otherwise the file would promise secrets that no container receives.
		return stack, fmt.Errorf("%s is not used: no service names %s in env_file", secretsFile, t.render.file(stack.name))
	}
	if err := t.render.guarded(t.envDirs).protect(stack.directory, &document); err != nil {
		return stack, fmt.Errorf("%s: %w", composeFile, err)
	}
	return stack, nil
}

// severalDocuments reports whether anything follows the first YAML document.
func severalDocuments(content []byte) bool {
	decoder := yaml.NewDecoder(bytes.NewReader(content))
	var document yaml.Node
	if decoder.Decode(&document) != nil {
		return false
	}
	return !errors.Is(decoder.Decode(&document), io.EOF)
}

// coreTags are the tags of YAML itself. Writing them out changes nothing.
var coreTags = []string{"!!str", "!!int", "!!float", "!!bool", "!!null", "!!map", "!!seq", "!!merge"}

// inspectNode checks what is below node before anything interprets it. budget is
// how many more values the document may have, and a value counts again for each
// alias that refers to it.
//
// It rejects every tag that is not one of YAML itself. Compose gives !reset and
// !override a meaning: a value with !reset is dropped, so a service whose
// profiles carry it always runs, while Nodekeep would take it for disabled.
//
// It also rejects a variable in the name of an environment variable. The names
// are shown to administrators, and the values in .env files are not.
func inspectNode(node *yaml.Node, budget *int) error {
	if *budget--; *budget < 0 {
		return fmt.Errorf("more than %d values, counting what aliases repeat, are not supported", maxNodes)
	}
	if node.Style&yaml.TaggedStyle != 0 && !slices.Contains(coreTags, node.ShortTag()) {
		return fmt.Errorf("line %d has a YAML tag, which is not supported, because tags such as !reset make Compose read something other than Nodekeep compares", node.Line)
	}
	switch node.Kind {
	case yaml.AliasNode:
		if node.Alias != nil {
			return inspectNode(node.Alias, budget)
		}
	case yaml.MappingNode:
		for i := 0; i+1 < len(node.Content); i += 2 {
			if node.Content[i].Value == "environment" {
				if err := literalNames(node.Content[i+1]); err != nil {
					return err
				}
			}
		}
		fallthrough
	default:
		for _, child := range node.Content {
			if err := inspectNode(child, budget); err != nil {
				return err
			}
		}
	}
	return nil
}

// literalNames checks the list form of environment, in which each entry has the
// form NAME=value or NAME.
func literalNames(node *yaml.Node) error {
	if node.Kind == yaml.AliasNode && node.Alias != nil {
		node = node.Alias
	}
	if node.Kind != yaml.SequenceNode {
		return nil
	}
	for _, item := range node.Content {
		if item.Kind == yaml.AliasNode && item.Alias != nil {
			item = item.Alias
		}
		if name, _, _ := strings.Cut(item.Value, "="); item.Kind == yaml.ScalarNode && strings.Contains(name, "$") {
			return fmt.Errorf("line %d: the name of an environment variable cannot contain a variable", item.Line)
		}
	}
	return nil
}

// keepSecret remembers the values of variables, so that they can be removed from
// logs.
func (d *definition) keepSecret(variables map[string]string, limits *limits) error {
	if d.secrets == nil {
		d.secrets = map[string]struct{}{}
	}
	keep := func(value string) error {
		if _, known := d.secrets[value]; known || len(value) < minSecretBytes {
			return nil
		}
		if limits.secretLines--; limits.secretLines < 0 {
			return errSecretLines
		}
		d.secrets[value] = struct{}{}
		return nil
	}
	for _, value := range variables {
		// Values with several lines are printed line by line.
		for line := range strings.Lines(value) {
			line = strings.TrimSpace(line)
			if err := keep(line); err != nil {
				return err
			}
			// A program may print the password of an address by itself.
			if address, err := url.Parse(line); err == nil && address.User != nil {
				password, _ := address.User.Password()
				if err := keep(password); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// redactor returns what removes the values of environment variables from text,
// also where a program has printed them in another form.
func (d *definition) redactor() *command.Redactor {
	return command.NewRedactor("[redacted]", minSecretBytes, slices.Sorted(maps.Keys(d.secrets))...)
}

// redact replaces all values of environment variables in text.
func (d *definition) redact(text string) string { return d.redactor().Text(text) }

// expandNode replaces the variables in all values below node. Aliases refer to
// nodes that are visited in their own place.
func expandNode(node *yaml.Node, variables expander) error {
	switch node.Kind {
	case yaml.ScalarNode:
		if !strings.Contains(node.Value, "$") {
			return nil
		}
		value, err := variables.expand(node.Value)
		if err != nil {
			return fmt.Errorf("line %d: %w", node.Line, err)
		}
		node.Value = value
	case yaml.MappingNode:
		for i := 1; i < len(node.Content); i += 2 {
			if err := expandNode(node.Content[i], variables); err != nil {
				return err
			}
		}
	case yaml.DocumentNode, yaml.SequenceNode:
		for _, child := range node.Content {
			if err := expandNode(child, variables); err != nil {
				return err
			}
		}
	}
	return nil
}

// parseService reads a service. envFiles is how many more files the services of
// the stack may name in env_file.
func (t tree) parseService(stack *definition, name string, raw rawService, get lookup, limits *limits, envFiles *int) (service, error) {
	if !raw.Extends.IsZero() {
		return service{}, errors.New("extends is not supported, because Nodekeep compares a single file")
	}
	// Compose names images that it builds after the project and the service.
	result := service{image: canonicalImage(cmp.Or(raw.Image, stack.name+"-"+name))}
	if !validImage.MatchString(result.image) {
		return service{}, errors.New("the image is not a reference to an image")
	}

	var err error
	if result.ports, err = parsePorts(raw.Ports, limits); err != nil {
		return service{}, err
	}
	resources := raw.Deploy.Resources.Limits
	if result.memoryLimit, err = parseBytes(cmp.Or(resources.Memory, raw.MemoryLimit)); err != nil {
		return service{}, fmt.Errorf("the memory limit %w", err)
	}
	if result.nanoCPUs, err = parseCPUs(cmp.Or(resources.CPUs, raw.CPUs)); err != nil {
		return service{}, fmt.Errorf("the CPU limit %w", err)
	}

	environment, err := parseEnvironment(raw.Environment, get, limits)
	if err != nil {
		return service{}, err
	}
	keys := slices.Collect(maps.Keys(environment))
	if err := stack.keepSecret(environment, limits); err != nil {
		return service{}, err
	}
	files, err := parseEnvFiles(raw.EnvFile)
	if err != nil {
		return service{}, err
	}
	// The messages name the position of a file, not its path, which may consist of
	// values that are not shown.
	for i, file := range files {
		if *envFiles--; *envFiles < 0 {
			return service{}, fmt.Errorf("more than %d files in env_file are not supported in a stack", maxEnvFiles)
		}
		entry := fmt.Sprintf("file %d of env_file", i+1)
		// Compose replaces the tilde with the home directory of the agent, which is
		// not in the repository.
		if strings.HasPrefix(file.Path, "~") {
			return service{}, fmt.Errorf("%s starts with ~, which is not supported", entry)
		}
		if file.Format != "" {
			return service{}, fmt.Errorf("%s has a format, which is not supported", entry)
		}
		// The agent writes this file when it applies the stack, so there is nothing
		// to read yet. secrets.yaml tells which variables it will contain.
		if t.render.contains(file.Path) {
			if file.Path != t.render.file(stack.name) {
				return service{}, fmt.Errorf("%s is in the directory of rendered secrets, where a stack reads %s only", entry, t.render.file(stack.name))
			}
			if stack.render == nil {
				return service{}, fmt.Errorf("%s is the file of rendered secrets, which needs a %s in the directory of the stack", entry, secretsFile)
			}
			keys = append(keys, stack.render.names()...)
			stack.rendered = true
			continue
		}
		content, path, host, err := t.readEnvFile(stack.directory, file.Path)
		if errors.Is(err, fs.ErrNotExist) {
			if !file.required() {
				continue
			}
			return service{}, fmt.Errorf("%s is missing", entry)
		}
		if err != nil {
			return service{}, fmt.Errorf("%s %w", entry, err)
		}
		if host {
			stack.hostEnv = true
			mentionedSecrets(content, stack.mentioned)
		} else {
			stack.track(t, path)
		}
		variables, err := envFileParser{get: get, limits: limits}.parse(string(content))
		if err != nil {
			return service{}, fmt.Errorf("%s: %w", entry, err)
		}
		keys = slices.AppendSeq(keys, maps.Keys(variables))
		if err := stack.keepSecret(variables, limits); err != nil {
			return service{}, err
		}
	}
	slices.Sort(keys)
	result.envKeys = slices.Compact(keys)
	return result, nil
}

// showable reports whether a name from the repository can be shown as it is: it
// is not too long, and has no characters that are invisible or change the
// direction of the text around them.
func showable(name string) bool {
	if name == "" || len(name) > maxNameBytes || !utf8.ValidString(name) {
		return false
	}
	return !strings.ContainsFunc(name, func(r rune) bool {
		return unicode.In(r, unicode.Cc, unicode.Cf, unicode.Zl, unicode.Zp) || r == utf8.RuneError
	})
}

// parseEnvironment reads both forms of the setting. Variables without a value
// are taken from get, and left out if they are not set there.
func parseEnvironment(node yaml.Node, get lookup, limits *limits) (map[string]string, error) {
	values := map[string]string{}
	set := func(name string, value *string) error {
		if !showable(name) || strings.Contains(name, "=") {
			return errors.New("environment has a name that is empty, too long, or contains invisible characters")
		}
		if err := limits.variable(); err != nil {
			return err
		}
		if value != nil {
			values[name] = *value
			return nil
		}
		if err := inheritable(name); err != nil {
			return err
		}
		if inherited, ok := get(name); ok {
			values[name] = inherited
		}
		return nil
	}
	if node.IsZero() || node.Tag == "!!null" {
		return values, nil
	}
	var list []string
	if node.Decode(&list) == nil {
		for _, item := range list {
			name, value, assigned := strings.Cut(item, "=")
			var err error
			if assigned {
				err = set(name, &value)
			} else {
				err = set(name, nil)
			}
			if err != nil {
				return nil, err
			}
		}
		return values, nil
	}
	var mapping map[string]*string
	if node.Decode(&mapping) != nil {
		return nil, errors.New("environment is neither a list nor a mapping of single values")
	}
	for _, name := range slices.Sorted(maps.Keys(mapping)) {
		if err := set(name, mapping[name]); err != nil {
			return nil, err
		}
	}
	return values, nil
}

type envFile struct {
	Path     string `yaml:"path"`
	Required *bool  `yaml:"required"`
	// Format selects another way to read the file.
	Format string `yaml:"format"`
}

func (f envFile) required() bool { return f.Required == nil || *f.Required }

func parseEnvFiles(node yaml.Node) ([]envFile, error) {
	if node.IsZero() || node.Tag == "!!null" {
		return nil, nil
	}
	var single string
	if node.Decode(&single) == nil {
		return []envFile{{Path: single}}, nil
	}
	var items []yaml.Node
	if node.Decode(&items) != nil {
		return nil, errors.New("env_file is neither a path nor a list")
	}
	if len(items) > maxEnvFiles {
		return nil, fmt.Errorf("more than %d files in env_file are not supported in a stack", maxEnvFiles)
	}
	files := make([]envFile, 0, len(items))
	for _, item := range items {
		var file envFile
		if item.Decode(&file.Path) != nil && item.Decode(&file) != nil {
			return nil, errors.New("env_file has an invalid entry")
		}
		files = append(files, file)
	}
	return files, nil
}

// canonicalImage completes a reference the way the engine understands it, so
// that different spellings of the same image are equal.
func canonicalImage(reference string) string {
	reference = strings.TrimPrefix(strings.TrimPrefix(reference, "docker.io/"), "library/")
	if strings.Contains(reference, "@") {
		return reference
	}
	if name := reference[strings.LastIndexByte(reference, '/')+1:]; !strings.Contains(name, ":") {
		return reference + ":latest"
	}
	return reference
}

var byteSize = regexp.MustCompile(`^([0-9]+(?:\.[0-9]+)?) ?([bkmgt]?)(?:i?b)?$`)

// parseBytes reads a size such as "64m" or "1.5GiB". Units are powers of 1024.
func parseBytes(text string) (int64, error) {
	if text == "" {
		return 0, nil
	}
	match := byteSize.FindStringSubmatch(strings.ToLower(strings.TrimSpace(text)))
	if match == nil {
		return 0, errors.New("is not a size")
	}
	number, err := strconv.ParseFloat(match[1], 64)
	if err != nil {
		return 0, errors.New("is not a size")
	}
	factor := map[string]float64{"": 1, "b": 1, "k": 1 << 10, "m": 1 << 20, "g": 1 << 30, "t": 1 << 40}[match[2]]
	if number *= factor; number > 1<<60 {
		return 0, errors.New("is too large")
	}
	return int64(number), nil
}

// parseCPUs reads a number of CPUs and returns it in billionths.
func parseCPUs(text string) (int64, error) {
	if text == "" {
		return 0, nil
	}
	number, err := strconv.ParseFloat(strings.TrimSpace(text), 64)
	if err != nil || !(number >= 0 && number <= 4096) {
		return 0, errors.New("is not a number of CPUs")
	}
	return int64(math.Round(number * 1e9)), nil
}

// formatPort returns the canonical text of a published port. An empty host means
// that the engine chooses a port.
func formatPort(ip, host, container string) string {
	if ip == "0.0.0.0" || ip == "::" {
		ip = ""
	}
	if strings.Contains(ip, ":") {
		ip = "[" + ip + "]"
	}
	if host == "0" {
		host = ""
	}
	if !strings.Contains(container, "/") {
		container += "/tcp"
	}
	switch {
	case ip != "":
		return ip + ":" + host + ":" + container
	case host != "":
		return host + ":" + container
	}
	return container
}

func parsePorts(nodes []yaml.Node, limits *limits) ([]string, error) {
	var ports []string
	for i, node := range nodes {
		var parsed []string
		var short string
		err := node.Decode(&short)
		if err == nil {
			parsed, err = parseShortPort(short, limits)
		} else {
			var long struct {
				Target    string `yaml:"target"`
				Published string `yaml:"published"`
				HostIP    string `yaml:"host_ip"`
				Protocol  string `yaml:"protocol"`
			}
			if err = node.Decode(&long); err == nil {
				parsed, err = expandPort(long.HostIP, long.Published, long.Target, cmp.Or(long.Protocol, "tcp"), limits)
			}
		}
		if errors.Is(err, errPorts) {
			return nil, err
		}
		if err != nil {
			return nil, fmt.Errorf("entry %d of ports is invalid", i+1)
		}
		ports = append(ports, parsed...)
	}
	slices.Sort(ports)
	return slices.Compact(ports), nil
}

var (
	errPort  = errors.New("invalid port")
	errPorts = fmt.Errorf("more than %d published ports in a stack are not supported", maxPorts)
)

// parseShortPort reads [[IP:]HOST:]CONTAINER[/PROTOCOL], where both ports can be
// ranges.
func parseShortPort(text string, limits *limits) ([]string, error) {
	text, protocol, ok := strings.Cut(text, "/")
	if !ok {
		protocol = "tcp"
	}
	host, ip := "", ""
	container := text
	if i := strings.LastIndexByte(text, ':'); i >= 0 {
		host, container = text[:i], text[i+1:]
		if i := strings.LastIndexByte(host, ':'); i >= 0 {
			ip, host = strings.Trim(host[:i], "[]"), host[i+1:]
		}
	}
	return expandPort(ip, host, container, protocol, limits)
}

// expandPort returns the ports of one entry, and counts them: a few bytes can
// stand for a thousand ports.
func expandPort(ip, host, container, protocol string, limits *limits) ([]string, error) {
	if ip != "" {
		if _, err := netip.ParseAddr(ip); err != nil {
			return nil, errPort
		}
	}
	if !slices.Contains([]string{"tcp", "udp", "sctp"}, protocol) {
		return nil, errPort
	}
	first, last, err := parsePortRange(container)
	if err != nil {
		return nil, err
	}
	hostFirst, hostLast := -1, -1
	if host != "" {
		if hostFirst, hostLast, err = parsePortRange(host); err != nil {
			return nil, err
		}
	}
	// With a single container port, the engine chooses one of the range.
	chosen := first == last && hostFirst != hostLast
	if hostFirst >= 0 && !chosen && hostLast-hostFirst != last-first {
		return nil, errPort
	}
	if limits.ports -= last - first + 1; limits.ports < 0 {
		return nil, errPorts
	}
	ports := make([]string, 0, last-first+1)
	for port := first; port <= last; port++ {
		published := ""
		if chosen {
			published = host
		} else if hostFirst >= 0 {
			published = strconv.Itoa(hostFirst + port - first)
		}
		ports = append(ports, formatPort(ip, published, strconv.Itoa(port)+"/"+protocol))
	}
	return ports, nil
}

func parsePortRange(text string) (first, last int, err error) {
	from, to, isRange := strings.Cut(text, "-")
	if !isRange {
		to = from
	}
	start, startErr := strconv.ParseUint(from, 10, 16)
	end, endErr := strconv.ParseUint(to, 10, 16)
	if startErr != nil || endErr != nil || end < start || end-start >= maxPortRange {
		return 0, 0, errPort
	}
	return int(start), int(end), nil
}
