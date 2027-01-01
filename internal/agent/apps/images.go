package apps

import (
	"cmp"
	"maps"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
)

// imagePart matches the variables in the name of an image. One without braces ends where the name
// of the variable does.
var imagePart = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)(?:(:?[-?])([^${}]*))?\}|\$([A-Za-z_][A-Za-z0-9_]*)`)

// part is a piece of the name of an image: either as it is, or a variable.
type part struct {
	raw, value string
	// variable is empty for a piece without one. stored tells that its value is a secret of the
	// app, and not the default in the file.
	variable string
	stored   bool
}

// partsOf reads the name of an image. It returns nothing if a variable has no value, or if the name
// has something that Nodekeep does not understand.
func partsOf(raw string, values map[string]string) []part {
	var parts []part
	end := 0
	plain := func(text string) {
		if text != "" {
			parts = append(parts, part{raw: text, value: text})
		}
	}
	for _, match := range imagePart.FindAllStringSubmatchIndex(raw, -1) {
		group := func(i int) string {
			if match[2*i] < 0 {
				return ""
			}
			return raw[match[2*i]:match[2*i+1]]
		}
		plain(raw[end:match[0]])
		end = match[1]
		found := part{raw: group(0), variable: group(1) + group(4)}
		value, ok := values[found.variable]
		if operator := group(2); ok && (value != "" || !strings.HasPrefix(operator, ":")) {
			found.value, found.stored = value, true
		} else if strings.HasSuffix(operator, "-") {
			found.value = group(3)
		} else {
			return nil
		}
		parts = append(parts, found)
	}
	plain(raw[end:])
	if slices.ContainsFunc(parts, func(p part) bool { return p.variable == "" && strings.Contains(p.raw, "$") }) {
		return nil
	}
	return parts
}

func valueOf(parts []part) string {
	var text strings.Builder
	for _, part := range parts {
		text.WriteString(part.value)
	}
	return text.String()
}

// ImageName returns what an image of a Compose file is called with the values of its app. stored tells
// that one of these has a part in the name, so that it can have been another one before. ok is false if
// Nodekeep does not know the name.
func ImageName(raw string, values map[string]string) (name string, stored, ok bool) {
	parts := partsOf(raw, values)
	name = valueOf(parts)
	return name, slices.ContainsFunc(parts, func(p part) bool { return p.stored }), name != ""
}

var (
	// innerVariable matches a variable without another one in it, and bareVariable one without braces.
	innerVariable = regexp.MustCompile(`\$\{[^{}]*\}`)
	bareVariable  = regexp.MustCompile(`\$[A-Za-z0-9_]*`)
	tagOfDigest   = regexp.MustCompile(`:[^:@/]*@`)
	openTag       = regexp.MustCompile(`:([^:@/]*\x00[^:@/]*)$`)
)

// ImagePattern matches all names that an image of a Compose file can have, whatever its variables stand
// for. The names are as Docker shows them.
func ImagePattern(raw string) *regexp.Regexp {
	const variable = "\x00"
	name := strings.ToValidUTF8(raw, variable)
	for innerVariable.MatchString(name) {
		name = innerVariable.ReplaceAllString(name, variable)
	}
	name = bareVariable.ReplaceAllString(name, variable)
	for _, prefix := range []string{"index.docker.io/", "docker.io/", "library/"} {
		name = strings.TrimPrefix(name, prefix)
	}
	name = tagOfDigest.ReplaceAllString(name, "@") // Docker ignores the tag then.
	if last := name[strings.LastIndex(name, "/")+1:]; !strings.ContainsAny(last, ":@"+variable) {
		name += ":latest"
	}
	pattern := openTag.ReplaceAllString(regexp.QuoteMeta(name), "(:$1|@.*)") // One that has lost its tag only has a digest.
	if rest, ok := strings.CutPrefix(pattern, variable+"/"); ok {
		pattern = "(.*/)?" + rest // Docker leaves out its own registry.
	}
	return regexp.MustCompile("^" + strings.ReplaceAll(pattern, variable, ".*") + "$")
}

// changeOne returns the only part that can change so that the name becomes another one, and what
// it has to be then. ok is false if there are several of them, or none.
func changeOne(parts []part, image string) (index int, value string, ok bool) {
	for i := range parts {
		rest, starts := strings.CutPrefix(image, valueOf(parts[:i]))
		rest, ends := strings.CutSuffix(rest, valueOf(parts[i+1:]))
		if !starts || !ends || rest == "" {
			continue
		}
		if ok {
			return 0, "", false
		}
		index, value, ok = i, rest, true
	}
	return index, value, ok
}

// imageNode returns where the image of a service stands, or nil if it has none.
func (f *File) imageNode(service string) (*yaml.Node, error) {
	node, err := f.service(service)
	if err != nil {
		return nil, err
	}
	image := value(node, "image")
	if image != nil && image.Alias != nil {
		image = image.Alias
	}
	return image, nil
}

// ReplaceImages gives a Compose file other images, by the name of the old one, and leaves all other
// characters as they are. If the version of an image is the value of a variable, it changes that:
// the default in the file, or one of the values, which it then returns as well. values is nil if
// they stay. It returns an error if it is not clear what to change.
func ReplaceImages(text string, current map[string]string, images map[string]string) (compose string, values map[string]string, err error) {
	return replaceImages(text, current, images, "")
}

// replaceImages is ReplaceImages for only one service, or for all of them if only is empty.
func replaceImages(text string, current map[string]string, images map[string]string, only string) (compose string, values map[string]string, err error) {
	file, err := Parse(text)
	if err != nil {
		return "", nil, err
	}
	places := map[*yaml.Node]string{}
	replaced, variables := map[string]bool{}, map[string]bool{}
	wanted := map[string]string{} // what each service has to have in the end
	for _, name := range file.Services() {
		node, err := file.imageNode(name)
		if err != nil {
			return "", nil, err
		}
		if node == nil {
			continue
		}
		parts := partsOf(node.Value, current)
		old := valueOf(parts)
		image, ok := images[old]
		if !ok || only != "" && name != only {
			wanted[name] = old
			continue
		}
		wanted[name] = image
		if _, done := places[node]; done {
			continue
		}
		i, next, ok := changeOne(parts, image)
		if !ok {
			return "", nil, unclearImage(old)
		}
		replaced[old] = true
		switch changed := &parts[i]; {
		case changed.stored:
			if before, ok := values[changed.variable]; ok && before != next {
				return "", nil, unclearImage(old)
			}
			if values == nil {
				values = map[string]string{}
			}
			values[changed.variable], variables[changed.variable] = next, true
			continue
		case changed.variable != "":
			variables[changed.variable] = true
			changed.raw = strings.TrimSuffix(changed.raw, changed.value+"}") + next + "}"
		default:
			changed.raw = next
		}
		var raw strings.Builder
		for _, part := range parts {
			raw.WriteString(part.raw)
		}
		places[node] = raw.String()
	}
	for old := range images {
		if !replaced[old] {
			return "", nil, unclearImage(old)
		}
	}
	compose = file.replace(text, places)
	after := current
	if values != nil {
		after = maps.Clone(current)
		maps.Copy(after, values)
		values = after
	}
	if len(variables) > 0 {
		if err := checkImages(compose, after, wanted, variables, images); err != nil {
			return "", nil, err
		}
	}
	return compose, values, nil
}

// replace gives nodes of a file with a text other values, and leaves all other characters as they
// are if it can.
func (f *File) replace(text string, places map[*yaml.Node]string) string {
	lines, plain := strings.Split(text, "\n"), true
	// Those at the end of a line come first, so that the others stay where they are.
	for _, node := range slices.SortedFunc(maps.Keys(places), func(a, b *yaml.Node) int { return cmp.Compare(b.Column, a.Column) }) {
		line := []rune(lines[node.Line-1])
		before, after := string(line[:node.Column-1]), string(line[node.Column-1:])
		if node.Style == yaml.DoubleQuotedStyle || node.Style == yaml.SingleQuotedStyle {
			before, after = before+after[:1], after[1:]
		}
		if rest, ok := strings.CutPrefix(after, node.Value); ok {
			lines[node.Line-1] = before + places[node] + rest
		} else {
			plain = false // Such as a name with an anchor in front of it.
		}
	}
	if plain {
		return strings.Join(lines, "\n")
	}
	for node, value := range places {
		node.SetString(value)
	}
	return f.String()
}

// checkImages returns an error if a change of variables has given a service another image than the
// wanted one, or if something else in the file has one of them too.
func checkImages(compose string, values, wanted map[string]string, variables map[string]bool, images map[string]string) error {
	file, err := Parse(compose)
	if err != nil {
		return err
	}
	unclear := unclearImage(slices.Sorted(maps.Keys(images))[0])
	var items []*yaml.Node
	for name, image := range wanted {
		item, err := file.imageNode(name)
		if err != nil {
			return err
		}
		if item == nil || valueOf(partsOf(item.Value, values)) != image {
			return unclear
		}
		if image != "" {
			items = append(items, item)
		}
	}
	for _, item := range items {
		item.Value = "" // What is left is the rest of the file.
	}
	if slices.ContainsFunc(file.References(), func(r Reference) bool { return variables[r.Name] }) {
		return unclear
	}
	return nil
}

func unclearImage(image string) error {
	return fault.Newf("the compose.yaml makes the name %s of variables, and it is not clear which one to change. Change it there", image)
}
