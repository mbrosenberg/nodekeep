package apps

import (
	"bytes"
	"errors"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"go.yaml.in/yaml/v3"

	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
)

// File is a Compose file that is changed in place, so that comments and the order stay.
type File struct{ root *yaml.Node }

// maxNodes bounds a file, in which a few bytes can otherwise stand for a huge document.
const maxNodes = 50_000

// Parse reads a Compose file.
func Parse(text string) (*File, error) {
	var document yaml.Node
	decoder := yaml.NewDecoder(strings.NewReader(text))
	if err := decoder.Decode(&document); err != nil && !errors.Is(err, io.EOF) {
		return nil, fault.New(strings.TrimPrefix(err.Error(), "yaml: "))
	}
	// Compose would merge them.
	if err := decoder.Decode(&yaml.Node{}); !errors.Is(err, io.EOF) {
		return nil, fault.New("the file has more than one document")
	}
	if len(document.Content) != 1 || document.Content[0].Kind != yaml.MappingNode {
		return nil, fault.New("this is not a Compose file")
	}
	if size(&document, maxNodes) < 0 {
		return nil, fault.New("the file is too large")
	}
	file := &File{root: &document}
	if services := value(document.Content[0], "services"); services == nil || services.Kind != yaml.MappingNode {
		return nil, fault.New("the file has no services")
	}
	return file, nil
}

// size subtracts the number of nodes from left, where an alias counts as what it stands for.
func size(node *yaml.Node, left int) int {
	if left--; left < 0 {
		return left
	}
	if node.Alias != nil {
		return size(node.Alias, left)
	}
	for _, child := range node.Content {
		if left = size(child, left); left < 0 {
			return left
		}
	}
	return left
}

// String returns the file.
func (f *File) String() string {
	var text bytes.Buffer
	encoder := yaml.NewEncoder(&text)
	encoder.SetIndent(2)
	_ = encoder.Encode(f.root) // a buffer never fails
	return text.String()
}

// find returns where a mapping itself has a key, or -1. What is merged into it does not count.
func find(mapping *yaml.Node, key string) int {
	for i := 0; i+1 < len(mapping.Content); i += 2 {
		if mapping.Content[i].Value == key {
			return i
		}
	}
	return -1
}

// value returns the value of a key, or nil.
func value(mapping *yaml.Node, key string) *yaml.Node {
	if mapping == nil {
		return nil
	}
	if mapping.Alias != nil {
		mapping = mapping.Alias
	}
	if mapping.Kind != yaml.MappingNode {
		return nil
	}
	if i := find(mapping, key); i >= 0 {
		return mapping.Content[i+1]
	}
	for i := 0; i+1 < len(mapping.Content); i += 2 {
		if mapping.Content[i].Value != "<<" {
			continue
		}
		merged := []*yaml.Node{mapping.Content[i+1]}
		if merged[0].Kind == yaml.SequenceNode {
			merged = merged[0].Content
		}
		for _, other := range merged {
			if node := value(other, key); node != nil {
				return node
			}
		}
	}
	return nil
}

// has reports whether a mapping itself has a key, and not only what is merged into it.
func has(mapping *yaml.Node, key string) bool { return find(mapping, key) >= 0 }

// copied returns a copy of a node without its anchors, which a file must not have twice.
func copied(node *yaml.Node) *yaml.Node {
	result := *node
	result.Anchor, result.Content = "", nil
	for _, child := range node.Content {
		result.Content = append(result.Content, copied(child))
	}
	return &result
}

func set(mapping *yaml.Node, key string, node *yaml.Node) {
	if i := find(mapping, key); i >= 0 {
		node.HeadComment, node.LineComment = mapping.Content[i+1].HeadComment, mapping.Content[i+1].LineComment
		mapping.Content[i+1] = node
		return
	}
	mapping.Content = append(mapping.Content, scalar(key), node)
}

func remove(mapping *yaml.Node, key string) {
	if i := find(mapping, key); i >= 0 {
		mapping.Content = slices.Delete(mapping.Content, i, i+2)
	}
}

