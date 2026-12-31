package text

import (
	"testing"
	"time"
)

func TestCleanRemovesWhatCannotBeSeen(t *testing.T) {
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
		if got := Clean(text); got != want {
			t.Errorf("Clean(%q) = %q, want %q", text, got, want)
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

func TestList(t *testing.T) {
	for want, items := range map[string][]string{
		"":                          nil,
		"Photos":                    {"Photos"},
		"Photos and Wiki":           {"Photos", "Wiki"},
		"Photos, Recipes, and Wiki": {"Photos", "Recipes", "Wiki"},
		"a, b, c, d, e, and f":      {"a", "b", "c", "d", "e", "f"},
		"a, b, c, d, e, and 2 more": {"a", "b", "c", "d", "e", "f", "g"},
	} {
		if got := List(items); got != want {
			t.Errorf("List(%q) = %q, want %q", items, got, want)
		}
	}
}

func TestDuration(t *testing.T) {
	for long, want := range map[time.Duration]string{
		20 * time.Second:                "less than a minute",
		time.Minute:                     "1 minute",
		14*time.Minute + 20*time.Second: "14 minutes",
		119 * time.Minute:               "119 minutes",
		200 * time.Minute:               "3 hours",
		50 * time.Hour:                  "2 days",
	} {
		if got := Duration(long); got != want {
			t.Errorf("Duration(%s) = %q, want %q", long, got, want)
		}
	}
}

func TestUncapitalize(t *testing.T) {
	for text, want := range map[string]string{"The disk “Media”": "the disk “Media”", "USB disk": "USB disk", "Hard disk": "hard disk", "SD card": "SD card", "NVMe disk": "NVMe disk", "Ähnlich": "ähnlich", "": "", "A": "a"} {
		if got := Uncapitalize(text); got != want {
			t.Errorf("Uncapitalize(%q) = %q", text, got)
		}
	}
}
