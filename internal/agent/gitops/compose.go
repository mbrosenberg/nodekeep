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
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/mbrosenberg/nodekeep/internal/agent/command"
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
	// maxFileBytes bounds each file that is read from the repository.
	maxFileBytes = 1 << 20
	// maxStacks bounds the number of stacks.
	maxStacks = 200
	// maxPortRange bounds the number of ports in a range.
	maxPortRange = 1024
	// minSecretBytes is the length from which values are kept out of logs.
	// Shorter ones, such as "true", would make them unreadable.
	minSecretBytes = 6
)

var validName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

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
	secrets []string
}

// tree gives access to the files of the repository.
type tree struct{ root string }

// openTree returns the tree at directory.
func openTree(directory string) (tree, error) {
	root, err := filepath.EvalSymlinks(directory)
	if err != nil {
		return tree{}, fmt.Errorf("the configuration repository cannot be opened: %w", withoutPath(err))
	}
	return tree{root}, nil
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
// repository, whether through "..", an absolute path, or a symbolic link.
func (t tree) resolve(directory, name string) (string, error) {
	path := name
	if !filepath.IsAbs(name) {
		path = filepath.Join(directory, name)
	}
	// Checked first as well, so that nothing is revealed about files outside.
	if !t.contains(path) {
		return "", errOutside
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", withoutPath(err)
	}
	if !t.contains(resolved) {
		return "", errOutside
	}
	return resolved, nil
}

func (t tree) contains(path string) bool {
	relative, err := filepath.Rel(t.root, path)
	return err == nil && filepath.IsLocal(relative)
}

// read returns the content of a regular file, and its resolved path.
func (t tree) read(directory, name string) (content []byte, path string, err error) {
	if path, err = t.resolve(directory, name); err != nil {
		return nil, "", err
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, "", withoutPath(err)
	}
	if !info.Mode().IsRegular() {
		return nil, "", errors.New("is not a regular file")
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, "", withoutPath(err)
	}
	defer file.Close()
	content, err = io.ReadAll(io.LimitReader(file, maxFileBytes+1))
	if err != nil {
		return nil, "", withoutPath(err)
	}
	if len(content) > maxFileBytes {
		return nil, "", errors.New("is too large")
	}
	return content, path, nil
}

// stackNames returns the names of the stacks in the repository: those listed in
// nodekeep.yaml, or else every directory with a Compose file.
func (t tree) stackNames() ([]string, error) {
	content, _, err := t.read(t.root, configFile)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%s %w", configFile, err)
	}
	if err == nil {
		names, err := parseConfig(content)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", configFile, err)
		}
		if names != nil {
			return names, nil
		}
	}

	directory, err := t.resolve(t.root, stacksDirectory)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("%s %w", stacksDirectory, err)
	}
	entries, err := os.ReadDir(directory)
	if err != nil {
		return nil, fmt.Errorf("%s cannot be read: %w", stacksDirectory, withoutPath(err))
	}
	var names []string
	for _, entry := range entries {
		if !ValidName(entry.Name()) {
			continue
		}
		if _, err := os.Lstat(filepath.Join(directory, entry.Name(), composeFile)); err == nil {
			names = append(names, entry.Name())
		}
	}
	return checkCount(names)
}

func checkCount(names []string) ([]string, error) {
	if len(names) > maxStacks {
		return nil, fmt.Errorf("more than %d stacks are not supported", maxStacks)
	}
	return names, nil
}

// parseConfig returns the stacks listed in nodekeep.yaml, or nil if it does not
// list any.
func parseConfig(content []byte) ([]string, error) {
	var config struct {
		Version int      `yaml:"version"`
		Stacks  []string `yaml:"stacks"`
	}
	decoder := yaml.NewDecoder(strings.NewReader(string(content)))
	decoder.KnownFields(true)
	if err := decoder.Decode(&config); err != nil {
		return nil, yamlError(err)
	}
	if config.Version != configVersion {
		return nil, fmt.Errorf("version must be %d", configVersion)
	}
	if config.Stacks == nil {
		return nil, nil
	}
	names := config.Stacks
	slices.Sort(names)
	for i, name := range names {
		if !ValidName(name) {
			return nil, fmt.Errorf("%q is not a valid stack name", name)
		}
		if i > 0 && names[i-1] == name {
			return nil, fmt.Errorf("the stack %q is listed twice", name)
		}
	}
	return checkCount(names)
}