func scalar(text string) *yaml.Node {
	node := &yaml.Node{}
	node.SetString(text)
	return node
}

// Services returns the names of the services in the order of the file.
func (f *File) Services() []string {
	services := value(f.root.Content[0], "services")
	var names []string
	for i := 0; i+1 < len(services.Content); i += 2 {
		names = append(names, services.Content[i].Value)
	}
	return names
}

// HostVariable stands for the address of an app in its Compose file. Nodekeep writes the address
// there as soon as it saves the file.
const HostVariable = "NODEKEEP_HOST"

// WithHost returns a Compose file with the address in the place of HostVariable.
func WithHost(content, host string) string {
	return strings.ReplaceAll(content, "${"+HostVariable+"}", host)
}

// MoveHost returns a Compose file with another address in the place of the old one. A longer
// address that contains the old one stays.
func MoveHost(content, from, to string) string {
	inHost := func(r rune) bool { return r == '-' || r == '.' || unicode.IsLetter(r) || unicode.IsDigit(r) }
	var moved strings.Builder
	for {
		start := strings.Index(content, from)
		if start < 0 || from == "" {
			return moved.String() + content
		}
		end := start + len(from)
		before, _ := utf8.DecodeLastRuneInString(content[:start])
		after, _ := utf8.DecodeRuneInString(content[end:])
		moved.WriteString(content[:start])
		if inHost(before) || inHost(after) {
			moved.WriteString(from)
		} else {
			moved.WriteString(to)
		}
		content = content[end:]
	}
}

// Images returns the images as the file names them, sorted.
func (f *File) Images() []string {
	var images []string
	for _, name := range f.Services() {
		if image := f.image(name); image != "" {
			images = append(images, image)
		}
	}
	slices.Sort(images)
	return slices.Compact(images)
}

func (f *File) service(name string) (*yaml.Node, error) {
	service := value(value(f.root.Content[0], "services"), name)
	if service == nil || service.Kind != yaml.MappingNode {
		return nil, fault.Newf("the app has no service %s", name)
	}
	return service, nil
}

// own returns a service to change. It shares neither itself nor what the keys lead to with
// other services, which would change too.
func (f *File) own(service string, keys ...string) (*yaml.Node, error) {
	node, err := f.service(service)
	if err != nil {
		return nil, err
	}
	f.release(f.root, node)
	current := node
	for _, key := range keys {
		child := value(current, key)
		if child == nil {
			break
		}
		if child.Alias != nil || !has(current, key) {
			if child.Alias != nil {
				child = child.Alias
			}
			child = copied(child)
			set(current, key, child)
		} else {
			f.release(f.root, child)
		}
		if child.Kind != yaml.MappingNode {
			break
		}
		current = child
	}
	return node, nil
}

// release gives a copy of target to everything within node that refers to it.
func (f *File) release(node, target *yaml.Node) {
	if target.Anchor == "" {
		return
	}
	for _, child := range node.Content {
		if child.Alias == target {
			*child = *copied(target)
		} else {
			f.release(child, target)
		}
	}
	if node == f.root {
		target.Anchor = ""
	}
}

// SetImage changes the image of a service.
func (f *File) SetImage(service, image string) error {
	node, err := f.own(service, "image")
	if err == nil {
		set(node, "image", scalar(image))
		remove(node, "build")
	}
	return err
}

