package runs

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestJSON checks that clients of the first version of the API find what they
// know.
func TestJSON(t *testing.T) {
	data, err := json.Marshal(Run{ID: "1", Actor: "alex@example.com", AgentRunID: "hidden"})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"actor":"alex@example.com"`, `"initiator":"alex@example.com"`, `"finished_at":null`} {
		if !strings.Contains(string(data), want) {
			t.Errorf("JSON lacks %s: %s", want, data)
		}
	}
	if strings.Contains(string(data), "hidden") {
		t.Errorf("JSON contains the ID of the agent: %s", data)
	}
}

func TestCleanTextRemovesWhatCannotBeSeen(t *testing.T) {
	for text, want := range map[string]string{
		"plain text":                        "plain text",
		"two\nlines\r\n":                    "two lines",
		"\x1b[31mred\x1b[0m":                "red",
		"bell\a and escape \x1b]0;title":    "bell  and escape  ]0;title",
		"reversed \u202egnp.exe":            "reversed  gnp.exe",
		"isolate \u2066a\u2069":             "isolate  a",
		"zero\u200bwidth":                   "zero width",
		"line\u2028separator\u2029 end":     "line separator  end",
		"byte order mark \ufeff":            "byte order mark",
		"soft\u00adhyphen":                  "soft hyphen",
		"invalid \xff byte":                 "invalid \ufffd byte",
		"caf\u00e9 \u4e2d\u6587 \U0001f600": "caf\u00e9 \u4e2d\u6587 \U0001f600",
	} {
		if got := CleanText(text); got != want {
			t.Errorf("CleanText(%q) = %q, want %q", text, got, want)
		}
	}
	for _, r := range "\x00\x1b\x7f\u0085\u200e\u202a\u202e\u2066\u2028\u2029\ufeff" {
		if !Unprintable(r) {
			t.Errorf("Unprintable(%U) = false", r)
		}
	}
	for _, r := range "a \u00e9\u4e2d\U0001f600" {
		if Unprintable(r) {
			t.Errorf("Unprintable(%U) = true", r)
		}
	}
}
