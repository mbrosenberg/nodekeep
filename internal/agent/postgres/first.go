package postgres

import (
	"bytes"
	"io"
	"slices"
	"strings"
)

// firstUser takes the user of the first start out of a dump. The new server has it already, with a
// password that all scripts need until the end, also if it asks for one inside of its container.
type firstUser struct {
	name string
	// rights is the line that gives the user its rights and its password.
	rights []byte

	to      io.Writer
	pending []byte
	quote   byte // in which the next line begins, or zero
	created bool
	done    bool
}

func (f *firstUser) without(to io.Writer) io.Writer {
	f.to = to
	return f
}

// Write passes on all lines except for the two. All users come before any data.
func (f *firstUser) Write(data []byte) (int, error) {
	if f.done {
		return f.to.Write(data)
	}
	f.pending = append(f.pending, data...)
	for !f.done {
		end := bytes.IndexByte(f.pending, '\n') + 1
		if end == 0 {
			if len(f.pending) <= maxAnswer {
				return len(data), nil
			}
			f.done = true // No line about a user is that long.
			break
		}
		line := f.pending[:end]
		f.pending = f.pending[end:]
		if f.take(line) {
			continue
		}
		if _, err := f.to.Write(line); err != nil {
			return 0, err
		}
	}
	rest := f.pending
	f.pending = nil
	if _, err := f.to.Write(rest); err != nil {
		return 0, err
	}
	return len(data), nil
}

// take reports whether a line stays out of the dump. A name or a comment of another user can have
// several lines that look the same, but those are in quotes.
func (f *firstUser) take(line []byte) bool {
	quoted := f.quote != 0
	for _, b := range line {
		switch {
		case f.quote == 0 && (b == '\'' || b == '"'):
			f.quote = b
		case f.quote == b:
			f.quote = 0
		}
	}
	if quoted {
		return false
	}
	// PostgreSQL has quotes around some simple names too, because they are words of SQL.
	names := []string{f.name, quoteName(f.name)}
	if !f.created {
		f.created = slices.ContainsFunc(names, func(name string) bool { return string(line) == "CREATE ROLE "+name+";\n" })
		return f.created
	}
	f.done = slices.ContainsFunc(names, func(name string) bool { return bytes.HasPrefix(line, []byte("ALTER ROLE "+name+" WITH ")) })
	if f.done {
		f.rights = slices.Clone(line)
	}
	return f.done
}

func quoteName(name string) string { return `"` + strings.ReplaceAll(name, `"`, `""`) + `"` }
