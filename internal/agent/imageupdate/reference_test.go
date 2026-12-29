package imageupdate

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

// A digest in the form of a real one.
var (
	digestA = "sha256:" + strings.Repeat("a", 64)
	digestB = "sha256:" + strings.Repeat("b", 64)
)

func TestParseReference(t *testing.T) {
	t.Parallel()
	for reference, want := range map[string]Reference{
		"nginx":                                     {hub, "library/nginx", "latest", ""},
		"nginx:1.27":                                {hub, "library/nginx", "1.27", ""},
		"demo/budget:1.4.2":                         {hub, "demo/budget", "1.4.2", ""},
		"docker.io/library/nginx:1.27":              {hub, "library/nginx", "1.27", ""},
		"docker.io/nginx":                           {hub, "library/nginx", "latest", ""},
		"index.docker.io/demo/budget":               {hub, "demo/budget", "latest", ""},
		"registry.example.net/team/app:v2":          {"registry.example.net", "team/app", "v2", ""},
		"registry.example.net:5000/team/app":        {"registry.example.net:5000", "team/app", "latest", ""},
		"Registry.Example.NET/team/app:v2":          {"registry.example.net", "team/app", "v2", ""},
		"registry.example.net/demo/photos/worker:2": {"registry.example.net", "demo/photos/worker", "2", ""},
		"localhost/app:1":                           {"localhost", "app", "1", ""},
		"localhost:5000/app":                        {"localhost:5000", "app", "latest", ""},
		// Without a slash, the colon is in front of a tag.
		"localhost:5000":                      {hub, "library/localhost", "5000", ""},
		"192.0.2.10:5000/app:1":               {"192.0.2.10:5000", "app", "1", ""},
		"demo/my__app-x.y:1_0":                {hub, "demo/my__app-x.y", "1_0", ""},
		"demo/budget@" + digestA:              {hub, "demo/budget", "", digestA},
		"demo/budget:1.4.2@" + digestA:        {hub, "demo/budget", "1.4.2", digestA},
		"registry.example.net/app@" + digestB: {"registry.example.net", "app", "", digestB},
	} {
		got, err := ParseReference(reference)
		if err != nil || got != want {
			t.Errorf("ParseReference(%q) = %+v, %v, want %+v", reference, got, err, want)
		}
	}
}

func TestParseReferenceRejects(t *testing.T) {
	t.Parallel()
	for _, reference := range []string{
		"",
		" nginx",
		"nginx ",
		"nginx\n",
		"nginx:1.27; rm -rf /",
		"$(id)",
		"nginx`id`",
		"nginx|cat",
		"nginx&",
		"demo/budget:1.4.2 --privileged",
		// Paths that lead elsewhere.
		"../budget",
		"demo/../budget:1",
		"demo/./budget",
		"demo//budget",
		"/budget",
		"demo/budget/",
		"registry.example.net/../v2/_catalog",
		"registry.example.net/app?n=1",
		"registry.example.net/app#tag",
		"registry.example.net/%2e%2e/app",
		// Addresses instead of names.
		"http://registry.example.net/app",
		"https://registry.example.net/app",
		"user:secret@registry.example.net/app",
		// Registries that are none.
		"registry..example.net/app",
		"registry.example.net:/app",
		"registry.example.net:port/app",
		"registry.example.net:0/app",
		"registry.example.net:99999/app",
		"-registry.example.net/app",
		"registry-.example.net/app",
		"[2001:db8::1]:5000/app",
		// Repositories are written in lower case.
		"Demo/Budget:1",
		"demo/Budget",
		"NGINX",
		"demo/-budget",
		"demo/budget-",
		// Tags and digests.
		"demo/budget:",
		"demo/budget:-1",
		"demo/budget:.1",
		"demo/budget:" + strings.Repeat("1", 129),
		"demo/budget@sha256:abc",
		"demo/budget@md5:" + strings.Repeat("a", 32),
		"demo/budget@" + strings.ToUpper(digestA),
		"demo/budget@" + digestA + "@" + digestB,
		"demo/budget@",
		// Too long.
		strings.Repeat("a", 513),
		"registry.example.net/" + strings.Repeat("a", 256),
		strings.Repeat("a", 64) + ".example.net/app",
	} {
		if got, err := ParseReference(reference); !errors.Is(err, ErrReference) {
			t.Errorf("ParseReference(%q) = %+v, %v, want ErrReference", reference, got, err)
		}
	}
	for _, reference := range []string{digestA, strings.Repeat("0123456789abcdef", 4)} {
		if got, err := ParseReference(reference); !errors.Is(err, ErrImageID) {
			t.Errorf("ParseReference(%q) = %+v, %v, want ErrImageID", reference, got, err)
		}
	}
}

