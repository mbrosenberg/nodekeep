// Package text prepares text from programs and users for people.
package text

import (
	"net/mail"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// maxBytes bounds a single line.
const maxBytes = 1024

// ansi matches terminal control sequences such as colors.
var ansi = regexp.MustCompile("\x1b\\[[0-9;?]*[ -/]*[@-~]")

// Unprintable reports whether r changes how the text around it is shown, without
// being visible itself: control characters, format characters such as the ones
// that reverse the direction of writing, and separators of lines and paragraphs.
// Text from outside must not carry them into a log or a terminal, where they
// would make one entry look like another.
func Unprintable(r rune) bool {
	return unicode.In(r, unicode.Cc, unicode.Cf, unicode.Zl, unicode.Zp)
}

// Clean returns text as it is stored: a single line of valid UTF-8 without
// control and format characters, cut to a maximum length.
func Clean(text string) string { return Cut(Whole(text)) }

// Cut makes a text as short as Clean does.
func Cut(text string) string { return Truncate(text, maxBytes) }

// Whole is like Clean, but keeps the length.
func Whole(text string) string {
	text = ansi.ReplaceAllString(strings.ToValidUTF8(text, "\uFFFD"), "")
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if Unprintable(r) {
			return ' '
		}
		return r
	}, text))
}

// Truncate cuts valid UTF-8 to at most limit bytes, and marks the cut with an
// ellipsis.
func Truncate(text string, limit int) string {
	const ellipsis = "…"
	if len(text) <= limit {
		return text
	}
	end := limit - len(ellipsis)
	for !utf8.RuneStart(text[end]) {
		end--
	}
	return text[:end] + ellipsis
}

// Count returns a number with the noun that fits.
func Count(number int, singular, plural string) string {
	if number == 1 {
		return "1 " + singular
	}
	return strconv.Itoa(number) + " " + plural
}

// maxListed is how many things List names.
const maxListed = 5

// List writes some things for people, such as "Photos, Recipes, and Wiki". It names only the
// first ones of many.
func List(items []string) string {
	if more := len(items) - maxListed; more > 1 {
		items = append(slices.Clone(items[:maxListed]), strconv.Itoa(more)+" more")
	}
	switch last := len(items) - 1; {
	case last < 1:
		return strings.Join(items, "")
	case last == 1:
		return items[0] + " and " + items[1]
	default:
		return strings.Join(items[:last], ", ") + ", and " + items[last]
	}
}

// Duration writes for how long something was so, such as "14 minutes" or "3 hours".
func Duration(long time.Duration) string {
	switch minutes := int(long.Round(time.Minute) / time.Minute); {
	case minutes < 1:
		return "less than a minute"
	case minutes < 120:
		return Count(minutes, "minute", "minutes")
	case minutes < 48*60:
		return Count((minutes+30)/60, "hour", "hours")
	default:
		return Count((minutes+12*60)/(24*60), "day", "days")
	}
}

// Day writes a date for people, such as "3 May 2026".
func Day(at time.Time) string { return at.Local().Format("2 January 2006") }

// When writes a time for people, such as "3 May 2026, 15:04".
func When(at time.Time) string { return at.Local().Format("2 January 2006, 15:04") }

// Size writes a number of bytes for people, such as "412 MB".
func Size(bytes uint64) string {
	number, units := float64(bytes), []string{"B", "KB", "MB", "GB", "TB"}
	for number >= 1000 && len(units) > 1 {
		number, units = number/1024, units[1:]
	}
	digits := 0
	if number < 10 && units[0] != "B" {
		digits = 1
	}
	return strconv.FormatFloat(number, 'f', digits, 64) + " " + units[0]
}

// Sentence turns the text of an error into a sentence for users.
func Sentence(text string) string {
	text = strings.TrimSuffix(Clean(text), ".")
	if text == "" {
		return ""
	}
	return Capitalize(text) + "."
}

// Capitalize makes the first letter a capital one.
func Capitalize(text string) string {
	first, size := utf8.DecodeRuneInString(text)
	if size == 0 {
		return ""
	}
	return string(unicode.ToUpper(first)) + text[size:]
}

// Uncapitalize makes the first letter a small one, for the middle of a sentence. An abbreviation
// such as "USB disk" stays as it is.
func Uncapitalize(text string) string {
	first, size := utf8.DecodeRuneInString(text)
	if size == 0 {
		return ""
	}
	if second, _ := utf8.DecodeRuneInString(text[size:]); unicode.IsUpper(second) {
		return text
	}
	return string(unicode.ToLower(first)) + text[size:]
}

// ValidEmail reports whether a text is an email address, and nothing else.
func ValidEmail(address string) bool {
	parsed, err := mail.ParseAddress(address)
	return err == nil && parsed.Address == address
}
