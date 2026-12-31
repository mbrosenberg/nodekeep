package playbook

import (
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

const secretLookup = Collection + ".secret"

var (
	// secretCall is the beginning of a lookup of secrets.
	secretCall = regexp.MustCompile(`\b(?:lookup|query|q)\s*\(\s*(?:'nodekeep\.core\.secret'|"nodekeep\.core\.secret")`)
	// secretMention is the name of the lookup where a text can use it.
	secretMention = regexp.MustCompile(`['"]nodekeep\.core\.secret['"]`)
	// secretTerm is the next value of a lookup, if it is written out, and otherOption what
	// follows after the last one.
	secretTerm  = regexp.MustCompile(`^\s*,\s*(?:'([^'\\]*)'|"([^"\\]*)")\s*([,)])`)
	otherOption = regexp.MustCompile(`^\s*,\s*[A-Za-z_]\w*\s*=[^=]`)
	validSecret = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_./@-]*/[A-Za-z0-9_.-]+$`)
)

// findSecrets finds the secrets that a playbook reads. The agent gives it no other ones if it is
// from GitHub, so what this function does not see is safe.
func (p *Playbook) findSecrets(node *yaml.Node) {
	add := func(name string) {
		if !validSecret.MatchString(name) {
			p.ComputesSecrets = true
		} else if i, found := slices.BinarySearch(p.Secrets, name); !found {
			p.Secrets = slices.Insert(p.Secrets, i, name)
		}
	}
	if node.Kind == yaml.ScalarNode {
		calls := secretCall.FindAllStringIndex(node.Value, -1)
		if len(calls) < len(secretMention.FindAllStringIndex(node.Value, -1)) {
			p.ComputesSecrets = true
		}
		for _, call := range calls {
			rest := node.Value[call[1]:]
			for !strings.HasPrefix(rest, ")") && !otherOption.MatchString(rest) {
				term := secretTerm.FindStringSubmatchIndex(rest)
				if term == nil {
					p.ComputesSecrets = true
					break
				}
				found := secretTerm.FindStringSubmatch(rest)
				add(found[1] + found[2])
				rest = rest[term[6]:] // From the comma or the bracket after it.
			}
		}
	}
	for i, part := range node.Content {
		if node.Kind == yaml.MappingNode && i%2 == 0 && part.Value == "with_"+secretLookup {
			terms := node.Content[i+1]
			if terms.Kind == yaml.AliasNode {
				terms = terms.Alias
			}
			list := []*yaml.Node{terms}
			if terms.Kind == yaml.SequenceNode {
				list = terms.Content
			}
			for _, term := range list {
				add(term.Value)
			}
		}
		p.findSecrets(part)
	}
}
