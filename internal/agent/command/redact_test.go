package command

import (
	"encoding/base64"
	"strings"
	"testing"
)

func TestRedactor(t *testing.T) {
	const secret = `p&ss "word"/?`
	redactor := NewRedactor([]string{secret, "abc", "first line\nsecond line"})
	for text, want := range map[string]string{
		"the password is " + secret + ".":                        "the password is ***.",
		"GET /?key=p%26ss+%22word%22%2F%3F":                      "GET /?key=***",
		`{"password":"p&ss \"word\"/?"}`:                         `{"password":"***"}`,
		"cannot open postgres://photos:something@db:5432/photos": "cannot open postgres://db:5432/photos",
		"second line": "***",
		"abc":         "abc", // Too short to hide.
	} {
		if got := redactor.Clean(text); got != want {
			t.Errorf("Clean(%q) = %q, want %q", text, got, want)
		}
	}
}

// The password can be a part of what a program encodes, and each part has another beginning.
func TestRedactorBase64(t *testing.T) {
	const secret = "fake-p\xffssw\xfard-1"
	redactor := NewRedactor([]string{secret})
	for _, encoding := range []*base64.Encoding{base64.StdEncoding, base64.URLEncoding, base64.RawStdEncoding} {
		for _, before := range []string{"", "a:", "ab:", "alex:", "photos:"} {
			for _, after := range []string{"", "@", "@d", "@db"} {
				got := redactor.Clean("Basic " + encoding.EncodeToString([]byte(before+secret+after)))
				// What is left can tell a few bits of the first and the last letter.
				_, rest, ok := strings.Cut(got, hidden)
				if !ok || strings.Contains(rest, hidden) || len(got) > len("Basic ")+len(hidden)+(len(before)+len(after))*2+6 {
					t.Errorf("%q between %q and %q is %q", secret, before, after, got)
				}
			}
		}
	}
}
