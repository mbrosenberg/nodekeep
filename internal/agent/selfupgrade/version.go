package selfupgrade

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// validVersion matches the tag of a release: three numbers without leading
// zeros, each short enough for the type below. It matches nothing that could
// pass for an option, a path, or a second argument.
var validVersion = regexp.MustCompile(`^v(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})$`)

// version is a release of Nodekeep: major, minor, and patch.
type version [3]uint32

// parseVersion reads a version of the form v1.2.3.
func parseVersion(text string) (version, bool) {
	match := validVersion.FindStringSubmatch(text)
	if match == nil {
		return version{}, false
	}
	var result version
	for i, digits := range match[1:] {
		number, err := strconv.ParseUint(digits, 10, 32)
		if err != nil {
			return version{}, false
		}
		result[i] = uint32(number)
	}
	return result, true
}

// currentVersion reads the version that a program was built with, which has no
// leading "v". A development build has a name instead, or a suffix, and no
// version that can be compared.
func currentVersion(text string) (version, bool) {
	return parseVersion("v" + strings.TrimPrefix(strings.TrimSpace(text), "v"))
}

func (v version) String() string { return fmt.Sprintf("v%d.%d.%d", v[0], v[1], v[2]) }

// compare returns a negative number if v is older than other, zero if they are
// equal, and a positive number if v is newer.
func (v version) compare(other version) int { return slices.Compare(v[:], other[:]) }
