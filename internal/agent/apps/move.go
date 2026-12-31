package apps

import (
	"cmp"
	"maps"
	"path"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
)

// DatabaseMove is what changes in a Compose file if a database gets another version, which starts
// with a volume of its own.
type DatabaseMove struct {
	Service string
	// Image is the new one, and Before that of today.
	Image, Before string
	// From is where the data of today is mounted, and To where that of the new version is.
	From, To string
	// Volume is what the file calls the volume of today. It is empty if the data is in a folder.
	Volume string
	// Rename returns the name of the new volume for the one of a volume of today.
	Rename func(string) string
}

// Move returns a Compose file with the new version of a database, and what the file calls the new
// volume. The old volume is not in the file any more, but it stays on the node. current are the
// secrets of the app, which stay as they are.
func (m DatabaseMove) Move(text string, current map[string]string) (compose, volume string, err error) {
	text, values, err := replaceImages(text, current, map[string]string{m.Before: m.Image}, m.Service)
	if err != nil {
		return "", "", err
	}
	if values != nil {
		return "", "", fault.New("the version of its image is in Secrets. Write it into the compose.yaml first")
	}
	file, err := Parse(text)
	if err != nil {
		return "", "", err
	}
	service, err := file.service(m.Service)
	if err != nil {
		return "", "", err
	}
	item := mountAt(value(service, "volumes"), m.From, current)
	if item == nil {
		return "", "", fault.Newf("the compose.yaml does not say clearly what %s mounts at %s. Name a volume there", m.Service, m.From)
	}
	volume = m.Rename(cmp.Or(m.Volume, m.Service))
	declared := value(file.root.Content[0], "volumes")
	if value(declared, volume) != nil {
		return "", "", fault.Newf("the compose.yaml has a volume %s already", volume)
	}
	if m.Volume == "" {
		*item = *scalar(volume + ":" + m.To)
		if declared == nil {
			declared = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
			set(file.root.Content[0], "volumes", declared)
		}
		set(declared, volume, &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Style: yaml.FlowStyle})
		return file.String(), volume, nil
	}
	places := map[*yaml.Node]string{}
	if item.Kind == yaml.ScalarNode {
		source, rest, _ := strings.Cut(item.Value, ":")
		target, options, more := strings.Cut(rest, ":")
		if source != m.Volume || strings.Contains(target, "$") {
			return "", "", unclearVolume(m.Volume)
		}
		places[item] = volume + ":" + m.To
		if more {
			places[item] += ":" + options
		}
	} else {
		source, target := value(item, "source"), value(item, "target")
		if source == nil {
			source = value(item, "src")
		}
		if target == nil {
			target = cmp.Or(value(item, "destination"), value(item, "dst"))
		}
		if source == nil || target == nil || source.Value != m.Volume || strings.Contains(target.Value, "$") {
			return "", "", unclearVolume(m.Volume)
		}
		places[source], places[target] = volume, m.To
	}
	i := -1
	if declared != nil {
		i = find(declared, m.Volume)
	}
	if i < 0 {
		return "", "", unclearVolume(m.Volume)
	}
	places[declared.Content[i]] = volume
	if name := value(declared.Content[i+1], "name"); name != nil {
		if strings.Contains(name.Value, "$") {
			return "", "", unclearVolume(m.Volume)
		}
		places[name] = m.Rename(name.Value)
	}
	// What stays the same needs no place, and can have an anchor.
	maps.DeleteFunc(places, func(node *yaml.Node, value string) bool { return node.Value == value })
	return file.replace(text, places), volume, nil
}

func unclearVolume(volume string) error {
	return fault.Newf("the compose.yaml makes the volume %s of variables. Write its name and its folder there as they are", volume)
}

// mountAt returns what a list of volumes has for a folder in the container, or nil.
func mountAt(list *yaml.Node, folder string, values map[string]string) *yaml.Node {
	if list != nil && list.Alias != nil {
		list = list.Alias
	}
	if list == nil || list.Kind != yaml.SequenceNode {
		return nil
	}
	for _, item := range list.Content {
		if item.Alias != nil {
			item = item.Alias
		}
		var target string
		if item.Kind == yaml.ScalarNode {
			// A folder of the node has no colon either, because Compose could not read it then.
			parts := strings.Split(valueOf(partsOf(item.Value, values)), ":")
			if len(parts) < 2 {
				continue
			}
			target = parts[1]
		} else {
			for _, key := range []string{"target", "destination", "dst"} {
				if node := value(item, key); node != nil {
					target = valueOf(partsOf(node.Value, values))
				}
			}
		}
		if target != "" && path.Clean(target) == folder {
			return item
		}
	}
	return nil
}
