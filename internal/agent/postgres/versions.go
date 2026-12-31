// Package postgres moves the data of PostgreSQL to a version with another first number, which
// cannot read the files of the one before. The old version writes everything as SQL, and the new
// one reads that into an empty volume.
package postgres

import (
	"maps"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/registry"
)

// Oldest is the first version whose data can be moved. Those before it do not have all views that
// Nodekeep looks into.
const Oldest = 10

// lastFixes are the days on which the last fixes of the versions come. They are the final releases
// on https://www.postgresql.org/support/versioning/.
var lastFixes = map[int]time.Time{
	9:  day(2021, time.November, 11), // Of 9.6, the last one.
	10: day(2022, time.November, 10),
	11: day(2023, time.November, 9),
	12: day(2024, time.November, 21),
	13: day(2025, time.November, 13),
	14: day(2026, time.November, 12),
	15: day(2027, time.November, 11),
	16: day(2028, time.November, 9),
	17: day(2029, time.November, 8),
	18: day(2030, time.November, 14),
	19: day(2031, time.November, 19),
}

func day(year int, month time.Month, day int) time.Time {
	return time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
}

// LastFix returns when a version has got its last fixes, or no time if it still gets some.
func LastFix(major int, now time.Time) time.Time {
	last, ok := lastFixes[major]
	if !ok || !now.After(last.AddDate(0, 0, 1)) {
		return time.Time{}
	}
	return last
}

// version is a tag of an image with PostgreSQL.
type version struct {
	major int
	// minor are the numbers after the major one, and extras those of extensions and of Linux.
	minor, extras []int
	// form is the rest of the tag. Only a version of the same form can take the place of another.
	form string
}

var (
	// plainTag is that of the official image, such as "18.1-alpine3.22", and of those that count
	// like it, such as "18-3.6" for PostGIS 3.6.
	plainTag = regexp.MustCompile(`^([0-9]{1,2})((?:\.[0-9]+)*)(-.+)?$`)
	// namedTag has the version of PostgreSQL behind that of an extension or in front of it, such as
	// "0.8.1-pg18-trixie" and "pg18-v1.0.0".
	namedTag = regexp.MustCompile(`^((?:[^-]+-)*)pg([0-9]{1,2})((?:\.[0-9]+)*)(-.+)?$`)
	digits   = regexp.MustCompile(`[0-9]+`)
	// suite is a version of Debian, which has nothing to say about the data once it is SQL.
	suite = regexp.MustCompile(`-(?:stretch|buster|bullseye|bookworm|trixie|forky)$`)
)

// images are the last parts of the names of the official image, and of those built on it. Others
// have their data at another place, and other variables.
var images = []string{"postgres", "postgis", "pgvector", "timescaledb"}

func parse(tag string) (version, bool) {
	number, minor, rest := "", "", ""
	if match := namedTag.FindStringSubmatch(tag); match != nil {
		number, minor, rest = match[2], match[3], match[1]+"pg"+match[4]
	} else if match := plainTag.FindStringSubmatch(tag); match != nil {
		number, minor, rest = match[1], match[2], match[3]
	} else {
		return version{}, false
	}
	major, _ := strconv.Atoi(number)
	return version{
		major: major, minor: numbersIn(minor), extras: numbersIn(rest),
		form: strings.Repeat(".", strings.Count(minor, ".")) + digits.ReplaceAllString(rest, "#"),
	}, true
}

func numbersIn(text string) []int {
	var numbers []int
	for _, found := range digits.FindAllString(text, -1) {
		number, _ := strconv.Atoi(found)
		numbers = append(numbers, number)
	}
	return numbers
}

// Major returns the first number of the version of PostgreSQL in an image, or zero if its name does
// not say it, or if Nodekeep does not know the image.
func Major(image string) int {
	r, err := registry.Parse(image)
	if err != nil || !slices.Contains(images, r.Base()) {
		return 0
	}
	v, _ := parse(r.Tag)
	return v.major
}

// Title returns for example "PostgreSQL 18.1" for "postgres:18.1-alpine", or only "PostgreSQL".
func Title(image string) string {
	r, err := registry.Parse(image)
	if err != nil || Major(image) == 0 {
		return "PostgreSQL"
	}
	v, _ := parse(r.Tag)
	title := "PostgreSQL " + strconv.Itoa(v.major)
	for _, number := range v.minor {
		title += "." + strconv.Itoa(number)
	}
	return title
}

// Newer returns the versions among tags to which the data of an image can move: for each higher
// first number the best one, in ascending order. An extension keeps its version if that is possible.
func Newer(image string, tags []string) []string {
	major := Major(image)
	if major == 0 {
		return nil
	}
	r, _ := registry.Parse(image)
	now, _ := parse(r.Tag)
	// TimescaleDB reads only what the same version of it has written.
	exact := r.Base() == "timescaledb"
	found := now.newer(tags, now.form, exact)
	if len(found) == 0 && suite.MatchString(now.form) {
		found = now.newer(tags, suite.ReplaceAllString(now.form, ""), exact)
	}
	return found
}

// newer returns the tags that Newer wants, of one form. exact tells that the extensions have to stay
// as they are.
func (v version) newer(tags []string, form string, exact bool) []string {
	best, scores := map[int]string{}, map[int][]int{}
	for _, tag := range tags {
		other, ok := parse(tag)
		if !ok || other.form != form || other.major <= v.major || registry.IsTest(tag) {
			continue
		}
		same := 0
		if slices.Equal(other.extras, v.extras) {
			same = 1
		} else if exact {
			continue
		}
		// All of one form have the same number of numbers.
		if score := slices.Concat([]int{same}, other.minor, other.extras); slices.Compare(score, scores[other.major]) > 0 {
			best[other.major], scores[other.major] = tag, score
		}
	}
	found := make([]string, 0, len(best))
	for _, major := range slices.Sorted(maps.Keys(best)) {
		found = append(found, best[major])
	}
	return found
}

// first18 is the version from which on the image keeps its data in a folder with the number, and
// wants its volume above that.
const first18 = 18

// DataFolder returns where a version keeps its data. variable is the value of PGDATA, or empty.
func DataFolder(major int, variable string) string {
	switch {
	case variable != "":
		return path.Clean(variable)
	case major >= first18:
		return "/var/lib/postgresql/" + strconv.Itoa(major) + "/docker"
	}
	return "/var/lib/postgresql/data"
}

// MountFolder returns where the volume of a version has to be, if that of the version before was at
// a folder.
func MountFolder(major int, variable, before string) string {
	if major >= first18 && variable == "" {
		return "/var/lib/postgresql"
	}
	return before
}

var numbered = regexp.MustCompile(`_[0-9]{1,2}$`)

// VolumeName returns the name of the volume for a version: "db_18" for "db", and also for "db_16".
func VolumeName(before string, major int) string {
	return numbered.ReplaceAllString(before, "") + "_" + strconv.Itoa(major)
}
