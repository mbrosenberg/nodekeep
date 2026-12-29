package gitops

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/mbrosenberg/nodekeep/internal/agent/command"
)

const (
	// maxValueBytes bounds a single value after its variables were replaced.
	maxValueBytes = 64 << 10
	// maxExpandedBytes bounds all such values of a stack together, and all values
	// that its .env files define.
	maxExpandedBytes = 4 << 20
	// maxNesting bounds variables within the argument of another one.
	maxNesting = 8
	// maxVariables bounds the variables that the files of a stack define.
	maxVariables = 10_000
	// maxNameBytes bounds the name of a variable.
	maxNameBytes = 256
	// maxSecretLines bounds the lines of all values that are kept out of logs.
	maxSecretLines = 20_000
)

// lookup returns the value of a variable and whether it is set.
type lookup func(name string) (string, bool)

var (
	errInterpolation = errors.New("invalid use of $; write $$ for a literal dollar sign")
	errBraces        = errors.New("braces within ${…} are not supported, because Compose pairs them in its own way")
	errValueSize     = fmt.Errorf("a value is longer than %d KiB once its variables are replaced", maxValueBytes>>10)
	errExpandedSize  = fmt.Errorf("the values of the variables are longer than %d MiB together", maxExpandedBytes>>20)
	errNesting       = fmt.Errorf("variables are nested more than %d levels deep", maxNesting)
	errVariables     = fmt.Errorf("more than %d variables are not supported", maxVariables)
	errSecretLines   = fmt.Errorf("variables whose values have more than %d lines together are not supported", maxSecretLines)
)

// limits bounds what reading one stack may cost. Whoever can push to the
// repository chooses its content, and the agent reads it for every status
// request, long before an administrator has reviewed anything.
type limits struct {
	// expanded is how many more bytes values may grow to, variables how many more
	// of them files may define, ports how many more may be published, and
	// secretLines how many more lines of values may be kept out of logs.
	expanded, variables, ports, secretLines int
}

func newLimits() *limits {
	return &limits{expanded: maxExpandedBytes, variables: maxVariables, ports: maxPorts, secretLines: maxSecretLines}
}

// value counts a value of the given length.
func (l *limits) value(length int) error {
	if l.expanded -= length; l.expanded < 0 {
		return errExpandedSize
	}
	return nil
}

// variable counts one more variable.
func (l *limits) variable() error {
	if l.variables--; l.variables < 0 {
		return errVariables
	}
	return nil
}

// reservedVariable reports whether the agent or Compose itself gives name a
// value that the files of a stack do not contain: the address of the engine, the
// working directory, the name of the project, and what the Docker CLI adds for
// its plugins.
func reservedVariable(name string) bool {
	return name == "PWD" || strings.HasPrefix(name, "DOCKER_") || strings.HasPrefix(name, "COMPOSE_") || strings.HasPrefix(name, "OTEL_")
}

// agentVariable reports whether Compose takes name from its own environment
// instead of the files of the stack. A stack cannot use such a variable: its
// value is not in the repository, so a review could not tell what it becomes,
// and it may be a credential of the agent, such as the password of a proxy.
func agentVariable(name string) bool { return reservedVariable(name) || command.IsPassed(name) }