func TestValidTag(t *testing.T) {
	t.Parallel()
	for tag, want := range map[string]bool{
		"1.5.0": true, "latest": true, "v2": true, "_internal": true, "17-alpine3.20": true, strings.Repeat("a", 128): true,
		"": false, "-1": false, ".1": false, "1.5.0 ": false, "a/b": false, "a:b": false, "a@b": false, "1;id": false,
		"é": false, strings.Repeat("a", 129): false,
	} {
		if got := validTag.MatchString(tag); got != want {
			t.Errorf("validTag matches %q = %v, want %v", tag, got, want)
		}
	}
}

func TestParseVersion(t *testing.T) {
	t.Parallel()
	for tag, want := range map[string]version{
		"0":                {"", []int{0}, ""},
		"17":               {"", []int{17}, ""},
		"1.4":              {"", []int{1, 4}, ""},
		"1.4.2":            {"", []int{1, 4, 2}, ""},
		"v2.11":            {"v", []int{2, 11}, ""},
		"17-alpine":        {"", []int{17}, "-alpine"},
		"1.4.2-alpine3.20": {"", []int{1, 4, 2}, "-alpine3.20"},
		"2026.1.15":        {"", []int{2026, 1, 15}, ""},
		"1.5.0-rc.1":       {"", []int{1, 5, 0}, "-rc.1"},
	} {
		got, ok := parseVersion(tag)
		if !ok || got.prefix != want.prefix || got.suffix != want.suffix || !slices.Equal(got.numbers, want.numbers) {
			t.Errorf("parseVersion(%q) = %+v, %v, want %+v", tag, got, ok, want)
		}
	}
	for _, tag := range []string{
		"", "latest", "stable", "v", "1.", ".1", "1..2", "1.2.3.4", "V2", "a1", "1a", "1.4.2_1", "-1", "1.4.2-",
		// A date is a name: it would be higher than every version.
		"20260115", "123456",
	} {
		if got, ok := parseVersion(tag); ok {
			t.Errorf("parseVersion(%q) = %+v, want no version", tag, got)
		}
	}
}

func TestNewest(t *testing.T) {
	t.Parallel()
	tests := []struct {
		current string
		tags    []string
		want    string
	}{
		// Numbers count, not the order of texts.
		{"1.4.2", []string{"1.4.1", "1.4.2", "1.5.0", "1.10.0", "1.9.9"}, "1.10.0"},
		{"1.4.2", []string{"1.4.2", "1.4.1", "0.9.0"}, ""},
		{"1.4.2", nil, ""},
		// Another form is another line of releases.
		{"1.4.2", []string{"1.5.0-rc1", "latest", "1.5", "2", "v1.5.0", "1.5.0-alpine", "1.5.0.1"}, ""},
		{"17-alpine", []string{"17-alpine", "18-alpine", "18", "19-slim", "17.4-alpine", "18-alpine3.20"}, "18-alpine"},
		{"v2.11", []string{"v2.12", "2.13", "v3", "v2.12.1", "v2.9"}, "v2.12"},
		{"2", []string{"3", "10", "20260115", "9"}, "10"},
		{"1.5.0-rc1", []string{"1.5.0", "1.6.0-rc1", "1.6.0-rc2"}, "1.6.0-rc1"},
		// Two spellings of one version.
		{"1.4", []string{"1.05", "1.5"}, "1.5"},
		{"1.4", []string{"1.5", "1.05"}, "1.5"},
		{"1.4", []string{"1.5", "01.5", "1.05"}, "1.5"},
		{"1.4", []string{"1.05", "01.5"}, "01.5"},
		{"1.4", []string{"01.5", "1.05"}, "01.5"},
	}
	for _, test := range tests {
		current, ok := parseVersion(test.current)
		if !ok {
			t.Fatalf("parseVersion(%q) is no version", test.current)
		}
		if got := current.newest(test.tags); got != test.want {
			t.Errorf("newest of %v after %q = %q, want %q", test.tags, test.current, got, test.want)
		}
	}
}