// ReplaceImage gives a Compose file another image wherever it has the old one, and leaves
// all other characters as they are. It reports whether the file has the old one.
func ReplaceImage(text, old, image string) (string, bool, error) {
	file, err := Parse(text)
	if err != nil {
		return "", false, err
	}
	lines, places, plain := strings.Split(text, "\n"), map[*yaml.Node]bool{}, true
	for _, name := range file.Services() {
		node, err := file.service(name)
		if err != nil {
			return "", false, err
		}
		if node = value(node, "image"); node != nil && node.Alias != nil {
			node = node.Alias
		}
		if node == nil || node.Value != old || places[node] {
			continue
		}
		places[node] = true
		line := []rune(lines[node.Line-1])
		before, after := string(line[:node.Column-1]), string(line[node.Column-1:])
		if node.Style == yaml.DoubleQuotedStyle || node.Style == yaml.SingleQuotedStyle {
			before, after = before+after[:1], after[1:]
		}
		if rest, ok := strings.CutPrefix(after, old); ok {
			lines[node.Line-1] = before + image + rest
		} else {
			plain = false // Such as a name with an anchor in front of it.
		}
	}
	if !plain {
		for node := range places {
			node.SetString(image)
		}
		return file.String(), true, nil
	}
	return strings.Join(lines, "\n"), len(places) > 0, nil
}

// SetMemory changes the memory limit of a service. Zero removes it.
func (f *File) SetMemory(service string, bytes uint64) error {
	node, err := f.own(service, "deploy", "resources", "limits")
	if err != nil {
		return err
	}
	// Compose refuses a file that has the limit twice.
	if limits := value(value(value(node, "deploy"), "resources"), "limits"); limits != nil {
		remove(limits, "memory")
	}
	if bytes == 0 {
		if remove(node, "mem_limit"); value(node, "mem_limit") != nil {
			set(node, "mem_limit", scalar("0")) // It is merged into the service.
		}
		return nil
	}
	set(node, "mem_limit", scalar(size64(bytes)))
	return nil
}

// size64 writes a size as Compose reads it, such as "512m".
func size64(bytes uint64) string {
	if bytes%(1<<30) == 0 {
		return strconv.FormatUint(bytes>>30, 10) + "g"
	}
	if bytes%(1<<20) == 0 {
		return strconv.FormatUint(bytes>>20, 10) + "m"
	}
	return strconv.FormatUint(bytes, 10) + "b"
}

// Setting is a variable of a service whose value the file itself has.
type Setting struct{ Name, Value string }

// Settings returns the variables of a service that contain no reference to a secret.
func (f *File) Settings(service string) []Setting {
	var settings []Setting
	f.environment(service, func(name, text string) {
		if len(references(text)) == 0 {
			settings = append(settings, Setting{name, strings.ReplaceAll(text, "$$", "$")})
		}
	})
	return settings
}

// environment calls yield for each variable that the file gives to a service.
func (f *File) environment(service string, yield func(name, text string)) {
	node, err := f.service(service)
	if err != nil {
		return
	}
	environment := value(node, "environment")
	if environment != nil && environment.Alias != nil {
		environment = environment.Alias
	}
	switch {
	case environment == nil:
	case environment.Kind == yaml.MappingNode:
		for i := 0; i+1 < len(environment.Content); i += 2 {
			if environment.Content[i+1].Kind == yaml.ScalarNode {
				yield(environment.Content[i].Value, environment.Content[i+1].Value)
			}
		}
	case environment.Kind == yaml.SequenceNode:
		for _, item := range environment.Content {
			if name, text, ok := strings.Cut(item.Value, "="); ok {
				yield(name, text)
			}
		}
	}
}

// Set changes a variable of a service.
func (f *File) Set(service, name, text string) error {
	return f.setVariable(service, name, strings.ReplaceAll(text, "$", "$$"))
}

// Give lets a service get a secret of the app as a variable with the same name. It reports whether
// the service did not get it before.
func (f *File) Give(service, secret string) (bool, error) {
	_, given := f.Uses(service)
	f.environment(service, func(name, text string) { given = given || name == secret && text != "" })
	if given {
		return false, nil
	}
	err := f.setVariable(service, secret, "${"+secret+"}")
	return err == nil, err
}

func (f *File) setVariable(service, name, text string) error {
	node, err := f.own(service, "environment")
	if err != nil {
		return err
	}
	environment := value(node, "environment")
	if environment != nil && environment.Kind == yaml.SequenceNode {
		for _, item := range environment.Content {
			if key, _, _ := strings.Cut(item.Value, "="); key == name {
				item.SetString(name + "=" + text)
				return nil
			}
		}
		environment.Content = append(environment.Content, scalar(name+"="+text))
		return nil
	}
	if environment == nil || environment.Kind != yaml.MappingNode {
		environment = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		set(node, "environment", environment)
	}
	set(environment, name, scalar(text))
	return nil
}