// yamlError describes an error of the YAML parser. The parser quotes the content
// of the file, which may be secret, so only the position is kept.
func yamlError(err error) error {
	var typeError *yaml.TypeError
	if errors.As(err, &typeError) && len(typeError.Errors) > 0 {
		position, _, _ := strings.Cut(typeError.Errors[0], ":")
		return fmt.Errorf("%s has an unexpected key or type", position)
	}
	if errors.Is(err, io.EOF) {
		return errors.New("is empty")
	}
	return errors.New(strings.TrimPrefix(err.Error(), "yaml: "))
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

// load reads the definition of a stack. If the definition is invalid, the result
// still tells where it is.
func (t tree) load(name string) (definition, error) {
	stack := definition{name: name, path: filepath.ToSlash(filepath.Join(stacksDirectory, name, composeFile))}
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
	stack.file, stack.directory = file, filepath.Dir(file)

	// Compose reads .env from the project directory by itself.
	variables := map[string]string{}
	dotenv, _, err := t.read(stack.directory, ".env")
	if err == nil {
		variables, err = parseEnvFile(string(dotenv), command.PassedVariable)
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return stack, fmt.Errorf(".env: %w", err)
	}
	stack.keepSecret(variables)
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
		return stack, fmt.Errorf("%s: %w", composeFile, yamlError(err))
	}
	if severalDocuments(content) {
		return stack, fmt.Errorf("%s: several YAML documents are not supported, because Compose would merge them", composeFile)
	}
	if err := expandNode(&document, get); err != nil {
		return stack, fmt.Errorf("%s: %w", composeFile, err)
	}
	var raw struct {
		Include  yaml.Node             `yaml:"include"`
		Services map[string]rawService `yaml:"services"`
	}
	if err := document.Decode(&raw); err != nil {
		return stack, fmt.Errorf("%s: %w", composeFile, yamlError(err))
	}
	if !raw.Include.IsZero() {
		return stack, errors.New("include is not supported, because Nodekeep compares a single file")
	}
	stack.services = make(map[string]service, len(raw.Services))
	for _, serviceName := range slices.Sorted(maps.Keys(raw.Services)) {
		item := raw.Services[serviceName]
		if !item.active(profiles) {
			stack.optional = append(stack.optional, serviceName)
			continue
		}
		parsed, err := t.parseService(&stack, serviceName, item, get)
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

// keepSecret remembers the values of variables, so that they can be removed from
// logs.
func (d *definition) keepSecret(variables map[string]string) {
	for _, value := range variables {
		// Values with several lines are printed line by line.
		for line := range strings.Lines(value) {
			if line = strings.TrimSpace(line); len(line) >= minSecretBytes {
				d.secrets = append(d.secrets, line)
			}
		}
	}
}

// redact replaces all values of environment variables in text.
func (d *definition) redact(text string) string {
	// Longer values first, because one may contain another.
	secrets := slices.SortedFunc(slices.Values(d.secrets), func(a, b string) int { return cmp.Compare(len(b), len(a)) })
	for _, secret := range secrets {
		text = strings.ReplaceAll(text, secret, "[redacted]")
	}
	return text
}

// expandNode replaces the variables in all values below node. Aliases refer to
// nodes that are visited in their own place.
func expandNode(node *yaml.Node, get lookup) error {
	switch node.Kind {
	case yaml.ScalarNode:
		if !strings.Contains(node.Value, "$") {
			return nil
		}
		value, err := expand(node.Value, get)
		if err != nil {
			return fmt.Errorf("line %d: %w", node.Line, err)
		}
		node.Value = value
	case yaml.MappingNode:
		for i := 1; i < len(node.Content); i += 2 {
			if err := expandNode(node.Content[i], get); err != nil {
				return err
			}
		}
	case yaml.DocumentNode, yaml.SequenceNode:
		for _, child := range node.Content {
			if err := expandNode(child, get); err != nil {
				return err
			}
		}
	}
	return nil
}

func (t tree) parseService(stack *definition, name string, raw rawService, get lookup) (service, error) {
	if !raw.Extends.IsZero() {
		return service{}, errors.New("extends is not supported, because Nodekeep compares a single file")
	}
	// Compose names images that it builds after the project and the service.
	result := service{image: canonicalImage(cmp.Or(raw.Image, stack.name+"-"+name))}

	var err error
	if result.ports, err = parsePorts(raw.Ports); err != nil {
		return service{}, err
	}
	limits := raw.Deploy.Resources.Limits
	if result.memoryLimit, err = parseBytes(cmp.Or(limits.Memory, raw.MemoryLimit)); err != nil {
		return service{}, fmt.Errorf("the memory limit %w", err)
	}
	if result.nanoCPUs, err = parseCPUs(cmp.Or(limits.CPUs, raw.CPUs)); err != nil {
		return service{}, fmt.Errorf("the CPU limit %w", err)
	}

	environment, err := parseEnvironment(raw.Environment, get)
	if err != nil {
		return service{}, err
	}
	keys := slices.Collect(maps.Keys(environment))
	stack.keepSecret(environment)
	files, err := parseEnvFiles(raw.EnvFile)
	if err != nil {
		return service{}, err
	}
	for _, file := range files {
		content, _, err := t.read(stack.directory, file.Path)
		if errors.Is(err, fs.ErrNotExist) {
			if !file.required() {
				continue
			}
			return service{}, fmt.Errorf("env_file %q is missing", file.Path)
		}
		if err != nil {
			return service{}, fmt.Errorf("env_file %q %w", file.Path, err)
		}
		variables, err := parseEnvFile(string(content), get)
		if err != nil {
			return service{}, fmt.Errorf("env_file %q: %w", file.Path, err)
		}
		keys = slices.AppendSeq(keys, maps.Keys(variables))
		stack.keepSecret(variables)
	}
	slices.Sort(keys)
	result.envKeys = slices.Compact(keys)
	return result, nil
}

// parseEnvironment reads both forms of the setting. Variables without a value
// are taken from get, and left out if they are not set there.
func parseEnvironment(node yaml.Node, get lookup) (map[string]string, error) {
	values := map[string]string{}
	inherit := func(name string) {
		if value, ok := get(name); ok {
			values[name] = value
		}
	}
	if node.IsZero() || node.Tag == "!!null" {
		return values, nil
	}
	var list []string
	if node.Decode(&list) == nil {
		for _, item := range list {
			if name, value, ok := strings.Cut(item, "="); ok {
				values[name] = value
			} else {
				inherit(name)
			}
		}
		return values, nil
	}
	var mapping map[string]*string
	if node.Decode(&mapping) != nil {
		return nil, errors.New("environment is neither a list nor a mapping of single values")
	}
	for name, value := range mapping {
		if value != nil {
			values[name] = *value
		} else {
			inherit(name)
		}
	}
	return values, nil
}

type envFile struct {
	Path     string `yaml:"path"`
	Required *bool  `yaml:"required"`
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

func parsePorts(nodes []yaml.Node) ([]string, error) {
	var ports []string
	for i, node := range nodes {
		var parsed []string
		var short string
		err := node.Decode(&short)
		if err == nil {
			parsed, err = parseShortPort(short)
		} else {
			var long struct {
				Target    string `yaml:"target"`
				Published string `yaml:"published"`
				HostIP    string `yaml:"host_ip"`
				Protocol  string `yaml:"protocol"`
			}
			if err = node.Decode(&long); err == nil {
				parsed, err = expandPort(long.HostIP, long.Published, long.Target, cmp.Or(long.Protocol, "tcp"))
			}
		}
		if err != nil {
			return nil, fmt.Errorf("entry %d of ports is invalid", i+1)
		}
		ports = append(ports, parsed...)
	}
	slices.Sort(ports)
	return slices.Compact(ports), nil
}

var errPort = errors.New("invalid port")

// parseShortPort reads [[IP:]HOST:]CONTAINER[/PROTOCOL], where both ports can be
// ranges.
func parseShortPort(text string) ([]string, error) {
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
	return expandPort(ip, host, container, protocol)
}

func expandPort(ip, host, container, protocol string) ([]string, error) {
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
	var ports []string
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
