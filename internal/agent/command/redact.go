package command

import (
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

// redactor hides secrets in the output of a program.
type redactor struct{ replacer *strings.Replacer }

func newRedactor(secrets []string) redactor {
	var forms []string
	for _, secret := range secrets {
		for _, line := range strings.Split(secret, "\n") {
			if line = strings.TrimSpace(line); len(line) < minSecret {
				continue
			}
			quoted, _ := json.Marshal(line) // a string can always be encoded
			forms = append(forms, line, strings.Trim(string(quoted), `"`), url.QueryEscape(line), url.PathEscape(line))
		}
	}
	// Longer ones first, because one may be the start of another.
	slices.SortFunc(forms, func(a, b string) int { return len(b) - len(a) })
	var pairs []string
	for _, form := range slices.Compact(forms) {
		pairs = append(pairs, form, hidden)
	}
	return redactor{strings.NewReplacer(pairs...)}
}

func (r redactor) clean(text string) string {
	return urlCredentials.ReplaceAllString(r.replacer.Replace(text), "$1")
}
