package selfupgrade

import "testing"

func TestParseVersion(t *testing.T) {
	t.Parallel()
	for text, want := range map[string]version{
		"v0.3.1":                      {0, 3, 1},
		"v1.0.0":                      {1, 0, 0},
		"v10.20.30":                   {10, 20, 30},
		"v999999999.999999999.999999": {999999999, 999999999, 999999},
	} {
		if got, ok := parseVersion(text); !ok || got != want || got.String() != text {
			t.Errorf("parseVersion(%q) = %v, %v, want %v", text, got, ok, want)
		}
	}
}

// invalidVersions are texts that must never reach a program.
var invalidVersions = []string{
	"", "v", "0.3.1", "v0.3", "v0.3.1.0", "v.3.1", "v0..1", "V0.3.1", "v0.3.x", "latest",
	// Prereleases and builds are not what the releases page calls the latest release.
	"v0.3.1-rc.1", "v0.3.1+build", "v0.3.1~rc1",
	// Spaces and line breaks.
	" v0.3.1", "v0.3.1 ", "v0.3.1\n", "\nv0.3.1", "v0.3.1\r\n", "v0.3.1\t", "v0.3.1\x00",
	// What a shell would run, and what a program would take for an option or a path.
	"v0.3.1; rm -rf /", "v0.3.1 && reboot", "v0.3.1|sh", "$(reboot)", "`reboot`", "v0.3.1$(id)", "v0.3.1'", `v0.3.1"`,
	"--help", "-v0.3.1", "v0.3.1 --archive /etc/shadow", "v0.3.1\n--archive", "../v0.3.1", "v0.3.1/../..", "/v0.3.1",
	// Other spellings of a number.
	"v01.2.3", "v1.02.3", "v1.2.03", "v00.0.1", "v+1.2.3", "v-1.2.3", "v1e3.0.0", "v0x1.0.0",
	"v１.２.３", "v1.2.3\u200b", "v1.2.٣",
	// Numbers that no release has.
	"v99999999999999999999.0.0", "v0.4294967296.0", "v1.2.1234567890",
}

func TestParseVersionRejects(t *testing.T) {
	t.Parallel()
	for _, text := range invalidVersions {
		if got, ok := parseVersion(text); ok {
			t.Errorf("parseVersion(%q) = %v, want none", text, got)
		}
	}
}

func TestCompareVersions(t *testing.T) {
	t.Parallel()
	// Each version is older than the next one.
	order := []string{"v0.0.1", "v0.3.0", "v0.3.1", "v0.3.9", "v0.3.10", "v0.9.0", "v0.10.0", "v1.0.0", "v2.0.0", "v10.0.0"}
	for i, a := range order {
		for j, b := range order {
			first, _ := parseVersion(a)
			second, _ := parseVersion(b)
			if got := first.compare(second); (got < 0) != (i < j) || (got == 0) != (i == j) {
				t.Errorf("%s compared with %s = %d", a, b, got)
			}
		}
	}
}

func TestCurrentVersion(t *testing.T) {
	t.Parallel()
	for text, want := range map[string]string{"0.3.0": "v0.3.0", "v0.3.0": "v0.3.0", " 1.2.3\n": "v1.2.3"} {
		if got, ok := currentVersion(text); !ok || got.String() != want {
			t.Errorf("currentVersion(%q) = %v, %v, want %s", text, got, ok, want)
		}
	}
	for _, text := range []string{"", "dev", "0.3.1-next", "0.3.1-rc.1", "0.3", "vv0.3.1", "unknown"} {
		if got, ok := currentVersion(text); ok {
			t.Errorf("currentVersion(%q) = %v, want none", text, got)
		}
	}
}
