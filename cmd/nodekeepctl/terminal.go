package main

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// maxPrintable bounds a text of another program on the terminal.
const maxPrintable = 1024

// printable returns text as a terminal may show it. The text comes from another
// program, such as whatever answers on the port of the server, or from what the
// agent has read from containers and repositories. Escape sequences could rewrite
// the screen, and characters that change the direction of the text could make it
// read as something else, so both become question marks. The result is one line
// of a bounded length.
func printable(text string) string {
	return printableUpTo(text, maxPrintable)
}

func printableUpTo(text string, limit int) string {
	const ellipsis = "…"
	cut := len(text) > limit
	if cut {
		end := limit - len(ellipsis)
		for end > 0 && !utf8.RuneStart(text[end]) {
			end--
		}
		text = text[:end]
	}
	// No replacement is longer than what it replaces.
	var out strings.Builder
	for i, r := range text {
		switch {
		case r == utf8.RuneError && !strings.HasPrefix(text[i:], string(utf8.RuneError)):
			out.WriteByte('?') // not UTF-8
		case r == '\n' || r == '\t' || r == '\r':
			out.WriteByte(' ')
		case unicode.IsPrint(r):
			out.WriteRune(r)
		default:
			out.WriteByte('?')
		}
	}
	if cut {
		out.WriteString(ellipsis)
	}
	return out.String()
}
