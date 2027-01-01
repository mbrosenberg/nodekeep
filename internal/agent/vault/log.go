package vault

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"strings"
	"sync"
	"time"
)

const (
	// maxLogBytes is how much of the end of each file is read.
	maxLogBytes = 8 << 20
	// maxLine bounds a line. An app decides how long the names in its requests are.
	maxLine = 1 << 20
)

// What an app has done with the secrets at a path.
const (
	ActionRead    = "read"
	ActionChanged = "changed"
)

// Read is one request of an app to OpenBao.
type Read struct {
	Time         time.Time
	App          string
	Action, Path string
	Address      string
	Refused      bool
}

// Log is the log of OpenBao. It remembers what it has read, because the files are long, and only
// grow until another one begins.
type Log struct {
	// Old and Current are the names of the files.
	Old, Current string

	mu    sync.Mutex
	reads []Read
	// file is the current one, or nil if it was not there, and next is where its first line begins that
	// nobody has read yet.
	file fs.FileInfo
	next int64
}

// Reads returns the requests of apps, the oldest first.
func (l *Log) Reads() ([]Read, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	info, err := os.Stat(l.Current)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if info == nil || l.file == nil || !os.SameFile(info, l.file) || info.Size() < l.next {
		l.reads, l.file, l.next = nil, nil, 0
		if _, err := l.scan(l.Old, 0); err != nil {
			return nil, err
		}
	}
	next, err := l.scan(l.Current, l.next)
	if err != nil {
		l.file = nil // The next one begins again.
		return nil, err
	}
	l.file, l.next = info, next
	// Whoever has the list must not see what comes later.
	return l.reads[:len(l.reads):len(l.reads)], nil
}

// scan reads the lines of a file from a place on, or only the last ones if there are too many. It
// returns where the first line begins that is not complete yet.
func (l *Log) scan(name string, from int64) (int64, error) {
	file, err := os.Open(name)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return 0, err
	}
	start := max(from, info.Size()-maxLogBytes)
	lines := bufio.NewReaderSize(io.NewSectionReader(file, start, info.Size()-start), maxLine)
	// Nothing useful comes before the first end of a line there.
	next, at, skip := start, start, start > from
	for {
		line, err := lines.ReadSlice('\n')
		at += int64(len(line))
		switch {
		case errors.Is(err, bufio.ErrBufferFull):
			skip = true
			continue
		case errors.Is(err, io.EOF):
			return next, nil
		case err != nil:
			return 0, err
		}
		if read, ok := parseRead(line); ok && !skip {
			l.reads = append(l.reads, read)
		}
		next, skip = at, false
	}
}

func parseRead(line []byte) (Read, bool) {
	// Most lines are about Nodekeep. This is much faster than decoding all of them.
	if !bytes.Contains(line, []byte(`"type":"response"`)) || !bytes.Contains(line, []byte(`"role_name":"`+rolePrefix)) || bytes.Contains(line, []byte(`"role_name":"`+agentPrefix)) {
		return Read{}, false
	}
	var entry struct {
		Time time.Time
		Auth struct {
			Metadata struct {
				Role string `json:"role_name"`
			}
		}
		Request struct {
			Operation, Path string
			Address         string `json:"remote_address"`
		}
		Error string
	}
	if json.Unmarshal(line, &entry) != nil {
		return Read{}, false
	}
	path, ok := strings.CutPrefix(entry.Request.Path, DataPath(""))
	if !ok {
		if path, ok = strings.CutPrefix(entry.Request.Path, mount+"/metadata/"); !ok && entry.Error == "" {
			return Read{}, false // Its sign-in, for example.
		}
	}
	app, _, _ := strings.Cut(strings.TrimPrefix(entry.Auth.Metadata.Role, rolePrefix), ".")
	read := Read{Time: entry.Time, App: app, Action: ActionRead, Path: path, Address: entry.Request.Address, Refused: entry.Error != ""}
	if entry.Request.Operation != "read" && entry.Request.Operation != "list" {
		read.Action = ActionChanged
	}
	return read, true
}
