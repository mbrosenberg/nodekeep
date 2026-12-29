package command

import (
	"bytes"
	"encoding/json"
	"net/url"
	"regexp"
	"slices"
	"strings"
)

// urlCredentials matches the credentials in a URL. They end at the last @ before
// the path, because a password may contain one.
var urlCredentials = regexp.MustCompile(`(://)[^/\s]+@`)

// queryCredentials matches the query parameters of a URL whose names suggest a
// credential, such as private_token or X-Amz-Signature.
var queryCredentials = regexp.MustCompile(`(?i)([?&][a-z0-9_.-]*(?:token|key|secret|passw|pass|pwd|auth|signature|sig|credential)[a-z0-9_.-]*=)[^&#\s'"]+`)

// cutCredentials matches the start of a URL at the end of a line that was cut:
// whatever follows the scheme could be the beginning of credentials.
var cutCredentials = regexp.MustCompile(`(://)[^/\s]+$`)

// hiddenValue replaces the value of a query parameter that looks like a
// credential.
const hiddenValue = "***"

// WithoutCredentials removes credentials from all URLs in text: the part before
// the @ of the host, and the values of query parameters that are named like a
// token, a key, or a password.
func WithoutCredentials(text string) string {
	text = urlCredentials.ReplaceAllString(text, "$1")
	if strings.ContainsAny(text, "?&") {
		text = queryCredentials.ReplaceAllString(text, "${1}"+hiddenValue)
	}
	return text
}

// Redactor removes secret values from text that leaves the agent. A nil Redactor
// knows no values and removes the credentials of URLs only.
type Redactor struct {
	mark string
	// key is the length of the keys of index.
	key int
	// index holds every form of every value in lower case, by its first key
	// bytes, longer ones first.
	index map[string][]string
}

// NewRedactor returns a Redactor that replaces values with mark. Values shorter
// than minBytes are left out: replacing them would destroy the text.
//
// A value is also found in the forms in which programs print it: escaped for
// JSON, percent-encoded, decoded, and in another case.
func NewRedactor(mark string, minBytes int, values ...string) *Redactor {
	minBytes = max(minBytes, 1)
	r := &Redactor{mark: mark, key: minBytes, index: map[string][]string{}}
	seen := map[string]bool{}
	var all []string
	for _, value := range values {
		for _, form := range forms(value) {
			form = lowerASCII(form)
			if len(form) >= minBytes && !seen[form] {
				seen[form] = true
				all = append(all, form)
				r.key = min(r.key, len(form))
			}
		}
	}
	// Longer ones first, because one may be the start of another.
	slices.SortFunc(all, func(a, b string) int { return len(b) - len(a) })
	for _, form := range all {
		r.index[form[:r.key]] = append(r.index[form[:r.key]], form)
	}
	return r
}

// forms returns value as programs may print it.
func forms(value string) []string {
	all := []string{value, url.QueryEscape(value), url.PathEscape(value)}
	if decoded, err := url.PathUnescape(value); err == nil {
		all = append(all, decoded)
	}
	if decoded, err := url.QueryUnescape(value); err == nil {
		all = append(all, decoded)
	}
	for _, html := range []bool{true, false} {
		var escaped bytes.Buffer
		encoder := json.NewEncoder(&escaped)
		encoder.SetEscapeHTML(html)
		if encoder.Encode(value) == nil {
			text := strings.TrimSuffix(escaped.String(), "\n")
			all = append(all, strings.TrimSuffix(strings.TrimPrefix(text, `"`), `"`))
		}
	}
	return all
}

// lowerASCII is like strings.ToLower for ASCII letters only, so that every byte
// keeps its place.
func lowerASCII(text string) string {
	if strings.IndexFunc(text, func(r rune) bool { return 'A' <= r && r <= 'Z' }) < 0 {
		return text
	}
	lower := []byte(text)
	for i, b := range lower {
		if 'A' <= b && b <= 'Z' {
			lower[i] = b + 'a' - 'A'
		}
	}
	return string(lower)
}

// match returns the length of the longest value that text starts with.
func (r *Redactor) match(text string) int {
	if len(text) < r.key {
		return 0
	}
	for _, form := range r.index[text[:r.key]] {
		if strings.HasPrefix(text, form) {
			return len(form)
		}
	}
	return 0
}

// cutValue returns where the start of a value begins that reaches the end of
// text, or len(text) if there is none. A line that was cut may end like this.
func (r *Redactor) cutValue(text string) int {
	at := len(text)
	for _, bucket := range r.index {
		for _, form := range bucket {
			for length := min(len(form)-1, len(text)); length > len(text)-at; length-- {
				if strings.HasSuffix(text, form[:length]) {
					at = len(text) - length
					break
				}
			}
		}
	}
	return at
}

// Text returns text without the values, and without the credentials of URLs.
// Values that overlap are replaced as one. Text expects single lines as Stream
// and Output yield them: a line of the maximum length was cut, and loses the
// start of a value at its end as well.
func (r *Redactor) Text(text string) string {
	cut := len(text) >= maxOutputLine
	if r != nil && len(r.index) > 0 {
		text = r.values(text, cut)
	}
	if cut {
		text = cutCredentials.ReplaceAllString(text, "$1")
	}
	return WithoutCredentials(text)
}

func (r *Redactor) values(text string, cut bool) string {
	lower := lowerASCII(text)
	var clean strings.Builder
	// text[:written] is in clean, and text[from:to] is the value that was found
	// last. It grows while others overlap it.
	written, from, to := 0, -1, -1
	found := func(start, end int) {
		if from >= 0 && start <= to {
			to = max(to, end)
			return
		}
		if from >= 0 {
			clean.WriteString(text[written:from])
			clean.WriteString(r.mark)
			written = to
		}
		from, to = start, end
	}
	for i := 0; i+r.key <= len(lower); i++ {
		if length := r.match(lower[i:]); length > 0 {
			found(i, i+length)
		}
	}
	if cut {
		if at := r.cutValue(lower); at < len(lower) {
			found(at, len(lower))
		}
	}
	if from < 0 {
		return text
	}
	clean.WriteString(text[written:from])
	clean.WriteString(r.mark)
	clean.WriteString(text[to:])
	return clean.String()
}
