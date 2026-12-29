package gitops

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// lookup returns the value of a variable and whether it is set.
type lookup func(name string) (string, bool)

var errInterpolation = errors.New("invalid use of $; write $$ for a literal dollar sign")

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

// expand replaces variables the way Compose does: $NAME, ${NAME}, and the forms
// with a default (-), an error (?), and an alternative (+). Unset variables
// become empty. Errors name variables, but contain no values.
func expand(text string, get lookup) (string, error) {
	var out strings.Builder
	for {
		before, rest, found := strings.Cut(text, "$")
		out.WriteString(before)
		if !found {
			return out.String(), nil
		}
		switch {
		case strings.HasPrefix(rest, "$"):
			out.WriteByte('$')
			text = rest[1:]
		case strings.HasPrefix(rest, "{"):
			end := closingBrace(rest)
			if end < 0 {
				return "", errInterpolation
			}
			value, err := expandBraces(rest[1:end], get)
			if err != nil {
				return "", err
			}
			out.WriteString(value)
			text = rest[end+1:]
		default:
			name := variableName(rest)
			if name == "" {
				return "", errInterpolation
			}
			value, _ := get(name)
			out.WriteString(value)
			text = rest[len(name):]
		}
	}
}

// closingBrace returns the index of the brace that closes the one at the start
// of text, or -1.
func closingBrace(text string) int {
	depth := 0
	for i := range len(text) {
		switch text[i] {
		case '{':
			depth++
		case '}':
			if depth--; depth == 0 {
				return i
			}
		}
	}
	return -1
}

func expandBraces(expression string, get lookup) (string, error) {
	name := variableName(expression)
	if name == "" {
		return "", errInterpolation
	}
	value, set := get(name)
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
		return expand(argument, get)
	case '+':
		if !set {
			return "", nil
		}
		return expand(argument, get)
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

// parseEnvFile reads the format of .env files. Variables without a value are
// taken from get, and left out if they are not set there either. As in Compose,
// get takes precedence over earlier lines.
func parseEnvFile(text string, get lookup) (map[string]string, error) {
	values := map[string]string{}
	inFile := func(name string) (string, bool) {
		if value, ok := get(name); ok {
			return value, true
		}
		value, ok := values[name]
		return value, ok
	}
	for number := 1; text != ""; number++ {
		var line string
		line, text, _ = strings.Cut(text, "\n")
		line = strings.TrimSpace(line)
		if line == "" || line[0] == '#' {
			continue
		}
		name, value, assigned := strings.TrimPrefix(line, "export "), "", false
		// Compose accepts the notation of YAML as well.
		if end := strings.IndexAny(name, "=:"); end >= 0 {
			name, value, assigned = name[:end], name[end+1:], true
		}
		name = strings.TrimSpace(name)
		if name == "" || strings.ContainsAny(name, " \t\"'") {
			return nil, fmt.Errorf("line %d is not a variable", number)
		}
		if !assigned {
			if inherited, ok := inFile(name); ok {
				values[name] = inherited
			}
			continue
		}
		value = strings.TrimSpace(value)
		if value != "" && (value[0] == '"' || value[0] == '\'') {
			quote, body := value[0], value[1:]
			end := closingQuote(body, quote)
			for start := number; end < 0; number++ {
				// A quoted value may continue on the next line.
				if text == "" {
					return nil, fmt.Errorf("the quote on line %d is not closed", start)
				}
				line, text, _ = strings.Cut(text, "\n")
				body += "\n" + line
				end = closingQuote(body, quote)
			}
			if value = unquote(body[:end], quote); quote == '\'' {
				values[name] = value
				continue
			}
		} else if comment := strings.Index(value, " #"); comment >= 0 {
			value = strings.TrimSpace(value[:comment])
		}
		// A value that cannot be expanded is Compose's to complain about.
		if expanded, err := expand(value, inFile); err == nil {
			value = expanded
		}
		values[name] = value
	}
	return values, nil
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