// ClosePorts removes all ports of the node that lead to a service, and keeps them as
// ports inside the network of the app.
func (f *File) ClosePorts(expose map[string][]int) {
	for _, name := range f.Services() {
		node, err := f.service(name)
		if err != nil || value(node, "ports") == nil {
			continue
		}
		remove(node, "ports")
		if value(node, "ports") != nil { // They come from an anchor, and only a list of its own hides them.
			set(node, "ports", &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq", Style: yaml.FlowStyle})
		}
		if len(expose[name]) > 0 && value(node, "expose") == nil {
			ports := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
			for _, port := range expose[name] {
				ports.Content = append(ports.Content, scalar(strconv.Itoa(port)))
			}
			set(node, "expose", ports)
		}
	}
}

// opens reports whether a service opens ports of the node.
func (f *File) opens() bool { return f.ports() != "" }

// ports returns the part of the file that opens ports of the node, or an empty text.
func (f *File) ports() string {
	services := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	for _, name := range f.Services() {
		node, err := f.service(name)
		if err != nil {
			continue
		}
		ports := value(node, "ports")
		if ports != nil && ports.Alias != nil {
			ports = ports.Alias
		}
		if ports != nil && len(ports.Content) > 0 {
			service := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
			set(service, "ports", copied(ports))
			set(services, name, service)
		}
	}
	if len(services.Content) == 0 {
		return ""
	}
	root := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	set(root, "services", services)
	return (&File{root: root}).String()
}

// exposed returns the ports inside the network of the app that its services name.
func (f *File) exposed() map[string][]int {
	ports := map[string][]int{}
	for _, name := range f.Services() {
		node, err := f.service(name)
		if err != nil {
			continue
		}
		if expose := value(node, "expose"); expose != nil {
			for _, item := range expose.Content {
				if port, err := strconv.Atoi(item.Value); err == nil {
					ports[name] = append(ports[name], port)
				}
			}
		}
	}
	return ports
}

// Detach removes the names that the file has chosen itself for containers, volumes, and
// networks, so that the app can run twice.
func (f *File) Detach() {
	root := f.root.Content[0]
	remove(root, "name")
	for _, name := range f.Services() {
		if node, err := f.service(name); err == nil {
			remove(node, "container_name")
		}
	}
	for _, kind := range []string{"volumes", "networks"} {
		items := value(root, kind)
		if items == nil {
			continue
		}
		for i := 1; i < len(items.Content); i += 2 {
			remove(items.Content[i], "name")
			remove(items.Content[i], "external")
		}
	}
}

// Reference is a variable that a Compose file asks for.
type Reference struct {
	Name string
	// Default tells that the file has a value for the case that there is none.
	Default bool
}

// reference matches the beginning of a variable, and the braces that show where it ends.
var reference = regexp.MustCompile(`\$\$|\$\{([A-Za-z_][A-Za-z0-9_]*)(:?[-?+])?|\$([A-Za-z_][A-Za-z0-9_]*)|[{}]`)

// references returns the variables in a text, also those within the default of another one.
func references(text string) []Reference {
	var list []Reference
	depth := 0 // of the braces of variables
	for _, match := range reference.FindAllStringSubmatch(text, -1) {
		if name := match[1] + match[3]; name != "" {
			// Compose itself knows the name of the app. One within another variable is not always
			// needed, so the app starts without it too.
			optional := name == "COMPOSE_PROJECT_NAME" || strings.HasSuffix(match[2], "-") || strings.HasSuffix(match[2], "+") || depth > 0
			list = append(list, Reference{name, optional})
		}
		switch {
		case match[1] != "" || match[0] == "{" && depth > 0:
			depth++
		case match[0] == "}" && depth > 0:
			depth--
		}
	}
	return list
}

// collect calls yield for each reference within node. Compose looks for none in a key.
func collect(node *yaml.Node, yield func(Reference)) {
	if node == nil {
		return
	}
	if node.Alias != nil {
		node = node.Alias
	}
	if node.Kind == yaml.ScalarNode {
		for _, item := range references(node.Value) {
			yield(item)
		}
	}
	for i, child := range node.Content {
		if node.Kind != yaml.MappingNode || i%2 == 1 {
			collect(child, yield)
		}
	}
}

// References returns the variables of the whole file in the order in which they appear.
func (f *File) References() []Reference {
	nodes := []*yaml.Node{f.root}
	for _, kind := range shared {
		if items := value(f.root.Content[0], kind); items != nil {
			for i := 1; i < len(items.Content); i += 2 {
				nodes = append(nodes, variable(items.Content[i]))
			}
		}
	}
	return distinct(nodes...)
}

// waiting returns the networks with a variable in their addresses that has no value.
func (f *File) waiting(values map[string]string) ([]string, error) {
	var file struct{ Networks map[string]yaml.Node }
	if err := f.root.Decode(&file); err != nil {
		return nil, fault.New(strings.TrimPrefix(err.Error(), "yaml: "))
	}
	// A default does not count if another place needs the value.
	missing := Missing(f, values)
	var names []string
	for name, network := range file.Networks {
		if slices.ContainsFunc(distinct(value(value(&network, "ipam"), "config")), func(r Reference) bool { return slices.Contains(missing, r.Name) }) {
			names = append(names, name)
		}
	}
	return names, nil
}

// shared are the parts of a file whose items services use by name.
var shared = []string{"configs", "secrets"}

// variable returns a reference to the variable from which a config or a secret takes its
// content, or nil. The file names it without a dollar sign.
func variable(item *yaml.Node) *yaml.Node {
	if name := value(item, "environment"); name != nil && name.Value != "" {
		return scalar("${" + name.Value + "}")
	}
	return nil
}

// sharedBy returns the configs and secrets of the file that a service uses.
func (f *File) sharedBy(service *yaml.Node) []*yaml.Node {
	var nodes []*yaml.Node
	for _, kind := range shared {
		used := value(service, kind)
		if used != nil && used.Alias != nil {
			used = used.Alias
		}
		if used == nil {
			continue
		}
		for _, item := range used.Content {
			name := item.Value
			if source := value(item, "source"); source != nil {
				name = source.Value
			}
			if found := value(value(f.root.Content[0], kind), name); found != nil {
				nodes = append(nodes, found, variable(found))
			}
		}
	}
	return nodes
}

// SecretVariables returns the names of the variables in the container of a service whose
// value has a reference.
func (f *File) SecretVariables(service string) []string {
	var names []string
	f.environment(service, func(name, text string) {
		if len(references(text)) > 0 {
			names = append(names, name)
		}
	})
	return names
}

// Uses returns the names of the variables that a service gets. all is true if it gets
// every one, as the file .env.
func (f *File) Uses(service string) (names []string, all bool) {
	node, err := f.service(service)
	if err != nil {
		return nil, false
	}
	for _, item := range distinct(append(f.sharedBy(node), node)...) {
		names = append(names, item.Name)
	}
	// It can name no other file.
	return names, value(node, "env_file") != nil
}

// UsesAny reports whether one of the services gets one of the variables.
func (f *File) UsesAny(wanted []string, services ...string) bool {
	return slices.ContainsFunc(services, func(service string) bool {
		names, all := f.Uses(service)
		return all || slices.ContainsFunc(names, func(name string) bool { return slices.Contains(wanted, name) })
	})
}

func distinct(nodes ...*yaml.Node) []Reference {
	var list []Reference
	add := func(item Reference) {
		i := slices.IndexFunc(list, func(other Reference) bool { return other.Name == item.Name })
		if i < 0 {
			list = append(list, item)
		} else {
			list[i].Default = list[i].Default && item.Default
		}
	}
	for _, node := range nodes {
		collect(node, add)
	}
	return list
}