func isNameStart(b byte) bool {
	return b == '_' || (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

// variableName returns the name at the start of text, or an empty string.
func variableName(text string) string {
	end := 0
	for end < len(text) && (isNameStart(text[end]) || (end > 0 && text[end] >= '0' && text[end] <= '9')) {
		end++
	}
	return text[:end]
}

// expander replaces variables the way Compose does: $NAME, ${NAME}, and the
// forms with a default (-), an error (?), and an alternative (+). Unset
// variables become empty. Errors name variables, but contain no values.
type expander struct {
	get lookup
	// lenient keeps a dollar sign that starts nothing, as Compose does. Without
	// it, such a sign is an error, which is safer where people write by hand.
	lenient bool
	// limits bounds the result, unless it is nil.
	limits *limits
}

// expand is a strict expander without limits.
func expand(text string, get lookup) (string, error) { return expander{get: get}.expand(text) }

// expand returns text with its variables replaced, and counts the result.
func (x expander) expand(text string) (string, error) {
	value, err := x.replace(text, 0)
	if err != nil {
		return "", err
	}
	if x.limits != nil {
		if err := x.limits.value(len(value)); err != nil {
			return "", err
		}
	}
	return value, nil
}

// value returns the value of a variable.
func (x expander) value(name string) (string, bool, error) {
	if agentVariable(name) {
		return "", false, fmt.Errorf("the variable %s belongs to the agent or to Compose, and a stack cannot use it", name)
	}
	value, set := x.get(name)
	return value, set, nil
}

func (x expander) replace(text string, depth int) (string, error) {
	if depth > maxNesting {
		return "", errNesting
	}
	var out strings.Builder
	write := func(value string) error {
		if out.Len()+len(value) > maxValueBytes {
			return errValueSize
		}
		out.WriteString(value)
		return nil
	}
	for {
		before, rest, found := strings.Cut(text, "$")
		if err := write(before); err != nil {
			return "", err
		}
		if !found {
			return out.String(), nil
		}
		value := ""
		switch {
		case strings.HasPrefix(rest, "$"):
			value, text = "$", rest[1:]
		case strings.HasPrefix(rest, "{"):
			end, err := closingBrace(rest)
			if err != nil {
				return "", err
			}
			if value, err = x.braces(rest[1:end], depth); err != nil {
				return "", err
			}
			text = rest[end+1:]
		default:
			name := variableName(rest)
			switch {
			case name != "":
				var err error
				if value, _, err = x.value(name); err != nil {
					return "", err
				}
			case x.lenient:
				value = "$"
			default:
				return "", errInterpolation
			}
			text = rest[len(name):]
		}
		if err := write(value); err != nil {
			return "", err
		}
	}
}

// closingBrace returns the index of the brace that closes the one at the start
// of text. Within, a brace may only open another variable: Compose pairs other
// braces in a way of its own, and Nodekeep would read something else.
func closingBrace(text string) (int, error) {
	depth := 0
	for i := range len(text) {
		switch text[i] {
		case '{':
			if i > 0 && text[i-1] != '$' {
				return 0, errBraces
			}
			depth++
		case '}':
			if depth--; depth == 0 {
				return i, nil
			}
		}
	}
	return 0, errInterpolation
}

func (x expander) braces(expression string, depth int) (string, error) {
	name := variableName(expression)
	if name == "" {
		return "", errInterpolation
	}
	value, set, err := x.value(name)
	if err != nil {
		return "", err
	}
	operator := expression[len(name):]
	if operator == "" {
		return value, nil
	}
	// With a colon, an empty variable counts as unset.
	if rest, ok := strings.CutPrefix(operator, ":"); ok {
		operator, set = rest, set && value != ""
	}
	if operator == "" {
		return "", errInterpolation
	}
	switch argument := operator[1:]; operator[0] {
	case '-':
		if set {
			return value, nil
		}
		return x.replace(argument, depth+1)
	case '+':
		if !set {
			return "", nil
		}
		return x.replace(argument, depth+1)
	case '?':
		if set {
			return value, nil
		}
		return "", fmt.Errorf("the required variable %s is not set", name)
	}
	return "", errInterpolation
}

// escapeSequence matches what Compose replaces in double quotes.
var escapeSequence = regexp.MustCompile(`\\(?:[abcfnrtv$"\\]|0\d{0,3})`)

// unquote returns the value of text, which was enclosed in quote, the way Compose
// reads it. Variables are not replaced yet.
func unquote(text string, quote byte) string {
	var out strings.Builder
	for i := 0; i < len(text); i++ {
		if text[i] == '\\' && i+1 < len(text) {
			if i++; text[i] != quote {
				out.WriteByte('\\')
			}
		}
		out.WriteByte(text[i])
	}
	if quote == '\'' {
		return out.String()
	}
	return escapeSequence.ReplaceAllStringFunc(out.String(), func(sequence string) string {
		if sequence == `\$` {
			return "$$" // a literal dollar sign for expand
		}
		// Go writes octal numbers without the leading zero.
		sequence = strings.Replace(sequence, `\0`, `\`, 1)
		char, _, _, err := strconv.UnquoteChar(sequence, '"')
		if err != nil {
			return sequence
		}
		return string(char)
	})
}

// byteOrderMark starts some files that were written on Windows.
const byteOrderMark = "\uFEFF"

// errByteOrderMark rejects a file that starts with a byte order mark. Not every
// version of Compose removes it, so the first line would define one variable
// for some and another for others, and people who review the file do not see
// the mark.
var errByteOrderMark = errors.New("starts with a byte order mark; save the file without one")

// isBlank reports whether Compose skips r within a line.
func isBlank(r rune) bool {
	switch r {
	case '\t', '\v', '\f', '\r', ' ', 0x85, 0xA0:
		return true
	}
	return false
}

// parseEnvFile reads the format of .env files without limits. See envFileParser.
func parseEnvFile(text string, get lookup) (map[string]string, error) {
	return envFileParser{get: get}.parse(text)
}

// envFileParser reads the format of .env files, statement by statement, as
// Compose does. Variables without a value are taken from get, and left out if
// they are not set there either. As in Compose, get takes precedence over
// earlier lines. A value that cannot be read is an error: Compose would not
// start the stack either, or would read it differently.
type envFileParser struct {
	get    lookup
	limits *limits
}

func (p envFileParser) parse(text string) (map[string]string, error) {
	if strings.HasPrefix(text, byteOrderMark) {
		return nil, errByteOrderMark
	}
	values := map[string]string{}
	inFile := func(name string) (string, bool) {
		if value, ok := p.get(name); ok {
			return value, true
		}
		value, ok := values[name]
		return value, ok
	}
	set := func(name, value string) error {
		if _, known := values[name]; !known && p.limits != nil {
			if err := p.limits.variable(); err != nil {
				return err
			}
		}
		values[name] = value
		return nil
	}
	// Compose keeps a dollar sign that starts nothing in these files.
	variables := expander{get: inFile, lenient: true, limits: p.limits}
	line := 1
	// skip moves on by count bytes, and counts their lines.
	skip := func(count int) {
		line += strings.Count(text[:count], "\n")
		text = text[count:]
	}
	for {
		skip(len(text) - len(strings.TrimLeftFunc(text, unicode.IsSpace)))
		if text == "" {
			return values, nil
		}
		start := line
		if text[0] == '#' {
			skip(max(strings.IndexByte(text, '\n'), 0))
			if text[0] == '#' {
				return values, nil // a comment without a line break ends the file
			}
			continue
		}
		if rest, ok := strings.CutPrefix(text, "export"); ok && rest != "" && strings.ContainsRune("\t\n\f\r ", rune(rest[0])) {
			text = strings.TrimLeftFunc(rest, isBlank)
		}
		end := strings.IndexAny(text, "=:\n")
		name, assigned := text, false
		if end >= 0 {
			name, assigned = text[:end], text[end] != '\n'
		}
		name = strings.TrimRightFunc(name, unicode.IsSpace)
		if !validVariableName(name) {
			return nil, fmt.Errorf("line %d is not a variable", start)
		}
		if !assigned {
			skip(len(name))
			if err := inheritable(name); err != nil {
				return nil, fmt.Errorf("line %d: %w", start, err)
			}
			if inherited, ok := inFile(name); ok {
				if err := set(name, inherited); err != nil {
					return nil, err
				}
			}
			continue
		}
		skip(end + 1)
		text = strings.TrimLeftFunc(text, isBlank)
		var value string
		expand := true
		if text != "" && (text[0] == '"' || text[0] == '\'') {
			quote := text[0]
			end := closingQuote(text[1:], quote)
			if end < 0 {
				return nil, fmt.Errorf("the quote on line %d is not closed", start)
			}
			value, expand = unquote(text[1:1+end], quote), quote == '"'
			// What follows the quote is the next statement, even on the same line.
			skip(end + 2)
		} else {
			raw, _, _ := strings.Cut(text, "\n")
			skip(len(raw))
			raw, _, _ = strings.Cut(raw, " #")
			value = strings.TrimRightFunc(raw, unicode.IsSpace)
		}
		if expand {
			var err error
			if value, err = variables.expand(value); err != nil {
				return nil, fmt.Errorf("line %d: %w", start, err)
			}
		} else if p.limits != nil {
			if err := p.limits.value(len(value)); err != nil {
				return nil, err
			}
		}
		if err := set(name, value); err != nil {
			return nil, err
		}
	}
}

// inheritable reports whether a stack can pass the variable name of the agent on
// to a container without giving it a value. The agent knows what Compose makes
// of its own variables, but not of those that Compose or the Docker CLI add.
func inheritable(name string) error {
	if reservedVariable(name) && !command.IsPassed(name) {
		return fmt.Errorf("the variable %s belongs to Compose, and a stack cannot pass it on without a value", name)
	}
	return nil
}

// validVariableName reports whether Compose accepts name in an .env file, and
// whether it is fit to be shown.
func validVariableName(name string) bool {
	if name == "" || len(name) > maxNameBytes {
		return false
	}
	for _, r := range name {
		if !unicode.IsLetter(r) && !unicode.IsNumber(r) && !strings.ContainsRune("_.-[]", r) {
			return false
		}
	}
	return utf8.ValidString(name)
}

// closingQuote returns the index of the first quote in text that is not escaped,
// or -1. Compose knows escaped quotes of both kinds.
func closingQuote(text string, quote byte) int {
	for i := 0; i < len(text); i++ {
		switch {
		case text[i] == '\\':
			i++
		case text[i] == quote:
			return i
		}
	}
	return -1
}
