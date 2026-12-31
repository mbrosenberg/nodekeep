package registry

import (
	"cmp"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Newer are the versions of an image that can replace one.
type Newer struct {
	// Same is the newest with the same first number, or empty.
	Same string
	// Major is the newest of all if its first number is higher, or empty. The data of a
	// database, for example, does not fit it. A date has none.
	Major string
}

// class is what the numbers of a version mean. Those of two classes say nothing about each other.
type class int

const (
	counted class = iota // such as 2.4.1
	yearly               // such as 2026.1.3, which counts within a year
	dated                // such as 20260115
	timed                // such as RELEASE.2025-09-07T16-13-09Z
)

// form is what two versions must have in common so that one can follow the other.
type form struct {
	class class
	// platform is the processor in front, such as "arm64v8", and prefix the rest, such as "v".
	platform, prefix string
	// digits is how many numbers there are.
	digits int
	// variant is what follows, such as "-alpine3.21" or "-ls#", with a "#" for the number of a
	// build. hashed tells that there is also the name of a commit, which says nothing.
	variant string
	hashed  bool
}

type version struct {
	form
	numbers []int
	builds  []int
	// words are those of the variant, such as "alpine", without numbers and builds.
	words string
	// test tells that it is no finished version, such as a "rc".
	test bool
}

// A number has at most five digits, because a longer one is a date, or belongs to a commit.
var (
	prefixTag = regexp.MustCompile(`^(?:(?:version|release)-)?v?`)
	numberTag = regexp.MustCompile(`^([0-9]{1,5})(?:\.([0-9]{1,5}))?(?:\.([0-9]{1,5}))?(?:\.([0-9]{1,5}))?(-[A-Za-z0-9._-]+)?$`)
	dayTag    = regexp.MustCompile(`^(20[0-9]{6})([0-9]{4}|[0-9]{6})?(-[A-Za-z0-9._-]+)?$`)
	dashedTag = regexp.MustCompile(`^(20[0-9]{2}-[0-9]{2}-[0-9]{2})(-[A-Za-z0-9._-]+)?$`)
	timeTag   = regexp.MustCompile(`^(?:RELEASE\.)?(20[0-9]{2}-[0-9]{2}-[0-9]{2}T[0-9]{2}-[0-9]{2}-[0-9]{2}Z)(-[A-Za-z0-9._-]+)?$`)

	buildPart  = regexp.MustCompile(`^(ls|r|rev|build|patch|p|ce\.|ee\.)([0-9]{1,8})$`)
	numberPart = regexp.MustCompile(`^[0-9]{1,8}$`)
	hashPart   = regexp.MustCompile(`^g?[0-9a-f]{7,40}$`)
	earlyPart  = regexp.MustCompile(`^[abm][0-9]+$`)
	longNumber = regexp.MustCompile(`[0-9]{4}`)
	wordInPart = regexp.MustCompile(`[A-Za-z]+`)
)

// testWords are those of versions that are not finished, and channelWords those that lead to the
// newest finished one.
var (
	testWords = []string{"alpha", "beta", "canary", "ci", "dev", "devel", "develop", "development", "ea", "eap", "edge", "experimental",
		"insiders", "main", "master", "milestone", "next", "nightly", "pr", "pre", "prerelease", "preview", "rc", "snapshot", "test", "testing", "trunk", "unstable"}
	channelWords = []string{"latest", "lts", "release", "stable"}
	// machineWords are those of images that do not run on Linux.
	machineWords = []string{"nanoserver", "windows", "windowsservercore"}
)

// processors are the names of processors in tags, with those that Go has for them.
var processors = map[string]string{
	"amd64": "amd64", "x86_64": "amd64", "arm64": "arm64", "arm64v8": "arm64", "aarch64": "arm64", "arm32v7": "arm", "arm32v6": "arm",
	"armhf": "arm", "armv7": "arm", "armv6": "arm", "i386": "386", "ppc64le": "ppc64le", "s390x": "s390x", "riscv64": "riscv64",
}

func isTest(word string) bool { return slices.Contains(testWords, strings.ToLower(word)) }

// parseVersion reads a tag that stands for a version. ok is false for any other one.
func parseVersion(tag string) (v version, ok bool) {
	rest := tag
	if first, others, ok := strings.Cut(tag, "-"); ok && processors[first] != "" {
		v.platform, rest = first, others
	}
	if match := timeTag.FindStringSubmatch(rest); match != nil {
		at, err := time.Parse("2006-01-02T15-04-05Z", match[1])
		if err != nil {
			return version{}, false
		}
		v.class, v.prefix, v.numbers = timed, strings.TrimSuffix(rest, match[1]+match[2]), []int{int(at.Unix())}
		return v.with(match[2])
	}
	v.prefix = prefixTag.FindString(rest)
	rest = strings.TrimPrefix(rest, v.prefix)
	if match := dayTag.FindStringSubmatch(rest); match != nil {
		v.prefix += strings.Repeat("0", len(match[2])) // With the time of the day, it is another form.
		return v.onDay("20060102", match[1], match[2], match[3])
	}
	if match := dashedTag.FindStringSubmatch(rest); match != nil {
		v.prefix += "-"
		return v.onDay("2006-01-02", match[1], "", match[2])
	}
	match := numberTag.FindStringSubmatch(rest)
	if match == nil {
		return version{}, false
	}
	for _, digits := range match[1:5] {
		if digits != "" {
			number, _ := strconv.Atoi(digits)
			v.numbers = append(v.numbers, number)
		}
	}
	if v.numbers[0] >= 2000 && v.numbers[0] < 2100 {
		v.class = yearly
	}
	return v.with(match[5])
}

func (v version) onDay(layout, day, clock, suffix string) (version, bool) {
	at, err := time.Parse(layout, day)
	if err != nil {
		return version{}, false
	}
	seconds, _ := strconv.Atoi(clock)
	v.class, v.numbers = dated, []int{int(at.Unix()), seconds}
	return v.with(suffix)
}

// with adds what stands behind the numbers.
func (v version) with(suffix string) (version, bool) {
	v.digits = len(v.numbers)
	var words []string
	for i, part := range strings.Split(suffix, "-") {
		switch match := buildPart.FindStringSubmatch(part); {
		case i == 0: // It is empty.
			continue
		case match != nil:
			v.addBuild(match[1], match[2])
		case numberPart.MatchString(part) && len(words) == 0:
			v.addBuild("", part)
		case hashPart.MatchString(part) && strings.ContainsAny(part, "0123456789"):
			v.hashed = true
		default:
			v.variant += "-" + part
			v.test = v.test || earlyPart.MatchString(part)
			for _, word := range wordInPart.FindAllString(part, -1) {
				v.test = v.test || isTest(word)
				words = append(words, word)
			}
		}
	}
	v.words = strings.Join(words, "-")
	return v, true
}

func (v *version) addBuild(name, digits string) {
	number, _ := strconv.Atoi(digits)
	v.variant, v.builds = v.variant+"-"+name+"#", append(v.builds, number)
}

// clear reports whether others of the same form can follow the version. Behind three numbers, the
// name of a commit can be on the way to the next version. The fourth number counts the builds.
func (v version) clear() bool { return !v.test && (!v.hashed || v.digits == 4) }

// compare returns whether v is older than another version of the same form, or newer.
func (v version) compare(other version) int {
	return cmp.Or(slices.Compare(v.numbers, other.numbers), slices.Compare(v.builds, other.builds))
}

// IsVersion reports whether a tag stands for a finished version that others can follow, and not
// for something like "latest" or "2.0-rc1".
func IsVersion(tag string) bool {
	v, ok := parseVersion(tag)
	return ok && v.clear()
}

// IsTest reports whether a tag stands for something that is not finished.
func IsTest(tag string) bool {
	if v, ok := parseVersion(tag); ok {
		return v.test
	}
	return slices.ContainsFunc(wordInPart.FindAllString(tag, -1), isTest)
}

// IsChannel reports whether a tag always leads to the newest finished version, such as "latest" or
// "stable-alpine".
func IsChannel(tag string) bool {
	first, rest, _ := strings.Cut(tag, "-")
	return slices.Contains(channelWords, first) && !longNumber.MatchString(rest) && !IsTest(tag)
}

// After returns the versions among tags that follow a tag: with the same form, so that
// "17-alpine" is followed by "18-alpine", and neither by "18" nor by "17.4-alpine".
func After(tag string, tags []string) Newer {
	current, ok := parseVersion(tag)
	if !ok || !current.clear() {
		return Newer{}
	}
	var newer Newer
	same, major := current, current
	for _, other := range tags {
		v, ok := parseVersion(other)
		if !ok || !v.clear() || v.form != current.form {
			continue
		}
		if v.class == dated || v.class == timed || v.numbers[0] == current.numbers[0] {
			if v.compare(same) > 0 {
				same, newer.Same = v, other
			}
		} else if v.compare(major) > 0 {
			major, newer.Major = v, other
		}
	}
	return newer
}

// First returns the first number of a version, or zero.
func First(tag string) int {
	v, ok := parseVersion(tag)
	if !ok {
		return 0
	}
	return v.numbers[0]
}

// Older reports whether a version comes before another one of the same form.
func Older(tag, than string) bool { return After(tag, []string{than}) != (Newer{}) }

// Beyond returns the newest version among tags that is newer than a tag, but has another form,
// such as "3.12.9-alpine3.21" for "3.12.4-alpine3.18". Whether it can replace that is not clear.
// It is empty if there is none.
func Beyond(tag string, tags []string, now time.Time) string {
	current, ok := parseVersion(tag)
	if !ok || !current.clear() {
		return ""
	}
	found := newestOf(tags, now, func(v version) bool {
		return v.platform == current.platform && v.words == current.words && current.behind(v, now)
	})
	if found != "" || current.platform == "" && current.words == "" {
		return found
	}
	// The repository may not have this variant any more.
	others := slices.DeleteFunc(slices.Clone(tags), func(tag string) bool { return namesPlatform(tag, "") })
	return cmp.Or(newestOf(others, now, func(v version) bool { return v.words == "" && current.behind(v, now) }), newestOf(others, now, func(v version) bool { return current.behind(v, now) }))
}

// behind reports whether another version is newer for sure, whatever its form is.
func (v version) behind(other version, now time.Time) bool {
	switch {
	case v.class != other.class && other.class == counted:
		// Whoever has stopped to count in years or days counts from there.
		return !v.recent(now)
	case v.class == counted && other.class == yearly:
		// Some change to years. If the last one is old, they have gone back from there.
		return other.recent(now)
	case other.class == yearly && v.class != yearly:
		return other.year() > v.year()
	case v.class != other.class:
		return false
	case v.digits != other.digits && other.digits == 1: // It can also be the number of a build.
		return false
	}
	// "2.4.1" can be the same as "2.4", but "2.5.0" is not.
	common := min(v.digits, other.digits)
	return slices.Compare(other.numbers[:common], v.numbers[:common]) > 0
}

// year returns when a version was made, if its numbers say so.
func (v version) year() int {
	if v.class == dated || v.class == timed {
		return time.Unix(int64(v.numbers[0]), 0).UTC().Year()
	}
	return v.numbers[0]
}

func (v version) recent(now time.Time) bool { return v.year() >= now.Year()-1 }

// Newest returns the newest finished version among tags, for a tag that names none, or an empty
// text. If it can, it returns the same variant, such as "3.2.1-alpine" for "nightly-alpine".
func Newest(tag string, tags []string, now time.Time) string {
	var words []string
	if v, ok := parseVersion(tag); ok {
		words = strings.Split(v.words, "-")
	} else {
		words = wordInPart.FindAllString(tag, -1)
	}
	wanted := strings.Join(slices.DeleteFunc(words, func(word string) bool { return isTest(word) || slices.Contains(channelWords, word) }), "-")
	for _, words := range slices.Compact([]string{wanted, ""}) {
		if found := newestOf(tags, now, func(v version) bool { return v.platform == "" && v.words == words }); found != "" {
			return found
		}
	}
	return ""
}

// newestOf returns the newest finished version among those that fit.
func newestOf(tags []string, now time.Time, fits func(version) bool) string {
	var best version
	found := ""
	for _, tag := range tags {
		v, ok := parseVersion(tag)
		if !ok || !v.clear() || !fits(v) {
			continue
		}
		// The shortest name of the same version is the usual one.
		if found == "" || cmp.Or(cmp.Compare(v.rank(now), best.rank(now)), slices.Compare(v.numbers, best.numbers), cmp.Compare(len(found), len(tag)), v.compare(best)) > 0 {
			best, found = v, tag
		}
	}
	return found
}

// rank says which of several classes in one repository has the versions of today.
func (v version) rank(now time.Time) int {
	switch {
	case v.class == yearly && v.recent(now):
		return 3
	case v.class == counted:
		return 2
	case v.class == yearly:
		return 1
	}
	return 0
}

// Sort returns the tags that somebody can choose on a node with a processor, such as "arm64": the
// finished versions first, with the newest at the top, then the others as they are. Those that
// name another processor or system are not there.
func Sort(tags []string, architecture string, now time.Time) []string {
	type item struct {
		version
		tag      string
		finished bool
	}
	var items []item
	for _, tag := range tags {
		if !namesPlatform(tag, architecture) {
			v, ok := parseVersion(tag)
			items = append(items, item{v, tag, ok && v.clear()})
		}
	}
	slices.SortStableFunc(items, func(a, b item) int {
		switch {
		case a.finished != b.finished:
			return map[bool]int{true: -1, false: 1}[a.finished]
		case !a.finished:
			return 0
		}
		return cmp.Or(cmp.Compare(b.rank(now), a.rank(now)), -slices.Compare(a.numbers, b.numbers), cmp.Compare(len(a.words), len(b.words)), -slices.Compare(a.builds, b.builds), cmp.Compare(a.tag, b.tag))
	})
	sorted := make([]string, 0, len(items))
	for _, item := range items {
		sorted = append(sorted, item.tag)
	}
	return sorted
}

// namesPlatform reports whether a tag is only for another processor or system, or no image at all,
// such as the signature of one.
func namesPlatform(tag, architecture string) bool {
	if strings.HasPrefix(tag, "sha256-") {
		return true
	}
	for _, part := range strings.FieldsFunc(strings.ToLower(tag), func(r rune) bool { return r == '-' || r == '.' }) {
		if name, ok := processors[part]; ok && name != architecture || slices.Contains(machineWords, strings.TrimRight(part, "0123456789")) {
			return true
		}
	}
	return false
}
