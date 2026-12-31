package command

import (
	"bytes"
	"encoding/base64"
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
			forms = append(forms, inBase64(line)...)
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

// inBase64 returns what Base64 makes of a text, also as a part of a longer one, such as the
// password in the header of a request. There, the text can begin at each of the three bytes that
// four characters stand for, and the first and last characters also depend on what is next to it.
func inBase64(text string) []string {
	var forms []string
	for _, encoding := range []*base64.Encoding{base64.StdEncoding, base64.URLEncoding} {
		forms = append(forms, encoding.EncodeToString([]byte(text)))
		for before := range 3 {
			whole := encoding.EncodeToString(append(make([]byte, before), text...))
			forms = append(forms, whole[(before*8+5)/6:(before+len(text))*8/6])
		}
	}
	return forms
}

// Clean returns a text without the secrets, and without credentials in addresses.
func (r Redactor) Clean(text string) string {
	return urlCredentials.ReplaceAllString(r.replacer.Replace(text), "$1")
}
