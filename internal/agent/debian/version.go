package debian

import (
	"cmp"
	"strings"
)

// Compare compares two versions like dpkg does: it is negative if a is older than b.
func Compare(a, b string) int {
	epochA, restA := cutEpoch(a)
	epochB, restB := cutEpoch(b)
	upstreamA, revisionA := cutRevision(restA)
	upstreamB, revisionB := cutRevision(restB)
	return cmp.Or(compareDigits(epochA, epochB), comparePart(upstreamA, upstreamB), comparePart(revisionA, revisionB))
}

func cutEpoch(version string) (epoch, rest string) {
	if before, after, ok := strings.Cut(version, ":"); ok {
		return before, after
	}
	return "", version
}

func cutRevision(version string) (upstream, revision string) {
	if i := strings.LastIndexByte(version, '-'); i >= 0 {
		return version[:i], version[i+1:]
	}
	return version, ""
}

func isDigit(c byte) bool { return '0' <= c && c <= '9' }

// order is the rank of a character: "~" is older than the end, and letters are older than
// all others.
func order(text string) int {
	if text == "" || isDigit(text[0]) {
		return 0
	}
	switch c := text[0]; {
	case c == '~':
		return -1
	case 'a' <= c|0x20 && c|0x20 <= 'z':
		return int(c)
	default:
		return int(c) + 256
	}
}

// comparePart compares texts and numbers in turn.
func comparePart(a, b string) int {
	for a != "" || b != "" {
		for order(a) != 0 || order(b) != 0 {
			if diff := cmp.Compare(order(a), order(b)); diff != 0 {
				return diff
			}
			a, b = a[1:], b[1:]
		}
		var numberA, numberB string
		numberA, a = cutDigits(a)
		numberB, b = cutDigits(b)
		if diff := compareDigits(numberA, numberB); diff != 0 {
			return diff
		}
	}
	return 0
}

func cutDigits(text string) (digits, rest string) {
	i := 0
	for i < len(text) && isDigit(text[i]) {
		i++
	}
	return text[:i], text[i:]
}

func compareDigits(a, b string) int {
	a, b = strings.TrimLeft(a, "0"), strings.TrimLeft(b, "0")
	return cmp.Or(cmp.Compare(len(a), len(b)), strings.Compare(a, b))
}
