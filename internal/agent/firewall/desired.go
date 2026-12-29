package firewall

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io"

	"go.yaml.in/yaml/v3"

	"github.com/mbrosenberg/nodekeep/internal/yamlfile"
)

const (
	// fileVersion is the supported version of firewall.yaml.
	fileVersion = 1
	// maxFileBytes bounds the file, and maxRules its rules. Each rule is a
	// command of its own when it is applied.
	maxFileBytes = 64 << 10
	maxRules     = 200
)

// rawRule is a rule as the file writes it.
type rawRule struct {
	Port      string `yaml:"port"`
	Proto     string `yaml:"proto"`
	Action    string `yaml:"action"`
	Direction string `yaml:"direction"`
	Source    string `yaml:"source"`
	Interface string `yaml:"interface"`
	Comment   string `yaml:"comment"`
}

// ParseDesired reads firewall.yaml. It accepts nothing that it does not know:
// a key that is misspelled would otherwise be a rule that is missing.
//
// The errors are fit for users, and name the file by no more than the position
// in it. They never repeat its content.
func ParseDesired(content []byte) (Desired, error) {
	if len(content) > maxFileBytes {
		return Desired{}, errors.New("is too large")
	}
	var file struct {
		Version         int       `yaml:"version"`
		DefaultIncoming string    `yaml:"default_incoming"`
		DefaultOutgoing string    `yaml:"default_outgoing"`
		Rules           []rawRule `yaml:"rules"`
	}
	decoder := yaml.NewDecoder(bytes.NewReader(content))
	decoder.KnownFields(true)
	if err := decoder.Decode(&file); err != nil {
		return Desired{}, yamlfile.Error(err)
	}
	var rest yaml.Node
	if err := decoder.Decode(&rest); !errors.Is(err, io.EOF) {
		return Desired{}, errors.New("several YAML documents are not supported")
	}
	if file.Version != fileVersion {
		return Desired{}, fmt.Errorf("version must be %d", fileVersion)
	}
	if len(file.Rules) > maxRules {
		return Desired{}, fmt.Errorf("more than %d rules are not supported", maxRules)
	}

	desired := Desired{
		DefaultIncoming: Action(cmp.Or(file.DefaultIncoming, string(Deny))),
		DefaultOutgoing: Action(cmp.Or(file.DefaultOutgoing, string(Allow))),
	}
	if !validDefault(desired.DefaultIncoming) {
		return Desired{}, errors.New("default_incoming must be allow, deny, or reject")
	}
	if !validDefault(desired.DefaultOutgoing) {
		return Desired{}, errors.New("default_outgoing must be allow, deny, or reject")
	}
	// The rules by what they are about, and by what they do with it.
	matches, keys := map[string]int{}, map[string]int{}
	for i, raw := range file.Rules {
		number := i + 1
		rule, err := raw.rule()
		if err != nil {
			return Desired{}, fmt.Errorf("rule %d: %w", number, err)
		}
		if first, ok := keys[rule.key()]; ok {
			return Desired{}, fmt.Errorf("rule %d repeats rule %d", number, first)
		}
		// UFW keeps one rule for the same connections, so one of the two would never
		// be in effect, and the firewall would never match the file.
		if first, ok := matches[rule.match()]; ok {
			return Desired{}, fmt.Errorf("rule %d is about the same connections as rule %d, with another action", number, first)
		}
		keys[rule.key()], matches[rule.match()] = number, number
		desired.Rules = append(desired.Rules, rule)
	}
	return desired, nil
}

// rule checks a rule of the file, and returns it in the spelling that rules are
// compared in.
func (raw rawRule) rule() (Rule, error) {
	rule := Rule{
		Managed: true, Action: Action(raw.Action), Direction: Direction(cmp.Or(raw.Direction, string(In))),
		Protocol: raw.Proto, Interface: raw.Interface, Comment: raw.Comment,
	}
	switch rule.Action {
	case Allow, Deny, Reject, Limit:
	default:
		return Rule{}, errors.New("the action must be allow, deny, reject, or limit")
	}
	if rule.Direction != In && rule.Direction != Out {
		return Rule{}, errors.New("the direction must be in or out")
	}
	if rule.Action == Limit && rule.Direction == Out {
		return Rule{}, errors.New("limit is for incoming connections only")
	}
	if rule.Protocol != "" && rule.Protocol != "tcp" && rule.Protocol != "udp" {
		return Rule{}, errors.New("the protocol must be tcp or udp")
	}
	var err error
	if raw.Port != "" {
		if rule.Port, err = canonicalPorts(raw.Port); err != nil {
			return Rule{}, err
		}
		if !single(rule.Port) && rule.Protocol == "" {
			return Rule{}, errors.New("a range or a list of ports needs a protocol")
		}
	}
	if raw.Source != "" && raw.Source != "any" {
		if rule.Source, err = canonicalSource(raw.Source); err != nil {
			return Rule{}, err
		}
	}
	if rule.Interface != "" && !validInterface.MatchString(rule.Interface) {
		return Rule{}, errors.New("the interface must be the name of a network interface, of up to 15 letters, digits, periods, hyphens, and underscores")
	}
	if rule.Comment != "" && !validComment.MatchString(rule.Comment) {
		return Rule{}, errors.New("the comment starts with a letter or a digit, and consists of up to 64 letters, digits, spaces, and the characters ._:/()+-")
	}
	// UFW would take such a word for a part of the rule, and refuse the command
	// in the middle of an apply.
	if reserved(rule.Interface) {
		return Rule{}, errors.New("the interface cannot be a word that ufw reads as a part of a rule, such as in, out, or log")
	}
	if reserved(rule.Comment) {
		return Rule{}, errors.New("the comment cannot be a single word that ufw reads as a part of a rule, such as in, out, or log")
	}
	if rule.Port == "" && rule.Source == "" && rule.Interface == "" {
		return Rule{}, errors.New("a rule needs a port, a source, or an interface, because the defaults decide about everything else")
	}
	return rule, nil
}
