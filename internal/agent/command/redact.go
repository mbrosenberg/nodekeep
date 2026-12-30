package command

import (
	"bytes"
	"encoding/json"
	"net/url"
	"regexp"
	"slices"
	"strings"
)

const (
	hidden = "***"
	// minSecret is the length from which a value is hidden. Hiding shorter ones would
	// make the text unreadable, and tell what they are.
	minSecret = 5
)

// urlCredentials matches the credentials in a URL. They end at the last @ before the
// path, because a password may contain one.
var urlCredentials = regexp.MustCompile(`(://)[^/\s]+@`)

// Redactor hides secrets in the output of a program.
type Redactor struct{ replacer *strings.Replacer }

// NewRedactor returns a redactor for some secrets. Each line of them is one.
func NewRedactor(secrets []string) Redactor {
	var forms []string
	for _, secret := range secrets {
		for _, line := range strings.Split(secret, "\n") {
			if line = strings.TrimSpace(line); len(line) < minSecret {
				continue
			}
			forms = append(forms, line, strings.Join(strings.Fields(line), " "), inJSON(line, true), inJSON(line, false), url.QueryEscape(line), url.PathEscape(line))
		}
	}
	// Longer ones first, because one may be the start of another.
	slices.SortFunc(forms, func(a, b string) int { return len(b) - len(a) })
	var pairs []string
	for _, form := range slices.Compact(forms) {
		pairs = append(pairs, form, hidden)
	}
	return Redactor{strings.NewReplacer(pairs...)}
}

// inJSON returns a text as it is between the quotes of JSON. Go writes <, >, and & in another
// way there than most programs.
func inJSON(text string, html bool) string {
	var quoted bytes.Buffer
	encoder := json.NewEncoder(&quoted)
	encoder.SetEscapeHTML(html)
	_ = encoder.Encode(text) // a string can always be encoded
	return strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(quoted.String()), `"`), `"`)
}

// Clean returns a text without the secrets, and without credentials in addresses.
func (r Redactor) Clean(text string) string {
	return urlCredentials.ReplaceAllString(r.replacer.Replace(text), "$1")
}
